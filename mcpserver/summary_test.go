package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ReCasaOS/ReCasaOS-MCP/catalogue"
	"github.com/ReCasaOS/ReCasaOS-MCP/service"
)

func reply(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

func status(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

func utilBody(sent, recv int) string {
	return fmt.Sprintf(`{"data":{"cpu":{"percent":5,"per_core":[4,6],"temperature":41},"mem":{"total":100,"available":60,"used":40},"net":[{"bytesSent":%d,"bytesRecv":%d}]}}`, sent, recv)
}

const (
	disksBody   = `{"data":{"disks":[{"name":"sda","model":"WDC","temperature":34,"smart_status":"passed","health":"true"}]}}`
	storageBody = `{"data":[{"children":[{"label":"DATA","mount_point":"/DATA","size":"3600","used":"1200","avail":"2400"}]}]}`
	versionBody = `{"data":{"current_version":"0.5.281","need_update":true,"version":{"version":"0.5.282"}}}`
)

// serveAll makes the four sources answer.
func (f *fixture) serveAll() {
	f.setAction("GET /v1/sys/utilization", reply(utilBody(100, 300)))
	f.setAction("GET /v1/disks", reply(disksBody))
	f.setAction("GET /v1/storage", reply(storageBody))
	f.setAction("GET /v1/sys/version/check", reply(versionBody))
}

func (f *fixture) getSummary(plain string) (*http.Response, Summary, map[string]any) {
	f.t.Helper()
	req, _ := http.NewRequest("GET", f.summary.URL, nil)
	if plain != "" {
		req.Header.Set("Authorization", "Bearer "+plain)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	var raw map[string]any
	var s Summary
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &raw)
	_ = json.Unmarshal(b, &s)
	return resp, s, raw
}

func journalLines(f *fixture) []string {
	b, _ := os.ReadFile(f.journal)
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestSummaryWithAReadToken(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	var query sync.Map
	f.setAction("GET /v1/storage", func(w http.ResponseWriter, r *http.Request) {
		query.Store("q", r.URL.RawQuery)
		reply(storageBody)(w, r)
	})
	plain, _ := f.token(service.LevelRead, 1)
	resp, body, raw := f.getSummary(plain)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("status %d, type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if body.Schema != 1 || body.Version == nil || *body.Version != "0.5.281" {
		t.Fatalf("schema/version: %+v", body)
	}
	if body.CPU == nil || body.CPU.Model == nil || *body.CPU.Model != "Intel(R) Core(TM) i5-8500 CPU @ 3.00GHz" {
		t.Fatalf("cpu: %+v", body.CPU)
	}
	if errs, ok := raw["errors"].([]any); !ok || len(errs) != 0 {
		t.Fatalf("errors: %v", raw["errors"])
	}
	if len(body.Disks) != 1 || len(body.Volumes) != 1 || body.Memory == nil || body.Update == nil || !body.Update.Available {
		t.Fatalf("body: %+v", body)
	}
	if f.actionHits.Load() != 4 {
		t.Fatalf("action hits %d", f.actionHits.Load())
	}
	if q, _ := query.Load("q"); q != "system=1" {
		t.Fatalf("storage query %v", q)
	}
}

func TestSummaryWithoutATokenIs401(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	resp, _, _ := f.getSummary("")
	if resp.StatusCode != 401 || f.gatewayHits.Load() != 0 {
		t.Fatalf("status %d, gateway hits %d", resp.StatusCode, f.gatewayHits.Load())
	}
}

func TestSummaryWithAFullTokenAlsoWorks(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	plain, _ := f.token(service.LevelFull, 1)
	if resp, _, _ := f.getSummary(plain); resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestSummaryKeepsWhatAnswered(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	f.setAction("GET /v1/disks", status(500, `{"success":500}`))
	f.setAction("GET /v1/storage", reply("<html>"))
	plain, _ := f.token(service.LevelRead, 1)
	resp, body, raw := f.getSummary(plain)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got := strings.Join(body.Errors, ","); got != "disks,storage" {
		t.Fatalf("errors %q", got)
	}
	if d, v := raw["disks"].([]any), raw["volumes"].([]any); len(d) != 0 || len(v) != 0 {
		t.Fatalf("disks %v volumes %v", d, v)
	}
	if body.CPU == nil || body.Version == nil {
		t.Fatalf("body: %+v", body)
	}
}

func TestSummaryAStatusOtherThan200IsAFailedSource(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	f.setAction("GET /v1/sys/version/check", status(403, versionBody))
	plain, _ := f.token(service.LevelRead, 1)
	_, body, _ := f.getSummary(plain)
	if strings.Join(body.Errors, ",") != "version" || body.Version != nil {
		t.Fatalf("body: %+v", body)
	}
}

func TestSummaryWhenNothingAnswersIs502(t *testing.T) {
	f := newFixture(t)
	for _, k := range summarySources {
		f.setAction(k, status(500, `{}`))
	}
	plain, _ := f.token(service.LevelRead, 1)
	resp, _, raw := f.getSummary(plain)
	if resp.StatusCode != 502 || raw["message"] != "the box did not answer" {
		t.Fatalf("status %d, %v", resp.StatusCode, raw)
	}
}

func TestSummaryOfADeletedAccountIs401(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	plain, _ := f.token(service.LevelRead, 1)
	f.setStatus(1, 404)
	resp, _, raw := f.getSummary(plain)
	if msg, _ := raw["message"].(string); resp.StatusCode != 401 || !strings.Contains(msg, "no longer exists") {
		t.Fatalf("status %d, %v", resp.StatusCode, raw)
	}
}

func TestSummaryNetworkRate(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	plain, _ := f.token(service.LevelRead, 1)
	_, first, _ := f.getSummary(plain)
	f.clock.add(10 * time.Second)
	f.setAction("GET /v1/sys/utilization", reply(utilBody(1100, 2300)))
	_, second, _ := f.getSummary(plain)
	if first.Network != nil {
		t.Fatalf("first: %+v", first.Network)
	}
	if second.Network == nil || second.Network.Up != 100 || second.Network.Down != 200 {
		t.Fatalf("second: %+v", second.Network)
	}
}

func TestSummaryJournalIsThrottled(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	plain, _ := f.token(service.LevelRead, 1)
	for range 3 {
		f.getSummary(plain)
	}
	if got := journalLines(f); len(got) != 1 || !strings.HasSuffix(got[0], "summary\t-\t200") {
		t.Fatalf("lines: %q", got)
	}
	f.clock.add(61 * time.Minute)
	f.getSummary(plain)
	if got := journalLines(f); len(got) != 2 {
		t.Fatalf("lines: %q", got)
	}
	f.setAction("GET /v1/disks", status(500, `{}`))
	f.getSummary(plain)
	f.getSummary(plain)
	got := journalLines(f)
	if len(got) != 3 || !strings.HasSuffix(got[2], "summary\t-\tpartial") {
		t.Fatalf("lines: %q", got)
	}
}

func TestSummaryReadsOnlyReadActions(t *testing.T) {
	classes := catalogue.Classes()
	for _, id := range summarySources {
		if classes[id] != catalogue.Read {
			t.Errorf("%s is not a read action", id)
		}
	}
}

func TestSummaryFailedUtilizationLeavesNoCPUAndTheRateUntouched(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	plain, _ := f.token(service.LevelRead, 1)
	f.getSummary(plain)
	f.clock.add(10 * time.Second)
	f.setAction("GET /v1/sys/utilization", status(500, `{}`))
	_, body, raw := f.getSummary(plain)
	if raw["cpu"] != nil || raw["memory"] != nil || raw["network"] != nil || strings.Join(body.Errors, ",") != "utilization" {
		t.Fatalf("body: %v", raw)
	}
	f.clock.add(10 * time.Second)
	f.setAction("GET /v1/sys/utilization", reply(utilBody(1100, 2300)))
	_, last, _ := f.getSummary(plain)
	// 20 s since the only stored reading: the failed call stored nothing
	if last.Network == nil || last.Network.Up != 50 || last.Network.Down != 100 {
		t.Fatalf("network: %+v", last.Network)
	}
}

func TestSummaryNetworkRateIsTimedAtTheUtilizationReading(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	plain, _ := f.token(service.LevelRead, 1)
	// the first poll waits 9 s on a slow source after the counters were read
	served := make(chan struct{})
	f.setAction("GET /v1/sys/utilization", func(w http.ResponseWriter, r *http.Request) {
		reply(utilBody(100, 300))(w, r)
		close(served)
	})
	f.setAction("GET /v1/disks", func(w http.ResponseWriter, r *http.Request) {
		<-served
		time.Sleep(200 * time.Millisecond) // let the handler read the utilization reply first
		f.clock.add(9 * time.Second)
		reply(disksBody)(w, r)
	})
	f.getSummary(plain)
	f.setAction("GET /v1/disks", reply(disksBody))
	f.clock.add(1 * time.Second)
	f.setAction("GET /v1/sys/utilization", reply(utilBody(1100, 2300)))
	_, second, _ := f.getSummary(plain)
	// the readings are 10 s apart (9 s wait + 1 s), not 1 s as the end of the first poll suggests
	if second.Network == nil || second.Network.Up != 100 || second.Network.Down != 200 {
		t.Fatalf("second: %+v", second.Network)
	}
}

func TestSummaryReadsTheVersionOnceAWindow(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	var hits atomic.Int32
	f.setAction("GET /v1/sys/version/check", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		reply(versionBody)(w, r)
	})
	plain, _ := f.token(service.LevelRead, 1)
	_, a, _ := f.getSummary(plain)
	f.clock.add(time.Minute)
	_, b, _ := f.getSummary(plain)
	if hits.Load() != 1 || !reflect.DeepEqual(a.Version, b.Version) || !reflect.DeepEqual(a.Update, b.Update) || b.Version == nil || b.Update == nil {
		t.Fatalf("hits %d, %+v / %+v", hits.Load(), a, b)
	}
	f.clock.add(10 * time.Minute)
	f.getSummary(plain)
	if hits.Load() != 2 {
		t.Fatalf("hits %d after the window", hits.Load())
	}
}

func TestSummaryKeepsAFailedVersionForTheWindow(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	var hits atomic.Int32
	f.setAction("GET /v1/sys/version/check", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		status(500, `{}`)(w, r)
	})
	plain, _ := f.token(service.LevelRead, 1)
	_, a, _ := f.getSummary(plain)
	f.clock.add(time.Minute)
	_, b, _ := f.getSummary(plain)
	for _, s := range []Summary{a, b} {
		if strings.Join(s.Errors, ",") != "version" || s.Version != nil || s.Update != nil {
			t.Fatalf("body: %+v", s)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("hits %d", hits.Load())
	}
	if got := journalLines(f); len(got) != 1 || !strings.HasSuffix(got[0], "summary	-	partial") {
		t.Fatalf("lines: %q", got)
	}
}

func TestSummaryDoesNotKeepAVersionReadTheCallerHungUpOn(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	var hits atomic.Int32
	entered := make(chan struct{})
	f.setAction("GET /v1/sys/version/check", func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			close(entered)
			<-r.Context().Done() // held until the summary gives up on it
			return
		}
		reply(versionBody)(w, r)
	})
	plain, _ := f.token(service.LevelRead, 1)
	ctx, hangUp := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", f.summary.URL, nil)
	req.Header.Set("Authorization", "Bearer "+plain)
	go func() {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-entered
	hangUp()
	// the hung-up request still journals once its sources are done
	for deadline := time.Now().Add(5 * time.Second); len(journalLines(f)) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the hung-up request never finished")
		}
	}
	_, s, _ := f.getSummary(plain)
	if len(s.Errors) != 0 || s.Version == nil || hits.Load() != 2 {
		t.Fatalf("hits %d, body %+v", hits.Load(), s)
	}
}

func TestSummaryAllFailedStillIs502WithAReusedVersionFailure(t *testing.T) {
	f := newFixture(t)
	f.serveAll()
	f.setAction("GET /v1/sys/version/check", status(500, `{}`))
	plain, _ := f.token(service.LevelRead, 1)
	f.getSummary(plain)
	for _, k := range summarySources {
		f.setAction(k, status(500, `{}`))
	}
	f.clock.add(time.Minute)
	if resp, _, _ := f.getSummary(plain); resp.StatusCode != 502 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}
