package configure

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestManualOwnerInfoDoesNotStopOwner(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e := &editor{host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole, version: "v1.26.0", generation: rand.Text(),
		lifetime: ctx, stop: cancel, service: &service{port: 8001, serve: &http.Server{}},
		entry: entry{key: "synthetic locator key", nonces: make(map[string]int64)}}
	req := resumeRequest{Operation: "owner-info", Caller: standaloneRole, Owner: standaloneRole,
		Nonce: rand.Text(), Expires: time.Now().Add(5 * time.Second).Unix()}
	makeRequest := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://"+e.host+e.prefix+"resume", strings.NewReader(req.message()))
		r.Header.Set("X-MCP-Proof", locator{Key: e.entry.key}.sign("request "+req.message()))
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w
	}
	w := makeRequest()
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "v1.26.0") || e.service.closing.Load() || ctx.Err() != nil {
		t.Fatalf("read-only owner info: HTTP %d, closing %t", w.Code, e.service.closing.Load())
	}
	if got := makeRequest().Code; got != http.StatusNotFound {
		t.Fatalf("replayed owner info: HTTP %d", got)
	}
}

// protectTestDir gives a directory the permissions that the program sets on its own one.
// Windows tests replace it: there t.TempDir inherits access for Administrators.
var protectTestDir = func(dir string) error { return os.Chmod(dir, 0700) }

func privateTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := protectTestDir(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func manualReopenTestOwner(t *testing.T) (dir string, lock *os.File, e *editor) {
	t.Helper()
	dir = privateTestDir(t)
	lock, err := profile.LockInstance(dir)
	if err != nil || lock == nil {
		t.Fatalf("acquire test owner: %v", err)
	}
	t.Cleanup(func() { lock.Close() })
	generation := rand.Text()
	if err := writeInstanceGeneration(lock, generation); err != nil {
		t.Fatal(err)
	}
	e = &editor{prefix: "/" + rand.Text() + "/", role: standaloneRole, version: "v1.26.0", generation: generation,
		service: &service{port: 8001, serve: &http.Server{}},
		entry:   entry{key: rand.Text(), nonces: make(map[string]int64)}}
	return dir, lock, e
}

func TestManualReopenSharesConfirmationDeadline(t *testing.T) {
	const waitInfo = 650 * time.Millisecond
	for _, test := range []struct {
		name          string
		budget, open  time.Duration
		delayOpenBody bool
	}{
		{name: "both signed replies after 500ms", budget: 6 * time.Second, open: waitInfo},
		{name: "deadline while reading second reply", budget: 2500 * time.Millisecond, open: 2100 * time.Millisecond, delayOpenBody: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir, lock, owner := manualReopenTestOwner(t)
			var requests atomic.Int32
			var openHeaders atomic.Bool
			wait := func(r *http.Request, d time.Duration) bool {
				timer := time.NewTimer(d)
				defer timer.Stop()
				select {
				case <-timer.C:
					return true
				case <-r.Context().Done():
					return false
				}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != owner.prefix+"resume" {
					http.NotFound(w, r)
					return
				}
				phase := requests.Add(1)
				if phase == 1 {
					if wait(r, waitInfo) {
						owner.resume(w, r)
					}
					return
				}
				if !test.delayOpenBody {
					if wait(r, test.open) {
						owner.resume(w, r)
					}
					return
				}
				reply := httptest.NewRecorder()
				owner.resume(reply, r)
				for k, values := range reply.Header() {
					w.Header()[k] = values
				}
				w.WriteHeader(reply.Code)
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Errorf("send test response headers: %v", err)
					return
				}
				openHeaders.Store(true)
				if wait(r, test.open) {
					_, _ = io.Copy(w, reply.Body)
				}
			}))
			defer server.Close()
			loc := locator{Endpoint: server.URL + owner.prefix + "resume", Key: owner.entry.key,
				Role: standaloneRole, Handover: handoverEPF, Manual: manualCapability, DirectRoutes: true}

			startup, cancel := context.WithTimeout(t.Context(), test.budget)
			defer cancel()
			acquired, address, prepared, err := prepareManualHandoff(t.Context(), startup, dir, owner.version, loc)
			t.Logf("signed handler started %d phases, second headers=%t", requests.Load(), openHeaders.Load())
			if test.delayOpenBody {
				if err == nil || err.Error() != "Истекло время ожидания ответа действующей службы. Повторите запуск" ||
					address != "" || !openHeaders.Load() {
					t.Fatalf("second response body: success address=%t, started=%d, error=%v", address != "", requests.Load(), err)
				}
			} else if err != nil || address != server.URL+"/" {
				t.Fatalf("delayed owner did not open: root=%t, started=%d, error=%v", address == server.URL+"/", requests.Load(), err)
			}
			if acquired != nil || prepared != nil || requests.Load() != 2 {
				t.Fatalf("read-only confirmation changed ownership or repeated a phase: started=%d", requests.Load())
			}
			if current, err := instanceGeneration(lock); err != nil || current != owner.generation || owner.service.closing.Load() {
				t.Fatal("confirmation changed the marker or closed the owner")
			}
		})
	}
}

func TestManualReadOnlyRefusalDistinguishesUnconfirmedOwnerFromChangedGeneration(t *testing.T) {
	for _, test := range []struct {
		name             string
		closedListener   bool
		interruptOpen    bool
		changeGeneration bool
		cancelStartup    bool
		wrongProof       bool
		otherVersion     string
		want             error
		requests         int32
	}{
		{name: "owner-info connection refused", closedListener: true, want: errManualUnconfirmed},
		{name: "open-direct connection lost", interruptOpen: true, want: errManualUnconfirmed, requests: 2},
		{name: "signed generation mismatch", changeGeneration: true, want: errManualChanged, requests: 1},
		{name: "canceled startup", cancelStartup: true, want: errManualUnconfirmed},
		{name: "invalid proof", wrongProof: true, want: errManualUnconfirmed, requests: 1},
		{name: "incomparable development versions", otherVersion: "dev-design-first", want: errManualLegacy, requests: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir, lock, e := manualReopenTestOwner(t)
			generation := e.generation
			candidateVersion := e.version
			if test.otherVersion != "" {
				e.version = test.otherVersion
				candidateVersion = "dev-design-second"
			}
			if test.changeGeneration {
				e.generation = rand.Text()
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				request := requests.Add(1)
				if test.interruptOpen && request == 2 {
					conn, _, err := http.NewResponseController(w).Hijack()
					if err != nil {
						t.Errorf("interrupt test connection: %v", err)
						return
					}
					conn.Close()
					return
				}
				if test.wrongProof {
					signed := httptest.NewRecorder()
					e.resume(signed, r)
					w.Header().Set("X-MCP-Proof", "invalid-test-proof")
					w.WriteHeader(signed.Code)
					_, _ = io.Copy(w, signed.Body)
					return
				}
				e.resume(w, r)
			}))
			defer server.Close()
			if test.closedListener {
				server.Close()
			}
			l := locator{Endpoint: server.URL + e.prefix + "resume", Key: e.entry.key,
				Role: standaloneRole, Handover: handoverEPF, Manual: manualCapability}
			startup, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			if test.cancelStartup {
				cancel()
			}
			acquired, address, prepared, err := prepareManualHandoff(t.Context(), startup, dir, candidateVersion, l)
			if err != test.want || acquired != nil || address != "" || prepared != nil || requests.Load() != test.requests {
				t.Errorf("read-only refusal: acquired=%t address=%t prepared=%t error=%v requests=%d",
					acquired != nil, address != "", prepared != nil, err, requests.Load())
			}
			if current, err := instanceGeneration(lock); err != nil || current != generation || e.service.closing.Load() {
				t.Fatal("read-only refusal changed the marker or closed the owner")
			}
		})
	}
}

func TestManualLegacyConfirmationKeepsItsShortBudget(t *testing.T) {
	for _, test := range []struct {
		name   string
		closed bool
	}{
		{name: "signed reply exceeds 500ms"},
		{name: "refused connection", closed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir, _, owner := manualReopenTestOwner(t)
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				timer := time.NewTimer(650 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-timer.C:
					owner.resume(w, r)
				case <-r.Context().Done():
				}
			}))
			defer server.Close()
			loc := locator{Endpoint: server.URL + owner.prefix + "resume", Key: owner.entry.key,
				Role: standaloneRole, Handover: handoverEPF}
			if test.closed {
				server.Close()
			}
			startup, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			gone, err := inspectLegacyOwner(startup, dir, loc)
			if test.closed {
				if !gone || err != nil || requests.Load() != 0 {
					t.Fatalf("refused legacy listener did not retire safely: gone=%t, requests=%d, error=%v", gone, requests.Load(), err)
				}
			} else if gone || err != errManualTimeout || requests.Load() != 1 {
				t.Fatalf("legacy reply wait: gone=%t, requests=%d, error=%v", gone, requests.Load(), err)
			}
		})
	}
}

func TestManualVersionOrder(t *testing.T) {
	for _, test := range []struct {
		a, b       string
		order      int
		comparable bool
	}{
		{"v1.26.10", "v1.26.9", 1, true},
		{"v2.0.0", "v1.987.999", 1, true},
		{"v1.1.9", "v1.2.0", -1, true},
		{"v1.2.0", "v1.2.0", 0, true},
		{"build-42", "build-42", 0, true},
		{"build-42", "build-41", 0, false},
		{"dev", "dev", 0, false},
		{"v2.0", "v1.0.0", 0, false},
		{"v2.0.0-rc.1", "v1.0.0", 0, false},
		{"v2.0.18446744073709551616", "v1.0.0", 0, false},
		{"v2.0.0", "v1.09.0", 0, false},
		{strings.Repeat("x", 129), strings.Repeat("x", 129), 0, false},
	} {
		order, ok := compareManualVersions(test.a, test.b)
		if order != test.order || ok != test.comparable {
			t.Errorf("compare %q with %q returned (%d, %t)", test.a, test.b, order, ok)
		}
	}
}

func TestManualHandoffChecksGenerationAndWorkBeforeWritingMarker(t *testing.T) {
	dir := privateTestDir(t)
	lock, err := profile.LockInstance(dir)
	if err != nil || lock == nil {
		t.Fatalf("acquire test owner: %v", err)
	}
	defer lock.Close()
	generation := rand.Text()
	if err := writeInstanceGeneration(lock, generation); err != nil {
		t.Fatal(err)
	}
	e := &editor{store: &profile.Store{Directory: dir}, instance: lock, generation: generation, version: "v1.26.0",
		service: &service{port: 8001, serve: &http.Server{}}}
	request := manualRequest{Generation: generation, OwnerVersion: e.version, NextVersion: "v1.26.1", Attempt: rand.Text()}

	if wrong := (manualRequest{Generation: rand.Text(), OwnerVersion: request.OwnerVersion, NextVersion: request.NextVersion, Attempt: request.Attempt}); e.acceptManualHandoff(wrong) != manualStale {
		t.Fatal("a request for a different generation was accepted")
	}
	if older := (manualRequest{Generation: generation, OwnerVersion: e.version, NextVersion: "v1.25.0", Attempt: request.Attempt}); e.acceptManualHandoff(older) != manualUnsupported {
		t.Fatal("an older version was permitted to stop the owner")
	}
	if err := e.service.beginHandoffWork(); err != nil {
		t.Fatal(err)
	}
	if got := e.acceptManualHandoff(request); got != manualBusy {
		t.Fatalf("active work got %q", got)
	}
	if got, err := instanceGeneration(lock); err != nil || got != generation || e.service.closing.Load() {
		t.Fatal("a refused stop changed the generation or closed the owner")
	}
	e.service.endHandoffWork()
	if got := e.acceptManualHandoff(request); got != manualOK {
		t.Fatalf("admission after work got %q", got)
	}
	if got, err := instanceGeneration(lock); err != nil || got != request.Attempt || !e.service.closing.Load() {
		t.Fatal("the accepted stop did not persist its attempt before closing")
	}
	if !errors.Is(e.service.beginHandoffWork(), errManualClosing) {
		t.Fatal("new work admitted after accepting the handoff")
	}
}

func TestManualLostReplyRequiresSameMarkedInstance(t *testing.T) {
	for _, state := range []string{"before marker", "after marker", "successor stopped", "replaced file"} {
		t.Run(state, func(t *testing.T) {
			dir := privateTestDir(t)
			owner, err := profile.LockInstance(dir)
			if err != nil || owner == nil {
				t.Fatalf("acquire test owner: %v", err)
			}
			defer owner.Close()
			generation, attempt := rand.Text(), rand.Text()
			if err := writeInstanceGeneration(owner, generation); err != nil {
				t.Fatal(err)
			}
			observed, got, err := readManualGeneration(dir)
			if err != nil || got != generation {
				t.Fatal("candidate did not read the initial generation")
			}
			defer observed.Close()
			if state != "before marker" {
				if err := writeInstanceGeneration(owner, attempt); err != nil {
					t.Fatal(err)
				}
			}
			owner.Close()
			if state == "replaced file" {
				path := filepath.Join(dir, profile.InstanceLockFile)
				if err := os.Rename(path, path+".before"); err != nil {
					const windowsSharingViolation = syscall.Errno(32)
					if runtime.GOOS == "windows" && errors.Is(err, windowsSharingViolation) {
						t.Skipf("Windows does not let the observed lock file be replaced while it is open: %v", err)
					}
					t.Fatal(err)
				}
			}
			if state == "successor stopped" || state == "replaced file" {
				successor, err := profile.LockInstance(dir)
				if err != nil || successor == nil {
					t.Fatalf("acquire successor: %v", err)
				}
				if state == "successor stopped" {
					attemptForSuccessor := rand.Text()
					err = writeInstanceGeneration(successor, attemptForSuccessor)
				} else {
					err = writeInstanceGeneration(successor, attempt)
				}
				successor.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			acquired, err := awaitManualLock(t.Context(), dir, observed, generation, attempt)
			if acquired != nil {
				defer acquired.Close()
			}
			if state == "after marker" {
				if err != nil || acquired == nil {
					t.Fatal("candidate could not recover the accepted marked handoff")
				}
			} else if !errors.Is(err, errManualChanged) || acquired != nil {
				t.Fatalf("candidate acquired a vacancy without the original consent: %v", err)
			}
		})
	}
}

func TestManualStartupAllowsSDKHandshakeAndBlocksToolExecution(t *testing.T) {
	var queries atomic.Int32
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/query" {
			queries.Add(1)
			io.WriteString(w, `{"columns":["marker"],"rows":[["after publication"]],"total":1}`)
		} else {
			http.NotFound(w, r)
		}
	}))
	defer source.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("LOCALAPPDATA", home)
	store, err := profile.Open(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := newService(t.Context(), "v1.26.1", false, profile.ProjectSettings{})
	defer s.close()
	s.startingHandoff = true
	s.live.Store(makeLive(profile.Connection{Base: source.URL, Revision: 1, TimeoutSeconds: 10, MaxResponseMiB: 8}))
	s.start(store, true)
	e := &editor{service: s, prefix: "/" + rand.Text() + "/"}
	if path, err := e.issueAddress(chatEntry{}); path != "" || !errors.Is(err, errManualStarting) {
		t.Fatal("the older direct opener obtained the unpublished address")
	}
	endpoint, ready := s.registrationEndpoint()
	if endpoint == "" || !ready {
		t.Fatal("the test owner did not bind the saved endpoint")
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "handoff-client", Version: "1"}, nil)
	open := func() *mcp.ClientSession {
		session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: endpoint, DisableStandaloneSSE: true}, nil)
		if err != nil || session.InitializeResult().ServerInfo.Version != "v1.26.1" {
			t.Fatalf("handshake on the saved endpoint failed: %v", err)
		}
		return session
	}
	before := open()
	defer before.Close()
	call := &mcp.CallToolParams{Name: "execute_query", Arguments: map[string]any{"query": "ВЫБРАТЬ 1"}}
	result, err := before.CallTool(t.Context(), call)
	if err != nil || !result.IsError || len(result.Content) != 1 || result.Content[0].(*mcp.TextContent).Text != errManualStarting.Error() ||
		queries.Load() != 0 {
		t.Fatal("unpublished owner executed a tool or returned the wrong temporary outcome")
	}
	s.mu.Lock()
	s.startingHandoff = false
	s.mu.Unlock()
	after := open()
	defer after.Close()
	if result, err := after.CallTool(t.Context(), call); err != nil || result.IsError || queries.Load() != 1 {
		t.Fatal("the published owner did not execute exactly one tool")
	}
}
