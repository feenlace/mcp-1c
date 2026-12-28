package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type runtimeEditor struct {
	base, csrf, settingsDir string
	entry, tab              string
	http                    *http.Client
	stop                    func()
	done                    <-chan struct{}
	pid                     int
}

func isolatedCommand(binary, home string, args ...string) *exec.Cmd {
	cmd := exec.Command(binary, args...)
	cmd.Env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "LOCALAPPDATA=" + home, "PATH="}
	return cmd
}

func startRuntimeEditor(t *testing.T, binary, home string, observe ...func(pid int, address string)) *runtimeEditor {
	t.Helper()
	return startRuntimeOwner(t, binary, home, false, false, observe...)
}

func startRuntimeEditorWithDialRetry(t *testing.T, binary, home string) *runtimeEditor {
	t.Helper()
	return startRuntimeOwner(t, binary, home, false, true)
}

func startRuntimeOwner(t *testing.T, binary, home string, legacy, retryInitialRead bool, observe ...func(pid int, address string)) *runtimeEditor {
	t.Helper()
	cmd := isolatedCommand(binary, home, "configure")
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error
	paths := make(chan string, 1)
	go func() {
		scan := bufio.NewScanner(output)
		for scan.Scan() {
			line := scan.Text()
			if legacy && strings.HasSuffix(line, ".html") || !legacy && strings.HasPrefix(line, "http://127.0.0.1:") {
				select {
				case paths <- scan.Text():
				default:
				}
			}
		}
		waitErr = cmd.Wait()
		close(done)
	}()
	stop := func() {
		select {
		case <-done:
			return
		default:
		}
		cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			<-done
		}
	}
	t.Cleanup(stop)
	var path string
	select {
	case path = <-paths:
	case <-done:
		t.Fatalf("configure ended before opening its editor: %v", waitErr)
	case <-time.After(10 * time.Second):
		t.Fatal("configure did not expose the settings entry")
	}
	for _, receive := range observe {
		receive(cmd.Process.Pid, path)
	}
	var e *runtimeEditor
	if legacy {
		e = enterLegacyRuntimeEditor(t, path)
	} else {
		e = runtimeEditorAt(t, path, runtimeSettingsDir(home))
		readRuntimeCSRF(t, e, retryInitialRead)
	}
	e.stop, e.done, e.pid = stop, done, cmd.Process.Pid
	return e
}

func runtimeSettingsDir(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "mcp-1c")
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(home, "mcp-1c-settings")
	}
	return filepath.Join(home, "mcp-1c")
}

func readRuntimeEditor(t *testing.T, address, settingsDir string) *runtimeEditor {
	t.Helper()
	e := runtimeEditorAt(t, address, settingsDir)
	readRuntimeCSRF(t, e, false)
	return e
}

const runtimeEditorTimeout = 15 * time.Second

func runtimeEditorAt(t *testing.T, address, settingsDir string) *runtimeEditor {
	t.Helper()
	uri, err := url.Parse(address)
	if err != nil || uri.Scheme != "http" || uri.Hostname() != "127.0.0.1" || uri.Port() == "" ||
		uri.User != nil || uri.RawPath != "" || uri.RawQuery != "" || uri.ForceQuery {
		t.Fatal("runtime editor did not return a local settings address")
	}
	e := &runtimeEditor{base: address, settingsDir: settingsDir, http: &http.Client{Timeout: runtimeEditorTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if uri.Path == "/chat/connection" || uri.Path == "/chat/start" {
		tab, ok := strings.CutPrefix(uri.Fragment, "tab=")
		if !ok || !regexp.MustCompile(`^[A-Z2-7]{26}$`).MatchString(tab) {
			t.Fatal("runtime editor did not return a tab binding")
		}
		e.base, e.entry, e.tab = uri.Scheme+"://"+uri.Host+"/chat/", uri.Path[len("/chat/"):], tab
	} else if !strings.HasSuffix(uri.Path, "/") || uri.Fragment != "" {
		t.Fatal("runtime editor did not return a local settings address")
	}
	return e
}

// Capture only the address passed by the product's ordinary OS browser command.
func captureRuntimeBrowser(t *testing.T, cmd *exec.Cmd, fail bool) string {
	t.Helper()
	dir := t.TempDir()
	addressFile := filepath.Join(dir, "settings-address")
	exit := "0"
	if fail {
		exit = "1"
	}
	script := `#!/bin/sh
test "$#" = 1 || exit 2
printf '%s\n' "$1" > "$MCP_TEST_SETTINGS_ADDRESS"
printf 'opened\n' >> "$MCP_TEST_SETTINGS_ADDRESS.calls"
exit ` + exit + "\n"
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cmd.Env = append(cmd.Env, "PATH="+dir, "DISPLAY=:mcp-test", "MCP_TEST_SETTINGS_ADDRESS="+addressFile)
	return addressFile
}

func capturedRuntimeAddress(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal("the browser command did not receive a settings address")
	}
	return strings.TrimSpace(string(data))
}

// Older test binaries still need their own browser entry to seed a legacy profile.
func enterLegacyRuntimeEditor(t *testing.T, path string) *runtimeEditor {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	launch := regexp.MustCompile(`(?s)action="([^"]+)".*name="code" value="([^"]+)"`).FindSubmatch(body)
	if len(launch) != 3 {
		t.Fatal("private launcher is missing the entry form")
	}
	jar, _ := cookiejar.New(nil)
	e := &runtimeEditor{base: strings.TrimSuffix(string(launch[1]), "open"), settingsDir: filepath.Dir(path),
		http: &http.Client{Timeout: 15 * time.Second, Jar: jar}}
	code, entered := e.request(t, "open", "null", url.Values{"code": {string(launch[2])}})
	if code != 200 {
		t.Fatalf("private launch returned HTTP %d", code)
	}
	if tab := regexp.MustCompile(`href="\./(chat/[^/]+/)"`).FindSubmatch(entered); len(tab) == 2 {
		e.base += string(tab[1])
	}
	readRuntimeCSRF(t, e, false)
	return e
}

func readRuntimeCSRF(t *testing.T, e *runtimeEditor, retryDial bool) {
	t.Helper()
	status, page := e.read(t, "", retryDial)
	token := regexp.MustCompile(`name="csrf-token" content="([^"]+)"`).FindSubmatch(page)
	if status != http.StatusOK || len(token) != 2 {
		t.Fatalf("editor did not render its form: HTTP %d", status)
	}
	e.csrf = string(token[1])
}

func isRuntimeTCPDialTimeout(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial" &&
		(op.Net == "tcp" || op.Net == "tcp4" || op.Net == "tcp6") && errors.Is(op.Err, syscall.ETIMEDOUT)
}

func TestRuntimeTCPDialTimeout(t *testing.T) {
	wrapped := func(op, network string, err error) error {
		return &url.Error{Op: "Get", Err: &net.OpError{Op: op, Net: network, Err: os.NewSyscallError("connect", err)}}
	}
	for _, test := range []struct {
		name string
		err  error
		want bool
	}{
		{"TCP connect timeout", wrapped("dial", "tcp", syscall.ETIMEDOUT), true},
		{"IPv4 connect timeout", wrapped("dial", "tcp4", syscall.ETIMEDOUT), true},
		{"other transport", wrapped("dial", "udp", syscall.ETIMEDOUT), false},
		{"connection refused", wrapped("dial", "tcp", syscall.ECONNREFUSED), false},
		{"overall deadline", wrapped("dial", "tcp", context.DeadlineExceeded), false},
		{"cancellation", wrapped("dial", "tcp", context.Canceled), false},
		{"after connect", wrapped("read", "tcp", syscall.ETIMEDOUT), false},
		{"timeout without dial phase", syscall.ETIMEDOUT, false},
		{"success", nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := isRuntimeTCPDialTimeout(test.err); got != test.want {
				t.Fatalf("system TCP dial timeout = %t, want %t", got, test.want)
			}
		})
	}
}

func (e *runtimeEditor) address(name string) string {
	if name == "" {
		name = e.entry
	}
	return e.base + name
}

func (e *runtimeEditor) attachTab(req *http.Request) {
	if e.tab != "" {
		req.Header.Set("X-MCP-Settings-Tab", e.tab)
	}
}

func (e *runtimeEditor) read(t *testing.T, name string, retryDial bool) (int, []byte) {
	t.Helper()
	if !retryDial {
		return e.request(t, name, "", nil)
	}
	started := time.Now()
	ctx, cancel := context.WithDeadline(t.Context(), started.Add(runtimeEditorTimeout))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.address(name), nil)
	if err != nil {
		t.Fatal("could not form editor GET")
	}
	e.attachTab(req)
	resp, err := e.http.Do(req)
	if resp == nil && ctx.Err() == nil && isRuntimeTCPDialTimeout(err) {
		t.Logf("editor GET %q: TCP dial ETIMEDOUT after %s, retrying in the same budget", name, time.Since(started))
		resp, err = e.http.Do(req)
	}
	if err != nil {
		phase := "HTTP"
		var op *net.OpError
		if errors.As(err, &op) {
			phase = op.Op
		}
		t.Fatalf("editor GET %q: failed in %s after %s (timeout=%t)", name, phase, time.Since(started), os.IsTimeout(err))
	}
	code, body, err := readRuntimeResponse(resp)
	if err != nil {
		t.Fatalf("editor GET %q: response read failed after %s (HTTP %d, timeout=%t)", name, time.Since(started), code, os.IsTimeout(err))
	}
	return code, body
}

func (e *runtimeEditor) request(t *testing.T, name, origin string, fields url.Values) (int, []byte) {
	t.Helper()
	method := http.MethodGet
	if fields != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequest(method, e.address(name), strings.NewReader(fields.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	if method == http.MethodPost {
		if origin == "" {
			target, _ := url.Parse(e.base)
			origin = target.Scheme + "://" + target.Host
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-CSRF-Token", e.csrf)
	}
	e.attachTab(req)
	resp, err := e.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	code, body, err := readRuntimeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	return code, body
}

func readRuntimeResponse(resp *http.Response) (int, []byte, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

func runtimeFields(target string, revision, seconds, mib int) url.Values {
	return url.Values{"name": {"Runtime fixture"}, "base": {target}, "no-password": {"on"},
		"revision": {strconv.Itoa(revision)}, "timeout": {strconv.Itoa(seconds)}, "max-response": {strconv.Itoa(mib)}}
}

func (e *runtimeEditor) save(t *testing.T, target string, revision, seconds, mib, wantHTTP int) {
	t.Helper()
	code, body := e.request(t, "save", "", runtimeFields(target, revision, seconds, mib))
	if code != wantHTTP {
		t.Fatalf("save revision %d returned HTTP %d, want %d (%s)", revision, code, wantHTTP, body)
	}
	if wantHTTP == http.StatusServiceUnavailable && !strings.Contains(string(body), "Настройки заняты") {
		t.Fatal("SQLite write did not report the expected busy condition")
	}
}

func runtimeConnect(t *testing.T, transport mcp.Transport, name string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: name, Version: "1"}, nil)
	session, err := client.Connect(t.Context(), transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	t.Logf("%s protocol %s", name, session.InitializeResult().ProtocolVersion)
	return session
}

func runtimeTool(ctx context.Context, session *mcp.ClientSession, name string, args map[string]any) (string, bool, error) {
	out, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "", false, err
	}
	var text strings.Builder
	for _, content := range out.Content {
		if value, ok := content.(*mcp.TextContent); ok {
			text.WriteString(value.Text)
		}
	}
	return text.String(), out.IsError, nil
}

func runtimeExpectTool(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any, marker string, failed bool) {
	t.Helper()
	text, toolError, err := runtimeTool(t.Context(), session, tool, args)
	if err != nil || toolError != failed || !strings.Contains(text, marker) {
		t.Fatalf("%s error=%t transport=%v, expected marker %q (%s)", tool, toolError, err, marker, text)
	}
}

func TestBuiltDirectResponseSizeByteRange(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || strconv.IntSize < 64 {
		t.Skip("requires MCP_1C_TEST_BINARY and a 64-bit int")
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"name":"ByteRangeFixture","version":"0.4.10"}`)
	}))
	defer target.Close()
	for _, size := range []string{"8796093022207", "8796093022208"} {
		t.Run(size, func(t *testing.T) {
			cmd := isolatedCommand(binary, t.TempDir(), "--base", target.URL+"/owned/hs/mcp", "--max-response-size", size)
			cmd.Env = append(cmd.Env, "MCP_1C_MAX_RESPONSE_SIZE=257")
			session := runtimeConnect(t, &mcp.CommandTransport{Command: cmd}, "direct-size")
			runtimeExpectTool(t, session, "get_configuration_info", nil, "ByteRangeFixture", false)
		})
	}
}

type runtimeClientView struct {
	Name, Last, Passport string
	Sessions, Active     int
}

type runtimeServiceView struct {
	Endpoint, Source    string
	Ready, CheckCurrent bool
	EPF                 struct {
		Ready, Paired, Blocked bool
		Port                   int
	}
	Applied struct {
		Base           string
		Revision       int64
		TimeoutSeconds int64
		MaxResponseMiB int
	}
	Clients []runtimeClientView
}

func (e *runtimeEditor) overview(t *testing.T) runtimeServiceView {
	t.Helper()
	return e.readOverview(t, false)
}

func (e *runtimeEditor) readOverview(t *testing.T, retryDial bool) runtimeServiceView {
	t.Helper()
	code, data := e.read(t, "overview", retryDial)
	var state struct{ Overview runtimeServiceView }
	if code != http.StatusOK || json.Unmarshal(data, &state) != nil {
		t.Fatalf("overview unavailable: HTTP %d", code)
	}
	return state.Overview
}

func (e *runtimeEditor) waitClient(t *testing.T, name string, sessions, active int) runtimeClientView {
	t.Helper()
	return e.waitClientFromFirstRead(t, name, sessions, active, false)
}

func (e *runtimeEditor) waitClientFromFirstRead(t *testing.T, name string, sessions, active int, retryFirstRead bool) runtimeClientView {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		clients := e.readOverview(t, retryFirstRead).Clients
		retryFirstRead = false
		for _, client := range clients {
			if client.Name == name && client.Sessions == sessions && client.Active == active {
				return client
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s overview did not reach %d sessions, %d active", name, sessions, active)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestConfigureBuiltActivity(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set MCP_1C_TEST_BINARY to observe the built service with an isolated Unix home")
	}
	e := startRuntimeEditor(t, binary, t.TempDir())
	endpoint := e.overview(t).Endpoint
	first := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: endpoint}, "codex")
	if client := e.waitClient(t, "Codex", 1, 1); client.Last == "" || client.Passport != "" {
		t.Fatal("an initialized standalone stream should show activity without a passport")
	}
	second := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: endpoint, DisableStandaloneSSE: true}, "claude-code")
	e.waitClient(t, "Claude Code", 1, 0)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if client := e.waitClient(t, "Codex", 0, 0); client.Last == "" {
		t.Fatal("closed standalone stream lost its last observed activity")
	}
	e.waitClient(t, "Claude Code", 1, 0)
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	e.waitClient(t, "Claude Code", 0, 0)
}

func TestConfigureBuiltRuntime(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set MCP_1C_TEST_BINARY to run the built editor with an isolated Unix home")
	}
	e := startRuntimeEditorWithDialRetry(t, binary, t.TempDir())
	state := e.overview(t)
	if !state.Ready || state.Endpoint == "" {
		t.Fatal("MCP URL was not ready")
	}
	endpoint := state.Endpoint
	session := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: endpoint}, "codex")
	if tools, err := session.ListTools(t.Context(), nil); err != nil || len(tools.Tools) < 11 {
		t.Fatalf("tool registry unavailable: %v", err)
	}
	passport := map[string]any{}
	runtimeExpectTool(t, session, "environment_passport", passport, "mcp-1c configure", true)

	enterA, releaseA := make(chan struct{}), make(chan struct{})
	var aConf, aVersion, bQuery atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/a/configuration":
			if aConf.Add(1) == 1 {
				close(enterA)
				select {
				case <-releaseA:
				case <-r.Context().Done():
					return
				}
			}
			io.WriteString(w, `{"name":"Controlled A"}`)
		case "/a/version":
			aVersion.Add(1)
			io.WriteString(w, `{"version":"0.4.11"}`)
		case "/b/configuration":
			io.WriteString(w, `{"name":"Controlled B"}`)
		case "/b/version":
			io.WriteString(w, `{"version":"0.4.12"}`)
		case "/b/query":
			if r.Method != http.MethodPost {
				http.Error(w, "method", 405)
				return
			}
			bQuery.Add(1)
			var req struct{ Query string }
			json.NewDecoder(r.Body).Decode(&req)
			wait := time.Duration(0)
			switch {
			case strings.Contains(req.Query, "medium_delay"):
				wait = 2500 * time.Millisecond
			case strings.Contains(req.Query, "long_delay"):
				wait = 31 * time.Second
			}
			if wait != 0 {
				select {
				case <-time.After(wait):
				case <-r.Context().Done():
					return
				}
			}
			io.WriteString(w, `{"columns":["marker"],"rows":[["Query B marker"]],"total":1`)
			if strings.Contains(req.Query, "medium_size") {
				io.WriteString(w, `,"padding":"`+strings.Repeat("x", 1536<<10)+`"`)
			}
			io.WriteString(w, "}")
		case "/slow/configuration", "/slow/version":
			select {
			case <-time.After(12 * time.Second):
				io.WriteString(w, `{"name":"Slow"}`)
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	e.save(t, upstream.URL+"/a", 0, 3, 2, 200)
	oldResult := make(chan error, 1)
	go func() {
		value, failed, err := runtimeTool(t.Context(), session, "environment_passport", passport)
		if err == nil && (failed || !strings.Contains(value, "Controlled A") || !strings.Contains(value, "0.4.11")) {
			err = errors.New("in-flight passport mixed targets")
		}
		oldResult <- err
	}()
	select {
	case <-enterA:
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight passport did not visit target A")
	}
	e.save(t, upstream.URL+"/b", 1, 12, 1, 200)
	close(releaseA)
	if err := <-oldResult; err != nil || aVersion.Load() != 1 {
		t.Fatalf("passport did not finish on A: %v, version requests=%d", err, aVersion.Load())
	}
	query := func(label string) map[string]any { return map[string]any{"query": "ВЫБРАТЬ 1 КАК " + label} }
	runtimeExpectTool(t, session, "execute_query", query("normal"), "Query B marker", false)
	runtimeExpectTool(t, session, "execute_query", query("medium_size"), "МиБ", true)
	if bQuery.Load() != 2 || aConf.Load() != 1 {
		t.Fatal("existing session did not route exact POST /query calls to B")
	}
	second := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: endpoint, DisableStandaloneSSE: true}, "claude-code")
	runtimeExpectTool(t, second, "environment_passport", passport, "Controlled B", false)
	if client := e.waitClient(t, "Claude Code", 1, 0); client.Last == "" || client.Passport == "" {
		t.Fatal("GUI did not report the successful passport against the active revision")
	}
	e.save(t, upstream.URL+"/a", 1, 3, 2, 409)
	db, err := sql.Open("sqlite", filepath.Join(e.settingsDir, "profile.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lock, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := lock.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	e.save(t, upstream.URL+"/a", 2, 3, 2, 503)
	if _, err := lock.ExecContext(t.Context(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	applied := e.overview(t).Applied
	if applied.Base != upstream.URL+"/b" || applied.Revision != 2 || applied.TimeoutSeconds != 12 || applied.MaxResponseMiB != 1 {
		t.Fatal("failed writes changed the applied revision")
	}
	countBefore := bQuery.Load()
	startedQuery := time.Now()
	text, toolError, err := runtimeTool(t.Context(), session, "execute_query", query("normal"))
	queryElapsed, queryCount := time.Since(startedQuery), bQuery.Load()-countBefore
	t.Logf("after SQLite busy: elapsed=%s requests=%d", queryElapsed, queryCount)
	if err != nil || toolError || !strings.Contains(text, "Query B marker") || queryCount != 1 {
		t.Fatalf("after SQLite busy expected one query to B, requests=%d error=%t transport=%v (%s)", queryCount, toolError, err, text)
	}
	e.save(t, upstream.URL+"/b", 2, 2, 1, 200)
	countBefore = bQuery.Load()
	runtimeExpectTool(t, session, "execute_query", query("medium_delay"), "context deadline exceeded", true)
	if bQuery.Load() != countBefore+1 {
		t.Fatal("the controlled fixture did not receive the query with the short timeout")
	}
	e.save(t, upstream.URL+"/b", 3, 40, 2, 200)
	runtimeExpectTool(t, session, "execute_query", query("medium_delay"), "Query B marker", false)
	countBefore = bQuery.Load()
	startedQuery = time.Now()
	text, toolError, err = runtimeTool(t.Context(), session, "execute_query", query("medium_size"))
	queryElapsed, queryCount = time.Since(startedQuery), bQuery.Load()-countBefore
	t.Logf("medium_size: elapsed=%s requests=%d", queryElapsed, queryCount)
	if err != nil || toolError || !strings.Contains(text, "Query B marker") || queryCount != 1 {
		t.Fatalf("medium_size expected one query to B, requests=%d error=%t transport=%v (%s)", queryCount, toolError, err, text)
	}

	start := time.Now()
	code, data := e.request(t, "probe", "", runtimeFields(upstream.URL+"/slow", 4, 40, 2))
	if elapsed := time.Since(start); elapsed < 7500*time.Millisecond || elapsed > 10*time.Second ||
		code != 200 || !strings.Contains(string(data), "не ответила вовремя") {
		t.Fatalf("short check did not stop at its bound: %s HTTP %d", elapsed, code)
	}
	start = time.Now()
	runtimeExpectTool(t, session, "execute_query", query("long_delay"), "Query B marker", false)
	if time.Since(start) < 30*time.Second {
		t.Fatal("long request did not cross the editor write timeout")
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	e.waitClientFromFirstRead(t, "Claude Code", 0, 0, true)
	t.Logf("passed scoped target selection, 2s/40s timeout, 1/2 MiB size, 8s draft probe and 31s MCP invocation")
}

func TestConfigureBuiltOfflinePassport(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set MCP_1C_TEST_BINARY to run the built editor with an isolated Unix home")
	}
	const xmlVersion = "3.0.150.25 (доработанная)"
	const xmlVendor = "=СофтСервис="
	root := t.TempDir()
	xml := `<MetaDataObject><Configuration><Properties><Name>OfflineFixture</Name><Version>` + xmlVersion + `</Version><Vendor>` + xmlVendor + `</Vendor></Properties><ChildObjects/></Configuration></MetaDataObject>`
	if err := os.WriteFile(filepath.Join(root, "Configuration.xml"), []byte(xml), 0600); err != nil {
		t.Fatal("could not write configuration fixture")
	}
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/configuration":
			io.WriteString(w, `{"name":"Live Fixture","version":"1.2.3","vendor":"Live Vendor"}`)
		case "/version":
			io.WriteString(w, `{"version":"0.4.11"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	e := startRuntimeEditor(t, binary, t.TempDir())
	e.save(t, upstream.URL, 0, 3, 2, http.StatusOK)
	state := e.overview(t)
	if !state.Ready || state.Endpoint == "" || state.Applied.Revision == 0 {
		t.Fatal("saved profile was not ready")
	}
	type dumpResponse struct {
		Error   string
		Started bool
		Dump    struct {
			Source, Token string
			Busy          bool
			Choice        profile.DumpSettings
			Active        dump.DumpSource
			Operation     *struct {
				ID, Error string
				Running   bool
			}
		}
	}
	dumpRequest := func(name string, fields url.Values) dumpResponse {
		t.Helper()
		code, body := e.request(t, name, "", fields)
		var result dumpResponse
		if code != http.StatusOK || json.Unmarshal(body, &result) != nil || result.Error != "" {
			t.Fatalf("%s did not succeed (HTTP %d)", name, code)
		}
		return result
	}
	initial := dumpRequest("dump-state", nil).Dump
	apply := dumpRequest("dump-action", url.Values{
		"action": {"apply"}, "mode": {"offline"}, "path": {root}, "command": {initial.Token},
		"revision": {strconv.FormatInt(initial.Choice.Revision, 10)}, "deep-scan": {strconv.Itoa(initial.Choice.DeepScan)},
	})
	if !apply.Started {
		t.Fatal("offline dump operation did not start")
	}
	deadline := time.Now().Add(runtimeEditorTimeout)
	for {
		current := dumpRequest("dump-state", nil).Dump
		if current.Operation == nil || current.Operation.ID != initial.Token || current.Operation.Error != "" {
			t.Fatal("offline dump operation was lost or failed")
		}
		if !current.Busy && !current.Operation.Running {
			if current.Source != "offline" || current.Active.Root != root || !current.Active.XML {
				t.Fatal("completed operation did not select the XML dump")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("offline dump operation did not complete")
		}
		time.Sleep(25 * time.Millisecond)
	}
	session := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: state.Endpoint, DisableStandaloneSSE: true}, "codex")
	readPassport := func() (string, tools.EnvironmentPassport) {
		t.Helper()
		text, failed, err := runtimeTool(t.Context(), session, "environment_passport", map[string]any{})
		before, after, split := strings.Cut(text, "\n\n```json\n")
		data, fence := strings.CutSuffix(after, "\n```")
		var passport tools.EnvironmentPassport
		if err != nil || failed || !split || !fence || json.Unmarshal([]byte(data), &passport) != nil {
			t.Fatal("runtime did not return a readable passport")
		}
		if strings.Contains(text, xmlVersion) || strings.Contains(text, xmlVendor) {
			t.Fatal("runtime disclosed a hidden XML value")
		}
		return before, passport
	}
	beforeCalls := upstreamCalls.Load()
	preamble, offline := readPassport()
	const heading = "# Паспорт среды\n\n"
	const sourceNotice = " Статус относится к указанному источнику."
	if preamble != heading+"Версия конфигурации (`configuration_version`) указана в выгрузке, но скрыта в паспорте. Поставщик (`vendor`) указан в выгрузке, но скрыт в паспорте."+sourceNotice ||
		offline.Transport != "offline" || offline.ConfigurationName != "OfflineFixture" || offline.ConfigurationVersion != "" || offline.Vendor != "" ||
		offline.ConfigurationStatus.Source != "dump_xml" || offline.ConfigurationStatus.Status != "available" ||
		offline.VersionStatus.Source != "offline" || offline.VersionStatus.Status != "unavailable" || upstreamCalls.Load() != beforeCalls {
		t.Fatal("offline passport did not report the hidden fields from the selected XML")
	}
	if overview := e.overview(t); overview.Source != "offline" || overview.CheckCurrent || e.waitClient(t, "Codex", 1, 0).Passport != "" {
		t.Fatal("offline passport was reported as a successful live check")
	}
	current := dumpRequest("dump-state", nil).Dump
	live := dumpRequest("dump-action", url.Values{
		"action": {"use-live"}, "mode": {"http"}, "command": {current.Token},
		"revision": {strconv.FormatInt(current.Choice.Revision, 10)}, "saved-revision": {strconv.FormatInt(state.Applied.Revision, 10)},
	}).Dump
	if live.Source != "http" {
		t.Fatal("HTTP profile was not selected")
	}
	preamble, online := readPassport()
	if preamble != heading+"Незаполненные значения недоступны."+sourceNotice || online.Transport != "http" ||
		online.ConfigurationName != "Live Fixture" || online.ConfigurationVersion != "1.2.3" || online.Vendor != "Live Vendor" || online.ExtensionVersion != "0.4.11" ||
		online.ConfigurationStatus.Source != "live_configuration" || online.ConfigurationStatus.Status != "available" ||
		online.VersionStatus.Source != "live_extension" || online.VersionStatus.Status != "available" {
		t.Fatal("existing session did not return a live passport without XML notices")
	}
	if e.waitClient(t, "Codex", 1, 0).Passport == "" {
		t.Fatal("client overview did not record the successful live passport")
	}
}

func TestConfigureBuiltDirectEntryAcrossExistingOwners(t *testing.T) {
	binary, previous := os.Getenv("MCP_1C_TEST_BINARY"), os.Getenv("MCP_1C_TEST_DIRECT_PREVIOUS")
	if binary == "" || previous == "" || runtime.GOOS == "windows" {
		t.Skip("set both local GUI builds to check incompatible owners and the saved profile")
	}
	home := t.TempDir()
	old := startRuntimeOwner(t, previous, home, true, false)
	old.save(t, "http://127.0.0.1:1/fixture", 0, 17, 8, http.StatusOK)
	control := filepath.Join(old.settingsDir, "configure-control.html")
	if err := os.WriteFile(control, []byte("unrelated existing file"), 0600); err != nil {
		t.Fatal(err)
	}
	list := func() []string {
		t.Helper()
		names, err := filepath.Glob(filepath.Join(old.settingsDir, "configure-*.html"))
		if err != nil {
			t.Fatal(err)
		}
		return names
	}
	refused := func(candidate, expected string) {
		t.Helper()
		result, err := isolatedCommand(candidate, home, "configure").CombinedOutput()
		if err == nil || !bytes.Contains(result, []byte(expected)) || bytes.Contains(result, []byte("http://")) {
			t.Fatal("an incompatible command did not refuse the running owner safely")
		}
	}
	before := list()
	refused(binary, "«Завершить службу»")
	chat := runtimeConnect(t, &mcp.CommandTransport{Command: isolatedCommand(binary, home,
		"--stdio", "--marketplace", "--base", "http://127.0.0.1:1/fixture")}, "codex")
	text, failed, err := runtimeTool(t.Context(), chat, "open_1c_settings", nil)
	if err != nil || !failed || !strings.Contains(text, "«Завершить службу»") || strings.Contains(text, "http://") || strings.Contains(text, home) {
		t.Fatal("the chat did not explain how to close the incompatible owner safely")
	}
	if err := chat.Close(); err != nil {
		t.Fatal(err)
	}
	if got := list(); !slices.Equal(got, before) || old.overview(t).Applied.Revision != 1 {
		t.Fatal("new opener changed the legacy owner's launch files or profile")
	}
	if status, _ := old.request(t, "stop", "", url.Values{}); status != http.StatusOK {
		t.Fatalf("legacy owner Stop returned HTTP %d", status)
	}
	select {
	case <-old.done:
	case <-time.After(5 * time.Second):
		t.Fatal("legacy owner did not exit after Stop")
	}
	current := startRuntimeEditor(t, binary, home)
	if view := current.overview(t); view.Applied.Revision != 1 || view.Applied.TimeoutSeconds != 17 || view.Applied.MaxResponseMiB != 8 {
		t.Fatal("the cold direct owner did not restore the accepted profile")
	}
	if got := list(); !slices.Equal(got, []string{control}) {
		t.Fatal("cold direct startup changed an unrelated file or created a launcher")
	}
	refused(previous, "Действующая служба")
	if got := list(); !slices.Equal(got, []string{control}) || current.overview(t).Applied.Revision != 1 {
		t.Fatal("legacy opener changed the direct owner's launch files or profile")
	}
	if got, err := os.ReadFile(control); err != nil || string(got) != "unrelated existing file" {
		t.Fatal("the unrelated HTML file changed")
	}
}

func TestConfigureBuiltV1Upgrade(t *testing.T) {
	binary, previous := os.Getenv("MCP_1C_TEST_BINARY"), os.Getenv("MCP_1C_TEST_BASELINE")
	configuration := os.Getenv("MCP_1C_TEST_CONFIGURATION")
	if binary == "" || previous == "" || configuration == "" || runtime.GOOS == "windows" {
		t.Skip("set the built candidate, v1 baseline and synthetic native publication for the read-only migration check")
	}
	home := t.TempDir()
	old := startRuntimeOwner(t, previous, home, true, false)
	protected, password := os.Getenv("MCP_1C_TEST_BASIC_URL"), os.Getenv("MCP_1C_TEST_BASIC_PASSWORD")
	if protected == "" || password == "" {
		t.Fatal("set the synthetic Caddy URL and password to confirm preserved credentials")
	}
	fields := runtimeFields(protected, 0, 300, 128)
	fields.Del("no-password")
	fields.Set("user", "reader")
	fields.Set("password", password)
	if code, _ := old.request(t, "save", "", fields); code != 200 {
		t.Fatalf("baseline save returned HTTP %d", code)
	}
	if code, _ := old.request(t, "theme", "", url.Values{"theme": {"dark"}}); code != 200 {
		t.Fatalf("baseline theme returned HTTP %d", code)
	}
	old.stop()
	db, err := sql.Open("sqlite", filepath.Join(old.settingsDir, "profile.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	version := func(want int) {
		t.Helper()
		var value int
		if err := db.QueryRow("PRAGMA user_version").Scan(&value); err != nil || value != want {
			t.Fatalf("SQLite schema version=%d, want %d (%v)", value, want, err)
		}
	}
	version(1)
	client := runtimeConnect(t, &mcp.CommandTransport{Command: isolatedCommand(binary, home, "--profile", "default")}, "stdio-v1")
	runtimeExpectTool(t, client, "environment_passport", map[string]any{}, configuration, false)
	client.Close()
	version(1)
	editor := startRuntimeEditor(t, binary, home)
	version(2)
	_, page := editor.request(t, "", "", nil)
	for _, expected := range []string{`data-theme="dark"`, `name="revision" value="1"`, `value="300"`, `value="128"`, protected} {
		if !strings.Contains(string(page), expected) {
			t.Fatalf("editor did not preserve %q", expected)
		}
	}
	var rows int
	if err := db.QueryRow("SELECT count(*) FROM profile WHERE title=? AND base=? AND username=? AND password=? AND revision=1", "Runtime fixture", protected, "reader", password).Scan(&rows); err != nil || rows != 1 {
		t.Fatal("migration did not preserve the synthetic profile row")
	}

	var fixtureQueries atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			io.WriteString(w, `{"version":"0.4.10"}`)
			return
		}
		if r.URL.Path == "/query" && r.Method == http.MethodPost {
			fixtureQueries.Add(1)
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "slow") {
				time.Sleep(1500 * time.Millisecond)
			}
			fmt.Fprintf(w, `{"columns":["marker"],"rows":[["stdio marker"]],"total":1,"padding":"%s"}`, strings.Repeat("x", 1536<<10))
		}
	}))
	defer fixture.Close()
	editor.save(t, fixture.URL, 1, 1, 1, 200)
	start := func(env []string, options ...string) *mcp.ClientSession {
		t.Helper()
		cmd := isolatedCommand(binary, home, append([]string{"--profile", "default"}, options...)...)
		cmd.Env = append(cmd.Env, env...)
		return runtimeConnect(t, &mcp.CommandTransport{Command: cmd}, "stdio-v2")
	}
	client = start(nil)
	runtimeExpectTool(t, client, "execute_query", map[string]any{"query": "ВЫБРАТЬ 1 КАК slow"}, "context deadline exceeded", true)
	runtimeExpectTool(t, client, "execute_query", map[string]any{"query": "ВЫБРАТЬ 1 КАК large"}, "МиБ", true)
	client.Close()
	env := []string{"MCP_1C_REQUEST_TIMEOUT=3", "MCP_1C_MAX_RESPONSE_SIZE=2"}
	client = start(env)
	runtimeExpectTool(t, client, "execute_query", map[string]any{"query": "ВЫБРАТЬ 1 КАК slow"}, "stdio marker", false)
	client.Close()
	client = start(env, "--request-timeout", "1", "--max-response-size", "1")
	queriesBefore := fixtureQueries.Load()
	runtimeExpectTool(t, client, "execute_query", map[string]any{"query": "ВЫБРАТЬ 1 КАК slow"}, "context deadline exceeded", true)
	if fixtureQueries.Load() != queriesBefore+1 {
		t.Fatal("the controlled fixture did not receive the query with the explicit 1s timeout")
	}
	client.Close()

	client = start(env, "--request-timeout", "12", "--max-response-size", "1")
	runtimeExpectTool(t, client, "execute_query", map[string]any{"query": "ВЫБРАТЬ 1 КАК large"}, "ответ 1С превысил лимит размера (1 MiB)", true)
	if fixtureQueries.Load() != queriesBefore+2 {
		t.Fatal("the controlled fixture did not receive the query with the explicit 1 MiB cap")
	}
}

func TestConfigureBuiltNative(t *testing.T) {
	binary, native := os.Getenv("MCP_1C_TEST_BINARY"), os.Getenv("MCP_1C_TEST_NATIVE_URL")
	protected, password := os.Getenv("MCP_1C_TEST_BASIC_URL"), os.Getenv("MCP_1C_TEST_BASIC_PASSWORD")
	configuration, extension := os.Getenv("MCP_1C_TEST_CONFIGURATION"), os.Getenv("MCP_1C_TEST_EXTENSION_VERSION")
	if binary == "" || native == "" || protected == "" || password == "" || configuration == "" || extension == "" || runtime.GOOS == "windows" {
		t.Skip("set the built candidate and both synthetic native and Caddy URLs")
	}
	e := startRuntimeEditor(t, binary, t.TempDir())
	state := e.overview(t)
	if !state.Ready || state.Endpoint == "" {
		t.Fatal("MCP URL was not ready")
	}
	session := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: state.Endpoint}, "native-sdk")
	e.save(t, native, 0, 300, 128, 200)
	text, toolError, err := runtimeTool(t.Context(), session, "environment_passport", map[string]any{})
	if err != nil || toolError || !strings.Contains(text, configuration) ||
		!strings.Contains(text, extension) || !regexp.MustCompile(`"source": "live_configuration",\s+"status": "available"`).MatchString(text) {
		t.Fatal("direct native passport did not confirm the synthetic configuration and extension")
	}
	e.save(t, protected, 1, 300, 128, 200)
	runtimeExpectTool(t, session, "environment_passport", map[string]any{}, `"status": "denied"`, false)
	fields := runtimeFields(protected, 2, 300, 128)
	fields.Del("no-password")
	fields.Set("user", "reader")
	fields.Set("password", password)
	if code, _ := e.request(t, "save", "", fields); code != 200 {
		t.Fatalf("restore synthetic credentials returned HTTP %d", code)
	}
	runtimeExpectTool(t, session, "environment_passport", map[string]any{}, configuration, false)
}

func TestConfigureBuiltDiagnosticsRestartAndRotation(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set MCP_1C_TEST_BINARY for the built service with an isolated Unix home")
	}
	home := t.TempDir()
	chosen := filepath.Join(home, "diagnostic-cache")
	observe := func(pid int, launcher string) {
		t.Helper()
		var state struct {
			Endpoint string
			PID      int
		}
		receipt, err := os.ReadFile(filepath.Join(runtimeSettingsDir(home), "configure-instance.json"))
		if err != nil || json.Unmarshal(receipt, &state) != nil || state.PID != pid {
			t.Fatal("owner receipt and launched process do not match")
		}
		endpoint, err := url.Parse(state.Endpoint)
		if err != nil || endpoint.Hostname() != "127.0.0.1" || endpoint.Port() == "" {
			t.Fatal("owner receipt does not point to a local editor")
		}
		listenerVerified := false
		if runtime.GOOS == "darwin" {
			listening, _ := exec.Command("/usr/sbin/lsof", "-nP", "-a", "-p", strconv.Itoa(pid), "-iTCP:"+endpoint.Port(), "-sTCP:LISTEN", "-Fpn").Output()
			listenerVerified = bytes.Contains(listening, []byte("p"+strconv.Itoa(pid)+"\n")) && bytes.Contains(listening, []byte("n"+endpoint.Host+"\n"))
		}
		conn, err := net.DialTimeout("tcp", endpoint.Host, 2*time.Second)
		t.Logf("owner pid=%d listener=%s kernel-listen-owner=%t tcp-connect=%t", pid, endpoint.Host, listenerVerified, err == nil)
		if err != nil {
			t.Fatal("owner TCP handshake did not complete before opening settings")
		}
		conn.Close()
	}
	first := startRuntimeEditor(t, binary, home, observe)
	if status, _ := first.request(t, "diagnostics-cache", "", url.Values{"revision": {"0"}, "cache": {chosen}}); status != 200 {
		t.Fatalf("cache-only selection: HTTP %d", status)
	}
	if status, _ := first.request(t, "diagnostics-options", "", url.Values{"revision": {"0"}, "debug": {"on"}, "verbosity": {"quiet"}}); status != 200 {
		t.Fatalf("diagnostics settings: HTTP %d", status)
	}
	type view struct {
		Path, CacheRoot string
		CanRead         bool
		Settings        struct {
			Debug     bool
			Verbosity string
		}
	}
	readView := func(e *runtimeEditor) view {
		t.Helper()
		status, body := e.request(t, "diagnostics", "", nil)
		var state struct{ Diagnostics view }
		if status != 200 || json.Unmarshal(body, &state) != nil || !state.Diagnostics.CanRead {
			t.Fatalf("no diagnostics owner view: HTTP %d", status)
		}
		return state.Diagnostics
	}
	old := readView(first)
	firstEndpoint := first.overview(t).Endpoint
	session := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: firstEndpoint}, "codex")
	runtimeExpectTool(t, session, "bsl_syntax_help", map[string]any{"query": "СтрНайти"}, "СтрНайти", false)
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if status, _ := first.request(t, "stop", "", url.Values{}); status != 200 {
		t.Fatalf("normal owner shutdown returned HTTP %d", status)
	}
	select {
	case <-first.done:
	case <-time.After(5 * time.Second):
		t.Fatal("first owner did not exit")
	}
	second := startRuntimeEditor(t, binary, home, observe)
	state := readView(second)
	if second.pid == first.pid || state.Path != old.Path || state.CacheRoot != chosen || !state.Settings.Debug || state.Settings.Verbosity != "quiet" {
		t.Fatal("new owner did not restore the accepted diagnostics on its original path")
	}
	status, history := second.request(t, "service-log", "", nil)
	stopped := bytes.Index(history, []byte(`"event":"service_stopped"`))
	started := bytes.LastIndex(history, []byte(`"event":"service_started"`))
	if status != 200 || !bytes.Contains(history, []byte(`"operation":"bsl_syntax_help"`)) || stopped < 0 || started <= stopped {
		t.Fatal("restarted owner's viewer lost the old operation or lifecycle boundaries")
	}
	f, err := os.OpenFile(state.Path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil || info.Size() >= 8<<20 {
		f.Close()
		t.Fatal("test fixture exceeded rotation threshold")
	}
	_, err = f.Write(bytes.Repeat([]byte{'\n'}, (8<<20)-int(info.Size())))
	if errors.Join(err, f.Close()) != nil {
		t.Fatal("could not seed exact rotation threshold")
	}
	client := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: second.overview(t).Endpoint}, "claude-code")
	_, failed, err := runtimeTool(t.Context(), client, "form_patterns", map[string]any{"selection": "all"})
	if err != nil || failed {
		t.Fatal("first request after rotation did not complete successfully")
	}
	status, archive := second.request(t, "service-log-previous", "", nil)
	if status != 200 || !bytes.Contains(archive, []byte(`"operation":"bsl_syntax_help"`)) {
		t.Fatal("owner viewer could not read previous generation after live rotation")
	}
	status, current := second.request(t, "service-log", "", nil)
	if status != 200 || !bytes.Contains(current, []byte(`"operation":"form_patterns"`)) || bytes.Contains(current, []byte(`"operation":"bsl_syntax_help"`)) {
		t.Fatal("rotated current generation did not contain the new operation only")
	}
	t.Logf("old owner pid=%d exited, new owner pid=%d, same profile-bound sink and accessible rotated archive", first.pid, second.pid)
}
