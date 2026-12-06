package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ReCasaOS/ReCasaOS-MCP/service"
)

// summarySources are catalogue action ids, all read-only; the names in Summary.Errors follow them.
var summarySources = []string{"GET /v1/sys/utilization", "GET /v1/disks", "GET /v1/storage", "GET /v1/sys/version/check"}

var summarySourceNames = []string{"utilization", "disks", "storage", "version"}

const (
	sourceTimeout = 10 * time.Second
	journalEvery  = time.Hour
	versionEvery  = 10 * time.Minute
)

// summary answers GET /v2/mcp/summary: the box's health, resources and disks in one document.
type summary struct {
	deps Deps
	now  func() time.Time
	rate rate

	mu      sync.Mutex
	written map[string]time.Time // journal lines by token id and status, to write each once an hour
	version versionRead          // the last version look-up, box-wide
}

// versionRead is kept because the core caches a look-up only when it succeeds: offline, every poll
// would make it reach out again.
type versionRead struct {
	at  time.Time
	ver *string
	upd *Update
	err error
}

// SummaryHandler serves GET /v2/mcp/summary behind the same guard as Handler, with its own limiters.
func SummaryHandler(deps Deps) http.Handler {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	note := deps.Note
	if note == nil {
		note = func(string, string, int) {}
	}
	s := &summary{deps: deps, now: now, written: map[string]time.Time{}}
	return &guard{tokens: deps.Tokens, limit: newLimiter(now, maxAddresses), refused: newLimiter(now, maxAddresses), note: note, next: s}
}

func (s *summary) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	t, ok := tokenFrom(r.Context())
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var (
		util  utilization
		disks []Disk
		vols  []Volume
		ver   *string
		upd   *Update
		errs  = make([]error, len(summarySources))
		wg    sync.WaitGroup
		// utilAt is when the counters were read, not when the slowest source answered
		utilAt time.Time
	)
	parse := []func([]byte) error{
		func(b []byte) (err error) { utilAt = s.now(); util, err = parseUtilization(b); return },
		func(b []byte) (err error) { disks, err = parseDisks(b); return },
		func(b []byte) (err error) { vols, err = parseStorage(b); return },
	}
	for i, id := range summarySources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i == 3 {
				ver, upd, errs[i] = s.readVersion(r.Context(), t)
				return
			}
			errs[i] = s.fetch(r.Context(), t, id, parse[i])
		}()
	}
	wg.Wait()

	failed := 0
	out := Summary{Schema: 1}
	for i, err := range errs {
		if errors.Is(err, service.ErrAccountGone) {
			s.answer(w, t, http.StatusUnauthorized, "401", "the account this token belongs to no longer exists", errs)
			return
		}
		if err != nil {
			failed++
			out.Errors = append(out.Errors, summarySourceNames[i])
		}
	}
	if failed == len(errs) {
		s.answer(w, t, http.StatusBadGateway, "502", "the box did not answer", errs)
		return
	}
	if errs[0] == nil {
		out.CPU, out.Memory, out.GPU = util.CPU, util.Memory, util.GPU
		out.Network = s.rate.next(util.Sent, util.Received, utilAt)
	}
	if errs[1] == nil {
		out.Disks = disks
	}
	if errs[2] == nil {
		out.Volumes = vols
	}
	if errs[3] == nil {
		out.Version, out.Update = ver, upd
	}
	root := s.deps.ProcRoot
	if root == "" {
		root = "/"
	}
	l := readLocal(root)
	out.UptimeSeconds, out.Load, out.RebootRequired = l.Uptime, l.Load, l.Reboot
	// a cpu part without a reading would show 0 %: the model alone makes no part
	if l.Model != nil && out.CPU != nil {
		out.CPU.Model = l.Model
	}

	status := "200"
	if failed > 0 {
		status = "partial"
	}
	s.journal(t, status, errs)
	writeJSON(w, http.StatusOK, out)
}

// fetch calls one source as the token's account; anything but a whole 200 that parses is a failure.
func (s *summary) fetch(ctx context.Context, t service.Token, id string, parse func([]byte) error) error {
	ctx, cancel := context.WithTimeout(ctx, sourceTimeout)
	defer cancel()
	method, path, _ := strings.Cut(id, " ")
	var q url.Values
	if id == "GET /v1/storage" {
		q = url.Values{"system": {"1"}}
	}
	rep, err := s.deps.Box.Do(ctx, t.Account, method, path, q, nil)
	switch {
	case err != nil:
		return err
	case rep.Status != http.StatusOK || rep.Truncated:
		return errors.New("the source did not answer in full")
	}
	return parse(rep.Body)
}

// readVersion reads the version source at most once per versionEvery and reuses its result, error included.
func (s *summary) readVersion(ctx context.Context, t service.Token) (*string, *Update, error) {
	s.mu.Lock()
	c := s.version
	s.mu.Unlock()
	if !c.at.IsZero() && s.now().Sub(c.at) < versionEvery {
		return c.ver, c.upd, c.err
	}
	c = versionRead{}
	c.err = s.fetch(ctx, t, summarySources[3], func(b []byte) (err error) { c.ver, c.upd, err = parseVersion(b); return })
	// a gone account is the token's failure and a hung-up caller is the caller's, not the box's
	if !errors.Is(c.err, service.ErrAccountGone) && ctx.Err() == nil {
		c.at = s.now()
		s.mu.Lock()
		s.version = c
		s.mu.Unlock()
	}
	return c.ver, c.upd, c.err
}

// answer sends a refusal and journals it.
func (s *summary) answer(w http.ResponseWriter, t service.Token, code int, status, message string, errs []error) {
	s.journal(t, status, errs)
	writeJSON(w, code, map[string]string{"message": message})
}

// journal writes one line per token and status an hour: dashboards poll every few seconds.
// The sources' unexpected errors go to the log at the same pace, so an outage cannot flood it.
func (s *summary) journal(t service.Token, status string, errs []error) {
	key, now := t.ID+"\x00"+status, s.now()
	s.mu.Lock()
	last, seen := s.written[key]
	if seen && now.Sub(last) < journalEvery {
		s.mu.Unlock()
		return
	}
	s.written[key] = now
	s.mu.Unlock()
	s.deps.Journal.Write(t, "summary", "-", status)
	for i, err := range errs {
		if err != nil {
			logUnexpected("a summary source could not be read", summarySources[i], err)
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
