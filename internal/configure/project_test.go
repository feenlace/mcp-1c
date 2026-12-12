package configure

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
)

func TestProjectSettingsStaySeparateFromSharedGrants(t *testing.T) {
	store := dumpTestStore(t)
	oldRoot := t.TempDir()
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{Root: oldRoot, SharedWrite: true})
	s.serve, s.source = &http.Server{}, sourceHTTP
	t.Cleanup(s.close)
	e := &editor{store: store, service: s, host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole,
		csrf:  "fixture-csrf",
		entry: entry{tabs: map[string]chatEntry{routeFixtureTab: {ID: "fixture-chat"}}}}
	project := filepath.Join(t.TempDir(), "Проект с пробелами")
	if err := os.CopyFS(project, os.DirFS(filepath.Join("..", "..", "dump", "testdata", "help-native"))); err != nil {
		t.Fatal(err)
	}
	fixture, output := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(fixture, "1Cv8.1CD"), []byte("synthetic validation marker"), 0600); err != nil {
		t.Fatal(err)
	}
	platform := filepath.Join(t.TempDir(), "Designer.EXE")
	if err := os.WriteFile(platform, []byte("placeholder for validation only"), 0700); err != nil {
		t.Fatal(err)
	}
	request := func(route string, owner bool, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		method := http.MethodGet
		if form != nil {
			method = http.MethodPost
		}
		path, csrf := "/"+route, e.csrf
		if !owner {
			path = e.prefix + route
		}
		if strings.HasPrefix(route, "chat/") {
			csrf = tabCSRF(e.csrf, routeFixtureTab)
		}
		r := httptest.NewRequest(method, "http://"+e.host+path, strings.NewReader(form.Encode()))
		r.Header.Set("Origin", "http://"+e.host)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-CSRF-Token", csrf)
		if strings.HasPrefix(route, "chat/") {
			r.Header.Set(settingsTabHeader, routeFixtureTab)
		}
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w
	}
	values := url.Values{"revision": {"0"}, "root": {project}, "platform": {platform}, "file-db": {fixture}}
	if result := request("project-options", true, values); result.Code != 400 {
		t.Fatalf("partial native paths returned %d", result.Code)
	}
	values.Set("output", project)
	if result := request("project-options", true, values); result.Code != 400 {
		t.Fatalf("output inside the project returned %d", result.Code)
	}
	values.Set("output", output)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(platform, 0600); err != nil {
			t.Fatal(err)
		}
		if result := request("project-options", true, values); result.Code != 400 {
			t.Fatalf("non-executable platform returned %d", result.Code)
		}
		if err := os.Chmod(platform, 0700); err != nil {
			t.Fatal(err)
		}
	}
	result := request("project-options", true, values)
	var saved response
	if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &saved) != nil || saved.Project == nil || !saved.Project.Pending ||
		saved.Project.Active.Root != oldRoot || saved.Project.Saved.SharedWrite || saved.Project.Saved.SharedBuild {
		t.Fatalf("saving paths changed effective access: HTTP %d", result.Code)
	}
	if repeat := request("project-options", true, values); repeat.Code != 409 {
		t.Fatalf("stale revision returned %d", repeat.Code)
	}
	for _, route := range []string{"project", "chat/project", "chat/project.js"} {
		if result := request(route, route != "project", nil); result.Code != 404 || strings.Contains(result.Body.String(), project) {
			t.Fatalf("restricted project route %s returned HTTP %d or exposed its path", route, result.Code)
		}
	}
	inspect := url.Values{"revision": {"1"}, "manifest": {"HelpProbeProcessor.xml"}, "root": {oldRoot}}
	if result := request("chat/project-inspect", true, inspect); result.Code != 404 {
		t.Fatalf("restricted inspection returned %d", result.Code)
	}
	result = request("project-inspect", true, inspect)
	var inspected response
	if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &inspected) != nil || inspected.ProjectSource == nil ||
		len(inspected.ProjectSource.Files) == 0 || len(inspected.ProjectSource.SourceTreeSHA256) != 64 || strings.Contains(result.Body.String(), project) {
		t.Fatalf("owner did not inspect the saved root with relative results: HTTP %d", result.Code)
	}
	inspect.Set("manifest", "../HelpProbeProcessor.xml")
	if result := request("project-inspect", true, inspect); result.Code != 400 {
		t.Fatalf("outside inspection returned %d", result.Code)
	}
	ctx, source, release := s.acquireDump(t.Context())
	defer release()
	if source.MetadataRoot != oldRoot || source.Index != nil || !source.Offline {
		t.Fatal("runtime did not retain the old project as its offline metadata source")
	}
	if _, _, _, err := s.connection(ctx); err == nil {
		t.Fatal("project-only metadata unexpectedly acquired a connection")
	}
	s.dumpChoice = profile.DumpSettings{Mode: sourceHTTP, Path: filepath.Join(t.TempDir(), "unavailable")}
	_, source, releaseUnavailable := s.acquireDump(t.Context())
	releaseUnavailable()
	if source.MetadataRoot != "" || source.Root != "" || source.Offline {
		t.Fatal("a declared unavailable dump fell back to B or lost its explicit HTTP selection")
	}

	values.Set("revision", "1")
	values.Set("shared-write", "enable")
	values.Set("shared-build", "enable")
	if result := request("project-options", true, values); result.Code != 200 {
		t.Fatalf("explicit new grants returned %d", result.Code)
	}
	values.Set("revision", "2")
	values.Set("shared-write", "on")
	values.Set("shared-build", "on")
	values.Set("output", t.TempDir())
	if result := request("project-options", true, values); result.Code != 200 {
		t.Fatalf("changed output returned %d", result.Code)
	}
	stored, err := store.ReadProject(t.Context())
	if err != nil || !stored.SharedWrite || stored.SharedBuild {
		t.Fatal("changed native paths reused build consent or lost project consent")
	}
	values.Set("revision", "3")
	values.Set("shared-build", "enable")
	if result := request("project-options", true, values); result.Code != 200 {
		t.Fatalf("explicit consent to changed output returned %d", result.Code)
	}
	values.Set("revision", "4")
	values.Set("root", oldRoot)
	values.Set("shared-build", "on")
	if result := request("project-options", true, values); result.Code != 200 {
		t.Fatalf("changed project returned %d", result.Code)
	}
	stored, err = store.ReadProject(t.Context())
	if err != nil || stored.SharedWrite || stored.SharedBuild {
		t.Fatal("changed project inherited earlier consent")
	}
	values.Set("revision", "5")
	values.Set("shared-write", "enable")
	values.Set("shared-build", "enable")
	if result := request("project-options", true, values); result.Code != 200 {
		t.Fatalf("explicit consent to changed project returned %d", result.Code)
	}
	if err := os.Remove(filepath.Join(fixture, "1Cv8.1CD")); err != nil {
		t.Fatal(err)
	}
	values.Set("revision", "6")
	values.Del("shared-write")
	values.Del("shared-build")
	if result := request("project-options", true, values); result.Code != 200 {
		t.Fatalf("revocation against an unavailable target returned %d", result.Code)
	}
	stored, err = store.ReadProject(t.Context())
	if err != nil || stored.SharedWrite || stored.SharedBuild || stored.FileDB != fixture {
		t.Fatal("revocation did not turn off both grants while retaining the path choice")
	}
}

func TestProjectStopDrainsAdmittedWrites(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{Root: t.TempDir(), SharedWrite: true})
	if err := s.beginProjectWrite(); err != nil {
		t.Fatal("the running service did not admit its project write")
	}
	stopped := make(chan struct{})
	go func() {
		s.close()
		close(stopped)
	}()
	finished := false
	defer func() {
		if !finished {
			s.endProjectWrite()
		}
		<-stopped
	}()
	deadline := time.After(time.Second)
	for !s.closing.Load() {
		select {
		case <-deadline:
			t.Fatal("stop did not fence new writes")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if err := s.beginProjectWrite(); err == nil {
		s.endProjectWrite()
		t.Fatal("shutdown admitted a new write")
	}
	select {
	case <-stopped:
		t.Fatal("shutdown finished while the admitted write was pending")
	default:
	}
	s.endProjectWrite()
	finished = true
	<-stopped
	if _, _, _, err := s.connection(t.Context()); !errors.Is(err, errServiceUnavailable) {
		t.Fatal("service still accepted new calls after shutdown")
	}
}

func TestProjectShortcutHandoffRefusesActiveWriteAndFencesNewWrites(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{Root: t.TempDir(), SharedWrite: true})
	if err := s.beginProjectWrite(); err != nil {
		t.Fatal(err)
	}
	if err := s.reserveProjectHandoff(); !errors.Is(err, errProjectWriteActive) || s.closing.Load() {
		t.Fatal("shortcut handoff interrupted the running write or retired the service")
	}
	s.endProjectWrite()
	if err := s.reserveProjectHandoff(); err != nil {
		t.Fatal(err)
	}
	if err := s.beginProjectWrite(); !errors.Is(err, errProjectHandoff) {
		t.Fatal("a new write was admitted during a reserved handoff")
	}
	s.releaseProjectHandoff()
	if err := s.beginProjectWrite(); err != nil {
		t.Fatal(err)
	}
	s.endProjectWrite()
}
