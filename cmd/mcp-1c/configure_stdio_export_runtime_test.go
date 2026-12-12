package main

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type runtimeStdioExport struct {
	Command string
	Args    []string
	Env     json.RawMessage
}

func readRuntimeStdioExport(t *testing.T, e *runtimeEditor, binary string, fields url.Values) runtimeStdioExport {
	t.Helper()
	status, payload := e.request(t, "stdio-export", "", fields)
	var envelope struct {
		StdioExport struct{ Config string }
	}
	if status != 200 || json.Unmarshal(payload, &envelope) != nil {
		t.Fatalf("owner did not get a generated record: HTTP %d", status)
	}
	var config struct {
		Servers map[string]runtimeStdioExport `json:"mcpServers"`
	}
	if json.Unmarshal([]byte(envelope.StdioExport.Config), &config) != nil {
		t.Fatal("generated JSON did not parse")
	}
	entry := config.Servers["fixture-stdio"]
	if entry.Env != nil {
		t.Fatal("generated entry declared an environment")
	}
	built, lookupErr := os.Stat(binary)
	command, err := os.Stat(entry.Command)
	if lookupErr != nil || err != nil || !os.SameFile(built, command) {
		t.Fatal("generated command did not point to the running binary")
	}
	return entry
}

func TestConfigureBuiltStdioExportRuntime(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set MCP_1C_TEST_BINARY to exercise the built editor with an isolated Unix home")
	}
	home := t.TempDir()
	project := filepath.Join(home, "Читаемый проект")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	writeProjectMetadata(t, project, "ExportedStandaloneProject")
	if err := os.WriteFile(filepath.Join(project, "fixture.xsd"), []byte(`<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"/>`), 0600); err != nil {
		t.Fatal(err)
	}
	e := startRuntimeEditor(t, binary, home)
	if status, _ := e.request(t, "project-options", "", url.Values{"revision": {"0"}, "root": {project}}); status != 200 {
		t.Fatalf("owner did not save the export project: HTTP %d", status)
	}
	fields := url.Values{"client": {"claude"}, "name": {"fixture-stdio"}, "dump-revision": {"0"}, "project-revision": {"1"},
		"source": {"offline"}, "project": {"read"}, "verbosity": {"default"}}
	entry := readRuntimeStdioExport(t, e, binary, fields)
	var upstreamRequests atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamRequests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer upstream.Close()
	other := t.TempDir()
	child := isolatedCommand(entry.Command, other, entry.Args...)
	inherited := []string{"MCP_1C_BASE_URL=" + upstream.URL + "/fixture/hs/mcp", "MCP_1C_USER=other", "MCP_1C_PASSWORD=other",
		"MCP_1C_CACHE_DIR=" + other, "MCP_1C_NO_TTY=1", "MCP_1C_REQUEST_TIMEOUT=1", "MCP_1C_MAX_RESPONSE_SIZE=1"}
	child.Env = append(child.Env, inherited...)
	session := runtimeConnect(t, &mcp.CommandTransport{Command: child}, "exported-stdio")
	runtimeExpectTool(t, session, "metadata_summary", map[string]any{"kind": "configuration"}, "ExportedStandaloneProject", false)
	runtimeExpectTool(t, session, "execute_query", map[string]any{"query": readonlyQuery}, "Только выгрузка", true)
	runtimeExpectTool(t, session, "register_schema", map[string]any{"xsd_path": "fixture.xsd", "manifest_path": "schemas.json", "version": "1"},
		"select an existing project directory", true)
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(project, "schemas.json")); !os.IsNotExist(err) || upstreamRequests.Load() != 0 {
		t.Fatal("generated read-only offline record wrote a file or contacted inherited HTTP")
	}
	cache := filepath.Join(home, ".cache", "mcp-1c", "stderr.log")
	if runtime.GOOS == "darwin" {
		cache = filepath.Join(home, "Library", "Caches", "mcp-1c", "stderr.log")
	}
	if info, err := os.Stat(cache); err != nil || !info.Mode().IsRegular() {
		t.Fatal("the child did not write its stderr log to the owner's platform cache")
	}

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"name":"ExportedOwnerProfile","version":"0.4.10"}`))
	}))
	defer target.Close()
	e.save(t, target.URL+"/owned/hs/mcp", 0, 3, 5, http.StatusOK)
	t.Setenv("HOME", other)
	t.Setenv("XDG_CONFIG_HOME", other)
	t.Setenv("LOCALAPPDATA", other)
	wrong, err := profile.Open(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = wrong.Save(t.Context(), profile.Connection{Name: "Other profile", Base: upstream.URL + "/wrong/hs/mcp",
		User: "unrelated", Password: "fixture-absolutely-not-shared", TimeoutSeconds: 2, MaxResponseMiB: 1})
	wrong.Close()
	if err != nil {
		t.Fatal(err)
	}
	fields.Set("source", "http")
	fields.Set("project", "none")
	entry = readRuntimeStdioExport(t, e, binary, fields)
	child = isolatedCommand(entry.Command, other, entry.Args...)
	child.Env = append(child.Env, inherited...)
	session = runtimeConnect(t, &mcp.CommandTransport{Command: child}, "exported-http-profile")
	runtimeExpectTool(t, session, "get_configuration_info", nil, "ExportedOwnerProfile", false)
	if err := session.Close(); err != nil || upstreamRequests.Load() != 0 {
		t.Fatal("generated HTTP profile contacted the unrelated saved publication")
	}
	e.stop()

	for _, args := range [][]string{
		{"--no-mcp-env"},
		{"--stdio", "--marketplace", "--no-mcp-env"},
		{"--stdio", "--no-mcp-env", "--profile="},
		{"--stdio", "--no-mcp-env", "--profile", "default"},
		{"--stdio", "--no-mcp-env", "--profile", runtimeSettingsDir(t.TempDir())},
		{"--stdio", "--profile", e.settingsDir},
	} {
		child = isolatedCommand(binary, other, args...)
		child.Env = append(child.Env, inherited...)
		var failure *exec.ExitError
		if err := child.Run(); !errors.As(err, &failure) || failure.ExitCode() == 0 {
			t.Fatal("an unsupported explicit profile selection did not refuse startup")
		}
	}
	legacy := isolatedCommand(binary, other, "--stdio", "--profile", "default", "--cache-dir", other,
		"--base", target.URL+"/owned/hs/mcp", "--user=", "--password=")
	legacy.Env = append(legacy.Env, inherited...)
	session = runtimeConnect(t, &mcp.CommandTransport{Command: legacy}, "legacy-http-profile")
	runtimeExpectTool(t, session, "get_configuration_info", nil, "ExportedOwnerProfile", false)
	if err := session.Close(); err != nil || upstreamRequests.Load() != 0 {
		t.Fatal("legacy profile with a base flag did not retain CLI precedence")
	}
}

func TestConfigureBuiltStdioExportEPFRuntime(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set MCP_1C_TEST_BINARY to exercise the built editor with an isolated Unix home")
	}
	home := t.TempDir()
	e := startRuntimeEditor(t, binary, home)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	addr := listener.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	path := filepath.Join(home, "Отдельный код EPF")
	const origin = "http://127.0.0.1:18088"
	fields := url.Values{"client": {"claude"}, "name": {"fixture-stdio"}, "dump-revision": {"0"}, "project": {"none"},
		"source": {"epf"}, "verbosity": {"default"}, "epf-port": {port}, "epf-file": {path},
		"epf-name": {"export_fixture"}, "epf-origin": {origin}, "epf-timeout": {"2"}}
	entry := readRuntimeStdioExport(t, e, binary, fields)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("the export issued a code before the child started")
	}
	listener.Close()
	child := isolatedCommand(entry.Command, t.TempDir(), entry.Args...)
	child.Env = append(child.Env, "MCP_1C_BASE_URL=http://127.0.0.1:1/other/hs/mcp", "MCP_1C_USER=other", "MCP_1C_PASSWORD=other",
		"MCP_1C_REQUEST_TIMEOUT=20", "MCP_1C_MAX_RESPONSE_SIZE=2", "MCP_1C_NO_TTY=1", "MCP_1C_CACHE_DIR="+t.TempDir())
	session := runtimeConnect(t, &mcp.CommandTransport{Command: child}, "exported-epf")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatal("the exported process did not create its private code file")
	}
	raw, err := os.ReadFile(path)
	code, found := strings.CutPrefix(string(raw), "MCP-EPF-ONE-TIME-CODE/1\n")
	if err != nil || !found || len(code) != 65 || !strings.HasSuffix(code, "\n") {
		t.Fatal("the exported process did not write the managed code envelope")
	}
	code = strings.TrimSuffix(code, "\n")
	native := nativeEPF{base: "http://" + addr, identity: "exported-epf-fixture", origin: origin}
	if status := native.pair(t, code); status != http.StatusOK || native.waitLimit != 2 {
		t.Fatalf("the exported EPF port, origin or wait limit failed: HTTP %d", status)
	}
	out := callRuntimeTool(t, session, "get_configuration_info")
	native.finish(t, native.next(t, "/configuration"), `{"name":"ExportedEPFConfiguration"}`)
	if text := <-out; !strings.Contains(text, "ExportedEPFConfiguration") || strings.Contains(text, code) || strings.Contains(text, native.session) {
		t.Fatal("the emitted EPF record did not return the simulator marker safely")
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
}
