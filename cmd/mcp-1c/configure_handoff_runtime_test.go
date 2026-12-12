package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestConfigureBuiltManualHandoff(t *testing.T) {
	next, previous := os.Getenv("MCP_1C_TEST_BINARY"), os.Getenv("MCP_1C_TEST_MANUAL_PREVIOUS")
	if next == "" || previous == "" || runtime.GOOS == "windows" {
		t.Skip("set the newer and older compatible local GUI builds")
	}
	entered, finish := make(chan struct{}), make(chan struct{})
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "reader" || password != "synthetic-password" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/version":
			io.WriteString(w, `{"version":"0.4.10"}`)
		case "/query":
			body, _ := io.ReadAll(r.Body)
			if bytes.Contains(body, []byte("delayed")) {
				close(entered)
				select {
				case <-finish:
				case <-r.Context().Done():
					return
				}
			}
			io.WriteString(w, `{"columns":["marker"],"rows":[["protected handoff fixture"]],"total":1}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer source.Close()

	home := t.TempDir()
	a := startRuntimeEditor(t, previous, home)
	fields := runtimeFields(source.URL, 0, 17, 8)
	fields.Del("no-password")
	fields.Set("user", "reader")
	fields.Set("password", "synthetic-password")
	if status, _ := a.request(t, "save", "", fields); status != http.StatusOK {
		t.Fatalf("saving the protected fixture returned HTTP %d", status)
	}
	if status, _ := a.request(t, "theme", "", url.Values{"theme": {"dark"}}); status != http.StatusOK {
		t.Fatalf("saving the theme returned HTTP %d", status)
	}
	endpoint := a.overview(t).Endpoint
	if endpoint == "" {
		t.Fatal("the first owner did not open MCP")
	}
	session := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: endpoint}, "manual-handoff-runtime")
	defer session.Close()
	versionA := session.InitializeResult().ServerInfo.Version
	stdio := runtimeConnect(t, &mcp.CommandTransport{Command: isolatedCommand(previous, home, "--profile", "default")}, "stdio-during-handoff")
	defer stdio.Close()
	args := func(alias string) map[string]any { return map[string]any{"query": "ВЫБРАТЬ 1 КАК " + alias} }

	result := make(chan error, 1)
	go func() {
		text, failed, err := runtimeTool(t.Context(), session, "execute_query", args("delayed"))
		if err == nil && (failed || !strings.Contains(text, "protected handoff fixture")) {
			err = fmt.Errorf("the admitted query did not finish on the first owner")
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first owner did not receive the delayed query")
	}
	delayedReleased := false
	defer func() {
		if !delayedReleased {
			close(finish)
		}
	}()
	refused := isolatedCommand(next, home, "configure")
	output, err := refused.CombinedOutput()
	if err == nil || !bytes.Contains(output, []byte("Дождитесь завершения операции")) || bytes.Contains(output, []byte("http://")) {
		t.Fatal("the new copy did not refuse to interrupt the admitted call")
	}
	select {
	case <-a.done:
		t.Fatal("the first owner stopped during the admitted call")
	default:
	}
	close(finish)
	delayedReleased = true
	if err := <-result; err != nil {
		t.Fatal("the admitted query failed at handoff")
	}

	// Leave the first, now idle SDK session attached while opening the newer executable.
	b := startRuntimeEditor(t, next, home)
	select {
	case <-a.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the first owner still runs after the newer copy opened its window")
	}
	if b.pid == a.pid || b.base == a.base {
		t.Fatal("the newer copy only reopened the first owner")
	}
	if state := b.overview(t); state.Endpoint != endpoint || !state.Ready || state.Applied.Revision != 1 ||
		state.Applied.TimeoutSeconds != 17 || state.Applied.MaxResponseMiB != 8 {
		t.Fatal("the new owner did not restore the accepted profile and MCP endpoint")
	}
	newSession := runtimeConnect(t, &mcp.StreamableClientTransport{Endpoint: endpoint}, "manual-handoff-runtime")
	defer newSession.Close()
	versionB := newSession.InitializeResult().ServerInfo.Version
	status, page := b.request(t, "", "", nil)
	if status != http.StatusOK || versionA == versionB || !bytes.Contains(page, []byte(`data-theme="dark"`)) ||
		!bytes.Contains(page, []byte("Версия MCP <code>"+versionB+"</code>")) {
		t.Fatal("the new document and SDK session did not identify the new version and preserved theme")
	}
	runtimeExpectTool(t, newSession, "execute_query", args("new_owner"), "protected handoff fixture", false)
	runtimeExpectTool(t, stdio, "execute_query", args("unchanged_stdio"), "protected handoff fixture", false)

	for _, binary := range []string{next, previous} {
		opener := isolatedCommand(binary, home, "configure")
		path := captureRuntimeBrowser(t, opener, false)
		deadline, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		cmd := exec.CommandContext(deadline, opener.Path, opener.Args[1:]...)
		cmd.Env = opener.Env
		_, err := cmd.CombinedOutput()
		cancel()
		address, readErr := os.ReadFile(path)
		if err != nil || readErr != nil {
			t.Fatal("reopening the same or earlier version did not open the running newer owner")
		}
		opened := strings.TrimSpace(string(address))
		if binary == next {
			if opened != b.base || !strings.HasSuffix(opened, "/") {
				t.Fatal("the current opener did not return the existing GUI root")
			}
		} else {
			// A compatible earlier caller can still receive the locator's private owner path.
			uri, err := url.Parse(opened)
			if err != nil || uri.Scheme+"://"+uri.Host+"/" != b.base || uri.User != nil ||
				uri.RawPath != "" || uri.RawQuery != "" || uri.Fragment != "" {
				t.Fatal("the earlier opener did not resolve to the existing owner")
			}
			legacyEntry := runtimeEditorAt(t, opened, b.settingsDir)
			if status, text := legacyEntry.request(t, "", "", nil); status != http.StatusOK ||
				!bytes.Contains(text, []byte(`<code id="mcp-endpoint">`+endpoint+`</code>`)) {
				t.Fatal("the earlier opener did not receive the existing owner's document")
			}
		}
		select {
		case <-b.done:
			t.Fatal("an opener stopped the running newer owner")
		default:
		}
	}
	t.Log("verified active-call refusal, idle-session handoff, preserved credential and settings, new SDK initialization, repeat and older open, and uninterrupted stdio")
}

func TestConfigureBuiltManualHandoffFromDirectLegacy(t *testing.T) {
	next, legacy := os.Getenv("MCP_1C_TEST_BINARY"), os.Getenv("MCP_1C_TEST_MANUAL_LEGACY")
	if next == "" || legacy == "" || runtime.GOOS == "windows" {
		t.Skip("set the newer local GUI build and the preceding direct-entry build")
	}
	home := t.TempDir()
	a := startRuntimeEditor(t, legacy, home)
	a.save(t, "http://127.0.0.1:1/fixture", 0, 17, 8, http.StatusOK)
	endpoint := a.overview(t).Endpoint
	path := filepath.Join(a.settingsDir, "configure-instance.json")
	known, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("reading the previous owner's locator failed")
	}
	var tampered map[string]any
	if err := json.Unmarshal(known, &tampered); err != nil {
		t.Fatal("parsing the previous owner's locator failed")
	}
	tampered["Key"] = "unconfirmed-synthetic-key"
	changed, err := json.Marshal(tampered)
	if err != nil || os.WriteFile(path, changed, 0600) != nil {
		t.Fatal("creating the unconfirmed locator fixture failed")
	}
	output, result := isolatedCommand(next, home, "configure").CombinedOutput()
	if err := os.WriteFile(path, known, 0600); err != nil {
		t.Fatal("restoring the confirmed locator failed")
	}
	if result == nil || !bytes.Contains(output, []byte("не подтвердила вход")) ||
		bytes.Contains(output, []byte("«Завершить службу»")) || bytes.Contains(output, []byte("http://")) {
		t.Fatal("the new copy issued the wrong instruction for an unconfirmed earlier direct owner")
	}
	if state := a.overview(t); !state.Ready || state.Endpoint != endpoint || state.Applied.Revision != 1 {
		t.Fatal("an unconfirmed earlier direct owner stopped serving the profile")
	}

	output, err = isolatedCommand(next, home, "configure").CombinedOutput()
	if err == nil || !bytes.Contains(output, []byte("«Завершить службу»")) || bytes.Contains(output, []byte("http://")) {
		t.Fatal("the new copy did not give a safe legacy Stop and reopen instruction")
	}
	if state := a.overview(t); !state.Ready || state.Endpoint != endpoint || state.Applied.Revision != 1 {
		t.Fatal("attempting to switch the earlier direct owner changed its service")
	}
	if status, _ := a.request(t, "stop", "", url.Values{}); status != http.StatusOK {
		t.Fatalf("stopping the earlier direct owner returned HTTP %d", status)
	}
	select {
	case <-a.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the earlier direct owner did not stop")
	}
	b := startRuntimeEditor(t, next, home)
	if state := b.overview(t); !state.Ready || state.Endpoint != endpoint || state.Applied.Revision != 1 {
		t.Fatal("the cold newer copy did not restore the earlier direct owner's profile")
	}
}
