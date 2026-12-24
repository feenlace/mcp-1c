package tools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// exactNameTools are the tools whose schema refuses an unknown argument and whose
// arguments the handler decodes by itself, each with a valid call.
func exactNameTools(t *testing.T) []struct {
	tool    *mcp.Tool
	handler mcp.ToolHandler
	args    string
} {
	root := t.TempDir()
	return []struct {
		tool    *mcp.Tool
		handler mcp.ToolHandler
		args    string
	}{
		{MetadataSummaryTool(), NewMetadataSummaryHandler(root), `{"kind":"object","object_type":"Catalog","name":"Товары"}`},
		{FindEventSubscriptionsTool(), NewFindEventSubscriptionsHandler(root), `{"name":"Товары","object_type":"Catalog"}`},
		{FormPatternsTool(), NewFormPatternsHandler(), `{"selection":"list"}`},
		{HelpAddTool(), NewHelpAddHandler(root, nil), `{"manifest_path":"A.xml","expected_source_sha256":"0","language":"ru","mode":"patch","content":"Текст"}`},
		{ImageGridTool(), NewImageGridHandler(root), `{"input_path":"a.png","output_path":"b.png","spacing":16}`},
		{SchemaRegistrationTool(), NewSchemaRegistrationHandler(root), `{"xsd_path":"a.xsd","version":"1","manifest_path":"m.json"}`},
	}
}

// refusedArgument returns the message of the invalid params error the call ends
// with, or "" when the arguments were accepted.
func refusedArgument(t *testing.T, handler mcp.ToolHandler, args string) string {
	t.Helper()
	_, _, err := callTool(t, handler, args)
	var protocol *jsonrpc.Error
	if !errors.As(err, &protocol) {
		return ""
	}
	if protocol.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("%s: code %d: %v", args, protocol.Code, err)
	}
	return protocol.Message
}

// TestArgumentNamesAreExact walks the published schemas: a name in another letter
// case, alone or beside the right one in either order, is refused by the schema and
// by the handler alike. encoding/json fills a field from a name in any case, so
// "Name" was read as "name" and the later of the two won. U+017F folds to "s".
func TestArgumentNamesAreExact(t *testing.T) {
	for _, tc := range exactNameTools(t) {
		t.Run(tc.tool.Name, func(t *testing.T) {
			var schema jsonschema.Schema
			if err := json.Unmarshal(tc.tool.InputSchema.(json.RawMessage), &schema); err != nil {
				t.Fatal(err)
			}
			resolved, err := schema.Resolve(nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(schema.Properties) == 0 {
				t.Fatal("the schema names no arguments")
			}
			refused := func(args, name string) {
				t.Helper()
				var given map[string]any
				if err := json.Unmarshal([]byte(args), &given); err != nil {
					t.Fatal(err)
				}
				if resolved.Validate(given) == nil {
					t.Errorf("control failed: the schema accepts %s", args)
				}
				want := `неизвестный аргумент "` + name + `"`
				if got := refusedArgument(t, tc.handler, args); got != want {
					t.Errorf("%s: got %q, want %q", args, got, want)
				}
			}

			if got := refusedArgument(t, tc.handler, tc.args); got != "" {
				t.Fatalf("known arguments were refused: %s", got)
			}
			body := strings.Trim(tc.args, "{}")
			refused(`{`+body+`,"invented":1}`, "invented")
			for name := range schema.Properties {
				for _, other := range []string{strings.ToUpper(name), strings.ToUpper(name[:1]) + name[1:], strings.ReplaceAll(name, "s", "\u017f")} {
					if other == name {
						continue
					}
					refused(`{"`+other+`":null,`+body+`}`, other)
					refused(`{`+body+`,"`+other+`":null}`, other)
					if key := `"` + name + `":`; strings.Contains(tc.args, key) {
						refused(strings.Replace(tc.args, key, `"`+other+`":`, 1), other)
					}
				}
			}
		})
	}
}

// TestLocalArgumentsKeepTheirChecks: the tools over local files refuse a repeated
// name and text that is not one JSON object, as before.
func TestLocalArgumentsKeepTheirChecks(t *testing.T) {
	handler := NewFormPatternsHandler()
	for args, want := range map[string]string{
		`{"selection":"list","selection":"all"}`:      "duplicate or invalid JSON object key",
		`{"selection":"list","\u0073election":"all"}`: "duplicate or invalid JSON object key",
		`[]`:                "expected one JSON object",
		`{} {}`:             "expected one JSON object",
		`{"selection":[1]}`: `аргумент "selection" должен быть: строка, а получено: массив`,
	} {
		if got := refusedArgument(t, handler, args); !strings.Contains(got, want) {
			t.Errorf("%s: got %q, want %q", args, got, want)
		}
	}
}

// TestMetadataSummaryArgumentMessages keeps the texts of the page arguments.
func TestMetadataSummaryArgumentMessages(t *testing.T) {
	handler := NewMetadataSummaryHandler(t.TempDir())
	for args, want := range map[string]string{
		`{"kind":"configuration","predefined_offset":null}`: "аргументы разобрать не удалось: predefined_offset must not be null",
		`{"kind":1}`: `аргумент "kind" должен быть: строка, а получено: число`,
	} {
		if got := refusedArgument(t, handler, args); got != want {
			t.Errorf("%s: got %q, want %q", args, got, want)
		}
	}
}
