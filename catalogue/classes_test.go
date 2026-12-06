package catalogue_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/ReCasaOS/ReCasaOS-MCP/catalogue"
	"github.com/ReCasaOS/ReCasaOS-MCP/service"
)

var params = regexp.MustCompile(`:[A-Za-z_]\w*|\{[^}]*\}`)

// norm makes ":id" and "{anything}" the same, so routes.txt compares to descriptions.
func norm(s string) string { return params.ReplaceAllString(s, "{}") }

// lines reads a data file: one entry per line, "#" comments and blanks skipped.
func lines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out
}

// described returns every action of testdata/specs, by id.
func described(t *testing.T) map[string]service.Action {
	t.Helper()
	files, _ := filepath.Glob("../testdata/specs/*.yaml")
	if len(files) != 7 {
		t.Fatalf("%d descriptions in testdata/specs, want 7", len(files))
	}
	out := map[string]service.Action{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		as, err := service.ParseActions(raw)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, a := range as {
			if _, dup := out[a.ID]; dup {
				t.Fatalf("%s: %s is described twice", f, a.ID)
			}
			out[a.ID] = a
		}
	}
	return out
}

// embeddedActions returns every action of the embedded descriptions, by id.
func embeddedActions(t *testing.T) map[string]service.Action {
	t.Helper()
	out := map[string]service.Action{}
	for name, raw := range catalogue.Embedded() {
		as, err := service.ParseActions(raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, a := range as {
			if _, dup := out[a.ID]; dup {
				t.Fatalf("%s: %s is described twice", name, a.ID)
			}
			out[a.ID] = a
		}
	}
	return out
}

// everyDescribed is the box's descriptions and the embedded ones.
func everyDescribed(t *testing.T) map[string]service.Action {
	t.Helper()
	out := described(t)
	for id, a := range embeddedActions(t) {
		out[id] = a
	}
	return out
}

var ownRoutes = []string{
	"POST /v2/mcp/server", "GET /v2/mcp/status", "GET /v2/mcp/tokens", "POST /v2/mcp/tokens",
	"DELETE /v2/mcp/tokens/{id}", "POST /v1/users/internal/access-token",
}

func TestEveryClassIsKnown(t *testing.T) {
	for id, c := range catalogue.Classes() {
		if !c.Valid() {
			t.Errorf("%s: %q is not a class", id, c)
		}
	}
}

func TestEveryDescribedActionIsClassedOrCounted(t *testing.T) {
	classes := catalogue.Classes()
	var missing []string
	for id := range described(t) {
		if _, ok := classes[id]; !ok {
			missing = append(missing, id)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("%d described actions have no class:\n%s", len(missing), strings.Join(missing, "\n"))
	}
}

func TestNoClassWithoutARoute(t *testing.T) {
	known := map[string]bool{}
	for id := range everyDescribed(t) {
		known[id] = true
	}
	for _, l := range lines(t, "../testdata/routes.txt") {
		known[norm(l)] = true
	}
	for _, l := range ownRoutes {
		known[norm(l)] = true
	}
	for id := range catalogue.Classes() {
		if !known[id] && !known[norm(id)] {
			t.Errorf("%s is neither described, nor a route of the box, nor the module's own: a typo?", id)
		}
	}
}

func TestEveryRouteIsDescribedOrListedUncovered(t *testing.T) {
	desc := map[string]bool{}
	for id := range everyDescribed(t) {
		desc[norm(id)] = true
	}
	routes := map[string]bool{}
	for _, l := range lines(t, "../testdata/routes.txt") {
		routes[norm(l)] = true
	}
	uncovered := map[string]bool{}
	for _, l := range lines(t, "uncovered.txt") {
		uncovered[norm(l)] = true
		if desc[norm(l)] {
			t.Errorf("uncovered.txt lists %s, which is described", l)
		}
		if !routes[norm(l)] {
			t.Errorf("uncovered.txt lists %s, which is not in routes.txt", l)
		}
	}
	for r := range routes {
		if !desc[r] && !uncovered[r] {
			t.Errorf("%s is neither described nor in uncovered.txt", r)
		}
	}
}

func TestOwnRoutesAreNever(t *testing.T) {
	classes := catalogue.Classes()
	for _, id := range ownRoutes {
		if classes[id] != catalogue.Never {
			t.Errorf("%s is %q, want never", id, classes[id])
		}
	}
	for id, c := range classes {
		if strings.Contains(id, " /v2/mcp/") && c != catalogue.Never {
			t.Errorf("%s is %q, want never", id, c)
		}
	}
}

func TestSourcesAreTheSevenDescriptions(t *testing.T) {
	want := []string{
		"/doc/v2/casaos/openapi.yaml", "/doc/v2/app_management/openapi.yaml", "/v1doc/v1/app_management/openapi_v1.yaml",
		"/doc/v2/local_storage/openapi.yaml", "/doc/v2/users/openapi.yaml", "/doc/v2/virt_management/openapi.yaml",
		"/doc/v2/vuln_scan/openapi.yaml",
	}
	if got := catalogue.Sources(); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("got %v", got)
	}
}

// Actions known to answer with a secret (or to take one): never plain reads.
func TestKnownSecretsAreNotRead(t *testing.T) {
	known := []string{
		"GET /v1/sys/weather",
		"GET /v1/container/docker-location",
		"GET /v1/folder",
		"GET /v1/folder/size",
		"GET /v1/folder/count",
		"GET /v1/file/search",
		"GET /v1/file/trash",
		"GET /v1/file/peers",
		"GET /v1/users",
		"GET /v1/users/name",
		"GET /v1/users/current",
		"GET /v1/users/{account}",
		"GET /v1/users/current/custom/{key}",
		"GET /v1/fleet",
		"GET /v1/fleet/backups",
		"GET /v1/fleet/remote",
		"GET /v1/samba/connections",
		"GET /v1/share",
		"GET /v1/share/guard",
		"GET /v1/share/guard/bans",
		"GET /v1/share/guard/events",
		"GET /v1/share/guard/relay-refusals",
		"GET /v1/cloud",
		"GET /v1/disks/snapraid",
		"GET /v1/container/{id}",
		"GET /v1/container/{id}/compose",
		"GET /v2/app_management/backup/destinations/{name}/restic/password",
		"GET /v2/app_management/backup/destinations/{name}/folders",
		"GET /v2/app_management/backup/destinations/{name}/runs",
		"GET /v2/app_management/backup/destinations/{name}/runs/{app}/{stamp}/files",
		"GET /v2/app_management/git/{app}/tags",
		"GET /v2/app_management/appstore",
		"GET /v2/app_management/compose",
		"GET /v2/app_management/compose/{id}",
		"GET /v2/app_management/compose/{id}/containers",
		"GET /v2/app_management/compose/{id}/containers/{containerId}/health",
		"GET /v2/app_management/compose/{id}/env",
		"GET /v2/app_management/compose/{id}/logs",
		"GET /v2/app_management/container/{id}/detail",
		"GET /v2/app_management/container/{id}/files/content",
		"GET /v2/app_management/git/{app}",
		"GET /v2/app_management/global",
		"GET /v2/app_management/global/{key}",
		"GET /v2/app_management/logs",
		"GET /v2/casaos/zt/info",
		"GET /v2/virt_management/images/downloads",
		"PUT /v2/app_management/backup/destinations/{name}/restic",
		"GET /v1/sys/alerts",
		"GET /v1/sys/debug",
		"GET /v1/sys/docker/update/status",
		"GET /v1/sys/feeds",
		"GET /v1/sys/logs",
		"GET /v1/sys/os/upgrade/runbook",
		"GET /v1/sys/os/upgrade/status",
		"GET /v1/sys/packages/update/status",
		"GET /v1/sys/os/upgrade/plan",
		"GET /v1/sys/modules/{name}/status",
		"GET /v1/sys/widgets",
		"GET /v1/sys/widgets/{id}/card",
	}
	classes := catalogue.Classes()
	for _, id := range known {
		c, ok := classes[id]
		if !ok {
			t.Errorf("%s has no class", id)
		} else if c == catalogue.Read {
			t.Errorf("%s answers with a secret, it cannot be read", id)
		}
	}
}

// A deliberate, visible edit is needed to change the class of any described action,
// the box's and the embedded ones alike. 186 are described by the box, the others by the files of v1/.
func TestClassCounts(t *testing.T) {
	want := map[catalogue.Class]int{
		catalogue.Read: 95, catalogue.Secret: 58, catalogue.Change: 77, catalogue.Danger: 100, catalogue.Never: 87,
	}
	got := map[catalogue.Class]int{}
	classes := catalogue.Classes()
	for id := range everyDescribed(t) {
		got[classes[id]]++
	}
	for c, n := range want {
		if got[c] != n {
			t.Errorf("%s: %d described actions, want %d", c, got[c], n)
		}
	}
	if len(got) != len(want) {
		t.Errorf("classes in use %v, want %v", got, want)
	}
}

func TestNoActingReadThroughACallerChosenHost(t *testing.T) {
	const id = "GET /v2/app_management/web/frame-check"
	if c := catalogue.Classes()[id]; c != catalogue.Change {
		t.Errorf("%s makes the box call a host the caller chooses: class %q, want change", id, c)
	}
}

func TestAReadThatContactsARemoteIsNotAPlainRead(t *testing.T) {
	want := map[string]catalogue.Class{
		"POST /v2/app_management/backup/destinations/{name}/check":                   catalogue.Change,
		"GET /v2/app_management/backup/destinations/{name}/folders":                  catalogue.Secret,
		"GET /v2/app_management/backup/destinations/{name}/runs":                     catalogue.Secret,
		"GET /v2/app_management/backup/destinations/{name}/runs/{app}/{stamp}/files": catalogue.Secret,
		"GET /v2/app_management/git/{app}/tags":                                      catalogue.Secret,
	}
	classes := catalogue.Classes()
	for id, c := range want {
		if classes[id] != c {
			t.Errorf("%s is %q, want %q", id, classes[id], c)
		}
	}
}

// Whatever opens the box more than before, or cuts someone off, goes through destroy;
// whatever takes a password or hands back a way in for one person is offered to nobody.
func TestSharingThatExposesIsDanger(t *testing.T) {
	classes := catalogue.Classes()
	for _, id := range []string{
		"POST /v1/samba/shares",
		"PUT /v1/samba/shares/{id}",
		"DELETE /v1/samba/shares/{id}",
		"DELETE /v1/samba/connections/{id}",
		"DELETE /v1/samba/users/{username}",
		"PUT /v1/samba/users/{username}/shares",
		"PUT /v1/share/apps/{name}",
		"DELETE /v1/share/apps",
		"DELETE /v1/share/apps/{name}",
		"PUT /v1/share/guard/protection",
		"PUT /v1/share/guard/box",
		"PUT /v1/share/guard/apps/{name}",
		"PUT /v1/share/guard/relay",
		"PUT /v1/share/guard/people/{id}",
		"DELETE /v1/share/guard/people/{id}",
		"DELETE /v1/share/guard/bans/{key}",
	} {
		if classes[id] != catalogue.Danger {
			t.Errorf("%s is %q, want danger", id, classes[id])
		}
	}
	for _, id := range []string{
		"POST /v1/samba/connections",
		"POST /v1/samba/users",
		"PUT /v1/samba/users/{username}/password",
		"POST /v1/share/guard/people",
		"POST /v1/share/guard/people/{id}/code",
		"PUT /v1/share/name",
	} {
		if classes[id] != catalogue.Never {
			t.Errorf("%s is %q, want never", id, classes[id])
		}
	}
}

// The relay to another box forwards calls with the master's authority, a join or pairing
// code is a way in, and a relay or master address named by the caller is one too: none is
// offered. What cuts a box or a device off is danger.
func TestFleetHandsOverNothing(t *testing.T) {
	classes := catalogue.Classes()
	for _, id := range []string{
		"GET /v1/fleet/boxes/{id}/relay/*",
		"POST /v1/fleet/boxes/{id}/relay/*",
		"PUT /v1/fleet/boxes/{id}/relay/*",
		"PATCH /v1/fleet/boxes/{id}/relay/*",
		"DELETE /v1/fleet/boxes/{id}/relay/*",
		"GET /v1/fleet/tunnel",
		"POST /v1/fleet/boxes",
		"POST /v1/fleet/boxes/{id}/code",
		"POST /v1/fleet/remote/devices",
		"PUT /v1/fleet/member",
		"PUT /v1/fleet/master",
		"PUT /v1/fleet/relay",
		"PUT /v1/fleet/remote",
	} {
		if classes[id] != catalogue.Never {
			t.Errorf("%s is %q, want never", id, classes[id])
		}
	}
	for _, id := range []string{
		"DELETE /v1/fleet/member",
		"DELETE /v1/fleet/boxes/{id}",
		"PATCH /v1/fleet/boxes/{id}",
		"DELETE /v1/fleet/remote/devices/{id}",
	} {
		if classes[id] != catalogue.Danger {
			t.Errorf("%s is %q, want danger", id, classes[id])
		}
	}
}

// Signing in, passwords, two-factor, tokens and the creation or deletion of an account are
// not offered, nor giving an account folders or saving a setting: both decide what
// someone later reaches or opens. What else changes an account is danger.
func TestAccountsGiveNoWayIn(t *testing.T) {
	classes := catalogue.Classes()
	for _, id := range []string{
		"POST /v1/users/login",
		"POST /v1/users/register",
		"POST /v1/users/refresh",
		"GET /v1/users/status",
		"POST /v1/users/2fa/setup",
		"POST /v1/users/2fa/enable",
		"POST /v1/users/2fa/disable",
		"POST /v1/users/2fa/verify",
		"PUT /v1/users/current/password",
		"POST /v1/users/current/sessions/end",
		"POST /v1/users/recovery/login",
		"POST /v1/users/passkeys/login/begin",
		"POST /v1/users/passkeys/login/finish",
		"GET /v1/users/current/passkeys",
		"PUT /v1/users/current/passkeys/{id}",
		"DELETE /v1/users/current/passkeys/{id}",
		"POST /v1/users/current/passkeys/register/begin",
		"POST /v1/users/current/passkeys/register/finish",
		"POST /v1/users/current/passkeys/confirm/begin",
		"POST /v1/users/current/passkeys/confirm/finish",
		"POST /v1/users/current/recovery-codes/confirm",
		"POST /v1/users/current/passwordless",
		"POST /v1/users/current/recovery-codes",
		"POST /v1/users/internal/access-token",
		"GET /v1/users/role/{id}",
		"POST /v1/users",
		"DELETE /v1/users/{account}",
		"GET /v1/users/avatar",
		"PUT /v1/users/avatar",
		"GET /v1/users/image",
		"POST /v1/users/current/image/{key}",
		"PUT /v1/users/{id}/folders",
		"POST /v1/users/current/custom/{key}",
	} {
		if classes[id] != catalogue.Never {
			t.Errorf("%s is %q, want never", id, classes[id])
		}
	}
	for _, id := range []string{
		"PUT /v1/users/current",
		"PUT /v1/users/login-style",
		"PUT /v1/users/{id}/rights",
		"DELETE /v1/users/current/custom/{key}",
		"PUT /v1/users/current/image/{key}",
		"DELETE /v1/users/current/image",
	} {
		if classes[id] != catalogue.Danger {
			t.Errorf("%s is %q, want danger", id, classes[id])
		}
	}
}

// The content of a file is neither read nor written, and nothing is moved, copied,
// renamed, deleted outside the trash or created as a file: none is offered. The trash,
// cancelling a task and creating a folder are danger; names are secret.
func TestFilesKeepTheirContent(t *testing.T) {
	classes := catalogue.Classes()
	for _, id := range []string{
		"GET /v1/file",
		"GET /v1/file/content",
		"PUT /v1/file",
		"GET /v1/file/upload",
		"POST /v1/file/upload",
		"GET /v1/file/ws",
		"GET /v1/batch",
		"GET /v1/image",
		"GET /v3/file",
		"PUT /v1/file/name",
		"PUT /v1/folder/name",
		"POST /v1/batch/task",
		"DELETE /v1/batch",
		"POST /v1/file",
	} {
		if classes[id] != catalogue.Never {
			t.Errorf("%s is %q, want never", id, classes[id])
		}
	}
	for _, id := range []string{
		"DELETE /v1/batch/{id}/task",
		"DELETE /v1/file/trash",
		"DELETE /v1/file/trash/all",
		"POST /v1/file/trash/restore",
		"POST /v1/folder",
	} {
		if classes[id] != catalogue.Danger {
			t.Errorf("%s is %q, want danger", id, classes[id])
		}
	}
}

// What stops the apps, moves or deletes Docker's data, changes the machine's power
// settings or lets a module update by itself is danger; what the box's own services post
// and the search that fetches an address are not offered.
func TestTheRestStopsNothingByItself(t *testing.T) {
	classes := catalogue.Classes()
	for _, id := range []string{
		"PUT /v1/container/archive/{id}",
		"POST /v1/container/docker-location",
		"DELETE /v1/container/docker-location/old",
		"PUT /v1/sys/power-tuning",
		"DELETE /v1/sys/power-tuning",
		"PUT /v1/sys/modules/{name}/auto-update",
	} {
		if classes[id] != catalogue.Danger {
			t.Errorf("%s is %q, want danger", id, classes[id])
		}
	}
	for _, id := range []string{
		"POST /v1/notify/{path}",
		"POST /v1/notify/system_status",
		"GET /v1/other/search",
	} {
		if classes[id] != catalogue.Never {
			t.Errorf("%s is %q, want never", id, classes[id])
		}
	}
	// reads that act or send what was typed outside the box are not plain reads
	for _, id := range []string{"GET /v1/container/docker-location/check", "GET /v1/sys/weather/places"} {
		if classes[id] != catalogue.Change {
			t.Errorf("%s is %q, want change", id, classes[id])
		}
	}
}

// Whatever can lose data or make it unreachable goes through destroy.
func TestStorageThatCanLoseDataIsDanger(t *testing.T) {
	classes := catalogue.Classes()
	for _, id := range []string{
		"POST /v1/storage",
		"PUT /v1/storage",
		"DELETE /v1/storage",
		"DELETE /v1/disks",
		"DELETE /v1/disks/usb",
		"DELETE /v1/cloud",
		"POST /v1/disks/raid",
		"DELETE /v1/disks/raid/{name}",
		"POST /v1/disks/raid/{name}/disks",
		"DELETE /v1/disks/raid/{name}/disks/{member}",
		"POST /v1/disks/raid/{name}/level",
		"POST /v1/disks/raid/{name}/filesystem",
		"POST /v1/disks/lvm/extend",
		"PUT /v1/disks/snapraid",
		"DELETE /v1/disks/snapraid",
		"DELETE /v1/disks/snapraid/job",
		"POST /v1/disks/snapraid/{action}",
		"PUT /v1/usb/usb-auto-mount",
		"PUT /v1/storage/rename",
		"DELETE /v1/disks/raid/{name}/check",
	} {
		if classes[id] != catalogue.Danger {
			t.Errorf("%s is %q, want danger", id, classes[id])
		}
	}
	for _, id := range []string{"GET /v1/recover/{type}", "POST /v1/cloud", "GET /v1/driver"} {
		if classes[id] != catalogue.Never {
			t.Errorf("%s is %q, want never", id, classes[id])
		}
	}
}

func TestSystemPowerAndUpdatesAreDanger(t *testing.T) {
	classes := catalogue.Classes()
	for _, id := range []string{
		"PUT /v1/sys/state/{state}",
		"POST /v1/sys/stop",
		"POST /v1/sys/update",
		"POST /v1/sys/packages/update",
		"POST /v1/sys/docker/update",
		"POST /v1/sys/modules/{name}/install",
		"POST /v1/sys/modules/{name}/remove",
		"POST /v1/sys/os/upgrade/start",
		"POST /v1/sys/os/upgrade/reboot",
		"POST /v1/sys/os/upgrade/resume",
		"POST /v1/sys/os/upgrade/abort",
		"POST /v1/sys/os/upgrade/refresh",
		"POST /v1/sys/os/upgrade/ack",
	} {
		if classes[id] != catalogue.Danger {
			t.Errorf("%s is %q, want danger", id, classes[id])
		}
	}
}

func TestTerminalAndFetchAreNever(t *testing.T) {
	classes := catalogue.Classes()
	for _, id := range []string{"GET /v1/sys/wsssh", "POST /v1/sys/ssh-login", "GET /v1/sys/proxy"} {
		if classes[id] != catalogue.Never {
			t.Errorf("%s is %q, want never", id, classes[id])
		}
	}
}

// reaches says whether a described action could be made into a route: same method,
// and segment by segment the same text or a parameter.
func reaches(action, route string) bool {
	a, r := strings.Split(norm(action), "/"), strings.Split(norm(route), "/")
	if len(a) != len(r) {
		return false
	}
	for i := range a {
		if a[i] != r[i] && a[i] != "{}" && r[i] != "{}" {
			return false
		}
	}
	return true
}

// The API widgets of the dashboard: an AI client reads the list and a card, both
// secret (addresses on the owner's network, and what the owner's services answer).
// What creates, changes, removes, tries or previews a widget would let it make the
// box read an address of its choosing: these five routes get no description and no
// class, and an action without both is not offered.
func TestAPIWidgetsAreOnlyRead(t *testing.T) {
	classes := catalogue.Classes()
	emb := embeddedActions(t)
	for _, id := range []string{"GET /v1/sys/widgets", "GET /v1/sys/widgets/{id}/card"} {
		if _, ok := emb[id]; !ok {
			t.Errorf("%s is not described", id)
		}
		if classes[id] != catalogue.Secret {
			t.Errorf("%s is %q, want secret", id, classes[id])
		}
	}
	all := everyDescribed(t)
	for _, route := range []string{
		"POST /v1/sys/widgets",
		"PUT /v1/sys/widgets/{id}",
		"DELETE /v1/sys/widgets/{id}",
		"POST /v1/sys/widgets/test",
		"POST /v1/sys/widgets/preview",
	} {
		if c, ok := classes[route]; ok {
			t.Errorf("%s has the class %q: it must have none", route, c)
		}
		for id := range all {
			if reaches(id, route) {
				t.Errorf("%s is described, by %s: an AI client must not write, try or preview a widget", route, id)
			}
		}
	}
}
