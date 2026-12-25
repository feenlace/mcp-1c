package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSubsystemPageInput(t *testing.T) {
	for _, args := range []string{`{"kind":"subsystem","name":"S","subsystem_content_offset":0}`, `{"kind":"subsystem","name":"S","subsystem_content_limit":2}`} {
		var sel dump.MetadataSelection
		if err := decodeMetadataSummaryInput([]byte(args), schemaArguments(MetadataSummaryTool()), &sel); err != nil {
			t.Fatalf("page rejected: %v", err)
		}
	}
}

func TestSubsystemPageTree(t *testing.T) {
	source := func(context.Context, string, string) (onec.ObjectStructure, bool, error) {
		return onec.ObjectStructure{Name: "Root", Content: []string{"R2", "R1"}, Subsystems: []onec.SubsystemNode{{Name: "B", Content: []string{"B2", "B1"}}, {Name: "A", Content: []string{"A2", "A1"}, Subsystems: []onec.SubsystemNode{{Name: "C", Content: []string{"C1"}}}}}}, true, nil
	}
	h := NewObjectStructureHandlerWithSource(nil, source)
	call := func(args string) string {
		t.Helper()
		r, e := h(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "get_object_structure", Arguments: json.RawMessage(args)}})
		if e != nil || r.IsError {
			t.Fatalf("call: %v %#v", e, r)
		}
		return r.Content[0].(*mcp.TextContent).Text
	}
	full := call(`{"object_type":"Subsystem","object_name":"Root"}`)
	for _, x := range []string{"R1", "R2", "A1", "A2", "B1", "B2", "C1"} {
		if !strings.Contains(full, x) {
			t.Fatalf("full missing %s", x)
		}
	}
	page := call(`{"object_type":"Subsystem","object_name":"Root","subsystem_content_offset":2,"subsystem_content_limit":2}`)
	for _, x := range []string{"A1", "A2"} {
		if !strings.Contains(page, x) {
			t.Errorf("page missing %s", x)
		}
	}
	for _, x := range []string{"R1", "R2", "B1", "B2", "C1"} {
		if strings.Contains(page, x) {
			t.Errorf("page contains %s", x)
		}
	}
	for _, x := range []string{"**A**", "**B**", "**C**"} {
		if !strings.Contains(page, x) {
			t.Errorf("tree missing %s", x)
		}
	}
}

func TestSubsystemPageBoundariesAndInput(t *testing.T) {
	for _, tc := range []struct {
		offset, limit string
		ok            bool
	}{
		{"0", "", true}, {"", "500", true}, {"2147483647", "1", true}, {"0.0", "1e0", true},
		{"-1", "1", false}, {"2147483648", "1", false}, {"0", "0", false}, {"0", "501", false}, {"null", "1", false}, {"0", "1.5", false}, {`"0"`, "1", false},
	} {
		var offset, limit json.RawMessage
		if tc.offset != "" {
			offset = json.RawMessage(tc.offset)
		}
		if tc.limit != "" {
			limit = json.RawMessage(tc.limit)
		}
		_, err := parseSubsystemPage(offset, limit, "Subsystem")
		if (err == nil) != tc.ok {
			t.Errorf("offset=%s limit=%s err=%v", tc.offset, tc.limit, err)
		}
	}
	if _, err := parseSubsystemPage(json.RawMessage("0"), nil, "Document"); err == nil {
		t.Error("page accepted for Document")
	}
}

func TestSubsystemPagePreservesInputAndOccurrences(t *testing.T) {
	obj := onec.ObjectStructure{Content: []string{"z", "same"}, Subsystems: []onec.SubsystemNode{{Name: "B", Content: []string{"same"}}, {Name: "A", Content: []string{"same", "a"}}}}
	before, _ := json.Marshal(obj)
	var got []string
	for offset := 0; offset < 5; offset += 2 {
		page, info := pageSubsystemObject(&obj, subsystemContentPage{Offset: offset, Limit: 2})
		if info.Total != 5 || info.Shown != min(2, 5-offset) {
			t.Fatalf("page info: %+v", info)
		}
		got = append(got, page.Content...)
		for _, node := range page.Subsystems {
			got = append(got, node.Content...)
		}
	}
	if strings.Join(got, ",") != "same,z,a,same,same" {
		t.Fatalf("all pages: %v", got)
	}
	after, _ := json.Marshal(obj)
	if string(before) != string(after) {
		t.Fatal("source object mutated")
	}
	_, info := pageSubsystemObject(&obj, subsystemContentPage{Offset: 2147483647, Limit: 500})
	if info.Total != 5 || info.Shown != 0 {
		t.Fatalf("past end: %+v", info)
	}
}
