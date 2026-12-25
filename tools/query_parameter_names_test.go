package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestQueryParameterNames: the extension reads the body into a structure, and a
// structure has no key such as "&Склад". The name is refused before the call, and
// the refusal says what to change.
func TestQueryParameterNames(t *testing.T) {
	tr := &queryReferenceTransport{status: 200, response: `{"columns":["П"],"rows":[["x"]],"total":1,"truncated":false,"references":[]}`}
	client := onec.NewClient("http://example.test", "", "")
	client.HTTPClient.Transport = tr
	handler := NewQueryHandler(client)
	call := func(name string, value any) (*mcp.CallToolResult, error) {
		t.Helper()
		args, err := json.Marshal(map[string]any{"query": "ВЫБРАТЬ 1", "parameters": map[string]any{name: value}})
		if err != nil {
			t.Fatal(err)
		}
		return handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "execute_query", Arguments: args}})
	}
	reference := map[string]any{"catalog_name": "Склады", "uuid": "3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11"}

	for _, name := range []string{"&Склад", "Мой Склад", " Склад", "Склад ", "Склад.Код", "Мой-Склад", "1Склад", "&", ""} {
		for _, value := range []any{1, []any{1, 2}, reference} {
			before := tr.calls
			res, err := call(name, value)
			if tr.calls != before {
				t.Errorf("parameter %q with value %v was sent to 1C", name, value)
				continue
			}
			if err == nil {
				t.Errorf("parameter %q was refused as a tool result, not as invalid params: %+v", name, res)
				continue
			}
			for _, want := range []string{`"` + name + `"`, "без амперсанда"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal of %q lacks %q: %v", name, want, err)
				}
			}
		}
	}

	// The last two spell й and ё as two characters: 1C has no structure key like that.
	for name, sent := range map[string]string{"Склад": "Склад", "склад_2": "склад_2", "_Склад": "_Склад", "Warehouse": "Warehouse", "Ё": "Ё",
		"Последнии\u0306": "Последни\u0439", "Объе\u0308м": "Объ\u0451м"} {
		before := tr.calls
		for _, value := range []any{1, reference} {
			if res, err := call(name, value); err != nil || res == nil || res.IsError {
				t.Errorf("parameter %q with value %v: %+v, %v", name, value, res, err)
			}
			if !strings.Contains(tr.body, `"parameters":{"`+sent+`":`) {
				t.Errorf("parameter %q went to 1C as %s", name, tr.body)
			}
		}
		if tr.calls != before+2 {
			t.Errorf("parameter %q: %d calls to 1C, want 2", name, tr.calls-before)
		}
	}

	// 1C tells no upper case from lower in a structure key and in a query parameter: of two
	// such values it would silently take one.
	for _, parameters := range []string{
		`{"Последнии\u0306":1,"Последни\u0439":2}`,
		`{"Мои\u0306":1,"мой":2}`,
		`{"мой":2,"Мои\u0306":1}`,
		`{"Склад":1,"склад":2}`,
		`{"СКЛАД":1,"Warehouse":3,"Склад":2}`,
	} {
		before := tr.calls
		args := json.RawMessage(`{"query":"ВЫБРАТЬ 1","parameters":` + parameters + `}`)
		_, err := handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "execute_query", Arguments: args}})
		if err == nil || !strings.Contains(err.Error(), "передан дважды") || tr.calls != before {
			t.Errorf("%s: %v, %d calls to 1C", parameters, err, tr.calls-before)
		}
	}
}
