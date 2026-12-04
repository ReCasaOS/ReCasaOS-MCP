package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ReCasaOS/ReCasaOS-MCP/common"
)

func TestEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.20":              "http://192.168.1.20/v2/mcp/server",
		"http://box/":               "http://box/v2/mcp/server",
		"https://box/v2/mcp/server": "https://box/v2/mcp/server",
		" box:8080 ":                "http://box:8080/v2/mcp/server",
	} {
		if got, err := endpoint(in); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "ftp://box", "http://box/files", "http://"} {
		if got, err := endpoint(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func secret(s string) func() (string, error) { return func() (string, error) { return s, nil } }

func TestLoginSavesAndChecks(t *testing.T) {
	f := newBox(t)
	e := env{args: []string{"login", strings.TrimPrefix(f.url, "http://")}, readSecret: secret(f.readToken + "\n"), configDir: t.TempDir()}
	code, out, errOut := cli(t, e)
	if code != exitOK || out != "" || strings.Contains(errOut, f.readToken) {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
	c, err := loadConn(env{getenv: func(string) string { return "" }, configDir: e.configDir})
	if err != nil || c.URL != f.url+mcpPath || c.Token != f.readToken {
		t.Fatalf("%+v %v", c, err)
	}
	if info, _ := os.Stat(configFile(e)); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	// the kept connection serves the next command
	if code, out, errOut := cli(t, env{args: []string{"search", "apps"}, configDir: e.configDir}); code != exitOK || !strings.HasPrefix(out, "[") {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
}

func TestLoginRefusesABadToken(t *testing.T) {
	f := newBox(t)
	e := env{args: []string{"login", f.url}, readSecret: secret("nope"), configDir: t.TempDir()}
	code, _, errOut := cli(t, e)
	if code != exitUsage || !strings.Contains(errOut, "refused this token") {
		t.Fatalf("code %d err %q", code, errOut)
	}
	if _, err := os.Stat(configFile(e)); err == nil {
		t.Fatal("a refused token was kept")
	}
	if code, _, errOut := cli(t, env{args: []string{"login", f.url}, readSecret: secret(" \n")}); code != exitUsage || !strings.Contains(errOut, "no token") {
		t.Fatalf("code %d err %q", code, errOut)
	}
}

func TestLoginOnABoxWithoutTheModule(t *testing.T) {
	for status, body := range map[int]string{404: "<html>not found</html>", 200: "<html>the dashboard</html>", 502: "bad gateway"} {
		srv := httptest.NewServer(reply(status, "text/html", body))
		e := env{args: []string{"login", srv.URL}, readSecret: secret("tok"), configDir: t.TempDir()}
		code, _, errOut := cli(t, e)
		srv.Close()
		if code != exitUsage || !strings.Contains(errOut, "no AI access module") || !strings.Contains(errOut, strconv.Itoa(status)) {
			t.Errorf("%d: code %d err %q", status, code, errOut)
		}
		if _, err := os.Stat(configFile(e)); err == nil {
			t.Errorf("%d: a connection was kept", status)
		}
	}
}

func TestABoxThatDoesNotAnswer(t *testing.T) {
	srv := httptest.NewServer(nil)
	srv.Close()
	code, _, errOut := cli(t, env{args: []string{"login", srv.URL}, readSecret: secret("tok")})
	if code != exitUsage || !strings.Contains(errOut, "cannot be reached") {
		t.Fatalf("code %d err %q", code, errOut)
	}
}

func TestEnvWinsOverTheFile(t *testing.T) {
	e := env{configDir: t.TempDir(), getenv: func(string) string { return "" }}
	if err := saveConn(e, conn{URL: "http://dead/v2/mcp/server", Token: "old"}); err != nil {
		t.Fatal(err)
	}
	e.getenv = func(k string) string { return map[string]string{"RECASAOS_URL": "box", "RECASAOS_TOKEN": "new"}[k] }
	if c, err := loadConn(e); err != nil || c.URL != "http://box/v2/mcp/server" || c.Token != "new" {
		t.Fatalf("%+v %v", c, err)
	}
	// one variable alone is refused: the command would go to the kept box, not the one meant
	for _, k := range []string{"RECASAOS_URL", "RECASAOS_TOKEN"} {
		e.getenv = func(q string) string { return map[string]string{k: "box"}[q] }
		if c, err := loadConn(e); err == nil {
			t.Fatalf("%s alone gave %+v", k, c)
		}
	}
	// a token read from a file ends with a new line
	e.getenv = func(k string) string { return map[string]string{"RECASAOS_URL": "box", "RECASAOS_TOKEN": "new\n"}[k] }
	if c, _ := loadConn(e); c.Token != "new" {
		t.Fatalf("%q", c.Token)
	}
	if _, err := loadConn(env{getenv: func(string) string { return "" }}); err == nil || !strings.Contains(err.Error(), "configuration folder") {
		t.Fatal(err)
	}
}

// The token is for the address the person gave: a box that redirects does not send it on.
func TestARedirectionIsNotFollowed(t *testing.T) {
	var got atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got.Add(1) }))
	defer other.Close()
	for _, status := range []int{301, 302, 307, 308} {
		srv := httptest.NewServer(http.RedirectHandler(other.URL+"/elsewhere", status))
		e := env{args: []string{"login", srv.URL}, readSecret: secret("tok"), configDir: t.TempDir()}
		code, _, errOut := cli(t, e)
		srv.Close()
		if code != exitUsage || !strings.Contains(errOut, "another address") || got.Load() != 0 {
			t.Fatalf("%d: code %d err %q, %d requests reached the other server", status, code, errOut, got.Load())
		}
		if _, err := os.Stat(configFile(e)); err == nil {
			t.Fatalf("%d: a connection was kept", status)
		}
	}
}

func TestNoConnectionSaysLogin(t *testing.T) {
	code, out, errOut := cli(t, env{args: []string{"apps"}})
	if code != exitUsage || out != "" || !strings.Contains(errOut, "recasaos login") {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
}

func TestVersionAndUsage(t *testing.T) {
	if code, out, _ := cli(t, env{args: []string{"version"}}); code != exitOK || out != `{"version":"`+common.Version+`"}`+"\n" {
		t.Fatalf("code %d out %q", code, out)
	}
	for _, args := range [][]string{nil, {"nope"}, {"login"}, {"apps", "extra"}} {
		if code, out, errOut := cli(t, env{args: args}); code != exitUsage || out != "" || errOut == "" {
			t.Errorf("%v: code %d out %q err %q", args, code, out, errOut)
		}
	}
}
