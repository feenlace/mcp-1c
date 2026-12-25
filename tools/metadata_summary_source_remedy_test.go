package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMetadataSummarySourceRemedyAndDistinctErrors(t *testing.T) {
	root := t.TempDir()
	call := func(dir, args string) (bool, string) {
		t.Helper()
		res, err := NewMetadataSummaryHandler(dir)(context.Background(), &mcp.CallToolRequest{
			Params: &mcp.CallToolParamsRaw{Name: "metadata_summary", Arguments: json.RawMessage(args)},
		})
		if err != nil {
			t.Fatal(err)
		}
		return res.IsError, resultText(t, res)
	}
	for _, dir := range []string{filepath.Join(root, "missing"), root} {
		isError, text := call(dir, `{"kind":"configuration"}`)
		if !isError {
			t.Fatalf("unavailable source accepted: %s", text)
		}
		for _, want := range []string{"--dump", "--project-root", "Configuration.xml", "права на чтение", "перезапустите"} {
			if !strings.Contains(text, want) {
				t.Errorf("unavailable source: missing %q in %s", want, text)
			}
		}
	}
	config := filepath.Join(root, "Configuration.xml")
	if err := os.WriteFile(config, []byte("<broken>"), 0600); err != nil {
		t.Fatal(err)
	}
	if isError, text := call(root, `{"kind":"configuration"}`); !isError || !strings.Contains(text, "malformed metadata XML") || strings.Contains(text, "--dump") {
		t.Fatalf("malformed XML lost its own error: %s", text)
	}
	if err := os.WriteFile(config, []byte(`<MetaDataObject><Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects/></Configuration></MetaDataObject>`), 0600); err != nil {
		t.Fatal(err)
	}
	if isError, text := call(root, `{"kind":"configuration"}`); isError || !strings.Contains(text, "Fixture") {
		t.Fatalf("valid source did not recover: %s", text)
	}
	if isError, text := call(root, `{"kind":"object","object_type":"Catalog","name":"Missing"}`); !isError || !strings.Contains(text, "не удалось однозначно определить объект") || strings.Contains(text, "--dump") {
		t.Fatalf("missing object lost its own error: %s", text)
	}
}
