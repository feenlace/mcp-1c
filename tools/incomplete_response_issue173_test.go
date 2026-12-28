package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestIssue173IncompleteResponses(t *testing.T) {
	for _, tc := range []struct {
		name, args, valid string
		handler           func(*onec.Client) mcp.ToolHandler
	}{
		{"query", `{"query":"SELECT 1"}`, `{"columns":[],"rows":[]}`, NewQueryHandler},
		{"events", `{}`, `{"events":[]}`, NewEventLogHandler},
		{"configuration", `{}`, `{"name":"Test"}`, NewConfigurationInfoHandler},
		{"form", `{"object_type":"Document","object_name":"Test"}`, `{"name":"Form"}`, func(c *onec.Client) mcp.ToolHandler { return NewFormStructureHandler(c, "") }},
	} {
		for _, response := range []string{"null", "{}", tc.valid, "", `{"broken":`} {
			t.Run(tc.name+"/"+response, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(response)) }))
				defer server.Close()
				result, err := tc.handler(onec.NewClient(server.URL, "", ""))(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: []byte(tc.args)}})
				if err != nil || result == nil {
					t.Fatalf("handler error: %v", err)
				}
				wantError := response != tc.valid
				if result.IsError != wantError {
					t.Fatalf("response %q: IsError=%v", response, result.IsError)
				}
				if response == "{}" {
					client := onec.NewClient(server.URL, "", "", onec.WithBaseSource(onec.BaseEPF))
					res, err := tc.handler(client)(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: []byte(tc.args)}})
					text := failureText(t, res, err)
					mustContain(t, text, "Повторите вызов")
					mustNotContain(t, text, "HTTP-сервис")
				}
				if response == "" || response == `{"broken":` {
					text := result.Content[0].(*mcp.TextContent).Text
					if !strings.Contains(text, "прокси") {
						t.Fatalf("missing guidance: %s", text)
					}
				}
			})
		}
	}
}

func TestIssue173RejectedFormDoesNotLeakIntoEmptyXMLFallback(t *testing.T) {
	root := t.TempDir()
	dumpWrite(t, root, `<Form/>`, "Documents", "Test", "Forms", "LocalForm", "Ext", "Form.xml")
	for _, response := range []string{
		`{"title":"RejectedTitle","elements":[{"name":"RejectedElement","type":"InputField"}]}`,
		`{"name":"  ","title":"RejectedTitle","elements":[{"name":"RejectedElement","type":"InputField"}]}`,
	} {
		t.Run(response, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(response))
			}))
			defer server.Close()
			handler := NewFormStructureHandler(onec.NewClient(server.URL, "", ""), root)
			text, err := runHandlerText(t, handler, "get_form_structure", map[string]any{
				"object_type": "Document", "object_name": "Test", "form_name": "LocalForm",
			})
			if err != nil {
				t.Fatal(err)
			}
			mustContain(t, text, "# Форма: LocalForm")
			mustNotContain(t, text, "RejectedTitle", "RejectedElement", "1С вернула другую форму", "Форму для ответа выбирает 1С")
		})
	}
}
