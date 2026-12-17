package server

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMetadataSummaryPredefinedThroughMCP(t *testing.T) {
	root := t.TempDir()
	for path, body := range map[string]string{
		"Configuration.xml":                 `<Configuration><Properties><Name>Fixture</Name></Properties></Configuration>`,
		"Catalogs/Steps.xml":                `<Catalog><Properties><Name>Steps</Name></Properties></Catalog>`,
		"Catalogs/Steps/Ext/Predefined.xml": `<PredefinedData><Item><Name>GroupA</Name><IsFolder>true</IsFolder><ChildItems><Item><Name>NestedStep</Name><IsFolder>false</IsFolder></Item></ChildItems></Item><Item><Name>PlainStep</Name><IsFolder>false</IsFolder></Item></PredefinedData>`,
		"Documents/Steps.xml":               `<Document><Properties><Name>Steps</Name></Properties></Document>`,
	} {
		file := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	session, _, cleanup := connectLoggedSession(t, NewWithOptions("test", nil, nil, Options{SourceRoot: root}), func() {})
	defer cleanup()
	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tool := range tools.Tools {
		if tool.Name == "metadata_summary" {
			found = true
			raw, _ := json.Marshal(tool.InputSchema)
			var schema struct {
				AdditionalProperties bool                      `json:"additionalProperties"`
				Properties           map[string]map[string]any `json:"properties"`
			}
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string][]float64{"predefined_offset": {0, 2147483647, 0}, "predefined_limit": {1, 500, 50}} {
				p := schema.Properties[name]
				if schema.AdditionalProperties || p["type"] != "integer" || p["minimum"] != want[0] || p["maximum"] != want[1] || p["default"] != want[2] {
					t.Fatalf("schema: %v", schema)
				}
			}
		}
	}
	if !found {
		t.Fatal("metadata_summary absent")
	}
	call := func(args string) (*mcp.CallToolResult, error) {
		return session.CallTool(t.Context(), &mcp.CallToolParams{Name: "metadata_summary", Arguments: json.RawMessage(args)})
	}
	const query = `{"kind":"object","object_type":"Catalog","name":"Steps"`
	if res, err := call(query + `,"unexpected":0}`); err == nil {
		t.Fatalf("unknown property accepted: %v", res)
	} else {
		var rpc *jsonrpc.Error
		if !errors.As(err, &rpc) || rpc.Code != jsonrpc.CodeInvalidParams {
			t.Fatal(err)
		}
	}

	for _, field := range []string{"predefined_offset", "predefined_limit"} {
		for _, raw := range []string{`null`, `"1"`, `1.5`, `1.000000000000000000001`, `1e20`} {
			res, err := call(query + `,"` + field + `":` + raw + `}`)
			var rpc *jsonrpc.Error
			if !errors.As(err, &rpc) || rpc.Code != jsonrpc.CodeInvalidParams || !strings.Contains(err.Error(), field) {
				t.Fatalf("%s=%s: %v %v", field, raw, res, err)
			}
		}
	}
	for _, args := range []string{query + `,"predefined_offset":-1}`, query + `,"predefined_offset":2147483648}`, query + `,"predefined_limit":0}`, query + `,"predefined_limit":501}`, `{"kind":"configuration","predefined_offset":0}`, `{"kind":"object","object_type":"Document","name":"Steps","predefined_limit":1}`} {
		res, err := call(args)
		if err != nil || res == nil || !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "predefined_") {
			t.Fatalf("%s: %v %v", args, res, err)
		}
	}
	for _, args := range []string{query + `,"predefined_offset":1.0,"predefined_limit":1e0}`, query + `,"predefined_offset":1,"predefined_limit":1}`} {
		res, err := call(args)
		if err != nil || res == nil || res.IsError {
			t.Fatalf("%s: %v %v", args, res, err)
		}
		_, raw, _ := strings.Cut(res.Content[0].(*mcp.TextContent).Text, "```json\n")
		raw, _, _ = strings.Cut(raw, "\n```")
		var body map[string]any
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatal(err)
		}
		var want any
		if err := json.Unmarshal([]byte(`{"status":"ok","offset":1,"limit":1,"total":3,"items":[{"name":"NestedStep","code":"","description":"","is_folder":false,"parent":"GroupA"}]}`), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(body["predefined"], want) {
			t.Fatal(body)
		}
	}
	res, err := call(`{"kind":"object","object_type":"Document","name":"Steps"}`)
	if err != nil || res == nil || res.IsError || strings.Contains(res.Content[0].(*mcp.TextContent).Text, `"predefined"`) {
		t.Fatalf("other kind %v %v", res, err)
	}
}
