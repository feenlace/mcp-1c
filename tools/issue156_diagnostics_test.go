package tools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestOnecResponseDiagnostics(t *testing.T) {
	const (
		objectArgs    = `{"object_type":"Catalog","object_name":"Товары"}`
		moduleArgs    = `{"object_type":"CommonModule","object_name":"Общий"}`
		subsystemArgs = `{"object_type":"Subsystem","object_name":"Продажи"}`
		queryArgs     = `{"query":"SELECT 1"}`
		htmlAdvice    = "Вместо JSON могла прийти страница HTML"
		kindAdvice    = "обработчик 1С не поддерживает этот вид"
	)
	for _, tc := range []struct {
		name, tool, args string
		handler          func(*onec.Client) mcp.ToolHandler
		status           int
		body             string
		isError          bool
		want, absent     string
	}{
		{"markup", "get_metadata_tree", "{}", NewMetadataHandler, 200, " \n\t<html>PrivateBody</html>", true, htmlAdvice, "PrivateBody"},
		{"inner angle bracket", "get_metadata_tree", "{}", NewMetadataHandler, 200, `{"data":<html>PrivateBody}`, true, "invalid character '<'", htmlAdvice},
		{"missing unsupported kind", "get_object_structure", moduleArgs, NewObjectStructureHandler, 404, `{"error":"Object not found"}`, true, kindAdvice, ""},
		{"missing known kind", "get_object_structure", objectArgs, NewObjectStructureHandler, 404, `{"error":"Object not found"}`, true, "Object not found", kindAdvice},
		{"different service error", "get_object_structure", moduleArgs, NewObjectStructureHandler, 404, `{"error":"Route not found"}`, true, "Route not found", kindAdvice},
		{"different status", "get_object_structure", moduleArgs, NewObjectStructureHandler, 403, `{"error":"Object not found"}`, true, "Object not found", kindAdvice},
		{"success on a newer service", "get_object_structure", moduleArgs, NewObjectStructureHandler, 200, `{"name":"Общий"}`, false, "Общий", kindAdvice},
		{"null object response", "get_object_structure", objectArgs, NewObjectStructureHandler, 200, `null`, true, "В поле name ожидалось", ""},
		{"null object name", "get_object_structure", objectArgs, NewObjectStructureHandler, 200, `{"name":null}`, true, "В поле name ожидалось", ""},
		{"empty object name", "get_object_structure", objectArgs, NewObjectStructureHandler, 200, `{"name":""}`, true, "В поле name ожидалось", ""},
		{"ambiguous subsystem", "get_object_structure", subsystemArgs, NewObjectStructureHandler, 200, `{"ambiguous":["Подсистема.А","Подсистема.Б"],"warnings":["WarningProbe"]}`, false, "WarningProbe", "Ответ 1С неполный"},
		{"missing valid", "validate_query", queryArgs, NewValidateQueryHandler, 200, `{}`, true, "В поле valid ожидалось", "Запрос содержит ошибки"},
		{"null valid", "validate_query", queryArgs, NewValidateQueryHandler, 200, `{"valid":null}`, true, "В поле valid ожидалось", "Запрос содержит ошибки"},
		{"wrong valid type", "validate_query", queryArgs, NewValidateQueryHandler, 200, `{"valid":"false"}`, true, "а ожидалась", "Ответ 1С неполный"},
		{"valid query", "validate_query", queryArgs, NewValidateQueryHandler, 200, `{"valid":true}`, false, "Запрос корректен", ""},
		{"invalid query", "validate_query", queryArgs, NewValidateQueryHandler, 200, `{"valid":false,"errors":["DiagnosticProbe"]}`, false, "DiagnosticProbe", ""},
		{"invalid query without details", "validate_query", queryArgs, NewValidateQueryHandler, 200, `{"valid":false}`, false, "1С не передала подробности", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			result, err := tc.handler(onec.NewClient(server.URL, "", ""))(t.Context(), &mcp.CallToolRequest{
				Params: &mcp.CallToolParamsRaw{Name: tc.tool, Arguments: json.RawMessage(tc.args)},
			})
			if err != nil {
				t.Fatal(err)
			}
			message := resultText(t, result)
			if result.IsError != tc.isError || !strings.Contains(message, tc.want) ||
				(tc.absent != "" && strings.Contains(message, tc.absent)) {
				t.Fatalf("IsError=%t, want %t; want %q absent %q; response %s", result.IsError, tc.isError, tc.want, tc.absent, message)
			}
		})
	}
}
