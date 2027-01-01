package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestToolsWithoutArgumentsRefuseAnUnknownOne: a tool that takes no arguments names
// the one it was given, in the schema and in the handler alike, and does no work.
func TestToolsWithoutArgumentsRefuseAnUnknownOne(t *testing.T) {
	worked := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		worked = true
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"Демо","version":"1.0"}`))
	}))
	defer srv.Close()
	client := onec.NewClient(srv.URL, "", "")
	reload := func(context.Context) (dump.ReloadReport, error) {
		worked = true
		return dump.ReloadReport{}, nil
	}
	for _, tc := range []struct {
		tool    *mcp.Tool
		handler mcp.ToolHandler
	}{
		{ConfigurationInfoTool(), NewConfigurationInfoHandler(client)},
		{EnvironmentPassportTool(), NewEnvironmentPassportHandler(client, PassportContext{Mode: ModeLive})},
		{ReloadDumpTool(), NewObservedReloadDumpHandler(oneModuleIndex(t), reload)},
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
			if resolved.Validate(map[string]any{"path": "x"}) == nil {
				t.Error("the schema accepts an unknown argument")
			}
			worked = false
			if got, want := refusedArgument(t, tc.handler, `{"path":"x"}`), `неизвестный аргумент "path"`; got != want {
				t.Errorf("got %q, want %q", got, want)
			}
			if worked {
				t.Error("the work was done before the arguments were checked")
			}
			for _, args := range []string{``, `{}`, `null`} {
				if got := refusedArgument(t, tc.handler, args); got != "" {
					t.Errorf("%q is refused: %s", args, got)
				}
			}
		})
	}
}
