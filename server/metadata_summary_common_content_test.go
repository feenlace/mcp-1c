package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMetadataSummaryCommonContentThroughMCP(t *testing.T) {
	root := t.TempDir()
	for path, body := range map[string]string{
		"Configuration.xml":         `<Configuration><Properties><Name>Fixture</Name></Properties></Configuration>`,
		"CommonAttributes/Mark.xml": `<CommonAttribute><Properties><Name>Mark</Name><Content><Item><Metadata>Catalog.Shelves</Metadata><Use>Use</Use></Item><Item><Metadata>Document.Intake</Metadata><Use>DontUse</Use></Item></Content></Properties></CommonAttribute>`,
	} {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	session, _, cleanup := connectLoggedSession(t, NewWithOptions("test", nil, nil, Options{SourceRoot: root}), func() {})
	defer cleanup()
	call := func(args string) (*mcp.CallToolResult, error) {
		return session.CallTool(t.Context(), &mcp.CallToolParams{Name: "metadata_summary", Arguments: json.RawMessage(args)})
	}
	query := `{"kind":"object","object_type":"CommonAttribute","name":"Mark"`
	res, err := call(query + `,"common_content_offset":1,"common_content_limit":1}`)
	if err != nil || res.IsError {
		t.Fatalf("%v %v", res, err)
	}
	_, raw, _ := strings.Cut(res.Content[0].(*mcp.TextContent).Text, "```json\n")
	raw, _, _ = strings.Cut(raw, "\n```")
	var body struct {
		CommonContent struct {
			Status string `json:"status"`
			Total  int    `json:"total"`
			Items  []struct {
				Metadata string `json:"metadata"`
				Use      string `json:"use"`
			} `json:"items"`
		} `json:"common_content"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	if got := body.CommonContent; got.Status != "ok" || got.Total != 2 || len(got.Items) != 1 || got.Items[0].Metadata != "Document.Intake" || got.Items[0].Use != "DontUse" {
		t.Fatalf("%+v", got)
	}
	for _, field := range []string{"common_content_offset", "common_content_limit"} {
		for _, value := range []string{"null", `"1"`, "1.5"} {
			if res, err := call(query + `,"` + field + `":` + value + `}`); err == nil {
				t.Fatalf("accepted %s=%s: %v", field, value, res)
			}
		}
	}
}
