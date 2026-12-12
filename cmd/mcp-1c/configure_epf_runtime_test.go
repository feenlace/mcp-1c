package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type nativeEPF struct {
	base, session, identity, origin string
	waitLimit                       float64
	client                          *http.Client
}

type nativeEPFRequestContextKey struct{}

func nativeEPFDial(t *testing.T, dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(transportCtx context.Context, network, address string) (net.Conn, error) {
		requestCtx, marked := transportCtx.Value(nativeEPFRequestContextKey{}).(context.Context)
		if !marked {
			return dial(transportCtx, network, address)
		}
		if err := requestCtx.Err(); err != nil {
			return nil, err
		}
		// Transport preserves context values, but detaches the request's deadline and cancellation.
		deadline, _ := requestCtx.Deadline()
		ctx, cancel := context.WithDeadline(transportCtx, deadline)
		defer cancel()
		stopCancel := context.AfterFunc(requestCtx, cancel)
		defer stopCancel()
		started := time.Now()
		conn, err := dial(ctx, network, address)
		if conn != nil || !isRuntimeTCPDialTimeout(err) || requestCtx.Err() != nil || ctx.Err() != nil {
			return conn, err
		}
		t.Logf("native pair: TCP dial ETIMEDOUT after %s, retrying in the same budget", time.Since(started))
		return dial(ctx, network, address)
	}
}

func TestNativeEPFColdDial(t *testing.T) {
	tcpTimeout := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ETIMEDOUT)}
	for _, test := range []struct {
		name                            string
		firstErr, secondErr, wantErr    error
		unmarked, expired, cancel, conn bool
		calls                           int
	}{
		{name: "first socket succeeds", conn: true, calls: 1},
		{name: "one more dial succeeds", firstErr: tcpTimeout, calls: 2},
		{name: "second dial fails", firstErr: tcpTimeout, secondErr: tcpTimeout, wantErr: tcpTimeout, calls: 2},
		{name: "socket already obtained", firstErr: tcpTimeout, conn: true, wantErr: tcpTimeout, calls: 1},
		{name: "another error", firstErr: syscall.ECONNREFUSED, wantErr: syscall.ECONNREFUSED, calls: 1},
		{name: "ordinary request", unmarked: true, firstErr: tcpTimeout, wantErr: tcpTimeout, calls: 1},
		{name: "request canceled during dial", cancel: true, firstErr: tcpTimeout, wantErr: tcpTimeout, calls: 1},
		{name: "expired budget", expired: true, wantErr: context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			deadline := time.Now().Add(time.Minute)
			if test.expired {
				deadline = time.Now().Add(-time.Second)
			}
			requestCtx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			transportCtx := context.WithoutCancel(requestCtx)
			if !test.unmarked {
				transportCtx = context.WithValue(transportCtx, nativeEPFRequestContextKey{}, requestCtx)
			}
			socket, peer := net.Pipe()
			defer socket.Close()
			defer peer.Close()
			const address = "127.0.0.1:1"
			calls := 0
			dial := nativeEPFDial(t, func(ctx context.Context, network, target string) (net.Conn, error) {
				calls++
				gotDeadline, bounded := ctx.Deadline()
				if network != "tcp" || target != address || bounded == test.unmarked || bounded && !gotDeadline.Equal(deadline) {
					t.Fatal("dial changed its destination or request deadline")
				}
				if test.cancel {
					cancel()
					<-ctx.Done()
					if ctx.Err() != context.Canceled {
						t.Fatal("request cancellation did not reach the dial")
					}
				}
				if calls == 1 {
					if test.conn {
						return socket, test.firstErr
					}
					return nil, test.firstErr
				}
				if test.secondErr != nil {
					return nil, test.secondErr
				}
				return socket, nil
			})
			gotConn, err := dial(transportCtx, "tcp", address)
			if calls != test.calls || !errors.Is(err, test.wantErr) || (gotConn != nil) != (test.conn || test.wantErr == nil) {
				t.Fatalf("dials=%d, connected=%t, error=%v", calls, gotConn != nil, err)
			}
		})
	}
}

func (n nativeEPF) request(t *testing.T, method, path, token, body string) (int, []byte, error) {
	t.Helper()
	return n.requestWithin(t, method, path, token, body, 2*time.Second, false)
}

func (n nativeEPF) requestWithin(t *testing.T, method, path, token, body string, timeout time.Duration, coldPair bool) (int, []byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	client := n.client
	if client == nil {
		client = http.DefaultClient
	}
	if coldPair {
		ctx = context.WithValue(ctx, nativeEPFRequestContextKey{}, ctx)
		direct := *client
		direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &direct
	}
	req, err := http.NewRequestWithContext(ctx, method, n.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal("could not form synthetic native request")
	}
	if coldPair {
		// Only the dial may retry. A stale pooled connection must not replay the POST.
		req.GetBody = nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if n.origin != "" {
		req.Header.Set("Origin", n.origin)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, data, err
}

func (n *nativeEPF) pair(t *testing.T, code string) int {
	t.Helper()
	status, _ := n.pairWithin(t, code, 2*time.Second, false)
	return status
}

func (n *nativeEPF) pairWithin(t *testing.T, code string, timeout time.Duration, coldPair bool) (int, error) {
	t.Helper()
	started := time.Now()
	status, body, err := n.requestWithin(t, http.MethodPost, "/pair", code, fmt.Sprintf(`{"protocol":1,"identity":%q}`, n.identity), timeout, coldPair)
	if err != nil {
		var transport *net.OpError
		phase := "HTTP"
		if status != 0 {
			phase = "response body"
		} else if errors.As(err, &transport) {
			phase = transport.Op
		}
		t.Logf("native pair transport failed: phase=%s elapsed=%s timeout=%t system_tcp_timeout=%t", phase, time.Since(started), os.IsTimeout(err), isRuntimeTCPDialTimeout(err))
		return status, err
	}
	if status == http.StatusOK {
		var pair struct {
			Session   string
			WaitLimit float64 `json:"effective_default_wait_timeout_seconds"`
		}
		if json.Unmarshal(body, &pair) != nil || pair.Session == "" {
			t.Fatal("native pairing response lacked a session")
		}
		n.session, n.waitLimit = pair.Session, pair.WaitLimit
	}
	return status, nil
}

func (n nativeEPF) next(t *testing.T, path string) string {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		status, body, err := n.request(t, http.MethodPost, "/poll", n.session, fmt.Sprintf(`{"identity":%q}`, n.identity))
		if err == nil && status == http.StatusOK {
			var task struct{ ID, Path string }
			if json.Unmarshal(body, &task) != nil || task.ID == "" || task.Path != path {
				t.Fatalf("expected native task %s, got %s", path, task.Path)
			}
			return task.ID
		}
		if err != nil || status != http.StatusNoContent {
			t.Fatalf("native polling failed, HTTP %d", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("did not receive native task %s", path)
	return ""
}

func (n nativeEPF) finish(t *testing.T, job, body string) {
	t.Helper()
	status, _, err := n.request(t, http.MethodPost, "/result/"+job, n.session, fmt.Sprintf(`{"identity":%q,"status":200,"body":%s}`, n.identity, body))
	if err != nil || status != http.StatusNoContent {
		t.Fatalf("native completion refused: HTTP %d", status)
	}
}

func (e *runtimeEditor) pairingCode(t *testing.T) string {
	t.Helper()
	status, body := e.request(t, "epf-code", "", url.Values{})
	var response struct {
		PairingCode struct {
			Value     string
			ExpiresAt time.Time
		}
	}
	if status != 200 || json.Unmarshal(body, &response) != nil || len(response.PairingCode.Value) != 64 || !response.PairingCode.ExpiresAt.After(time.Now()) {
		t.Fatalf("valid private code response unavailable: HTTP %d", status)
	}
	return response.PairingCode.Value
}

func (e *runtimeEditor) selectEPF(t *testing.T, enabled string, want int) {
	t.Helper()
	status, _ := e.request(t, "epf", "", url.Values{"enabled": {enabled}})
	if status != want {
		t.Fatalf("EPF switch returned HTTP %d, want %d", status, want)
	}
}

func callRuntimeTool(t *testing.T, session *mcp.ClientSession, name string) <-chan string {
	t.Helper()
	out := make(chan string, 1)
	go func() {
		ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
		defer cancel()
		text, failed, err := runtimeTool(ctx, session, name, nil)
		if !failed && err == nil {
			out <- text
		}
		close(out)
	}()
	return out
}

func readRuntimePassport(t *testing.T, out <-chan string) tools.EnvironmentPassport {
	t.Helper()
	var passport tools.EnvironmentPassport
	_, data, found := strings.Cut(<-out, "```json\n")
	body, _, closed := strings.Cut(data, "\n```")
	if !found || !closed || json.Unmarshal([]byte(body), &passport) != nil {
		t.Fatal("could not read structured passport")
	}
	return passport
}

func TestConfigureBuiltEPFSource(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set MCP_1C_TEST_BINARY to test the built editor with an isolated Unix home")
	}
	var requests atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if user, pass, _ := r.BasicAuth(); user != "learner" || pass != "synthetic-password" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/configuration") {
			fmt.Fprintf(w, `{"name":%q}`, strings.Split(r.URL.Path, "/")[1])
		} else {
			io.WriteString(w, `{"version":"0.4.10"}`)
		}
	}))
	defer upstream.Close()
	home := t.TempDir()
	e := startRuntimeEditorWithDialRetry(t, binary, home)
	fields := runtimeFields(upstream.URL+"/HttpA", 0, 7, 9)
	fields.Del("no-password")
	fields.Set("user", "learner")
	fields.Set("password", "synthetic-password")
	fields.Set("use-in-marketplace", "on")
	if status, _ := e.request(t, "save", "", fields); status != 200 {
		t.Fatal("could not save the initial HTTP profile")
	}
	initial := e.overview(t)
	transport := &mcp.StreamableClientTransport{Endpoint: initial.Endpoint, DisableStandaloneSSE: true}
	client := runtimeConnect(t, transport, "codex")
	assertHTTP := func(client *mcp.ClientSession, name string) {
		t.Helper()
		p := readRuntimePassport(t, callRuntimeTool(t, client, "environment_passport"))
		if p.Transport != "http" || p.ConfigurationName != name || p.ExtensionVersion != "0.4.10" || p.NativeConnectorVersion != "" {
			t.Fatal("passport did not describe the selected HTTP profile")
		}
	}
	assertHTTP(client, "HttpA")
	beforeEPF := requests.Load()
	assertBusySelection := func(enabled, source string, wantPort int) {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(e.settingsDir, "profile.sqlite3"))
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
		e.selectEPF(t, enabled, http.StatusServiceUnavailable)
		if _, err := writer.ExecContext(t.Context(), "ROLLBACK"); err != nil {
			t.Fatal(err)
		}
		view := e.overview(t)
		if view.Source != source || view.Endpoint != initial.Endpoint || view.EPF.Port != wantPort {
			t.Fatal("an uncommitted source change altered the active source or ports")
		}
	}
	assertBusySelection("true", "http", 0)
	e.selectEPF(t, "true", 200)
	view := e.overview(t)
	if !view.EPF.Ready || view.EPF.Paired || view.EPF.Port == 0 || view.Endpoint != initial.Endpoint || view.Source != "epf" {
		t.Fatal("EPF selection did not open a distinct unpaired bridge on the original service")
	}
	runtimeExpectTool(t, client, "get_configuration_info", nil, "ожидает подключения", true)
	nativeTransport := http.DefaultTransport.(*http.Transport).Clone()
	nativeTransport.DialContext = nativeEPFDial(t, nativeTransport.DialContext)
	t.Cleanup(nativeTransport.CloseIdleConnections)
	native := nativeEPF{base: fmt.Sprintf("http://127.0.0.1:%d", view.EPF.Port), identity: "synthetic-native", client: &http.Client{Transport: nativeTransport}}
	oldCode := e.pairingCode(t)
	const coldPairTimeout = 15 * time.Second
	if status, err := native.pairWithin(t, oldCode, coldPairTimeout, true); err != nil || status != http.StatusOK {
		t.Fatalf("initial synthetic native pair did not complete successfully: HTTP %d", status)
	}
	out := callRuntimeTool(t, client, "environment_passport")
	native.finish(t, native.next(t, "/configuration"), `{"name":"EpfB","version":"1.0"}`)
	native.finish(t, native.next(t, "/version"), `{"connector_version":"0.1.0","protocol":1}`)
	p := readRuntimePassport(t, out)
	if p.Transport != "epf" || p.ConfigurationName != "EpfB" || p.NativeConnectorVersion != "0.1.0" || p.ExtensionVersion != "" || p.NativeConnectorProtocol != 1 {
		t.Fatal("passport did not use both EPF reads and the native connector version")
	}
	if view := e.waitClient(t, "Codex", 1, 0); view.Passport == "" {
		t.Fatal("current native passport was omitted from client activity")
	}
	out = callRuntimeTool(t, client, "environment_passport")
	delayed := native.next(t, "/configuration")
	if status, _, _ := native.request(t, http.MethodDelete, "/session", native.session, ""); status != 204 {
		t.Fatal("could not end the first native session")
	}
	replacement := nativeEPF{base: native.base, identity: "replacement-native", client: native.client}
	if replacement.pair(t, e.pairingCode(t)) != 200 {
		t.Fatal("could not pair the replacement native client")
	}
	assertBusySelection("false", "epf", view.EPF.Port)
	if !e.overview(t).EPF.Paired {
		t.Fatal("a failed disable discarded the native pairing")
	}
	native.finish(t, delayed, `{"name":"EpfB","version":"1.0"}`)
	p = readRuntimePassport(t, out)
	if p.ConfigurationName != "EpfB" || p.VersionStatus.Status != "unavailable" || p.NativeConnectorVersion != "" {
		t.Fatal("in-progress passport crossed a native pairing boundary")
	}
	if view := e.waitClient(t, "Codex", 1, 0); view.Passport != "" {
		t.Fatal("an old pairing marked the replacement database as read")
	}
	fields.Set("base", upstream.URL+"/HttpD")
	fields.Set("revision", "1")
	if status, _ := e.request(t, "save", "", fields); status != 200 || e.overview(t).Source != "epf" {
		t.Fatal("saving HTTP settings unexpectedly changed the active EPF source")
	}
	if requests.Load() != beforeEPF {
		t.Fatal("EPF routed a client read to HTTP")
	}
	e.stop()
	e = startRuntimeEditorWithDialRetry(t, binary, home)
	view = e.overview(t)
	if view.Endpoint != initial.Endpoint || view.Source != "epf" || !view.EPF.Ready || view.EPF.Paired {
		t.Fatal("restart failed to restore the saved EPF choice and clear the session")
	}
	native.base = fmt.Sprintf("http://127.0.0.1:%d", view.EPF.Port)
	if status, err := native.pairWithin(t, oldCode, coldPairTimeout, true); err != nil || status != http.StatusUnauthorized {
		t.Fatalf("the prior owner code did not receive a complete HTTP 401 response: HTTP %d", status)
	}
	if status, _, _ := native.request(t, http.MethodPost, "/poll", native.session, fmt.Sprintf(`{"identity":%q}`, native.identity)); status != 401 {
		t.Fatal("a prior owner session was accepted")
	}
	client = runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: view.Endpoint}, "codex")
	runtimeExpectTool(t, client, "get_configuration_info", nil, "ожидает подключения", true)
	if requests.Load() != beforeEPF {
		t.Fatal("restart sent an unpaired request to HTTP")
	}
	e.selectEPF(t, "false", 200)
	if view := e.overview(t); view.Endpoint != initial.Endpoint || view.Source != "http" || view.EPF.Ready || view.EPF.Port != 0 {
		t.Fatal("explicit selection did not restore HTTP at the original endpoint")
	}
	assertHTTP(client, "HttpD")
}

func TestMarketplaceBuiltWithCLI_EPFOwner(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set MCP_1C_TEST_BINARY to test the built editor with an isolated Unix home")
	}
	home := t.TempDir()
	file := filepath.Join(home, "cli-pairing-code")
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	cmd := isolatedCommand(binary, home, "--stdio", "--marketplace", "--epf-listen", address, "--epf-token-file", file)
	addressFile := captureRuntimeBrowser(t, cmd, true)
	market := runtimeConnect(t, &mcp.CommandTransport{Command: cmd}, "codex")
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal("file issuer did not create its private envelope")
	}
	initialInfo, err := os.Stat(file)
	if err != nil || initialInfo.Mode().Perm() != 0600 {
		t.Fatal("file issuer did not create its private file with mode 0600")
	}
	_, code, _ := strings.Cut(strings.TrimSpace(string(original)), "\n")
	native := nativeEPF{base: "http://" + address, identity: "market-cli-native"}
	if native.pair(t, code) != 200 {
		t.Fatal("existing CLI bridge did not pair")
	}
	read := func() {
		t.Helper()
		out := callRuntimeTool(t, market, "get_configuration_info")
		native.finish(t, native.next(t, "/configuration"), `{"name":"SameNativeSession","version":"1.0"}`)
		if text := <-out; !strings.Contains(text, "SameNativeSession") || strings.Contains(text, code) || strings.Contains(text, native.session) {
			t.Fatal("CLI did not read the originally paired native session or disclosed private data")
		}
	}
	read()
	_, failed, err := runtimeTool(t.Context(), market, "open_1c_settings", nil)
	if err != nil || !failed {
		t.Fatal("isolated PATH should open an editor and report the browser dispatch unavailable")
	}
	if cmd.Process == nil {
		t.Fatal("Marketplace did not become the owner of its editor")
	}
	e := readRuntimeEditor(t, capturedRuntimeAddress(t, addressFile), runtimeSettingsDir(home))
	settings, err := url.Parse(e.base)
	if err != nil {
		t.Fatal("invalid editor origin")
	}
	for _, path := range []string{"/", "/connection", "/epf", "/overview"} {
		response, err := e.http.Get(settings.Scheme + "://" + settings.Host + path)
		if err != nil {
			t.Fatalf("direct GUI read %s did not get an HTTP response", path)
		}
		status, _, err := readRuntimeResponse(response)
		if err != nil || status != http.StatusNotFound {
			t.Fatalf("CLI EPF Marketplace exposed the ordinary at-root route %s: HTTP %d", path, status)
		}
	}
	e.selectEPF(t, "true", http.StatusServiceUnavailable)
	status, codeReply := e.request(t, "epf-code", "", url.Values{})
	if state := e.overview(t); !state.EPF.Blocked || state.EPF.Ready || state.EPF.Port != 0 || state.Source != "http" || status != 503 ||
		bytes.Contains(codeReply, []byte(`"PairingCode"`)) || !bytes.Contains(codeReply, []byte("Этот сеанс уже использует обработку EPF")) {
		t.Fatal("GUI did not refuse a second bridge for the owner of the file-backed CLI bridge")
	}
	after, err := os.ReadFile(file)
	afterInfo, infoErr := os.Stat(file)
	if err != nil || infoErr != nil || !bytes.Equal(original, after) || !os.SameFile(initialInfo, afterInfo) || afterInfo.Mode() != initialInfo.Mode() {
		t.Fatal("GUI changed the identity, mode or bytes of the CLI file")
	}
	read()
	t.Logf("CLI/Marketplace owner retained its bridge and original pairing in PID %d", cmd.Process.Pid)
}

func TestConfigureBuiltExpertEPF(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set MCP_1C_TEST_BINARY to test the built editor with an isolated Unix home")
	}
	home := t.TempDir()
	e := startRuntimeEditor(t, binary, home)
	originalEndpoint := e.overview(t).Endpoint
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	addr := occupied.Addr().String()
	expectedPort := occupied.Addr().(*net.TCPAddr).Port
	port := strconv.Itoa(expectedPort)
	path := filepath.Join(home, "синтетический код.epf-code")
	const acceptedOrigin = "http://127.0.0.1:18087"
	fields := url.Values{"revision": {"0"}, "mode": {"file"}, "name": {"fixture"}, "port": {port}, "code-file": {path},
		"web-origin": {acceptedOrigin}, "timeout": {"2"}, "max-response": {"1"}, "restart": {"false"}}
	if status, _ := e.request(t, "epf-options", "", fields); status != 200 {
		t.Fatalf("inactive EPF options returned HTTP %d", status)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) || e.overview(t).Source != "http" {
		t.Fatal("saving inactive options opened a bridge or reserved a code file")
	}
	e.selectEPF(t, "true", http.StatusServiceUnavailable)
	if state := e.overview(t); state.Source != "http" || state.EPF.Ready {
		t.Fatal("occupied port appeared live or switched the source")
	}
	occupied.Close()
	e.selectEPF(t, "true", 200)
	if state := e.overview(t); state.Endpoint != originalEndpoint || state.Source != "epf" || !state.EPF.Ready || state.EPF.Port != expectedPort {
		t.Fatal("the bridge did not bind the intended port at the original MCP address")
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0600 || !info.Mode().IsRegular() {
		t.Fatal("managed code file was not private and regular")
	}
	readCode := func() string {
		t.Helper()
		raw, err := os.ReadFile(path)
		const header = "MCP-EPF-ONE-TIME-CODE/1\n"
		if err != nil || !bytes.HasPrefix(raw, []byte(header)) || len(raw) != len(header)+65 {
			t.Fatal("managed code envelope missing")
		}
		return string(raw[len(header) : len(raw)-1])
	}
	initialCode := readCode()
	native := nativeEPF{base: "http://" + addr, identity: "synthetic-expert", origin: "http://127.0.0.1:18088"}
	if got := native.pair(t, initialCode); got != http.StatusForbidden {
		t.Fatalf("unselected browser origin received HTTP %d", got)
	}
	native.origin = acceptedOrigin
	if native.pair(t, initialCode) != 200 || native.waitLimit != 2 || native.pair(t, initialCode) != 401 {
		t.Fatal("selected origin, negotiated wait or one-time code contract failed")
	}
	if status, body := e.request(t, "epf-code", "", url.Values{}); status != 409 || bytes.Contains(body, []byte(initialCode)) {
		t.Fatal("file-backed mode exposed its code in the settings window")
	}
	client := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: originalEndpoint, DisableStandaloneSSE: true}, "codex")
	out := callRuntimeTool(t, client, "get_configuration_info")
	native.finish(t, native.next(t, "/configuration"), `{"name":"ExpertFixture","version":"1.0"}`)
	if text := <-out; !strings.Contains(text, "ExpertFixture") || strings.Contains(text, initialCode) || strings.Contains(text, native.session) {
		t.Fatal("small response failed or exposed a pairing secret")
	}
	type toolResult struct {
		text   string
		failed bool
		err    error
	}
	read := func() <-chan toolResult {
		results := make(chan toolResult, 1)
		go func() {
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			text, failed, err := runtimeTool(ctx, client, "get_configuration_info", nil)
			results <- toolResult{text, failed, err}
		}()
		return results
	}
	large := read()
	native.finish(t, native.next(t, "/configuration"), `{"name":"`+strings.Repeat("a", (1<<20)+16)+`"}`)
	if result := <-large; !result.failed || result.err != nil || !strings.Contains(result.text, "1 MiB") {
		t.Fatal("reply above the configured 1 MiB limit was not refused by MCP")
	}
	start := time.Now()
	timed := read()
	_ = native.next(t, "/configuration")
	if result, elapsed := <-timed, time.Since(start); !result.failed || result.err != nil || elapsed < time.Second || elapsed >= 5*time.Second {
		t.Fatal("incomplete EPF work did not finish within the explicit MCP wait limit")
	}
	fields.Set("revision", "1")
	fields.Set("restart", "true")
	blockNext, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blockNext.Close()
	_, nextPort, _ := net.SplitHostPort(blockNext.Addr().String())
	fields.Set("port", nextPort)
	if status, _ := e.request(t, "epf-options", "", fields); status != 400 || e.overview(t).Source != "epf" || e.overview(t).EPF.Ready {
		t.Fatal("failed restart kept stale authority or switched the selected source")
	}
	if status, _ := e.request(t, "retry", "", url.Values{}); status != 200 {
		t.Fatalf("reopen of accepted EPF settings returned HTTP %d", status)
	}
	if state := e.overview(t); !state.EPF.Ready || state.EPF.Paired || state.EPF.Port != expectedPort {
		t.Fatal("recovery did not use the former port with a clean pairing")
	}
	fresh := readCode()
	if fresh == initialCode || native.pair(t, initialCode) != 401 || native.pair(t, fresh) != 200 {
		t.Fatal("a former pairing recovered or the new file code was unusable")
	}
	fields.Set("port", port)
	fields.Set("timeout", "3")
	if status, _ := e.request(t, "epf-options", "", fields); status != 200 {
		t.Fatalf("explicit same-port and same-file restart returned HTTP %d", status)
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) || native.pair(t, fresh) != 401 || native.pair(t, readCode()) != 200 || native.waitLimit != 3 {
		t.Fatal("restart did not retain the owned file and apply the new wait with fresh authority")
	}
	status, log := e.request(t, "service-log", "", nil)
	if status != 200 || bytes.Contains(log, []byte(initialCode)) || bytes.Contains(log, []byte(readCode())) ||
		bytes.Contains(log, []byte(native.session)) || bytes.Contains(log, []byte(path)) {
		t.Fatal("owner diagnostics leaked private EPF connection values")
	}
}

func TestConfigureBuiltEPFLegacyDenyOnlyFile(t *testing.T) {
	binary, baseline := os.Getenv("MCP_1C_TEST_BINARY"), os.Getenv("MCP_1C_TEST_BASELINE")
	if binary == "" || baseline == "" || runtime.GOOS != "darwin" {
		t.Skip("set both product binaries for the legacy-file ACL test on macOS")
	}
	home := t.TempDir()
	path := filepath.Join(home, "legacy-managed-code")
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	start := func(executable string) *mcp.ClientSession {
		t.Helper()
		cmd := isolatedCommand(executable, home, "--stdio", "--epf-listen", addr, "--epf-token-file", path)
		return runtimeConnect(t, &mcp.CommandTransport{Command: cmd}, "codex")
	}
	first := start(baseline)
	before, err := os.ReadFile(path)
	info, infoErr := os.Lstat(path)
	if err != nil || infoErr != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatal("the predecessor's CLI did not create its private file")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("/bin/chmod", "+a", "everyone deny delete", path).Run(); err != nil {
		t.Fatal("could not install the fixture's single deny-only ACL")
	}
	t.Cleanup(func() {
		if err := exec.Command("/bin/chmod", "-N", path).Run(); err != nil {
			t.Error("could not clear the fixture ACL")
		}
	})
	current := start(binary)
	after, err := os.ReadFile(path)
	now, infoErr := os.Lstat(path)
	if err != nil || infoErr != nil || bytes.Equal(before, after) || !os.SameFile(info, now) || now.Mode().Perm() != 0600 {
		t.Fatal("current CLI did not rotate the earlier envelope in place")
	}
	_, originalCode, _ := strings.Cut(strings.TrimSpace(string(before)), "\n")
	_, currentCode, _ := strings.Cut(strings.TrimSpace(string(after)), "\n")
	native := nativeEPF{base: "http://" + addr, identity: "legacy-acl-fixture"}
	if native.pair(t, originalCode) != 401 || native.pair(t, currentCode) != 200 {
		t.Fatal("the predecessor's code survived or the current code could not pair")
	}
	out := callRuntimeTool(t, current, "get_configuration_info")
	native.finish(t, native.next(t, "/configuration"), `{"name":"LegacyACLFixture"}`)
	if text := <-out; !strings.Contains(text, "LegacyACLFixture") || strings.Contains(text, currentCode) || strings.Contains(text, native.session) {
		t.Fatal("the current CLI did not use the renewed pairing safely")
	}
}
