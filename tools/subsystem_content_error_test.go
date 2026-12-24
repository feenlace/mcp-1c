package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSubsystemPageErrorContract(t *testing.T) {
	calls := 0
	source := func(context.Context, string, string) (onec.ObjectStructure, bool, error) {
		calls++
		return onec.ObjectStructure{}, true, nil
	}
	handler := NewObjectStructureHandlerWithSource(nil, source)
	invoke := func(typ, field, value string) (*mcp.CallToolResult, error) {
		t.Helper()
		args := fmt.Sprintf(`{"object_type":%q,"object_name":"S",%q:%s}`, typ, field, value)
		return handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "get_object_structure", Arguments: json.RawMessage(args)}})
	}
	for _, field := range []string{"subsystem_content_offset", "subsystem_content_limit"} {
		for _, value := range []string{`"1"`, `true`, `{}`, `1.5`, `1e20`, `null`} {
			r, err := invoke("Subsystem", field, value)
			var e *jsonrpc.Error
			if r != nil || !errors.As(err, &e) || e.Code != jsonrpc.CodeInvalidParams || !strings.Contains(e.Message, field) || goInternals.MatchString(e.Message) {
				t.Errorf("%s=%s: result=%v error=%v", field, value, r, err)
			}
		}
		values := []string{"0", "501"}
		if field == "subsystem_content_offset" {
			values = []string{"-1", "2147483648"}
		}
		for _, value := range values {
			r, err := invoke("Subsystem", field, value)
			if err != nil || r == nil || !r.IsError || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, field) {
				t.Errorf("%s=%s: result=%v error=%v", field, value, r, err)
			}
		}
		r, err := invoke("Document", field, "1")
		if err != nil || r == nil || !r.IsError {
			t.Errorf("Document %s: result=%v error=%v", field, r, err)
		}
	}
	if calls != 0 {
		t.Errorf("source called %d times for invalid inputs", calls)
	}
}

func TestMetadataSubsystemPageErrorContract(t *testing.T) {
	handler := NewMetadataSummaryHandler("")
	invoke := func(kind, objectType, field, value string) (*mcp.CallToolResult, error) {
		t.Helper()
		args := fmt.Sprintf(`{"kind":%q,"object_type":%q,"name":"S",%q:%s}`, kind, objectType, field, value)
		return handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "metadata_summary", Arguments: json.RawMessage(args)}})
	}
	for _, field := range []string{"subsystem_content_offset", "subsystem_content_limit"} {
		for _, value := range []string{`"1"`, `true`, `{}`, `1.5`, `1e20`, `null`} {
			r, err := invoke("subsystem", "", field, value)
			var e *jsonrpc.Error
			if r != nil || !errors.As(err, &e) || e.Code != jsonrpc.CodeInvalidParams || !strings.Contains(e.Message, field) || goInternals.MatchString(e.Message) {
				t.Errorf("%s=%s: result=%v error=%v", field, value, r, err)
			}
		}
		values := []string{"0", "501"}
		if field == "subsystem_content_offset" {
			values = []string{"-1", "2147483648"}
		}
		for _, value := range values {
			r, err := invoke("subsystem", "", field, value)
			if err != nil || r == nil || !r.IsError || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, field) {
				t.Errorf("%s=%s: result=%v error=%v", field, value, r, err)
			}
		}
		r, err := invoke("object", "Document", field, "1")
		if err != nil || r == nil || !r.IsError || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, field) {
			t.Errorf("Document %s: result=%v error=%v", field, r, err)
		}
	}
}
