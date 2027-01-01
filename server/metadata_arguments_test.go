package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestIntegration_UnknownMetadataAndQueryArguments(t *testing.T) {
	var connections atomic.Int32
	srv := NewWithOptions("test", nil, nil, Options{
		LiveConnection: func(ctx context.Context) (context.Context, *onec.Client, string, error) {
			connections.Add(1)
			return ctx, nil, "", errors.New("connection unavailable")
		},
	})
	session, cleanup := connectSession(t, srv, func() {})
	defer cleanup()
	for _, tc := range []struct{ tool, args, unknown string }{
		{"analyze_subsystems", `{"action":"orphans","type":"Document"}`, "type"},
		{"get_form_structure", `{"object_type":"Document","object_name":"Заказ","form":"Список"}`, "form"},
		{"get_configuration_info", `{"path":"other"}`, "path"},
		{"environment_passport", `{"проба":1}`, "проба"},
		{"get_metadata_tree", `{"filtr":"Справочники"}`, "filtr"},
		{"get_object_structure", `{"object_type":"Document","object_name":"Заказ","name":"Другой"}`, "name"},
		{"get_storage_structure", `{"object_type":"Document","object_name":"Заказ","name":"Другой"}`, "name"},
		{"execute_query", `{"query":"SELECT 1","limt":1}`, "limt"},
		{"validate_query", `{"query":"SELECT 1","text":"SELECT 2"}`, "text"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			got, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: json.RawMessage(tc.args)})
			var wire *jsonrpc.Error
			want := fmt.Sprintf("неизвестный аргумент %q", tc.unknown)
			if !errors.As(err, &wire) || wire.Code != jsonrpc.CodeInvalidParams || wire.Message != want {
				t.Errorf("expected -32602 with %q, got %+v, %v", want, got, err)
			}
		})
	}
	if got := connections.Load(); got != 0 {
		t.Errorf("selected a live connection %d times for invalid arguments", got)
	}
}

func TestIntegration_UnknownQueryArgumentWithoutPreflight(t *testing.T) {
	session, cleanup := connectSession(t, New("test", nil, nil), func() {})
	defer cleanup()
	const key = "лишний\"\nключ"
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "execute_query",
		Arguments: map[string]any{"query": "SELECT 1", key: true},
	})
	var wire *jsonrpc.Error
	want := fmt.Sprintf("неизвестный аргумент %q", key)
	if !errors.As(err, &wire) || wire.Code != jsonrpc.CodeInvalidParams || wire.Message != want {
		t.Fatalf("expected -32602 with %q, got %+v, %v", want, result, err)
	}
}

func TestIntegration_MetadataFilterAliases(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Справочники":["DemoПрисоединенныеФайлы"],"РегистрыСведений":[],"Документы":["Продажа"],"Document":["Exact"],"Другие":["Unknown"],"warnings":["skipped"]}`))
	}))
	srv := New("test", onec.NewClient(mock.URL, "", ""), nil)
	session, cleanup := connectSession(t, srv, mock.Close)
	defer cleanup()
	call := func(args any) string {
		t.Helper()
		got, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_metadata_tree", Arguments: args})
		if err != nil || got.IsError {
			t.Fatalf("get_metadata_tree %v: %+v, %v", args, got, err)
		}
		return got.Content[0].(*mcp.TextContent).Text
	}
	for _, tc := range []struct{ filter, marker string }{
		{"Catalog", "после исключения"},
		{"Справочник", "после исключения"},
		{"Регистры сведений", "список объектов пуст"},
		{"Document", "Exact"},
		{"Documents", "в ответе 1С нет"},
		{"Другие", "Unknown"},
		{"другие", "в ответе 1С нет"},
	} {
		t.Run(tc.filter, func(t *testing.T) {
			got := call(map[string]string{"Filter": tc.filter})
			if !strings.Contains(got, tc.marker) || !strings.Contains(got, "skipped") {
				t.Errorf("missing %q or metadata diagnostics in %s", tc.marker, got)
			}
		})
	}
	if got, want := call(nil), call(map[string]string{}); got != want {
		t.Fatalf("omitting metadata arguments changed the result: %q, want %q", got, want)
	}
}

func TestIntegration_QualifiedMetadataObjectNames(t *testing.T) {
	root := t.TempDir()
	mkBSL(t, root, "Configuration.xml", `<Configuration><Properties><Name>Fixture</Name></Properties></Configuration>`)
	mkBSL(t, root, "Documents/Заказ.xml", `<Document><Properties><Name>Заказ</Name></Properties></Document>`)
	mkBSL(t, root, "Documents/Заказ/Forms/Список/Ext/Form.xml", `<Form><ChildItems><InputField name="Marker"/></ChildItems></Form>`)
	mkBSL(t, root, "Documents/Document.Legacy/Forms/Список/Ext/Form.xml", `<Form><ChildItems><InputField name="Legacy"/></ChildItems></Form>`)
	mkBSL(t, root, "Documents/Legacy/Forms/Список/Ext/Form.xml", `<Form><ChildItems><InputField name="Other"/></ChildItems></Form>`)
	mkBSL(t, root, "CommonForms/Общая/Ext/Form.xml", `<Form><ChildItems><InputField name="Common"/></ChildItems></Form>`)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/object/Document/Заказ":
			_, _ = w.Write([]byte(`{"name":"Заказ"}`))
		case "/form/Document/Заказ":
			_, _ = w.Write([]byte(`{"name":"Форма","title":"Заголовок"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Object not found"}`))
		}
	}))
	client := onec.NewClient(mock.URL, "", "")
	srv := NewWithOptions("test", client, nil, Options{
		AcquireDump: func(ctx context.Context) (context.Context, DumpSource, func()) {
			return ctx, DumpSource{Root: root, MetadataRoot: root}, func() {}
		},
	})
	session, cleanup := connectSession(t, srv, mock.Close)
	defer cleanup()
	for _, tc := range []struct{ tool, kind, property, name, extra, marker string }{
		{"metadata_summary", "Document", "name", "Документ.Заказ", `,"kind":"object"`, `Documents/Заказ.xml`},
		{"get_object_structure", "Документы", "object_name", "Documents.Заказ", "", "Заказ"},
		{"get_form_structure", "Document", "object_name", "Документ.Заказ", `,"form_name":"Список"`, "Marker"},
		{"get_form_structure", "CommonForm", "object_name", "ОбщаяФорма.Общая", "", "Common"},
		{"get_form_structure", "Document", "object_name", "Document.Legacy", `,"form_name":"Список"`, "Legacy"},
	} {
		t.Run(tc.tool+"/"+tc.name, func(t *testing.T) {
			args := fmt.Sprintf(`{"object_type":%q,%q:%q%s}`, tc.kind, tc.property, tc.name, tc.extra)
			got, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: json.RawMessage(args)})
			if err != nil || got.IsError || !strings.Contains(got.Content[0].(*mcp.TextContent).Text, tc.marker) {
				t.Fatalf("expected %q, got %+v, %v", tc.marker, got, err)
			}
		})
	}
}
