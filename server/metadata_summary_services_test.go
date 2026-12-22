package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMetadataSummaryServiceChildrenThroughMCP(t *testing.T) {
	root := t.TempDir()
	for path, body := range map[string]string{
		"Configuration.xml":       `<Configuration><Properties><Name>Demo</Name></Properties></Configuration>`,
		"HTTPServices/Prices.xml": `<HTTPService><Properties><Name>Prices</Name></Properties><ChildObjects><URLTemplate><Properties><Name>Item</Name><Template>/goods/{ID}</Template></Properties><ChildObjects><Method><Properties><Name>GET</Name><HTTPMethod>GET</HTTPMethod><Handler>GetPrice</Handler></Properties></Method></ChildObjects></URLTemplate></ChildObjects></HTTPService>`,
		"WebServices/Stock.xml":   `<WebService><Properties><Name>Stock</Name></Properties><ChildObjects><Operation><Properties><Name>One</Name><ProcedureName>DoOne</ProcedureName></Properties></Operation></ChildObjects></WebService>`,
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
	for _, tc := range []struct{ kind, name, expected string }{{"HTTPService", "Prices", `"handler": "GetPrice"`}, {"WebService", "Stock", `"procedure": "DoOne"`}} {
		args, _ := json.Marshal(map[string]string{"kind": "object", "object_type": tc.kind, "name": tc.name})
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "metadata_summary", Arguments: json.RawMessage(args)})
		if err != nil || res == nil || res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, tc.expected) {
			t.Fatalf("%s: %v %v", tc.kind, res, err)
		}
	}
}
