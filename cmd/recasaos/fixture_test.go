package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ReCasaOS/CasaOS-Common/external"
	"github.com/ReCasaOS/CasaOS-Common/utils/logger"
	"github.com/ReCasaOS/ReCasaOS-MCP/catalogue"
	"github.com/ReCasaOS/ReCasaOS-MCP/mcpserver"
	"github.com/ReCasaOS/ReCasaOS-MCP/service"
)

func TestMain(m *testing.M) {
	logger.LogInitConsoleOnly()
	os.Exit(m.Run())
}

const appsSpec = `openapi: 3.0.3
info: {title: t, version: '1'}
servers: [{url: /v2/app_management}]
paths:
  /apps:
    get: {summary: List the apps, operationId: listApps, responses: {'200': {description: ok}}}
    post:
      summary: Install an app
      operationId: installApp
      parameters: [{name: name, in: query, schema: {type: string}}]
      requestBody: {content: {application/json: {schema: {type: object}}}}
      responses: {'200': {description: ok}}
  /apps/{id}:
    delete:
      summary: Remove an app
      operationId: removeApp
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      responses: {'200': {description: ok}}
  /web/appgrid:
    get: {summary: The dashboard's apps, operationId: appGrid, responses: {'200': {description: ok}}}
`

const casaosSpec = `openapi: 3.0.3
info: {title: t, version: '1'}
servers: [{url: /v2/casaos}]
paths:
  /health/services:
    get: {summary: The services, operationId: services, responses: {'200': {description: ok}}}
`

// fakeBox is the real endpoint of the module in front of a fake Gateway.
type fakeBox struct {
	url, readToken, fullToken string

	mu      sync.Mutex
	actions map[string]http.HandlerFunc // by "METHOD /path"; JSON {"ok":true} when absent
	seen    []string                    // "METHOD /path?query body" of each action reached
}

func (f *fakeBox) set(key string, h http.HandlerFunc) {
	f.mu.Lock()
	f.actions[key] = h
	f.mu.Unlock()
}

func (f *fakeBox) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

func reply(status int, contentType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func newBox(t *testing.T) *fakeBox {
	t.Helper()
	f := &fakeBox{actions: map[string]http.HandlerFunc{}}

	accounts := httptest.NewServer(reply(200, "application/json", `{"data":{"access_token":"tok"}}`))
	t.Cleanup(accounts.Close)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/doc/v2/app_management/openapi.yaml":
			_, _ = w.Write([]byte(appsSpec))
		case r.URL.Path == "/doc/v2/casaos/openapi.yaml":
			_, _ = w.Write([]byte(casaosSpec))
		case strings.Contains(r.URL.Path, "openapi"):
			http.NotFound(w, r)
		default:
			body, _ := io.ReadAll(r.Body)
			f.mu.Lock()
			f.seen = append(f.seen, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
			action := f.actions[r.Method+" "+r.URL.Path]
			f.mu.Unlock()
			if action == nil {
				action = reply(200, "application/json", `{"ok":true}`)
			}
			action(w, r)
		}
	}))
	t.Cleanup(gateway.Close)

	runtime := t.TempDir()
	for name, content := range map[string]string{external.UserServiceAddressFilename: accounts.URL, external.InternalSecretFilename: "s3cret"} {
		if err := os.WriteFile(filepath.Join(runtime, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	u, _ := url.Parse(gateway.URL)
	ini := filepath.Join(runtime, "gateway.ini")
	if err := os.WriteFile(ini, []byte("[gateway]\nport="+u.Port()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tokens, err := service.OpenStore(filepath.Join(t.TempDir(), "tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	classes := map[string]catalogue.Class{
		"GET /v2/app_management/apps":         catalogue.Read,
		"POST /v2/app_management/apps":        catalogue.Change,
		"DELETE /v2/app_management/apps/{id}": catalogue.Danger,
	}
	for _, parts := range shortcuts {
		for _, p := range parts {
			classes[p.action] = catalogue.Read
		}
	}
	box := service.NewBox(runtime, ini, service.NewIdentity(runtime))
	journal := service.NewJournal(filepath.Join(t.TempDir(), "mcp-calls.log"))
	t.Cleanup(func() { _ = journal.Close() })
	srv := httptest.NewServer(mcpserver.Handler(mcpserver.Deps{
		Tokens: tokens, Catalogue: service.NewCatalogueWithClasses(box, classes), Box: box, Journal: journal,
	}))
	t.Cleanup(srv.Close)

	f.url = srv.URL
	if f.readToken, _, err = tokens.Create("reader", 1, service.LevelRead); err != nil {
		t.Fatal(err)
	}
	if f.fullToken, _, err = tokens.Create("owner", 1, service.LevelFull); err != nil {
		t.Fatal(err)
	}
	return f
}

// cli runs one command with the box and the token given through the environment.
func (f *fakeBox) cli(t *testing.T, token string, args ...string) (code int, out, errOut string) {
	t.Helper()
	return cli(t, env{args: args, getenv: func(k string) string {
		return map[string]string{"RECASAOS_URL": f.url, "RECASAOS_TOKEN": token}[k]
	}})
}

// cli runs one command; what the test leaves unset is empty and without a terminal.
func cli(t *testing.T, e env) (code int, out, errOut string) {
	t.Helper()
	var o, r bytes.Buffer
	e.stdout, e.stderr = &o, &r
	if e.getenv == nil {
		e.getenv = func(string) string { return "" }
	}
	if e.stdin == nil {
		e.stdin = strings.NewReader("")
	}
	if e.configDir == "" {
		e.configDir = t.TempDir()
	}
	code = run(e)
	return code, o.String(), r.String()
}
