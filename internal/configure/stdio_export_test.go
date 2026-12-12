package configure

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/pelletier/go-toml/v2"
)

func TestStdioExportUsesOnlySelectedSourcesAndExplicitRights(t *testing.T) {
	store := dumpTestStore(t)
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	e := &editor{store: store, service: s, host: "127.0.0.1:8000"}
	s.port = 8001
	s.dumpChoice = profile.DumpSettings{Path: t.TempDir(), CacheRoot: t.TempDir(), Revision: 7, DeepScan: 3}
	project := t.TempDir()
	fixture, output := t.TempDir(), t.TempDir()
	platform := filepath.Join(t.TempDir(), "Designer.EXE")
	if err := os.WriteFile(platform, []byte("owner-approved test fixture, never executed by export"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture, "1Cv8.1CD"), []byte("synthetic marker"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveProject(t.Context(), profile.ProjectSettings{Root: project, Platform: platform, FileDB: fixture, OutputRoot: output}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(t.Context(), profile.Connection{Name: "fixture", Base: "http://127.0.0.1:8002/hs/mcp",
		User: "synthetic_user", Password: "synthetic_password", TimeoutSeconds: 30, MaxResponseMiB: 12}); err != nil {
		t.Fatal(err)
	}
	codeFile := filepath.Join(t.TempDir(), "код файл")
	base := url.Values{"client": {"claude"}, "name": {"fixture-stdio"}, "dump-revision": {"7"}, "project-revision": {"1"},
		"source": {sourceHTTP}, "project": {"none"}, "verbosity": {"default"}, "epf-port": {"18089"}, "epf-file": {codeFile},
		"epf-name": {"fixture"}, "epf-origin": {"http://127.0.0.1:18088"}, "epf-timeout": {"2"}, "epf-response": {"1"}}
	for _, test := range []struct {
		name, source, project string
		dump, native          bool
		args                  []string
	}{
		{"HTTP", sourceHTTP, "none", false, false, []string{"--profile", store.Directory}},
		{"offline dump read-only", sourceOffline, "none", true, false, []string{"--dump", s.dumpChoice.Path, "--extension-deep-scan-limit", "3", "--project-read-only"}},
		{"project-only read", sourceOffline, "read", false, false, []string{"--project-root", project, "--project-read-only"}},
		{"HTTP and dump with separate project", sourceHTTP, "write", true, false, []string{"--profile", store.Directory, "--dump", s.dumpChoice.Path, "--extension-deep-scan-limit", "3", "--project-root", project}},
		{"separate native project", sourceOffline, "write", false, true, []string{"--project-root", project, "--native-check-platform", platform, "--native-check-file-db", fixture, "--native-check-output-root", output}},
		{"file EPF", sourceEPF, "none", false, false, []string{"--epf-listen", "fixture=127.0.0.1:18089", "--epf-token-file", "fixture=" + codeFile,
			"--epf-web-origin", "fixture=http://127.0.0.1:18088", "--request-timeout", "2", "--max-response-size", "1"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fields, _ := url.ParseQuery(base.Encode())
			fields.Set("source", test.source)
			fields.Set("project", test.project)
			if test.dump {
				fields.Set("use-dump", "on")
			}
			if test.native {
				fields.Set("native", "on")
			}
			view, err := e.makeStdioExport(t.Context(), fields)
			if err != nil {
				t.Fatal(err)
			}
			var config struct {
				Servers map[string]struct {
					claudeStdioEntry
					Env json.RawMessage
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal([]byte(view.Config), &config); err != nil {
				t.Fatal(err)
			}
			entry := config.Servers["fixture-stdio"]
			want := append([]string{"--stdio", "--no-mcp-env"}, test.args...)
			want = append(want, "--cache-dir", s.dumpChoice.CacheRoot)
			if entry.Type != "stdio" || !filepath.IsAbs(entry.Command) || !slices.Equal(entry.Args, want) {
				t.Fatalf("wired the wrong source, tool permissions or cache for %s", test.name)
			}
			if entry.Env != nil {
				t.Fatal("the generated entry included an env field")
			}
			if test.source == sourceHTTP {
				if view.HTTP == nil || *view.HTTP != (stdioHTTPView{"fixture", "http://127.0.0.1:8002/hs/mcp"}) {
					t.Fatal("export did not describe the selected stored connection")
				}
			} else if view.HTTP != nil {
				t.Fatal("a separate source described an HTTP profile")
			}
			encoded, err := json.Marshal(view)
			if err != nil || strings.Contains(string(encoded), "synthetic_password") || strings.Contains(string(encoded), "synthetic_user") {
				t.Fatal("export included HTTP account details")
			}
		})
	}
	if _, err := os.Lstat(codeFile); !os.IsNotExist(err) {
		t.Fatal("export created a code file before launch")
	}
	base.Set("source", sourceEPF)
	base.Set("epf-port", "8001")
	if _, err := e.makeStdioExport(t.Context(), base); err == nil {
		t.Fatal("export assigned the shared service's port to a second process")
	}
	base.Set("epf-port", "18089")
	base.Set("dump-revision", "6")
	if _, err := e.makeStdioExport(t.Context(), base); !errors.Is(err, profile.ErrConflict) {
		t.Fatal("export accepted stale saved cache and dump choices")
	}
	settings, err := e.stdioOptions(t.Context())
	if err != nil || !settings.NativeConfigured || settings.ProjectRevision != 1 ||
		settings.ProjectPlatform != platform || settings.ProjectFileDB != fixture || settings.ProjectOutput != output {
		t.Fatal("owner could not verify the native targets covered by the saved revision")
	}
}

func TestStdioExportUsesOwnerCacheAndRemembersRefusedRestore(t *testing.T) {
	store := dumpTestStore(t)
	cache := t.TempDir()
	t.Setenv("MCP_1C_CACHE_DIR", cache)
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	t.Cleanup(s.close)
	path := filepath.Join(t.TempDir(), "saved-dump")
	if err := os.WriteFile(path, []byte("not a dump directory"), 0600); err != nil {
		t.Fatal(err)
	}
	s.dumpChoice = profile.DumpSettings{Mode: sourceOffline, Path: path, Revision: 5}
	s.mu.Lock()
	s.restoreDumpLocked(store)
	restore := s.dumpRunning
	s.mu.Unlock()
	<-restore.done
	if restore.err == nil {
		t.Fatal("restore fixture did not produce the expected refusal")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.dumpLast = &dumpOperation{action: "prepare"}
	s.mu.Unlock()
	e := &editor{store: store, service: s}
	settings, err := e.stdioOptions(t.Context())
	if err != nil || !settings.DumpUnavailable || settings.CacheRoot != cache {
		t.Fatal("owner view forgot the restore refusal or gave a different cache root")
	}
	fields := url.Values{"client": {"claude"}, "name": {"fixture-stdio"}, "dump-revision": {"5"}, "source": {sourceOffline},
		"use-dump": {"on"}, "project": {"none"}, "verbosity": {"default"}}
	if _, err := e.makeStdioExport(t.Context(), fields); err == nil {
		t.Fatal("export offered a dump whose restore was refused")
	}
	if err := os.WriteFile(filepath.Join(path, "Configuration.xml"), []byte(`<MetaDataObject><Configuration><Properties><Name>RestoredFixture</Name></Properties></Configuration></MetaDataObject>`), 0600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.restoreDumpLocked(store)
	restore = s.dumpRunning
	s.mu.Unlock()
	<-restore.done
	view, err := e.makeStdioExport(t.Context(), fields)
	encodedCache, _ := json.Marshal(cache)
	if restore.err != nil || err != nil || !strings.Contains(view.Config, string(encodedCache)) {
		t.Fatal("available dump did not export with the owner's inherited cache")
	}
}

func TestStdioExportKeepsPlatformCacheOfOwner(t *testing.T) {
	base := t.TempDir()
	t.Setenv("MCP_1C_CACHE_DIR", "")
	var want string
	switch runtime.GOOS {
	case "darwin", "ios":
		t.Setenv("HOME", base)
		want = filepath.Join(base, "Library", "Caches", "mcp-1c")
	case "windows":
		t.Setenv("LOCALAPPDATA", base)
		want = filepath.Join(base, "mcp-1c")
	case "plan9":
		t.Setenv("home", base)
		want = filepath.Join(base, "lib", "cache", "mcp-1c")
	default:
		t.Setenv("XDG_CACHE_HOME", base)
		t.Setenv("HOME", t.TempDir())
		want = filepath.Join(base, "mcp-1c")
	}
	if got, err := stdioCacheRoot(""); err != nil || got != want {
		t.Fatal("export did not materialize the owner's platform-specific cache")
	}
}

func TestStdioExportCodexFragmentKeepsNeighborsAndStringValues(t *testing.T) {
	entry := stdioEntry{Command: `C:\Рабочий каталог\mcp("test").exe`,
		Args: []string{"--stdio", "--no-mcp-env", "--profile", `C:\Личный профиль\mcp-1c-settings`, "--dump", `C:\Выгрузка с пробелами`, "--project-read-only"}}
	view, err := entry.render("codex", "own-stdio")
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Servers map[string]stdioEntry `toml:"mcp_servers"`
	}
	const neighbors = "[mcp_servers]\n[mcp_servers.neighbor]\ncommand = 'existing'\n"
	if err := toml.Unmarshal([]byte(neighbors+view.Config), &config); err != nil {
		t.Fatal(err)
	}
	actual := config.Servers["own-stdio"]
	if config.Servers["neighbor"].Command != "existing" || actual.Command != entry.Command ||
		!slices.Equal(actual.Args, entry.Args) || strings.Contains(view.Config, "\nenv") {
		t.Fatal("copying the TOML fragment changed a neighbor or an argument, or added env")
	}
	entry.Args[3] = "/chosen/${EXAMPLE}/mcp-1c"
	if _, err := entry.render("claude", "own-stdio"); err == nil {
		t.Fatal("offered JSON with an HTTP profile location Claude could expand")
	}
}

func TestStdioExportRoutesRequireOwnerAddress(t *testing.T) {
	store := dumpTestStore(t)
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	e := &editor{store: store, service: s, host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole,
		csrf:  "fixture-csrf",
		entry: entry{tabs: map[string]chatEntry{routeFixtureTab: {ID: "fixture-chat"}}}}
	for _, fixture := range []struct {
		method, path string
		owner        bool
		status       int
	}{
		{"GET", "stdio-export", false, 404}, {"POST", "stdio-export", false, 404},
		{"GET", "chat/stdio-export", true, 404}, {"GET", "chat/stdio_export.js", true, 404},
		{"POST", "chat/stdio-export", true, 404}, {"GET", "stdio-export", true, 200},
		{"POST", "stdio-export", true, 409},
	} {
		body := strings.NewReader("client=claude&name=known&dump-revision=7")
		path, csrf := "/"+fixture.path, e.csrf
		if strings.HasPrefix(fixture.path, "chat/") {
			csrf = tabCSRF(e.csrf, routeFixtureTab)
		} else if !fixture.owner {
			path = e.prefix + fixture.path
		}
		r := httptest.NewRequest(fixture.method, "http://"+e.host+path, body)
		r.Header.Set("Origin", "http://"+e.host)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-CSRF-Token", csrf)
		if strings.HasPrefix(fixture.path, "chat/") {
			r.Header.Set(settingsTabHeader, routeFixtureTab)
		}
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		if w.Code != fixture.status {
			t.Fatalf("%s %s returned HTTP %d, want %d", fixture.method, fixture.path, w.Code, fixture.status)
		}
	}
}
