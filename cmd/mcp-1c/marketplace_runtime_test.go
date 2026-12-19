package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The subprocess runs the real main with both HTTP destinations owned by the test.
func TestMarketplaceDefaultRouteChild(t *testing.T) {
	target := os.Getenv("MCP_TEST_LEGACY_LISTENER")
	if target == "" {
		t.Skip("subprocess entry point")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "localhost:8080" {
			addr = target
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	http.DefaultTransport = transport
	args := flag.Args()
	if len(args) == 0 {
		args = []string{"--stdio", "--marketplace"}
	}
	os.Args = append([]string{"mcp-1c"}, args...)
	main()
	os.Exit(0)
}

func TestMarketplaceBuilt(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set MCP_1C_TEST_BINARY to test the built editor with an isolated Unix home")
	}
	var legacyRequests, selectedRequests, otherRequests atomic.Int64
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyRequests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/hs/mcp-1c/configuration":
			io.WriteString(w, `{"name":"Legacy publication"}`)
		case "/hs/mcp-1c/version":
			io.WriteString(w, `{"version":"0.4.10"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer legacy.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		otherRequests.Add(1)
		http.Error(w, "unexpected publication", http.StatusInternalServerError)
	}))
	defer other.Close()
	const password = "synthetic-marketplace-secret"
	var redirect atomic.Bool
	var selectedVersions atomic.Int64
	selected := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		selectedRequests.Add(1)
		user, pass, _ := r.BasicAuth()
		if user != "learner" || pass != password {
			http.Error(w, "authorization required", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/selected/configuration":
			if redirect.Load() {
				http.Redirect(w, r, other.URL, http.StatusFound)
				return
			}
			io.WriteString(w, `{"name":"Selected publication"}`)
		case "/selected/version":
			selectedVersions.Add(1)
			io.WriteString(w, `{"version":"0.4.10"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer selected.Close()
	home := t.TempDir()
	settingsDir := runtimeSettingsDir(home)
	market := func(name string) (*mcp.ClientSession, string) {
		cmd := isolatedCommand(os.Args[0], home, "-test.run=^TestMarketplaceDefaultRouteChild$")
		cmd.Env = append(cmd.Env, "MCP_TEST_LEGACY_LISTENER="+legacy.Listener.Addr().String())
		address := captureRuntimeBrowser(t, cmd, true)
		return runtimeConnect(t, &mcp.CommandTransport{Command: cmd}, name), address
	}
	codex, codexAddress := market("codex")
	claude, claudeAddress := market("claude-code")
	runtimeExpectTool(t, codex, "environment_passport", nil, "Legacy publication", false)
	for _, args := range [][]string{nil, {"--stdio"}} {
		cmd := isolatedCommand(binary, home, args...)
		cmd.Env = append(cmd.Env, "MCP_1C_BASE_URL="+selected.URL+"/selected", "MCP_1C_USER=learner", "MCP_1C_PASSWORD="+password)
		direct := runtimeConnect(t, &mcp.CommandTransport{Command: cmd}, "direct-stdio")
		listed, err := direct.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range listed.Tools {
			if tool.Name == "open_1c_settings" || tool.Name == "apply_1c_settings" {
				t.Fatal("direct stdio exposed Marketplace actions")
			}
		}
		runtimeExpectTool(t, direct, "environment_passport", nil, "Selected publication", false)
		if err := direct.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(settingsDir); !os.IsNotExist(err) {
		t.Fatal("passive startup created the editor profile")
	}
	owner := startRuntimeEditor(t, binary, home)
	open := func(session *mcp.ClientSession, name, addressFile string) *runtimeEditor {
		t.Helper()
		text, failed, err := runtimeTool(t.Context(), session, "open_1c_settings", nil)
		if err != nil || !failed || !strings.Contains(text, "браузер") || strings.Contains(text, home) || strings.Contains(text, "http://") {
			t.Fatalf("expected bounded browser refusal with private settings address (MCP error %t, transport %v)", failed, err)
		}
		e := readRuntimeEditor(t, capturedRuntimeAddress(t, addressFile), settingsDir)
		if e.entry != "connection" || e.tab == "" {
			t.Fatal("entry is not bound to its chat tab")
		}
		_, page := e.request(t, "", "", nil)
		if !strings.Contains(string(page), "Открыто из чата "+name) {
			t.Fatal("editor omitted chat attribution")
		}
		return e
	}
	first := open(codex, "Codex", codexAddress)
	endpoint := first.overview(t).Endpoint
	second := open(claude, "Claude Code", claudeAddress)
	assertEditorSource := func(e *runtimeEditor, expected string) {
		t.Helper()
		_, page := e.request(t, "", "", nil)
		if !strings.Contains(string(page), expected) {
			t.Fatalf("chat source did not contain %q", expected)
		}
	}
	assertEditorSource(first, "использовалось прежнее подключение по умолчанию")
	if first.base != second.base || first.tab == second.tab || second.overview(t).Endpoint != endpoint {
		t.Fatal("open did not reuse one service with distinct chat tabs")
	}
	fields := runtimeFields(selected.URL+"/selected", 0, 3, 5)
	fields.Del("no-password")
	fields.Set("user", "learner")
	fields.Set("password", password)
	fields.Set("use-in-marketplace", "on")
	if status, _ := first.request(t, "save", "", fields); status != 200 {
		t.Fatalf("first chat save status %d", status)
	}
	runtimeExpectTool(t, claude, "apply_1c_settings", nil, "вкладке из этого чата", true)
	runtimeExpectTool(t, codex, "apply_1c_settings", nil, "ревизия 1", false)
	assertEditorSource(second, "использовалось прежнее подключение по умолчанию")
	runtimeExpectTool(t, codex, "environment_passport", nil, "Selected publication", false)
	redirect.Store(true)
	runtimeExpectTool(t, codex, "environment_passport", nil, "publication_redirect", false)
	redirect.Store(false)
	if hits := otherRequests.Load(); hits != 0 {
		t.Fatalf("selected publication redirected %d requests to another target", hits)
	}
	db, err := sql.Open("sqlite", filepath.Join(settingsDir, "profile.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	writer, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	contender := runtimeConnect(t, &mcp.CommandTransport{Command: isolatedCommand(binary, home, "--stdio", "--marketplace")}, "pending-open")
	fields.Set("revision", "1")
	fields.Set("name", "Stopped service fixture")
	settingsOrigin, _ := url.Parse(first.base)
	req, err := http.NewRequest(http.MethodPost, first.base+"save", strings.NewReader(fields.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", settingsOrigin.Scheme+"://"+settingsOrigin.Host)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", first.csrf)
	first.attachTab(req)
	type saveOutcome struct {
		status int
		err    error
	}
	saved := make(chan saveOutcome, 1)
	go func() {
		response, err := first.http.Do(req)
		if err != nil {
			saved <- saveOutcome{err: err}
			return
		}
		response.Body.Close()
		saved <- saveOutcome{status: response.StatusCode}
	}()
	reader := *first.http
	reader.Timeout = 150 * time.Millisecond
	for deadline := time.Now().Add(time.Second); ; {
		req, err := http.NewRequest(http.MethodGet, first.address("overview"), nil)
		if err != nil {
			t.Fatal("could not form editor overview request")
		}
		first.attachTab(req)
		r, err := reader.Do(req)
		if err != nil {
			var timeout net.Error
			if !errors.As(err, &timeout) || !timeout.Timeout() {
				t.Fatal(err)
			}
			break
		}
		r.Body.Close()
		if time.Now().After(deadline) {
			t.Fatal("the old editor did not admit its pending SQLite save")
		}
		time.Sleep(5 * time.Millisecond)
	}
	stopEnd := make(chan error, 1)
	go func() {
		select {
		case result := <-saved:
			if result.err == nil {
				stopEnd <- errors.New("the save completed before Stop had to drain it")
				return
			}
		case <-time.After(4 * time.Second):
			stopEnd <- errors.New("Stop never shut down the old editor with a running save")
			return
		}
		_, err := writer.ExecContext(t.Context(), "ROLLBACK")
		stopEnd <- err
	}()
	if status, _ := first.request(t, "stop", "", url.Values{}); status != http.StatusOK {
		t.Fatalf("stop status %d", status)
	}
	runtimeExpectTool(t, contender, "open_1c_settings", nil, "Запуск локальной службы не подтверждён", true)
	owner.stop()
	if err := <-stopEnd; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(settingsDir, "configure-instance.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an open pending during Stop recreated the editor locator")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if conn, err := net.DialTimeout("tcp", parsed.Host, time.Second); err == nil {
		conn.Close()
		t.Fatal("an open pending during Stop restarted the HTTP listener")
	}
	standalone := startRuntimeEditor(t, binary, home)
	if view := standalone.overview(t); view.Endpoint != endpoint || view.Applied.Revision != 2 {
		t.Fatal("explicit restart did not reopen the saved URL with the completed revision")
	}
	if err := claude.Close(); err != nil {
		t.Fatal(err)
	}
	runtimeExpectTool(t, codex, "environment_passport", nil, "Selected publication", false)
	httpMCP := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: endpoint}, "restarted-http")
	runtimeExpectTool(t, httpMCP, "environment_passport", nil, "Selected publication", false)
	active := open(codex, "Codex", codexAddress)
	assertEditorSource(active, "использовалось подключение «Runtime fixture», версия настроек 1.")
	assertEditorSource(active, "Сохранено подключение «Stopped service fixture».")
	runtimeExpectTool(t, codex, "apply_1c_settings", nil, "вкладке из этого чата", true)
	versionsBefore := selectedVersions.Load()
	guard, guardAddress := market("claude-code")
	runtimeExpectTool(t, guard, "environment_passport", nil, "Selected publication", false)
	for deadline := time.Now().Add(time.Second); selectedVersions.Load() < versionsBefore+2; {
		if time.Now().After(deadline) {
			t.Fatal("positive control did not reach selected publication for startup and passport")
		}
		time.Sleep(5 * time.Millisecond)
	}
	open(guard, "Claude Code", guardAddress)
	if _, err := db.Exec("UPDATE profile SET base='ftp://127.0.0.1/not-a-publication'"); err != nil {
		t.Fatal(err)
	}
	counts := func() [3]int64 { return [3]int64{legacyRequests.Load(), selectedRequests.Load(), otherRequests.Load()} }
	before := counts()
	runtimeExpectTool(t, codex, "apply_1c_settings", nil, "недоступно", true)
	runtimeExpectTool(t, codex, "environment_passport", nil, "недоступно", true)
	runtimeExpectTool(t, guard, "apply_1c_settings", nil, "недоступно", true)
	runtimeExpectTool(t, guard, "environment_passport", nil, "недоступно", true)
	if err := guard.Close(); err != nil {
		t.Fatal(err)
	}
	unavailable, _ := market("claude-code")
	runtimeExpectTool(t, unavailable, "environment_passport", nil, "недоступно", true)
	if err := unavailable.Close(); err != nil {
		t.Fatal(err)
	}
	if got := counts(); got != before {
		t.Fatalf("failed source sent requests through shutdown: legacy, selected, redirected %v -> %v", before, got)
	}
	fields.Set("revision", "2")
	if status, _ := active.request(t, "save", "", fields); status != 200 {
		t.Fatalf("repair status %d", status)
	}
	runtimeExpectTool(t, codex, "apply_1c_settings", nil, "ревизия 3", false)
	runtimeExpectTool(t, codex, "environment_passport", nil, "Selected publication", false)
	fresh := runtimeConnect(t, &mcp.CommandTransport{Command: isolatedCommand(binary, home, "--stdio", "--marketplace")}, "exact-marketplace")
	runtimeExpectTool(t, fresh, "environment_passport", nil, "Selected publication", false)
	if err := codex.Close(); err != nil {
		t.Fatal(err)
	}
	runtimeExpectTool(t, httpMCP, "environment_passport", nil, "Selected publication", false)
	if status, _ := standalone.request(t, "stop", "", fields); status != 200 {
		t.Fatalf("stop status %d", status)
	}
	runtimeExpectTool(t, fresh, "environment_passport", nil, "Selected publication", false)
	if err := fresh.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE marketplace SET enabled=0; UPDATE profile SET timeout_seconds='invalid',check_result='invalid'"); err != nil {
		t.Fatal(err)
	}
	disabled, _ := market("claude-code")
	runtimeExpectTool(t, disabled, "environment_passport", nil, "Legacy publication", false)
	if err := disabled.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE marketplace SET enabled=1; DELETE FROM profile"); err != nil {
		t.Fatal(err)
	}
	before = counts()
	orphaned, _ := market("claude-code")
	runtimeExpectTool(t, orphaned, "environment_passport", nil, "недоступно", true)
	if err := orphaned.Close(); err != nil {
		t.Fatal(err)
	}
	if got := counts(); got != before {
		t.Fatalf("orphaned opted-in source sent requests through shutdown: %v -> %v", before, got)
	}
	if _, err := db.Exec("PRAGMA user_version=0"); err != nil {
		t.Fatal(err)
	}
	unknown, _ := market("claude-code")
	runtimeExpectTool(t, unknown, "environment_passport", nil, "недоступно", true)
	if err := unknown.Close(); err != nil {
		t.Fatal(err)
	}
	if got := counts(); got != before {
		t.Fatalf("unversioned nonempty source sent requests through shutdown: %v -> %v", before, got)
	}
}
