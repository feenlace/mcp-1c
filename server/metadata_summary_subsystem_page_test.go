package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMetadataSummarySubsystemPageThroughMCP(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "Subsystems"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Configuration.xml"), []byte(`<Configuration><Properties><Name>Fixture</Name></Properties></Configuration>`), 0600); err != nil {
		t.Fatal(err)
	}
	var content strings.Builder
	for i := 59; i >= 0; i-- {
		fmt.Fprintf(&content, "<Item>Catalog.Goods%02d</Item>", i)
	}
	body := `<MetaDataObject><Subsystem><Properties><Name>Sales</Name><Content>` + content.String() + `</Content></Properties></Subsystem></MetaDataObject>`
	if err := os.WriteFile(filepath.Join(root, "Subsystems", "Sales.xml"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	session, _, cleanup := connectLoggedSession(t, NewWithOptions("test", nil, nil, Options{SourceRoot: root}), func() {})
	defer cleanup()
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, tool := range listed.Tools {
		if tool.Name != "metadata_summary" && tool.Name != "get_object_structure" {
			continue
		}
		found[tool.Name] = true
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var schema struct {
			Properties map[string]map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"subsystem_content_offset", "subsystem_content_limit"} {
			prop, ok := schema.Properties[name]
			if !ok || prop["type"] != "integer" {
				t.Fatalf("%s missing %s: %v", tool.Name, name, prop)
			}
			if _, ok := prop["default"]; ok {
				t.Fatalf("%s %s has default", tool.Name, name)
			}
		}
	}
	if !found["metadata_summary"] || !found["get_object_structure"] {
		t.Fatalf("missing tools: %v", found)
	}
	call := func(args string) (*mcp.CallToolResult, error) {
		t.Helper()
		return session.CallTool(t.Context(), &mcp.CallToolParams{Name: "metadata_summary", Arguments: json.RawMessage(args)})
	}
	decode := func(args string) map[string]any {
		t.Helper()
		r, e := call(args)
		if e != nil || r.IsError {
			t.Fatalf("call: %v %+v", e, r)
		}
		raw := r.Content[0].(*mcp.TextContent).Text
		_, raw, _ = strings.Cut(raw, "```json\n")
		raw, _, _ = strings.Cut(raw, "\n```")
		var out map[string]any
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	full := decode(`{"kind":"subsystem","name":"Sales"}`)
	if len(full["content"].([]any)) != 60 || full["subsystem_content_total"] != nil {
		t.Fatalf("full: %+v", full)
	}
	first := decode(`{"kind":"subsystem","name":"Sales","subsystem_content_offset":0}`)
	if len(first["content"].([]any)) != 50 || first["subsystem_content_total"] != float64(60) || first["subsystem_content_limit"] != float64(50) {
		t.Fatalf("first: %+v", first)
	}
	last := decode(`{"kind":"subsystem","name":"Sales","subsystem_content_offset":50}`)
	if len(last["content"].([]any)) != 10 || last["content"].([]any)[0] != "Справочник.Goods50" {
		t.Fatalf("last: %+v", last)
	}
	empty := decode(`{"kind":"subsystem","name":"Sales","subsystem_content_offset":100}`)
	if len(empty["content"].([]any)) != 0 || empty["subsystem_content_total"] != float64(60) {
		t.Fatalf("empty: %+v", empty)
	}
	for _, args := range []string{`{"kind":"subsystem","name":"Sales","subsystem_content_limit":0}`, `{"kind":"subsystem","name":"Sales","subsystem_content_limit":501}`, `{"kind":"configuration","subsystem_content_offset":0}`} {
		r, e := call(args)
		if e == nil && !r.IsError {
			t.Fatalf("accepted %s", args)
		}
	}
}
