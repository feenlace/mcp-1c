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
	} {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tt.tool, Arguments: tt.args})
		if err != nil || !result.IsError {
			t.Fatalf("%s: want a refusal, got %+v, %v", tt.tool, result, err)
		}
		text := result.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(text, ErrOffline.Error()) {
			t.Errorf("%s: the refusal no longer names the mode:\n%s", tt.tool, text)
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
