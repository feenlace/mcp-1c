package server

import (
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestOfflineRefusalNamesTheDumpAlternative pins that a refusal without a 1C
// connection carries the note the tool gives when the base does not answer. Only
// the advice to connect a base used to come back, while metadata_summary answers
// from the same dump.
func TestOfflineRefusalNamesTheDumpAlternative(t *testing.T) {
	root := t.TempDir()
	mkBSL(t, root, "Configuration.xml", `<MetaDataObject><Configuration><Properties><Name>Demo</Name></Properties><ChildObjects><Catalog>Товары</Catalog></ChildObjects></Configuration></MetaDataObject>`)
	session, cleanup := connectSession(t, NewWithOptions("test", nil, nil, Options{SourceRoot: root, Offline: true}), func() {})
	defer cleanup()

	const object, tree, query = "metadata_summary с kind=object", "metadata_summary с kind=configuration", "По XML-выгрузке проверить запрос нельзя"
	for _, tt := range []struct {
		tool string
		args map[string]any
		want string // "" means the refusal has no note
	}{
		{"get_object_structure", map[string]any{"object_type": "Catalog", "object_name": "Товары"}, object},
		{"get_metadata_tree", map[string]any{}, tree},
		{"get_metadata_tree", map[string]any{"filter": "Справочники"}, tree},
		{"validate_query", map[string]any{"query": "ВЫБРАТЬ 1"}, query},
		{"execute_query", map[string]any{"query": "ВЫБРАТЬ 1"}, ""},
		{"get_configuration_info", map[string]any{}, ""},
		{"get_event_log", map[string]any{}, ""},
		{"analyze_subsystems", map[string]any{"action": "tree"}, ""},
		{"get_storage_structure", map[string]any{"object_type": "Catalog", "object_name": "Товары"}, ""},
		{"count_records", map[string]any{"object_type": "Catalog", "object_name": "Товары"}, ""},
	} {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tt.tool, Arguments: tt.args})
		if err != nil || !result.IsError {
			t.Fatalf("%s: want a refusal, got %+v, %v", tt.tool, result, err)
		}
		text := result.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(text, ErrOffline.Error()) {
			t.Errorf("%s: the refusal no longer names the mode:\n%s", tt.tool, text)
		}
		// The mode already advises to connect a base, the note must not repeat it.
		if got := strings.Count(text, "баз"); got != 1 {
			t.Errorf("%s: the refusal speaks of the base %d times, want once:\n%s", tt.tool, got, text)
		}
		if got := strings.Contains(text, "object_type=Subsystem"); got != (tt.want == object) {
			t.Errorf("%s: the exception for subsystems in the refusal = %v:\n%s", tt.tool, got, text)
		}
		for _, note := range []string{object, tree, query} {
			if got := strings.Contains(text, note); got != (note == tt.want) {
				t.Errorf("%s: note %q in the refusal = %v:\n%s", tt.tool, note, got, text)
			}
		}
	}

	// The advice is one the caller can follow in this very mode.
	summary := callText(t, session, "metadata_summary", map[string]any{"kind": "configuration"})
	if !strings.Contains(summary, `"Catalog": 1`) {
		t.Errorf("metadata_summary did not count the catalog of the dump:\n%s", summary)
	}
}

// TestOfflineRefusalLeadsToTheObject follows the refusal of get_object_structure to
// the answer: the same type and name, passed the way the note says, return the
// attribute and the form of the object.
func TestOfflineRefusalLeadsToTheObject(t *testing.T) {
	root := t.TempDir()
	mkBSL(t, root, "Configuration.xml", `<MetaDataObject><Configuration><Properties><Name>Demo</Name></Properties><ChildObjects><Catalog>Товары</Catalog></ChildObjects></Configuration></MetaDataObject>`)
	mkBSL(t, root, "Catalogs/Товары.xml", `<MetaDataObject><Catalog><Properties><Name>Товары</Name></Properties><ChildObjects><Attribute><Properties><Name>Артикул</Name></Properties></Attribute><Form>ФормаЭлемента</Form></ChildObjects></Catalog></MetaDataObject>`)
	session, cleanup := connectSession(t, NewWithOptions("test", nil, nil, Options{SourceRoot: root, Offline: true}), func() {})
	defer cleanup()

	const objectType, objectName = "Catalog", "Товары"
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_object_structure", Arguments: map[string]any{"object_type": objectType, "object_name": objectName}})
	if err != nil || !result.IsError {
		t.Fatalf("want a refusal, got %+v, %v", result, err)
	}
	text := result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"metadata_summary с kind=object", "Имя из object_name передай в name"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the refusal does not say %q:\n%s", want, text)
		}
	}

	summary := callText(t, session, "metadata_summary", map[string]any{"kind": "object", "object_type": objectType, "name": objectName})
	for _, want := range []string{"Артикул", "ФормаЭлемента"} {
		if !strings.Contains(summary, want) {
			t.Errorf("metadata_summary does not name %s:\n%s", want, summary)
		}
	}
}
