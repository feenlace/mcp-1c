package configure

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeUserManualConfigStaysSeparateFromPlugin(t *testing.T) {
	s := &service{ctx: t.Context(), port: 51842, serve: &http.Server{}}
	r := registration{kind: "claude", name: "fixture-1c", endpoint: "http://127.0.0.1:51842/mcp", service: s}
	path := filepath.Join(t.TempDir(), ".claude.json")
	manual := r.manual("fixture", path)
	help, snippet := manual.Instructions, manual.Command
	if !strings.Contains(help, path) || !strings.Contains(help, "mcpServers") || !strings.Contains(help, r.name) {
		t.Fatalf("the manual help must explain how to merge the named user entry: %q", help)
	}
	var direct struct {
		Servers map[string]map[string]string `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(snippet), &direct); err != nil {
		t.Fatalf("invalid manual JSON: %v", err)
	}
	server := direct.Servers[r.name]
	if len(direct.Servers) != 1 || len(server) != 2 || server["type"] != "http" || server["url"] != r.endpoint {
		t.Fatalf("expected the direct HTTP entry with the selected name and address: %+v", direct.Servers)
	}

	var plugin struct {
		Name    string                       `json:"name"`
		Servers map[string]map[string]string `json:"mcpServers"`
	}
	if err := json.Unmarshal(r.manifest(), &plugin); err != nil {
		t.Fatalf("invalid plugin manifest: %v", err)
	}
	if plugin.Name != r.name || len(plugin.Servers) != 1 || plugin.Servers["gui"]["url"] != r.endpoint || plugin.Servers["gui"]["type"] != "http" {
		t.Fatalf("expected the existing plugin manifest: %+v", plugin)
	}
}

func TestBusyClientRegistrationReportsAttention(t *testing.T) {
	e := &editor{service: &service{}}
	e.registrations[0].mu.Lock()
	defer e.registrations[0].mu.Unlock()
	r := httptest.NewRequest(http.MethodPost, "/client", nil)
	r.PostForm = url.Values{"client": {"codex"}, "action": {"status"}, "name": {"fixture"}}
	w := httptest.NewRecorder()
	e.configureClient(w, r, chatEntry{})
	var data response
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Registration == nil || data.Registration.Outcome != "attention" {
		t.Fatalf("busy registration did not return an attention outcome: HTTP %d", w.Code)
	}
}

func TestReceiptRemainsRevokedAfterLocalStorageFailure(t *testing.T) {
	dir := t.TempDir()
	r := registration{kind: "codex", name: "fixture", receiptDir: dir, state: &clientRegistrationState{}}
	path, content := r.receipt("fixture-destination"), []byte("expected content")
	if err := recordReceipt(path, "requested", "actual", content); err != nil {
		t.Fatal(err)
	}
	if owns, err := r.receiptMatches(path, content); !owns || err != nil {
		t.Fatal("fresh ownership was not recognized")
	}

	saved := filepath.Join(dir, "saved")
	if err := os.Rename(path, saved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	witness := filepath.Join(path, "cannot-unlink-directory")
	if err := os.WriteFile(witness, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.revokeReceipt(path); err == nil {
		t.Fatal("expected invalidation to fail")
	}
	if owns, err := r.receiptMatches(path, content); owns || err == nil {
		t.Fatal("failed invalidation became trusted")
	}
	if err := os.Remove(witness); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(saved, path); err != nil {
		t.Fatal(err)
	}
	if owns, err := r.receiptMatches(path, content); owns || err != nil {
		t.Fatal("restored receipt unexpectedly regained authority")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("durable invalidation did not remove the old receipt")
	}
}
