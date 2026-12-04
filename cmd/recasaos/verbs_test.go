package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ReCasaOS/ReCasaOS-MCP/catalogue"
)

const (
	listApps   = "GET /v2/app_management/apps"
	installApp = "POST /v2/app_management/apps"
	removeApp  = "DELETE /v2/app_management/apps/{id}"
)

func TestSearchPrintsTheList(t *testing.T) {
	f := newBox(t)
	code, out, errOut := f.cli(t, f.readToken, "search", "list", "apps", "--limit", "1")
	var list []map[string]any
	if code != exitOK || json.Unmarshal([]byte(out), &list) != nil || len(list) != 1 {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
	for _, args := range [][]string{{"search"}, {"search", "apps", "--limit"}, {"search", "apps", "--limit", "99"}} {
		if code, _, _ := f.cli(t, f.readToken, args...); code != exitUsage {
			t.Errorf("%v: code %d", args, code)
		}
	}
}

func TestDescribe(t *testing.T) {
	f := newBox(t)
	code, out, errOut := f.cli(t, f.readToken, "describe", listApps)
	var d map[string]any
	if code != exitOK || json.Unmarshal([]byte(out), &d) != nil {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
	// an action this token may not see is refused by the module, not by the command
	if code, out, errOut := f.cli(t, f.readToken, "describe", installApp); code != exitRefused || out != "" || errOut == "" {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
}

func TestReadPrintsTheBody(t *testing.T) {
	f := newBox(t)
	f.set(listApps, reply(200, "application/json", `{"id":12345678901234567890}`))
	if code, out, errOut := f.cli(t, f.readToken, "read", listApps); code != exitOK || out != `{"id":12345678901234567890}`+"\n" || errOut != "" {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
	f.set(listApps, reply(500, "application/json", `{"message":"down"}`))
	if code, out, errOut := f.cli(t, f.readToken, "read", listApps); code != exitRefused || out != `{"message":"down"}`+"\n" || !strings.Contains(errOut, "HTTP 500") {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
}

func TestParamsAndBodyReachTheBox(t *testing.T) {
	f := newBox(t)
	file := filepath.Join(t.TempDir(), "body.json")
	if err := os.WriteFile(file, []byte(" {\"x\":1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := f.cli(t, f.fullToken, "destroy", removeApp, "id=a=b", "--yes"); code != exitOK {
		t.Fatal(errOut)
	}
	if code, _, errOut := f.cli(t, f.fullToken, "change", installApp, "name=my app", "--body", `{"x":1}`); code != exitOK {
		t.Fatal(errOut)
	}
	if code, _, errOut := f.cli(t, f.fullToken, "change", installApp, "--body", "@"+file); code != exitOK {
		t.Fatal(errOut)
	}
	code, _, errOut := cli(t, env{args: []string{"change", installApp, "--body", "-"}, stdin: strings.NewReader(`{"x":1}`), getenv: func(k string) string {
		return map[string]string{"RECASAOS_URL": f.url, "RECASAOS_TOKEN": f.fullToken}[k]
	}})
	if code != exitOK {
		t.Fatal(errOut)
	}
	want := []string{
		"DELETE /v2/app_management/apps/a=b",
		`POST /v2/app_management/apps?name=my+app {"x":1}`,
		`POST /v2/app_management/apps {"x":1}`,
		`POST /v2/app_management/apps {"x":1}`,
	}
	if got := f.calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestANameGivenTwiceIsAList(t *testing.T) {
	c, err := parseCall([]string{listApps, "tag=a", "tag=b", "tag=c", "one=1"}, strings.NewReader(""))
	if err != nil || !reflect.DeepEqual(c.params, map[string]any{"tag": []any{"a", "b", "c"}, "one": "1"}) {
		t.Fatalf("%v %v", c.params, err)
	}
}

func TestABodyTooLargeIsARefusal(t *testing.T) {
	f := newBox(t)
	code, out, errOut := f.cli(t, f.fullToken, "change", installApp, "--body", `{"x":"`+strings.Repeat("x", 2<<20)+`"}`)
	if code != exitRefused || out != "" || !strings.Contains(errOut, "too large") || len(f.calls()) != 0 {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
}

func TestUsageErrorsReachNoBox(t *testing.T) {
	f := newBox(t)
	for _, args := range [][]string{
		{"read"},
		{"read", listApps, "novalue"},
		{"read", listApps, "=x"},
		{"read", listApps, "--nope"},
		{"read", listApps, "--yes"},
		{"change", installApp, "--body"},
		{"change", installApp, "--body", "{"},
		{"change", installApp, "--body", "3"},
		{"change", installApp, "--body", "-"},
		{"change", installApp, "--body", "@" + filepath.Join(t.TempDir(), "missing.json")},
		{"change", installApp, "--body", "{}", "--body", "{}"},
		{"describe"},
		{"describe", listApps, "extra"},
	} {
		if code, out, errOut := f.cli(t, f.fullToken, args...); code != exitUsage || out != "" || errOut == "" {
			t.Errorf("%v: code %d out %q err %q", args, code, out, errOut)
		}
	}
	if got := f.calls(); len(got) != 0 {
		t.Fatalf("the box was reached: %q", got)
	}
}

func TestReadTokenCannotChange(t *testing.T) {
	f := newBox(t)
	code, out, errOut := f.cli(t, f.readToken, "change", installApp, "--body", "{}")
	if code != exitRefused || out != "" || !strings.Contains(errOut, "Everything") || len(f.calls()) != 0 {
		t.Fatalf("code %d out %q err %q calls %q", code, out, errOut, f.calls())
	}
	// and the wrong verb for an action's class is the module's refusal too
	if code, _, _ := f.cli(t, f.fullToken, "read", installApp); code != exitRefused || len(f.calls()) != 0 {
		t.Fatalf("code %d calls %q", code, f.calls())
	}
}

func TestDestroyAsks(t *testing.T) {
	f := newBox(t)
	ask := func(tty bool, stdin string, args ...string) (int, string) {
		code, _, errOut := cli(t, env{args: append([]string{"destroy", removeApp, "id=7"}, args...), tty: tty, stdin: strings.NewReader(stdin), getenv: func(k string) string {
			return map[string]string{"RECASAOS_URL": f.url, "RECASAOS_TOKEN": f.fullToken}[k]
		}})
		return code, errOut
	}
	if code, errOut := ask(true, "no\n"); code != exitUsage || !strings.Contains(errOut, removeApp) {
		t.Fatalf("code %d err %q", code, errOut)
	}
	if code, errOut := ask(true, ""); code != exitUsage {
		t.Fatalf("code %d err %q", code, errOut)
	}
	if code, errOut := ask(false, "yes\n"); code != exitUsage || !strings.Contains(errOut, "--yes") {
		t.Fatalf("code %d err %q", code, errOut)
	}
	// a body on the standard input leaves nowhere to answer
	if code, errOut := ask(true, "{}", "--body", "-"); code != exitUsage || !strings.Contains(errOut, "--yes") {
		t.Fatalf("code %d err %q", code, errOut)
	}
	if got := f.calls(); len(got) != 0 {
		t.Fatalf("destroyed without a yes: %q", got)
	}
	if code, errOut := ask(true, " yes \n"); code != exitOK {
		t.Fatalf("code %d err %q", code, errOut)
	}
	if code, errOut := ask(false, "", "--yes"); code != exitOK {
		t.Fatalf("code %d err %q", code, errOut)
	}
	if got := f.calls(); len(got) != 2 {
		t.Fatalf("%q", got)
	}
}

func TestTextAndTruncatedBodies(t *testing.T) {
	f := newBox(t)
	f.set(listApps, reply(200, "text/plain", "all good"))
	if code, out, _ := f.cli(t, f.readToken, "read", listApps); code != exitOK || out != `"all good"`+"\n" {
		t.Fatalf("code %d out %q", code, out)
	}
	f.set(listApps, reply(204, "", ""))
	if code, out, errOut := f.cli(t, f.readToken, "read", listApps); code != exitOK || !json.Valid([]byte(out)) {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
	f.set(listApps, reply(200, "application/json", `{"big":"`+strings.Repeat("x", 4<<20)+`"}`))
	code, out, errOut := f.cli(t, f.readToken, "read", listApps)
	if code != exitOK || !json.Valid([]byte(out)) || !strings.Contains(errOut, "truncated") {
		t.Fatalf("code %d out %d bytes err %q", code, len(out), errOut)
	}
}

func TestShortcutsAreReads(t *testing.T) {
	classes := catalogue.Classes()
	for name, parts := range shortcuts {
		for _, p := range parts {
			if classes[p.action] != catalogue.Read {
				t.Errorf("%s: %s is %q in the catalogue, not read", name, p.action, classes[p.action])
			}
			if (len(parts) > 1) != (p.key != "") {
				t.Errorf("%s: %s: a key is for a shortcut of several actions", name, p.action)
			}
		}
	}
}

func TestAppsDisksStorage(t *testing.T) {
	f := newBox(t)
	for name, path := range map[string]string{"apps": "/v2/app_management/web/appgrid", "disks": "/v1/disks", "storage": "/v1/storage"} {
		f.set("GET "+path, reply(200, "application/json", `{"is":"`+name+`"}`))
		if code, out, errOut := f.cli(t, f.readToken, name); code != exitOK || out != `{"is":"`+name+`"}`+"\n" {
			t.Errorf("%s: code %d out %q err %q", name, code, out, errOut)
		}
	}
}

func TestStatusGathersThree(t *testing.T) {
	f := newBox(t)
	f.set("GET /v1/sys/version/current", reply(200, "application/json", `{"v":"0.5.259"}`))
	f.set("GET /v1/sys/utilization", reply(200, "application/json", `{"cpu":3}`))
	f.set("GET /v2/casaos/health/services", reply(200, "application/json", `["a"]`))
	if code, out, errOut := f.cli(t, f.readToken, "status"); code != exitOK || out != `{"version":{"v":"0.5.259"},"utilization":{"cpu":3},"services":["a"]}`+"\n" {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
	f.set("GET /v1/sys/utilization", reply(500, "application/json", `{"message":"down"}`))
	if code, out, _ := f.cli(t, f.readToken, "status"); code != exitRefused || out != `{"version":{"v":"0.5.259"},"utilization":{"error":"HTTP 500"},"services":["a"]}`+"\n" {
		t.Fatalf("code %d out %q", code, out)
	}
}
