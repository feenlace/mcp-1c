package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMetadataSummaryExchangeContentThroughMCP(t *testing.T) {
	root := t.TempDir()
	for path, body := range map[string]string{
		"Configuration.xml":                   `<Configuration><Properties><Name>Fixture</Name></Properties></Configuration>`,
		"ExchangePlans/Shops.xml":             `<ExchangePlan><Properties><Name>Shops</Name></Properties></ExchangePlan>`,
		"ExchangePlans/Shops/Ext/Content.xml": `<ExchangePlanContent xmlns="http://v8.1c.ru/8.3/xcf/extrnprops"><Item><Metadata>Catalog.Goods</Metadata><AutoRecord>Deny</AutoRecord></Item><Item><Metadata>Document.Order</Metadata><AutoRecord>Allow</AutoRecord></Item></ExchangePlanContent>`,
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
	query := `{"kind":"object","object_type":"ExchangePlan","name":"Shops"`
	res, err := call(query + `,"exchange_content_offset":1,"exchange_content_limit":1}`)
	if err != nil || res.IsError {
		t.Fatalf("%v %v", res, err)
	}
	_, raw, _ := strings.Cut(res.Content[0].(*mcp.TextContent).Text, "```json\n")
	raw, _, _ = strings.Cut(raw, "\n```")
	var body struct {
		ExchangeContent struct {
			Status string `json:"status"`
			Total  int    `json:"total"`
			Items  []struct {
				Metadata   string `json:"metadata"`
				AutoRecord string `json:"auto_record"`
			} `json:"items"`
		} `json:"exchange_content"`
		Sources []struct {
			SHA256 string `json:"sha256"`
		} `json:"sources"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	if body.ExchangeContent.Status != "ok" || body.ExchangeContent.Total != 2 || len(body.ExchangeContent.Items) != 1 || body.ExchangeContent.Items[0].Metadata != "Document.Order" || body.ExchangeContent.Items[0].AutoRecord != "Allow" || len(body.Sources) != 2 || body.Sources[1].SHA256 == "" {
		t.Fatalf("%+v", body)
	}
	for _, field := range []string{"exchange_content_offset", "exchange_content_limit"} {
		for _, value := range []string{"null", `"1"`, "1.5"} {
			if res, err := call(query + `,"` + field + `":` + value + `}`); err == nil {
				t.Fatalf("accepted %s=%s: %v", field, value, res)
			}
		}
	}
	for _, args := range []string{query + `,"exchange_content_offset":-1}`, query + `,"exchange_content_limit":501}`, `{"kind":"configuration","exchange_content_limit":1}`} {
		res, err := call(args)
		if err != nil || !res.IsError {
			t.Fatalf("accepted %s: %v %v", args, res, err)
		}
	}
}
