package configure

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const routeFixtureTab = "AAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestDirectEditorServesAssetsWithoutBootstrap(t *testing.T) {
	e := &editor{host: "127.0.0.1:8000", prefix: "/owner/", role: standaloneRole, csrf: "fixture", service: &service{},
		entry: entry{tabs: map[string]chatEntry{routeFixtureTab: {ID: "fixture-chat"}}}}
	for _, test := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/owner/settings.css", http.StatusNotFound},
		{http.MethodGet, "/settings.css", http.StatusOK},
		{http.MethodGet, "/settings.css?", http.StatusNotFound},
		{http.MethodGet, "/owner/theme", http.StatusNotFound},
		{http.MethodGet, "/chat/settings.css", http.StatusNotFound},
		{http.MethodGet, "/chat/project.js", http.StatusNotFound},
		{http.MethodGet, "/owner/chat/limited/settings.css", http.StatusNotFound},
		{http.MethodPost, "/owner/open", http.StatusNotFound},
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(test.method, "http://"+e.host+test.path, nil)
		request.Header.Set("Origin", "http://"+e.host)
		request.Header.Set("X-CSRF-Token", e.csrf)
		e.ServeHTTP(response, request)
		if response.Code != test.status || len(response.Result().Cookies()) != 0 {
			t.Errorf("%s %s: HTTP %d, want %d without a cookie", test.method, test.path, response.Code, test.status)
		}
	}
}

func TestDirectEditorRejectsWritesOutsideTheirContext(t *testing.T) {
	const host = "127.0.0.1:8000"
	origin := "http://" + host
	e := &editor{host: host, prefix: "/owner/", role: standaloneRole, csrf: "fixture", service: &service{},
		entry: entry{tabs: map[string]chatEntry{routeFixtureTab: {ID: "fixture-chat"}}}}
	for _, test := range []struct {
		name, host, path, csrf string
		origins                []string
		status                 int
	}{
		{"wrong host", "localhost:8000", "/theme", e.csrf, []string{origin}, http.StatusNotFound},
		{"missing origin", host, "/theme", e.csrf, nil, http.StatusForbidden},
		{"foreign origin", host, "/theme", e.csrf, []string{"http://127.0.0.1:8001"}, http.StatusForbidden},
		{"null origin", host, "/theme", e.csrf, []string{"null"}, http.StatusForbidden},
		{"duplicate origin", host, "/theme", e.csrf, []string{origin, origin}, http.StatusForbidden},
		{"missing CSRF", host, "/theme", "", []string{origin}, http.StatusForbidden},
		{"chat CSRF on owner", host, "/theme", tabCSRF(e.csrf, routeFixtureTab), []string{origin}, http.StatusForbidden},
		{"owner CSRF on chat", host, "/chat/theme", e.csrf, []string{origin}, http.StatusForbidden},
		{"unsigned resume", host, "/owner/resume", e.csrf, nil, http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "http://"+test.host+test.path, nil)
			for _, value := range test.origins {
				r.Header.Add("Origin", value)
			}
			r.Header.Set("X-CSRF-Token", test.csrf)
			if test.path == "/chat/theme" {
				r.Header.Set(settingsTabHeader, routeFixtureTab)
			}
			w := httptest.NewRecorder()
			e.ServeHTTP(w, r)
			if w.Code != test.status {
				t.Errorf("HTTP %d, want %d", w.Code, test.status)
			}
		})
	}
}

func TestBrowserAddressPreservesVerifiedOwnerAddress(t *testing.T) {
	const host = "127.0.0.1:8000"
	ownerPath := "/" + rand.Text() + "/"
	tabPath := "/chat/" + routeFixtureTab + "/"
	for _, tc := range []struct {
		name, path, browser string
		direct              bool
		chat                chatEntry
	}{
		{name: "older owner", path: ownerPath, browser: ownerPath},
		{name: "current owner", path: ownerPath, browser: "/", direct: true},
		{name: "chat", path: tabPath, browser: "/chat/connection#tab=" + routeFixtureTab, direct: true, chat: chatEntry{ID: "test-chat"}},
		{name: "shortcut", path: tabPath, browser: "/chat/start#tab=" + routeFixtureTab, direct: true, chat: chatEntry{ShortcutOpened: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := locator{DirectRoutes: tc.direct}
			entry := l.entryAddress(host, tc.path, tc.chat)
			if entry.verified != "http://"+host+tc.path || entry.browser != "http://"+host+tc.browser {
				t.Fatal("the verified path and browser address did not retain their separate contracts")
			}
		})
	}
}

func TestResumeRequestRetainsPreviousSignedShapeWithoutShortcutPackage(t *testing.T) {
	request := resumeRequest{
		Operation: "open", Caller: marketplaceRole, Owner: standaloneRole, Nonce: "nonce", Expires: 123,
		Chat: chatEntry{ID: "entry", Client: "Codex", Source: MarketplaceSource{Kind: "legacy"}},
	}
	const older = `{"Operation":"open","Caller":"marketplace","Owner":"standalone","Nonce":"nonce","Chat":{"ID":"entry","Client":"Codex","Source":{"Kind":"legacy","Name":"","Revision":0}},"Expires":123}`
	if got := request.message(); got != older {
		t.Fatalf("request for the older owner changed: %s", got)
	}
}

func TestMarketplaceHandoverCannotReplaceAStoppedSuccessor(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set MCP_1C_TEST_BINARY to test the built editor with an isolated Unix home")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	dir, err := profile.Directory(true)
	if err != nil {
		t.Fatal(err)
	}
	old, err := profile.LockInstance(dir)
	if err != nil || old == nil {
		t.Fatalf("acquire old instance lock: %v", err)
	}
	t.Cleanup(func() { old.Close() })
	path := filepath.Join(dir, locatorName)
	loc := locator{Role: marketplaceRole, Key: rand.Text(), Handover: handoverEPF}
	resumePath := "/" + rand.Text() + "/resume"
	transition := make(chan error, 1)
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != resumePath {
			http.NotFound(w, r)
			return
		}
		var req resumeRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Operation != handoverEPF || !req.valid() ||
			r.Header.Get("X-MCP-Proof") != loc.sign("request "+req.message()) {
			http.NotFound(w, r)
			return
		}
		// The successor has owned and stopped the service before the first caller receives its acknowledgement.
		if err := old.Close(); err != nil {
			transition <- err
			return
		}
		newer, err := profile.LockInstance(dir)
		if err != nil || newer == nil {
			t.Error("successor did not acquire the instance lock")
			transition <- err
			return
		}
		_, err = newer.WriteAt([]byte(rand.Text()), instanceGenerationOffset)
		newer.Close()
		if err == nil {
			err = os.Remove(path)
		}
		transition <- err
		w.Header().Set("X-MCP-Proof", loc.sign("response "+req.message()+" "))
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(listener.Close)
	loc.Endpoint = listener.URL + resumePath
	data, err := json.Marshal(loc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile.sqlite3"), []byte("not a database"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "--stdio", "--marketplace", "--base", listener.URL)
	cmd.Env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "PATH="}
	m := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := m.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "open_1c_settings"})
	if err != nil || !result.IsError || len(result.Content) != 1 {
		t.Fatalf("old handover replaced the stopped successor: transport error %v", err)
	}
	if text, ok := result.Content[0].(*mcp.TextContent); !ok || text.Text != errOwnerUnknown.Error() {
		t.Fatal("pending Open did not report the departed successor")
	}
	select {
	case err := <-transition:
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("authenticated handover did not reach the simulated prior owner")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the old handover recreated the locator")
	}
}
