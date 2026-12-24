package tools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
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
