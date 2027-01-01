package tools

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

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestToolsWithoutArgumentsRefuseAnUnknownOne(t *testing.T) {
	var requests, passports, reloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"Демо","version":"1.0"}`))
	}))
	defer srv.Close()
	client := onec.NewClient(srv.URL, "", "")
	reload := func(context.Context) (dump.ReloadReport, error) {
		reloads.Add(1)
		return dump.ReloadReport{}, nil
	}
	observe := func(context.Context, *mcp.CallToolRequest, *onec.Client, EnvironmentPassport) {
		passports.Add(1)
	}
	for _, tc := range []struct {
		tool      *mcp.Tool
		handler   mcp.ToolHandler
		text      string
		requests  int32
		passports int32
		reloads   int32
	}{
		{ConfigurationInfoTool(), NewConfigurationInfoHandler(client), "Демо", 1, 0, 0},
		{EnvironmentPassportTool(), NewObservedEnvironmentPassportHandler(client, PassportContext{Mode: ModeLive}, observe), "# Паспорт среды", 2, 1, 0},
		{ReloadDumpTool(), NewObservedReloadDumpHandler(oneModuleIndex(t), reload), "Выгрузка не изменилась", 0, 0, 1},
	} {
		t.Run(tc.tool.Name, func(t *testing.T) {
			var schema jsonschema.Schema
			if err := json.Unmarshal(tc.tool.InputSchema.(json.RawMessage), &schema); err != nil {
				t.Fatal(err)
			}
			resolved, err := schema.Resolve(nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"path", "проба"} {
				args := map[string]any{name: "x"}
				if resolved.Validate(args) == nil {
					t.Errorf("the schema accepts %q", name)
				}
				raw, err := json.Marshal(args)
				if err != nil {
					t.Fatal(err)
				}
				if got, want := refusedArgument(t, tc.handler, string(raw)), fmt.Sprintf("неизвестный аргумент %q", name); got != want {
					t.Errorf("got %q, want %q", got, want)
				}
			}
			_, _, err = callTool(t, tc.handler, `[]`)
			var wire *jsonrpc.Error
			if !errors.As(err, &wire) || wire.Code != jsonrpc.CodeInvalidParams {
				t.Errorf("non-object arguments returned %v, want InvalidParams", err)
			}
			if got := [3]int32{requests.Swap(0), passports.Swap(0), reloads.Swap(0)}; got != [3]int32{} {
				t.Errorf("refused call did work (HTTP, passport, reload): %v", got)
			}

			noRequest, err := tc.handler(t.Context(), nil)
			if err != nil || noRequest == nil || noRequest.IsError || len(noRequest.Content) == 0 {
				t.Fatalf("nil request failed: %+v, %v", noRequest, err)
			}
			want := [3]int32{tc.requests, tc.passports, tc.reloads}
			if got := [3]int32{requests.Swap(0), passports.Swap(0), reloads.Swap(0)}; got != want {
				t.Errorf("nil request did work (HTTP, passport, reload): %v, want %v", got, want)
			}
			for _, args := range []string{``, `{}`, `null`} {
				text, failed, err := callTool(t, tc.handler, args)
				if err != nil || failed || !strings.Contains(text, tc.text) {
					t.Errorf("%q: %q, isError=%t, %v", args, text, failed, err)
				}
				if got := [3]int32{requests.Swap(0), passports.Swap(0), reloads.Swap(0)}; got != want {
					t.Errorf("%q did work (HTTP, passport, reload): %v, want %v", args, got, want)
				}
			}
		})
	}
}
