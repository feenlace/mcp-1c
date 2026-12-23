package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSearchAllOfIssue105(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "CommonModules/Stock/Ext/Module.bsl", `Procedure Recalculate() Export
Query = New Query("SELECT * FROM AccumulationRegister.GoodsInStock");
TimeConsumingOperations.ExecuteInBackground("Stock.Fill", "LongOperation");
EndProcedure
Procedure Other()
Query = New Query("SELECT * FROM AccumulationRegister.GoodsInStock");
EndProcedure
Procedure Separate()
ExecuteInBackground("LongOperation");
EndProcedure`)
	index, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	waitReady(t, index, 30*time.Second)
	result, err := NewSearchCodeHandler(index)(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: []byte(`{"mode":"all_of","terms":["GoodsInStock","ExecuteInBackground","\"LongOperation\""]}`)}})
	if err != nil {
		t.Fatal(err)
	}
	body := result.Content[0].(*mcp.TextContent).Text
	if result.IsError || !strings.Contains(body, "Recalculate") || !strings.Contains(body, "1–4") || strings.Contains(body, "Other") || strings.Contains(body, "Separate") || !strings.Contains(body, "CommonModules/Stock/Ext/Module.bsl") {
		t.Fatalf("unexpected result: %s", body)
	}
}

func TestSearchAllOfValidationAndSchema(t *testing.T) {
	var schema jsonschema.Schema
	if err := json.Unmarshal(SearchCodeTool().InputSchema.(json.RawMessage), &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mkBSL(t, dir, "CommonModules/Stock/Ext/Module.bsl", "Procedure P() a^b; \"c$d\"; EndProcedure")
	idx, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	waitReady(t, idx, 30*time.Second)
	handler := NewSearchCodeHandler(idx)
	many := make([]string, 17)
	for i := range many {
		many[i] = fmt.Sprintf("v%d", i)
	}
	marshal := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	for _, tt := range []struct {
		raw                        string
		schemaOK, toolOK, protocol bool
	}{
		{`{"mode":"all_of","terms":["a^b","c$d"]}`, true, true, false},
		{`{"query":"a^b","mode":"exact"}`, true, true, false},
		{`{"query":"abc"}`, true, true, false},
		{`{"query":"a.*b","mode":"regex"}`, true, true, false},
		{`{"query":"abc","mode":"smart"}`, true, true, false},
		{`{"query":"abc","mode":"exact","offset":0}`, true, true, false},
		{`{"query":"abc","mode":"exact","offset":500.0}`, true, true, false},
		{`{"query":"abc","mode":"regex","offset":5e2}`, true, true, false},
		{`{"query":"abc","mode":"exact","offset":-1}`, false, false, false},
		{`{"query":"abc","mode":"exact","offset":1.5}`, false, false, true},
		{`{"query":"abc","mode":"exact","offset":"1"}`, false, false, true},
		{`{"query":"abc","mode":"exact","offset":null}`, false, false, true},
		{`{"query":"abc","mode":"exact","path":"CommonModules/"}`, true, true, false},
		{`{"query":"abc","mode":"exact","path":""}`, false, false, false},
		{`{"query":"abc","mode":"exact","path":null}`, false, false, true},
		{`{"query":"abc","mode":"exact","path":3}`, false, false, true},
		{`{"query":"abc","offset":0}`, false, false, false},
		{`{"query":"abc","mode":"smart","path":"CommonModules/"}`, false, false, false},
		{`{"mode":"all_of","terms":["abc","def"],"offset":0}`, false, false, false},
		{`{"mode":"all_of","terms":["abc","def"],"path":"CommonModules/"}`, false, false, false},
		{`{"query":"abc","mode":"invalid"}`, false, false, false},
		{`{"query":123}`, false, false, true},
		{`{"mode":"all_of","terms":["alpha","beta"],"query":null}`, false, false, false},
		{`{"mode":"all_of","terms":["alpha","beta"],"query":""}`, false, false, false},
		{`{"mode":"all_of"}`, false, false, false},
		{`{"mode":"all_of","terms":null}`, false, false, false},
		{`{"mode":"all_of","terms":"bad"}`, false, false, false},
		{`{"mode":"all_of","terms":["a",null]}`, false, false, false},
		{`{"mode":"all_of","terms":["a",17]}`, false, false, false},
		{`{"mode":"all_of","terms":["a"]}`, false, false, false},
		{`{"mode":"all_of","terms":["a",""]}`, false, false, false},
		{`{"mode":"all_of","terms":["a","  "]}`, true, false, false},
		{`{"mode":"all_of","terms":["a","A"]}`, true, false, false},
		{`{"mode":"all_of","terms":["a","\u2028b"]}`, true, false, false},
		{`{"mode":"all_of","terms":["a","\nb"]}`, true, false, false},
		{`{"query":"abc","terms":null}`, false, false, false},
		{`{"terms":["alpha","beta"]}`, false, false, false},
		{`{"mode":"all_of","terms":` + marshal(many) + `}`, false, false, false},
		{`{"mode":"all_of","terms":` + marshal(many[:16]) + `}`, true, true, false},
		{`{"mode":"all_of","terms":` + marshal([]string{"a", strings.Repeat("Ж", 256)}) + `}`, true, true, false},
		{`{"mode":"all_of","terms":` + marshal([]string{"a", strings.Repeat("Ж", 257)}) + `}`, false, false, false},
	} {
		var args map[string]any
		if err := json.Unmarshal([]byte(tt.raw), &args); err != nil {
			t.Fatal(err)
		}
		if err := resolved.Validate(args); (err == nil) != tt.schemaOK {
			t.Fatalf("schema %s: %v", tt.raw, err)
		}
		res, err := handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: []byte(tt.raw)}})
		if tt.protocol {
			var pe *jsonrpc.Error
			if !errors.As(err, &pe) || pe.Code != -32602 {
				t.Fatalf("protocol %s: %v", tt.raw, err)
			}
			continue
		}
		if err != nil || res == nil || res.IsError == tt.toolOK {
			t.Fatalf("call %s: %+v %v", tt.raw, res, err)
		}
	}
}

func TestSearchAllOfWithoutExtensions(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "CommonModules/Main/Ext/Module.bsl", "Procedure Base() alpha; beta; EndProcedure")
	index, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	waitReady(t, index, 30*time.Second)
	text := searchCodeText(t, index, map[string]any{"mode": "all_of", "terms": []string{"alpha", "beta"}, "namespace": "ext"})
	if !strings.Contains(text, noExtensionModulesMessage) || strings.Contains(text, noModulesForFiltersMessage) || strings.Contains(text, "Ничего не найдено") {
		t.Fatal(text)
	}
}

func TestSearchAllOfFiltersAndPartial(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "CommonModules/Main/Ext/Module.bsl", "Procedure Base() alpha; beta; EndProcedure")
	mkBSL(t, dir, "Расширения/Addon/CommonModules/Extension/Ext/Module.bsl", "Procedure Extension() alpha; EndProcedure")
	idx, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	waitReady(t, idx, 30*time.Second)
	h := NewSearchCodeHandler(idx)
	call := func(raw string) string {
		t.Helper()
		r, err := h(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: []byte(raw)}})
		if err != nil || r.IsError {
			t.Fatalf("%v %+v", err, r)
		}
		return r.Content[0].(*mcp.TextContent).Text
	}
	body := call(`{"mode":"all_of","terms":["alpha","beta"],"category":"CommonModules","module":"Module"}`)
	if !strings.Contains(body, "`Base`") || strings.Contains(body, "`Extension`") {
		t.Fatal(body)
	}
	encoded, _ := json.Marshal(map[string]any{"mode": "all_of", "terms": []string{"alpha", "beta", "```<b>"}, "category": "CommonModule", "module": "Module", "namespace": "ext"})
	body = call(string(encoded))
	if !strings.Contains(body, "`Extension`") || strings.Contains(body, "`Base`") || !strings.Contains(body, "Частичных совпадений: 1") || !strings.Contains(body, inlineCode("```<b>")) || !strings.Contains(body, "Найдено 1 из 3") {
		t.Fatal(body)
	}
	body = call(`{"mode":"all_of","terms":["alpha","beta"],"namespace":"ext","category":"Document"}`)
	if !strings.Contains(body, noModulesForFiltersMessage) || strings.Contains(body, "Ничего не найдено") || !strings.Contains(body, "сверки индекса") {
		t.Fatal(body)
	}
	body = call(`{"mode":"all_of","terms":["absent","missing"],"namespace":"ext","category":"CommonModule"}`)
	if !strings.Contains(body, "Ничего не найдено") || strings.Contains(body, noModulesForFiltersMessage) {
		t.Fatal(body)
	}
}
