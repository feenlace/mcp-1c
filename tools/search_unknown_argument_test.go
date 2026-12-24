package tools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/feenlace/mcp-1c/dump"
)

// TestSearchCodeRefusesUnknownArguments pins that an argument search_code does not
// know is refused by name, by the schema and by the handler alike. Dropped in
// silence, a misspelled filter gave a search over the whole dump that looked like
// a filtered one.
func TestSearchCodeRefusesUnknownArguments(t *testing.T) {
	var schema jsonschema.Schema
	if err := json.Unmarshal(SearchCodeTool().InputSchema.(json.RawMessage), &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewSearchCodeHandler(oneModuleIndex(t))

	for _, tt := range []struct {
		name, args string
		unknown    string // "" means the call is answered
	}{
		{"invented filter", `{"query":"Пример","mode":"exact","object":"Заказ"}`, "object"},
		{"misspelled filter", `{"query":"Пример","mode":"exact","categry":"CommonModule"}`, "categry"},
		{"default mode", `{"query":"Пример","object":"Заказ"}`, "object"},
		{"regex", `{"query":"Пример","mode":"regex","object":"Заказ"}`, "object"},
		{"all_of", `{"mode":"all_of","terms":["Процедура","Пример"],"object":"Заказ"}`, "object"},
		{"null value", `{"query":"Пример","object":null}`, "object"},
		// encoding/json fills a field from a name in any letter case, the schema does not.
		{"filter in another case", `{"query":"Пример","mode":"exact","Category":"ОбщийМодуль"}`, "Category"},
		{"path twice, the other case last", `{"query":"Пример","mode":"exact","path":"M.bsl","Path":"N.bsl"}`, "Path"},
		{"path twice, the other case first", `{"query":"Пример","mode":"exact","Path":"N.bsl","path":"M.bsl"}`, "Path"},
		{"escaped name", `{"query":"Пример","\u0050ath":"M.bsl"}`, "Path"},
		{"every line mode argument", `{"query":"Пример","mode":"exact","limit":1,"namespace":"ext","category":"ОбщийМодуль","module":"Модуль","path":"M.bsl","offset":0}`, ""},
		{"every all_of argument", `{"mode":"all_of","terms":["Процедура","Пример"],"limit":1,"namespace":"ext","category":"ОбщийМодуль","module":"Модуль"}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var args map[string]any
			if err := json.Unmarshal([]byte(tt.args), &args); err != nil {
				t.Fatal(err)
			}
			if err := resolved.Validate(args); (err == nil) != (tt.unknown == "") {
				t.Errorf("schema verdict on %s: %v", tt.args, err)
			}

			text, isErr, err := callTool(t, handler, tt.args)
			if tt.unknown == "" {
				if err != nil || isErr {
					t.Fatalf("a call with known arguments was refused: %v\n%s", err, text)
				}
				return
			}
			var protocol *jsonrpc.Error
			if !errors.As(err, &protocol) || protocol.Code != jsonrpc.CodeInvalidParams {
				t.Fatalf("want an invalid params error, got err=%v, text:\n%s", err, text)
			}
			if !strings.Contains(protocol.Message, `"`+tt.unknown+`"`) {
				t.Errorf("the refusal does not name %q: %s", tt.unknown, protocol.Message)
			}
		})
	}
}

// TestSearchCodeRefusesEveryNameInAnotherCase walks the published schema, so an
// argument added later is held to the same rule. U+017F folds to "s", which
// encoding/json accepts as well.
func TestSearchCodeRefusesEveryNameInAnotherCase(t *testing.T) {
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(SearchCodeTool().InputSchema.(json.RawMessage), &schema); err != nil {
		t.Fatal(err)
	}
	if len(schema.Properties) == 0 {
		t.Fatal("the schema names no arguments")
	}
	handler := NewSearchCodeHandler(oneModuleIndex(t))
	for name := range schema.Properties {
		for _, other := range []string{strings.ToUpper(name), strings.ToUpper(name[:1]) + name[1:], strings.ReplaceAll(name, "s", "\u017f")} {
			if other == name {
				continue
			}
			args, err := json.Marshal(map[string]any{"query": "Пример", "mode": "exact", other: nil})
			if err != nil {
				t.Fatal(err)
			}
			text, _, err := callTool(t, handler, string(args))
			var protocol *jsonrpc.Error
			if !errors.As(err, &protocol) || protocol.Code != jsonrpc.CodeInvalidParams || !strings.Contains(protocol.Message, `"`+other+`"`) {
				t.Errorf("%s: want an invalid params error naming %q, got err=%v, text:\n%s", args, other, err, text)
			}
		}
	}
}

// TestSearchCodePathIsNotReplacedByAnotherCase: a second spelling of path must not
// cancel the filter, whichever of the two comes first.
func TestSearchCodePathIsNotReplacedByAnotherCase(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"Заказ", "Счет"} {
		mkBSL(t, dir, "Documents/"+name+"/Ext/ObjectModule.bsl", "Отказ = Истина;\n")
	}
	index, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	waitReady(t, index, 30*time.Second)
	handler := NewSearchCodeHandler(index)

	for _, args := range []string{
		`{"mode":"exact","query":"Отказ =","path":"Documents/Заказ/","Path":"Documents/"}`,
		`{"mode":"exact","query":"Отказ =","Path":"Documents/","path":"Documents/Заказ/"}`,
	} {
		text, _, err := callTool(t, handler, args)
		var protocol *jsonrpc.Error
		if !errors.As(err, &protocol) || protocol.Code != jsonrpc.CodeInvalidParams || !strings.Contains(protocol.Message, `"Path"`) {
			t.Errorf("%s: want an invalid params error naming \"Path\", got err=%v, text:\n%s", args, err, text)
		}
	}

	text, isErr, err := callTool(t, handler, `{"mode":"exact","query":"Отказ =","path":"Documents/Заказ/"}`)
	if err != nil || isErr || !strings.Contains(text, "Документ.Заказ.") || strings.Contains(text, "Документ.Счет.") {
		t.Errorf("path alone must select one document: err=%v, text:\n%s", err, text)
	}
}
