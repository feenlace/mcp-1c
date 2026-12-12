package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const readonlyQuery = "SELECT 1 AS TestValue"

func writeProjectMetadata(t *testing.T, root, name string) {
	t.Helper()
	xml := `<MetaDataObject><Configuration><Properties><Name>` + name + `</Name></Properties><ChildObjects/></Configuration></MetaDataObject>`
	if err := os.WriteFile(filepath.Join(root, "Configuration.xml"), []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}
}

func expectReadOnlySearch(t *testing.T, session *mcp.ClientSession) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		text, failed, err := runtimeTool(ctx, session, "search_code", map[string]any{"query": "ReadOnlyCLIMarker", "mode": "regex"})
		if err != nil {
			t.Fatal(err)
		}
		if !failed && strings.Contains(text, "ОбщийМодуль.ReadOnlyProbe.Модуль") {
			return
		}
		if !failed || !strings.Contains(text, "search index is building, please retry") {
			t.Fatal(text)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func TestStdioProjectReadOnlyRuntime(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" {
		t.Skip("set MCP_1C_TEST_BINARY to exercise project access on the built binary")
	}
	root, project, cache, home := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	const manifest = "HelpProbeReport.xml"
	if err := os.CopyFS(root, os.DirFS(filepath.Join("..", "..", "dump", "testdata", "help-native"))); err != nil {
		t.Fatal(err)
	}
	writeProjectMetadata(t, root, "DumpA")
	writeProjectMetadata(t, project, "ProjectB")
	module := filepath.Join(root, "CommonModules", "ReadOnlyProbe", "Ext")
	if err := os.MkdirAll(module, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(module, "Module.bsl"), []byte("// ReadOnlyCLIMarker\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, project} {
		if err := os.WriteFile(filepath.Join(dir, "own.xsd"), []byte(`<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"/>`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 32, 24))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "own.png"), imageData.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	source, err := dump.InspectExternalSource(t.Context(), root, manifest)
	if err != nil {
		t.Fatal(err)
	}
	register := map[string]any{"xsd_path": "own.xsd", "manifest_path": "schemas.json", "version": "1"}
	metadata := map[string]any{"kind": "configuration"}
	for _, test := range []struct {
		name          string
		args          []string
		readOnly      bool
		writeEvidence string
	}{
		{"dump read-only", []string{"--stdio", "--dump", root, "--project-read-only"}, true, ""},
		{"explicit project read-only", []string{"--stdio", "--dump", root, "--project-root", project, "--project-read-only=true"}, true, ""},
		{"explicit writable project", []string{"--stdio", "--dump", root, "--project-root", project}, false, project},
		{"legacy implicit writable dump", []string{"--dump", root}, false, root},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := isolatedCommand(binary, home, append(test.args, "--cache-dir", cache)...)
			session := runtimeConnect(t, &mcp.CommandTransport{Command: cmd}, test.name)
			runtimeExpectTool(t, session, "metadata_summary", metadata, "DumpA", false)
			runtimeExpectTool(t, session, "execute_query", map[string]any{"query": readonlyQuery}, "Только выгрузка", true)
			if test.readOnly {
				expectReadOnlySearch(t, session)
				runtimeExpectTool(t, session, "register_schema", register, "select an existing project directory", true)
				runtimeExpectTool(t, session, "image_grid", map[string]any{"input_path": "own.png", "output_path": "grid.png", "spacing": 16}, "select an existing project directory", true)
				runtimeExpectTool(t, session, "help_add", map[string]any{"manifest_path": manifest, "expected_source_sha256": source.SourceTreeSHA256, "language": "ru", "content": "Справка", "mode": "patch_and_check", "artifact_path": "help.erf"}, "select an existing project source directory", true)
			} else {
				runtimeExpectTool(t, session, "register_schema", register, "schemas.json", false)
			}
			for _, dir := range []string{root, project} {
				path := filepath.Join(dir, "schemas.json")
				if dir == test.writeEvidence {
					if data, err := os.ReadFile(path); err != nil || !bytes.Contains(data, []byte("own.xsd")) {
						t.Fatalf("expected written schema manifest: %v", err)
					}
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				} else if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatalf("unexpected schema manifest at %s: %v", path, err)
				}
				for _, output := range []string{"grid.png", "help.erf"} {
					if _, err := os.Lstat(filepath.Join(dir, output)); !os.IsNotExist(err) {
						t.Fatalf("unexpected %s output: %v", output, err)
					}
				}
			}
		})
	}
	after, err := dump.InspectExternalSource(t.Context(), root, manifest)
	if err != nil || after.SourceTreeSHA256 != source.SourceTreeSHA256 {
		t.Fatalf("help source changed: %+v %v", after, err)
	}
}

func TestStdioProjectSourceKeepsDeclaredHTTPRuntime(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" {
		t.Skip("set MCP_1C_TEST_BINARY to exercise project access on the built binary")
	}
	project, cache, home := t.TempDir(), t.TempDir(), t.TempDir()
	writeProjectMetadata(t, project, "ProjectB")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("LOCALAPPDATA", home)
	var requests atomic.Int64
	httpSource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/query" {
			fmt.Fprint(w, `{"columns":["TestValue"],"rows":[["ProfileHTTPMarker"]],"total":1}`)
		} else {
			fmt.Fprint(w, `{"version":"1.0.0"}`)
		}
	}))
	defer httpSource.Close()
	store, err := profile.Open(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Save(t.Context(), profile.Connection{Base: httpSource.URL, TimeoutSeconds: 30, MaxResponseMiB: 16})
	store.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, want string
		profile    bool
		baseEnv    bool
	}{
		{"project only", "Только выгрузка", false, false},
		{"explicit saved profile", "ProfileHTTPMarker", true, false},
		{"explicit HTTP environment", "ProfileHTTPMarker", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := requests.Load()
			args := []string{"--stdio", "--project-root", project, "--project-read-only", "--cache-dir", cache}
			if test.profile {
				args = append(args, "--profile", "default")
			}
			cmd := isolatedCommand(binary, home, args...)
			if test.baseEnv {
				cmd.Env = append(cmd.Env, "MCP_1C_BASE_URL="+httpSource.URL)
			}
			session := runtimeConnect(t, &mcp.CommandTransport{Command: cmd}, test.name)
			runtimeExpectTool(t, session, "metadata_summary", map[string]any{"kind": "configuration"}, "ProjectB", false)
			offline := !test.profile && !test.baseEnv
			runtimeExpectTool(t, session, "execute_query", map[string]any{"query": readonlyQuery}, test.want, offline)
			if err := session.Close(); err != nil {
				t.Fatal(err)
			}
			if offline && requests.Load() != before {
				t.Fatal("an offline child requested the saved HTTP publication")
			}
		})
	}
}

// Catch regressions between the original CLI and an explicitly autonomous stdio entry.
func TestCLIDumpKeepsLegacyDefaultAlongsideAutonomousStdio(t *testing.T) {
	home, root, cache := t.TempDir(), t.TempDir(), t.TempDir()
	writeProjectMetadata(t, root, "SyntheticConfig")
	var queries atomic.Int64
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hs/mcp-1c/query" {
			http.NotFound(w, r)
			return
		}
		queries.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"columns":["TestValue"],"rows":[["LegacyDefaultMarker"]],"total":1}`)
	}))
	defer legacy.Close()
	for _, tc := range []struct {
		name, want string
		autonomous bool
	}{
		{"plain dump retains the default publication", "LegacyDefaultMarker", false},
		{"explicit stdio uses only the dump", "Только выгрузка", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"-test.run=^TestMarketplaceDefaultRouteChild$", "--", "--dump", root, "--cache-dir", cache}
			if tc.autonomous {
				args = append(args, "--stdio", "--no-mcp-env")
			}
			cmd := isolatedCommand(os.Args[0], home, args...)
			cmd.Env = append(cmd.Env, "MCP_TEST_LEGACY_LISTENER="+legacy.Listener.Addr().String())
			session := runtimeConnect(t, &mcp.CommandTransport{Command: cmd}, tc.name)
			defer session.Close()
			before := queries.Load()
			runtimeExpectTool(t, session, "metadata_summary", map[string]any{"kind": "configuration"}, "SyntheticConfig", false)
			runtimeExpectTool(t, session, "execute_query", map[string]any{"query": readonlyQuery}, tc.want, tc.autonomous)
			want := int64(1)
			if tc.autonomous {
				want = 0
			}
			if got := queries.Load() - before; got != want {
				t.Fatalf("legacy publication received %d queries, want %d", got, want)
			}
		})
	}
}
