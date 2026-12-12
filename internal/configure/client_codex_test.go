//go:build darwin || linux

package configure

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCodexFirstChatRequiresMatchingUserRecord(t *testing.T) {
	const endpoint = "http://127.0.0.1:23456/mcp"
	home := t.TempDir()
	root, err := os.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	config := filepath.Join(home, "config.toml")
	program := filepath.Join(home, "codex")
	marker := filepath.Join(home, "cli-was-run")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n: > '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cli := installedCLI{program: program, home: home, root: home, envKey: "CODEX_HOME", dir: root}
	r := registration{kind: "codex", name: "fixture", action: "status", endpoint: endpoint, receiptDir: t.TempDir(), state: &clientRegistrationState{}}
	for _, tc := range []struct {
		name, config   string
		want, conflict bool
	}{
		{"matching without ownership", "[mcp_servers.fixture]\nurl = \"" + endpoint + "\"\n", true, false},
		{"disabled", "[mcp_servers.fixture]\nurl = \"" + endpoint + "\"\nenabled = false\n", false, true},
		{"different endpoint", "[mcp_servers.fixture]\nurl = \"http://127.0.0.1:23457/mcp\"\n", false, true},
		{"different name", "[mcp_servers.other]\nurl = \"" + endpoint + "\"\n", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(config, []byte(tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			view := r.writeCodex(t.Context(), cli, nil)
			if view.Suitable != tc.want || view.Matched != tc.want || view.Removable || view.NameError != tc.conflict {
				t.Fatalf("suitable=%t match=%t removable=%t conflict=%t", view.Suitable, view.Matched, view.Removable, view.NameError)
			}
		})
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if view := r.writeCodex(t.Context(), cli, nil); view.Suitable || view.Matched || !view.Absent {
		t.Fatal("an absent record was marked suitable")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("passive status launched the client")
	}
}

func TestCodexEntryMissingOutput(t *testing.T) {
	const expected = "Error: No MCP server named 'fixture' found."
	tests := []struct {
		name, stderr, stdout string
		code                 string
		absent               bool
	}{
		{"bare", expected, "", "1", true},
		{"bare whitespace remains supported", " \t" + expected + " \r\n", "", "1", true},
		{"diagnostic before final line", "warning: fixture\n" + expected + "\n", "", "1", true},
		{"crlf and trailing blank lines", "warning: fixture\r\n" + expected + "\r\n \t\r\n", "", "1", true},
		{"later failure", expected + "\nfatal: unable to load configuration\n", "", "1", false},
		{"embedded final line", "warning: fixture\nprefix " + expected, "", "1", false},
		{"indented final line", "warning: fixture\n\t" + expected, "", "1", false},
		{"trailing text on final line", "warning: fixture\n" + expected + " extra", "", "1", false},
		{"trailing whitespace on final line", "warning: fixture\n" + expected + " \n", "", "1", false},
		{"non-CRLF carriage return", "warning: fixture\n" + expected + "\r", "", "1", false},
		{"different name", "warning: fixture\nError: No MCP server named 'other' found.", "", "1", false},
		{"wrong exit status", "warning: fixture\n" + expected, "", "2", false},
		{"nonempty stdout", "warning: fixture\n" + expected, " ", "1", false},
		{"successful exit", "warning: fixture\n" + expected, "", "0", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			program := filepath.Join(home, "codex")
			script := "#!/bin/sh\nprintf '%s' \"$MCP_TEST_STDOUT\"\nprintf '%s' \"$MCP_TEST_STDERR\" >&2\nexit \"$MCP_TEST_EXIT\"\n"
			if err := os.WriteFile(program, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			root, err := os.Open(home)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			t.Setenv("MCP_TEST_STDOUT", tt.stdout)
			t.Setenv("MCP_TEST_STDERR", tt.stderr)
			t.Setenv("MCP_TEST_EXIT", tt.code)
			cli := installedCLI{program: program, home: home, root: home, envKey: "CODEX_HOME", dir: root}
			_, present, err := cli.codexEntry(context.Background(), "fixture")
			if tt.absent && (err != nil || present) {
				t.Fatalf("expected absence, present=%t err=%v", present, err)
			}
			if !tt.absent && err == nil {
				t.Fatal("expected lookup to fail")
			}
		})
	}
}
