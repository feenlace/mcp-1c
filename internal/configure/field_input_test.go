package configure

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/internal/profile"
)

func expectFieldProblem(t *testing.T, w *httptest.ResponseRecorder, field string) {
	t.Helper()
	var got struct {
		Error       string
		FieldErrors map[string]string
	}
	if w.Code != http.StatusBadRequest || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Error == "" || got.FieldErrors[field] != got.Error {
		t.Fatalf("expected a field error for %s with unchanged error text, status %d", field, w.Code)
	}
}

func TestDumpFeedbackIdentifiesOnlyInvalidInput(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.serve, s.source = &http.Server{}, sourceHTTP
	e := &editor{service: s}
	request := func(path, depth string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/dump-action", nil)
		r.PostForm = url.Values{"command": {s.dumpToken}, "revision": {"0"}, "action": {"apply"}, "path": {path}, "mode": {"offline"}, "deep-scan": {depth}}
		w := httptest.NewRecorder()
		e.dumpAction(w, r, true)
		return w
	}
	expectFieldProblem(t, request("relative", "1"), "path")
	expectFieldProblem(t, request(t.TempDir(), "0"), "deep-scan")
}

func TestDependentProbeRefusesOtherSourceGeneration(t *testing.T) {
	store := dumpTestStore(t)
	settings := profile.Defaults()
	settings.Name, settings.Base = "fixture", "http://127.0.0.1:1/hs/mcp"
	revision, err := store.Save(t.Context(), settings)
	if err != nil {
		t.Fatal(err)
	}
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.serve, s.source, s.selection = &http.Server{}, sourceHTTP, 2
	e := &editor{store: store, service: s}
	r := httptest.NewRequest(http.MethodPost, "/probe", nil)
	r.PostForm = url.Values{"base": {settings.Base}, "name": {settings.Name}, "revision": {strconv.FormatInt(revision, 10)},
		"timeout": {"300"}, "max-response": {"128"}, "source-revision": {"1"}}
	w := httptest.NewRecorder()
	e.connection(w, r, "probe", chatEntry{})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Источник данных изменился") {
		t.Fatalf("probe for the previous activation returned HTTP %d", w.Code)
	}
	if p, err := store.Read(t.Context()); err != nil || p.Check.Status != "" {
		t.Fatal("an inapplicable dependent probe changed the stored check")
	}
}

func TestReturnToHTTPRefusesDifferentStoredProfile(t *testing.T) {
	store := dumpTestStore(t)
	settings := profile.Defaults()
	settings.Name, settings.Base = "Fixture A", "http://127.0.0.1:1/a/hs/mcp"
	revision, err := store.Save(t.Context(), settings)
	if err != nil {
		t.Fatal(err)
	}
	settings.Name, settings.Base, settings.Revision = "Fixture B", "http://127.0.0.1:1/b/hs/mcp", revision
	if _, err := store.Save(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.serve, s.source = &http.Server{}, sourceOffline
	s.dumpChoice = profile.DumpSettings{Mode: sourceOffline, Path: t.TempDir(), DeepScan: 64}
	e := &editor{store: store, service: s}
	r := httptest.NewRequest(http.MethodPost, "/dump-action", nil)
	r.PostForm = url.Values{"command": {s.dumpToken}, "revision": {"0"}, "action": {"use-live"}, "mode": {sourceHTTP},
		"saved-revision": {strconv.FormatInt(revision, 10)}}
	w := httptest.NewRecorder()
	e.dumpAction(w, r, true)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Сохранённое подключение изменилось") {
		t.Fatalf("return to a different profile returned HTTP %d", w.Code)
	}
	if s.source != sourceOffline || s.dumpChoice.Path == "" || s.dumpLast != nil {
		t.Fatal("the refusal changed the selected source or removed the dump")
	}
}

func TestCacheFeedbackIdentifiesPath(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	e := &editor{service: s}
	w := httptest.NewRecorder()
	e.showDiagnostics(w, http.StatusBadRequest, errDiagnosticCache)
	expectFieldProblem(t, w, "cache")
}

func TestEPFOptionsFeedbackIdentifiesCodeFile(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	e := &editor{service: s}
	r := httptest.NewRequest(http.MethodPost, "/epf-options", nil)
	r.PostForm = url.Values{"revision": {"0"}, "mode": {"file"}, "port": {"12045"}, "code-file": {"relative"}}
	w := httptest.NewRecorder()
	e.saveEPFOptions(w, r)
	expectFieldProblem(t, w, "code-file")
	r.PostForm.Set("code-file", filepath.Join(t.TempDir(), "missing", "код"))
	w = httptest.NewRecorder()
	e.saveEPFOptions(w, r)
	expectFieldProblem(t, w, "code-file")
	r.PostForm.Set("code-file", filepath.Join(t.TempDir(), "код "))
	r.PostForm.Set("web-origin", "https://example.test/not-an-origin")
	w = httptest.NewRecorder()
	e.saveEPFOptions(w, r)
	expectFieldProblem(t, w, "web-origin")
	r.PostForm.Set("web-origin", "")
	r.PostForm.Set("name", "two words")
	w = httptest.NewRecorder()
	e.saveEPFOptions(w, r)
	expectFieldProblem(t, w, "name")
}

func TestProjectFeedbackDistinguishesRootAndNativeGroup(t *testing.T) {
	store := dumpTestStore(t)
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.serve, s.source = &http.Server{}, sourceHTTP
	e := &editor{service: s, store: store}
	request := func(values url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/project-options", nil)
		r.PostForm = values
		w := httptest.NewRecorder()
		e.projectAction(w, r, "project-options")
		return w
	}
	expectFieldProblem(t, request(url.Values{"revision": {"0"}, "root": {"relative"}}), "root")
	expectFieldProblem(t, request(url.Values{"revision": {"0"}, "root": {t.TempDir()}, "file-db": {"relative"}}), "native")
}

func TestStdioFeedbackIdentifiesEPFCodeFile(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	e := &editor{service: s}
	r := httptest.NewRequest(http.MethodPost, "/stdio-export", nil)
	r.PostForm = url.Values{"client": {"codex"}, "name": {"fixture"}, "source": {"epf"}, "dump-revision": {"0"}, "epf-port": {"12045"}, "epf-file": {"relative"}}
	w := httptest.NewRecorder()
	e.exportStdio(w, r)
	expectFieldProblem(t, w, "epf-file")
	r.PostForm.Set("epf-file", filepath.Join(t.TempDir(), "код "))
	r.PostForm.Set("epf-origin", "https://example.test/not-an-origin")
	w = httptest.NewRecorder()
	e.exportStdio(w, r)
	expectFieldProblem(t, w, "epf-origin")
	r.PostForm.Set("epf-origin", "")
	r.PostForm.Set("epf-name", "two words")
	w = httptest.NewRecorder()
	e.exportStdio(w, r)
	expectFieldProblem(t, w, "epf-name")
}
