//go:build darwin && arm64

package configure

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/epf"
	"github.com/feenlace/mcp-1c/internal/profile"
)

func TestClaudeCutoverProtectsExistingEntries(t *testing.T) {
	home := t.TempDir()
	root, project := filepath.Join(home, ".claude"), filepath.Join(home, "project")
	for _, dir := range []string{root, project} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	rootDir, err := openClientRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer rootDir.Close()
	cli := claudeCutoverCLI{installedCLI: installedCLI{home: home, root: root, dir: rootDir}, project: project}
	r := registration{kind: "claude", name: claudeCutoverName, endpoint: "http://127.0.0.1:1234/mcp"}

	user := filepath.Join(home, ".claude.json")
	put := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(user, `{"mcpServers":{"feenlace-1c":{"type":"http","url":"http://127.0.0.1:1234/mcp"},"neighbor":{"command":"unchanged"}}}`)
	if entry, err := cli.readMCPEntries(r, ""); err != nil || entry.server != claudeCutoverName {
		t.Fatalf("existing exact HTTP entry was not reusable: %v", err)
	}
	local := filepath.Join(project, ".mcp.json")
	put(local, `{"mcpServers":{"feenlace-1c":{"command":"other"}}}`)
	if _, err := cli.readMCPEntries(r, ""); err == nil {
		t.Fatal("accepted project override")
	}
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	put(user, `{"mcpServers":{"feenlace-1c":{"type":"stdio","command":"manual"}}}`)
	if _, err := cli.readMCPEntries(r, ""); err == nil {
		t.Fatal("accepted manually occupied name")
	}
	put(user, `{"mcpServers":{"my-1c":{"type":"http","url":"http://127.0.0.1:1234/mcp"}}}`)
	if _, err := cli.readMCPEntries(r, ""); err == nil {
		t.Fatal("would add a second route beside an existing user HTTP alias")
	}
	put(user, `{"mcpServers":{"other-base":{"type":"http","url":"http://127.0.0.1:2345/mcp"}}}`)
	if entry, err := cli.readMCPEntries(r, ""); err != nil || entry.server != "" {
		t.Fatalf("an unrelated endpoint blocked cutover: %v", err)
	}
	alias := r
	alias.name = "my-1c"
	manifest := filepath.Join(root, alias.pluginPath())
	if err := os.MkdirAll(filepath.Dir(manifest), 0700); err != nil {
		t.Fatal(err)
	}
	put(manifest, string(alias.manifest()))
	if _, err := cli.readMCPEntries(r, ""); err == nil {
		t.Fatal("would add a second route beside an existing GUI HTTP alias")
	}
}

func TestClaudeCutoverHomeDoesNotTreatUserSettingsAsProjectOverride(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".claude")
	write := func(path, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "settings.json"), `{"enabledPlugins":{"`+claudePackageID+`":true}}`)
	if !claudeNoPackageOverride(home, root) {
		t.Fatal("the user-owned enabled package blocked the ordinary home profile")
	}
	project := filepath.Join(home, "workspace")
	settings := `{"enabledPlugins":{"` + claudePackageID + `":false}}`
	write(filepath.Join(project, ".claude", "settings.json"), settings)
	if claudeNoPackageOverride(project, root) {
		t.Fatal("a distinct project's override was accepted")
	}
	write(filepath.Join(root, "settings.local.json"), settings)
	if claudeNoPackageOverride(home, root) {
		t.Fatal("the ordinary home context's separate local override was accepted")
	}
}

func TestClaudeCutoverPassportStopsMatchingAfterSave(t *testing.T) {
	ctx := t.Context()
	t.Setenv("HOME", t.TempDir())
	store, err := profile.Open(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	initial := profile.Connection{Name: "A", Base: "http://127.0.0.1:2222/a/hs/mcp-1c", TimeoutSeconds: 3, MaxResponseMiB: 1}
	initial.Revision, err = store.Save(ctx, initial)
	if err != nil {
		t.Fatal(err)
	}
	s := &service{ctx: ctx, port: 1234, serve: &http.Server{}, source: sourceHTTP, selection: 1}
	s.live.Store(makeLive(initial))
	e := &editor{store: store, service: s}
	endpoint := s.localMCPURL()
	receipt := claudeCutoverReceipt{Operation: "fixture", RootIdentity: "physical", TargetCWD: "home", Server: claudeCutoverName, Endpoint: endpoint}
	stampA, ready := e.claudeSource(ctx, endpoint)
	passport := claudeCutoverPassport{Operation: receipt.Operation, RootIdentity: receipt.RootIdentity, TargetCWD: receipt.TargetCWD,
		Server: receipt.Server, Endpoint: receipt.Endpoint, Source: stampA}
	if !ready || !receipt.matchesPassport(passport, stampA) {
		t.Fatal("initial saved and live A did not match")
	}

	request := httptest.NewRequest(http.MethodPost, "/save", nil)
	request.PostForm = url.Values{
		"revision": {strconv.FormatInt(initial.Revision, 10)}, "base": {"http://127.0.0.1:2222/b/hs/mcp-1c"},
		"name": {"B"}, "timeout": {"3"}, "max-response": {"1"}, "no-password": {"on"},
	}
	result := httptest.NewRecorder()
	e.connection(result, request, "save", chatEntry{})
	if result.Code != http.StatusOK {
		t.Fatalf("Save failed: %d %s", result.Code, result.Body)
	}
	stampB, ready := e.claudeSource(ctx, endpoint)
	if !ready || stampB.Revision != stampA.Revision+1 || stampB.Selection != stampA.Selection || receipt.matchesPassport(passport, stampB) {
		t.Fatal("the A passport authorized retirement after Save published B on the same endpoint")
	}
}

func TestClaudeCutoverPassportStopsMatchingAfterEPFOwnerRestart(t *testing.T) {
	ctx := t.Context()
	t.Setenv("HOME", t.TempDir())
	store, err := profile.Open(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const endpoint = "http://127.0.0.1:1234/mcp"
	pairedSource := func(key string) claudeCutoverSource {
		t.Helper()
		bridge, addr, stop, err := epf.StartLocal()
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		code, _, err := bridge.PairingCode()
		if err != nil {
			t.Fatal(err)
		}
		pair := httptest.NewRequest(http.MethodPost, "http://"+addr.String()+"/pair",
			strings.NewReader(`{"protocol":1,"identity":"fixture"}`))
		pair.Header.Set("Authorization", "Bearer "+code)
		response := httptest.NewRecorder()
		bridge.Handler(addr.String()).ServeHTTP(response, pair)
		if response.Code != http.StatusOK {
			t.Fatalf("pairing failed: %d", response.Code)
		}
		s := &service{ctx: ctx, port: 1234, serve: &http.Server{}, source: sourceEPF, selection: 2, epf: &guiBridge{bridge: bridge}}
		e := &editor{store: store, service: s, entry: entry{key: key}}
		stamp, ready := e.claudeSource(ctx, endpoint)
		if !ready {
			t.Fatal("paired EPF source not ready")
		}
		return stamp
	}
	stampA, stampB := pairedSource("owner-a"), pairedSource("owner-b")
	if stampA.Revision != stampB.Revision || stampA.Selection != stampB.Selection || stampA.Pairing != stampB.Pairing {
		t.Fatal("fixture did not reproduce counters reused by the replacement")
	}
	receipt := claudeCutoverReceipt{Operation: "fixture", RootIdentity: "physical", TargetCWD: "home", Server: claudeCutoverName, Endpoint: endpoint}
	passport := claudeCutoverPassport{Operation: receipt.Operation, RootIdentity: receipt.RootIdentity, TargetCWD: receipt.TargetCWD,
		Server: receipt.Server, Endpoint: receipt.Endpoint, Source: stampA}
	if !receipt.matchesPassport(passport, stampA) || receipt.matchesPassport(passport, stampB) {
		t.Fatal("the old EPF passport was accepted by the replacement owner")
	}
}
