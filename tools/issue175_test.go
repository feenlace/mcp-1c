package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestIssue175ArgumentNames(t *testing.T) {
	for _, tc := range []struct {
		name, args, want string
		handler          mcp.ToolHandler
	}{
		{"period", `{"period":"x"}`, `аргумент "period" должен быть: объект`, NewRecordCountHandler(nil)},
		{"organization", `{"organization":"x"}`, `аргумент "organization" должен быть: объект`, NewRecordCountHandler(nil)},
		{"reference", `{"organization":{"reference":"x"}}`, `аргумент "organization.reference" должен быть: объект`, NewRecordCountHandler(nil)},
		{"nested", `{"period":{"field":1}}`, `аргумент "period.field"`, NewRecordCountHandler(nil)},
		{"count extra", `{"проба":1}`, `неизвестный аргумент "проба"`, NewRecordCountHandler(nil)},
		{"nested extra", `{"period":{"проба":1}}`, `неизвестный аргумент "period.проба"`, NewRecordCountHandler(nil)},
		{"event extra", `{"проба":1}`, `неизвестный аргумент "проба"`, NewEventLogHandler(nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: []byte(tc.args)}})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}
