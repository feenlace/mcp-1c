package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMetadataSummaryIssue79ThroughMCP(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "Documents"), 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"Configuration.xml":    `<MetaDataObject><Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects/></Configuration></MetaDataObject>`,
		"Documents/Orders.xml": `<MetaDataObject xmlns:xr="urn:xr"><Document><Properties><Name>Orders</Name><RegisterRecords><xr:Item>AccumulationRegister.Sales</xr:Item></RegisterRecords></Properties><ChildObjects><Form>ObjectForm</Form><Unknown>One</Unknown><Unknown>Two</Unknown></ChildObjects></Document></MetaDataObject>`,
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	srv := NewWithOptions("test", onec.NewClient("http://must-not-call.invalid", "", ""), nil, Options{SourceRoot: root})
	session, _, cleanup := connectLoggedSession(t, srv, func() {})
	defer cleanup()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "metadata_summary", Arguments: map[string]any{"kind": "object", "object_type": "Document", "name": "Orders"}})
	if err != nil || res.IsError || len(res.Content) != 1 {
		t.Fatalf("tool result: %+v, %v", res, err)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("unexpected result content %T", res.Content[0])
	}
	_, data, ok := strings.Cut(text.Text, "```json\n")
	if !ok {
		t.Fatal("result does not contain JSON")
	}
	data, _, ok = strings.Cut(data, "\n```")
	if !ok {
		t.Fatal("result JSON is not closed")
	}
	var got struct {
		Forms          []string            `json:"forms"`
		ReferenceLists map[string][]string `json:"reference_lists"`
		Warnings       []string            `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(data), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Forms, []string{"ObjectForm"}) || !reflect.DeepEqual(got.ReferenceLists["RegisterRecords"], []string{"AccumulationRegister.Sales"}) || !reflect.DeepEqual(got.Warnings, []string{"unsupported child node: Unknown"}) {
		t.Fatalf("metadata summary result: %+v", got)
	}
}
