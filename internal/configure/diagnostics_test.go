package configure

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDiagnosticsRequiresStandaloneOwner(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	e := &editor{service: s, host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole,
		csrf:  "fixture-csrf",
		entry: entry{tabs: map[string]chatEntry{routeFixtureTab: {ID: "fixture-chat"}}}}
	serve := func(method, path, csrf string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+e.host+path, nil)
		r.Header.Set("Origin", "http://"+e.host)
		r.Header.Set("X-CSRF-Token", csrf)
		if strings.HasPrefix(path, "/chat/") {
			r.Header.Set(settingsTabHeader, routeFixtureTab)
		}
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w
	}
	for _, suffix := range []string{"diagnostics", "service-log", "service-log-previous", "service-log?path=/tmp/other"} {
		if got := serve(http.MethodGet, e.prefix+suffix, ""); got.Code != 404 {
			t.Fatalf("unknown editor path read diagnostics: status %d", got.Code)
		}
		if got := serve(http.MethodGet, "/chat/"+suffix, ""); got.Code != 404 {
			t.Fatalf("chat diagnostics attempted to cross scope: status %d", got.Code)
		}
	}
	const privateRoot = "/synthetic-owner-cache"
	const observedIndex = "/existing-active-index"
	s.dumpChoice.CacheRoot = privateRoot
	s.dumpActive = &dumpBinding{index: &dump.Index{}, cached: observedIndex}
	s.dumpLast = &dumpOperation{action: "cache", cached: privateRoot, err: errors.New(privateRoot)}
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/chat/dump-state"}, {http.MethodPost, "/chat/dump-action"},
	} {
		got := serve(route.method, route.path, tabCSRF(e.csrf, routeFixtureTab))
		if strings.Contains(got.Body.String(), privateRoot) || !strings.Contains(got.Body.String(), observedIndex) {
			t.Fatalf("%s %s did not limit its response to the existing index: HTTP %d", route.method, route.path, got.Code)
		}
	}
	if got := serve(http.MethodGet, "/dump-state", ""); !strings.Contains(got.Body.String(), privateRoot) {
		t.Fatal("owner lost the accepted cache setting")
	}
	if got := serve(http.MethodGet, "/diagnostics", ""); got.Code != 200 {
		t.Fatalf("owner did not receive diagnostics: status %d", got.Code)
	}
	if got := serve(http.MethodPost, "/diagnostics-cache", ""); got.Code != 403 {
		t.Fatalf("missing CSRF still allowed diagnostics mutation: status %d", got.Code)
	}
}

func TestDiagnosticsCacheOnlyAndRequestedFailure(t *testing.T) {
	store := dumpTestStore(t)
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.source, s.diagnosticsDir = sourceEPF, store.Directory
	t.Cleanup(s.close)
	e := &editor{service: s, store: store}
	chosen := filepath.Join(t.TempDir(), "working-cache")
	if err := e.applyDiagnosticsCache(t.Context(), 0, chosen); err != nil {
		t.Fatal(err)
	}
	ok := e.diagnosticsView()
	if !ok.CanRead || ok.Issue != "" || !strings.HasPrefix(ok.Path, chosen+string(filepath.Separator)) {
		t.Fatal("selected cache has no writer")
	}
	if err := e.applyDiagnosticsCache(t.Context(), 0, chosen); !errors.Is(err, profile.ErrConflict) {
		t.Fatalf("stale cache revision: %v", err)
	}
	choice, err := store.ReadDump(t.Context())
	if err != nil || choice.Mode != sourceEPF || choice.Path != "" || choice.CacheRoot != chosen || s.epf != nil {
		t.Fatal("cache-only selection changed or activated the source")
	}
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, []byte("owned fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceStarted, Outcome: profile.ServiceOK})
	before, err := os.ReadFile(ok.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.applyDiagnosticsCache(t.Context(), choice.Revision, blocked); err != nil {
		t.Fatal(err)
	}
	failed := e.diagnosticsView()
	if failed.CanRead || failed.Issue == "" || !strings.HasPrefix(failed.Path, blocked+string(filepath.Separator)) {
		t.Fatal("a failed requested sink was silently replaced")
	}
	s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceStarted, Outcome: profile.ServiceFailed})
	after, err := os.ReadFile(ok.Path)
	if err != nil || string(after) != string(before) {
		t.Fatal("failed use of new location kept writing to the previous log")
	}
}

func TestDiagnosticsKeepsVisibleErrorsAndClassifiesProtocolFailures(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	d := &s.diagnostics
	d.setOptions(profile.DiagnosticsSettings{Debug: true, Verbosity: profile.ServiceVerbose})
	call := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "bsl_syntax_help"}}
	d.request("tools/call", s.diagnosticTool(call), call, nil, errors.New("synthetic-argument"), 0)
	call.Params.Name = "synthetic-request-name"
	d.request("tools/call", s.diagnosticTool(call), call, nil, errors.New("synthetic-argument"), 0)
	d.record(profile.ServiceLogEvent{Kind: profile.ServiceRequest, Outcome: profile.ServiceOK, Operation: "form_patterns"})
	d.setOptions(profile.DiagnosticsSettings{Verbosity: profile.ServiceQuiet})
	if len(d.recent) != 2 || d.recent[0].Outcome != profile.ServiceProtocolError ||
		d.recent[0].Operation != "bsl_syntax_help" || d.recent[1].Operation != "unknown" {
		t.Fatal("quiet lost an error or protocol classification leaked an incoming value")
	}
}

func TestDiagnosticsDumpApplyUsesOnlyAcceptedCache(t *testing.T) {
	store := dumpTestStore(t)
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.serve, s.source, s.diagnosticsDir = &http.Server{}, sourceHTTP, store.Directory
	t.Cleanup(s.close)
	e := &editor{service: s, store: store}
	chosen, draft := t.TempDir(), t.TempDir()
	if err := e.applyDiagnosticsCache(t.Context(), 0, chosen); err != nil {
		t.Fatal(err)
	}
	firstPath := e.diagnosticsView().Path
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "Configuration.xml"), []byte(`<MetaDataObject><Configuration><Properties><Name>CacheFixture</Name></Properties></Configuration></MetaDataObject>`), 0600); err != nil {
		t.Fatal(err)
	}
	moduleDir := filepath.Join(source, "CommonModules", "Fixture", "Ext")
	if err := os.MkdirAll(moduleDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moduleDir, "Module.bsl"), []byte("Процедура Проверить()\nКонецПроцедуры\n"), 0600); err != nil {
		t.Fatal(err)
	}
	apply := func(action, root, cache string) *dumpOperation {
		t.Helper()
		state := s.dumpView(true)
		if _, err := e.applyDumpCommand(t.Context(), state.Token, action, profile.DumpSettings{
			Path: root, Mode: sourceHTTP, DeepScan: dump.DefaultExtensionDeepScanLimit, Revision: state.Choice.Revision, CacheRoot: cache,
		}, true); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		op := s.dumpLast
		s.mu.Unlock()
		<-op.done
		return op
	}
	if op := apply("prepare", source, draft); op.err != nil || op.choice.CacheRoot != chosen {
		t.Fatalf("preparing accepted cache failed: %v", op.err)
	}
	if op := apply("apply", t.TempDir(), draft); op.err == nil {
		t.Fatal("invalid dump was accepted")
	}
	if path := e.diagnosticsView().Path; path != firstPath {
		t.Fatal("transient prepare or failed apply moved the writer")
	}
	if op := apply("apply", source, draft); op.err != nil || op.choice.CacheRoot != chosen {
		t.Fatalf("accepted dump did not use the committed root: %v", op.err)
	}
	if path := e.diagnosticsView().Path; path != firstPath {
		t.Fatal("an unrelated draft moved the writer")
	}
	if err := e.applyDiagnosticsCache(t.Context(), s.dumpView(true).Choice.Revision, draft); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	newCache := s.dumpLast
	s.mu.Unlock()
	<-newCache.done
	if state := e.diagnosticsView(); newCache.err != nil || state.CacheRoot != draft || !strings.HasPrefix(state.Path, draft+string(filepath.Separator)) {
		t.Fatalf("applying the new shared root did not move the writer: %v", newCache.err)
	}
	if _, err := os.Stat(firstPath); err != nil {
		t.Fatal("changing the shared root removed the original log")
	}
}

func TestDiagnosticsStopReportsFinalWriteFailureAndStillStops(t *testing.T) {
	store := dumpTestStore(t)
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.diagnosticsDir = store.Directory
	s.updateDiagnosticCache(t.TempDir())
	s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceStarted, Outcome: profile.ServiceOK})
	path := s.diagnostics.sink.Path(false)
	if err := os.Truncate(path, 8<<20); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.diagnostics.sink.Path(true), []byte("unrelated private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	stopped := false
	e := &editor{service: s, host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole,
		csrf: "fixture-csrf", stop: func() { stopped = true }}
	r := httptest.NewRequest(http.MethodPost, "http://"+e.host+"/stop", nil)
	r.Header.Set("Origin", "http://"+e.host)
	r.Header.Set("X-CSRF-Token", e.csrf)
	w := httptest.NewRecorder()
	e.ServeHTTP(w, r)
	if w.Code != 200 || !stopped || !strings.Contains(w.Body.String(), "DiagnosticsWarning") || s.diagnosticsCloseIssue == "" {
		t.Fatal("stop did not acknowledge both the shutdown and the final-write failure")
	}
	if f, err := os.Stat(path); err != nil || f.Size() != 8<<20 {
		t.Fatal("failed final rotation changed the saved current generation")
	}
}

func TestDiagnosticsKeepsPreviousViewerWhenCurrentCannotOpen(t *testing.T) {
	store := dumpTestStore(t)
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.diagnosticsDir = store.Directory
	cache := t.TempDir()
	s.updateDiagnosticCache(cache)
	s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceStarted, Outcome: profile.ServiceOK})
	current, previous := s.diagnostics.sink.Path(false), s.diagnostics.sink.Path(true)
	if err := s.diagnostics.sink.Close(); err != nil {
		t.Fatal(err)
	}
	s.diagnostics.sink = nil
	if err := os.Rename(current, previous); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(current, []byte("occupied current filename"), 0600); err != nil {
		t.Fatal(err)
	}
	s.updateDiagnosticCache(cache)
	t.Cleanup(s.close)
	e := &editor{service: s}
	if state := e.diagnosticsView(); state.CanRead || !state.CanReadPrevious || state.Issue == "" {
		t.Fatal("diagnostics did not keep the previous viewer available during an open failure")
	}
	w := httptest.NewRecorder()
	e.readServiceLog(w, true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"event":"service_started"`) {
		t.Fatal("the previous viewer lost its saved event")
	}
	if content, err := os.ReadFile(current); err != nil || string(content) != "occupied current filename" {
		t.Fatal("open failure altered an unrelated file")
	}
}
