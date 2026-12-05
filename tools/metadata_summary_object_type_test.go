package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestMetadataSummaryObjectTypeDescriptionMatchesTheTool holds the tool to what
// the description of object_type tells a model: a key of object_counts selects
// an object of that kind, and so does every spelling the text gives as an
// example.
func TestMetadataSummaryObjectTypeDescriptionMatchesTheTool(t *testing.T) {
	raw, ok := MetadataSummaryTool().InputSchema.(json.RawMessage)
	if !ok {
		t.Fatalf("InputSchema type = %T, want json.RawMessage", MetadataSummaryTool().InputSchema)
	}
	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	text := schema.Properties["object_type"].Description
	if !strings.Contains(text, "object_counts") {
		t.Fatalf("the description of object_type no longer sends a model to object_counts: %q", text)
	}

	// The spellings the text gives, each with the object it has to select: the
	// capitalised Latin words and the items in parentheses.
	want := map[string]string{
		"Catalog":      "Catalogs/Объект.xml",
		"Catalogs":     "Catalogs/Объект.xml",
		"Справочник":   "Catalogs/Объект.xml",
		"Справочники":  "Catalogs/Объект.xml",
		"CommonModule": "CommonModules/Объект.xml",
		"DefinedType":  "DefinedTypes/Объект.xml",
	}
	given := map[string]bool{}
	for _, word := range regexp.MustCompile(`\b[A-Z][A-Za-z]+\b`).FindAllString(text, -1) {
		given[word] = true
	}
	for _, group := range regexp.MustCompile(`\(([^)]*)\)`).FindAllStringSubmatch(text, -1) {
		for _, item := range strings.Split(group[1], ", ") {
			given[item] = true
		}
	}
	var examples []string
	for spelling := range given {
		examples = append(examples, spelling)
		if want[spelling] == "" {
			t.Errorf("the description gives the spelling %q and this test does not check it", spelling)
		}
	}
	sort.Strings(examples)
	if len(given) != len(want) {
		t.Errorf("the description gives the spellings %v, this test checks %d", examples, len(want))
	}

	root := t.TempDir()
	write := func(rel, data string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("Configuration.xml", `<MetaDataObject><Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects><Catalog>Объект</Catalog><CommonModule>Объект</CommonModule><DefinedType>Объект</DefinedType></ChildObjects></Configuration></MetaDataObject>`)
	for dir, element := range map[string]string{"Catalogs": "Catalog", "CommonModules": "CommonModule", "DefinedTypes": "DefinedType"} {
		write(dir+"/Объект.xml", "<MetaDataObject><"+element+"><Properties><Name>Объект</Name></Properties><ChildObjects/></"+element+"></MetaDataObject>")
	}
	call := func(selection dump.MetadataSelection) (dump.MetadataSummary, string) {
		t.Helper()
		args, err := json.Marshal(selection)
		if err != nil {
			t.Fatal(err)
		}
		res, err := NewMetadataSummaryHandler(root)(context.Background(), &mcp.CallToolRequest{
			Params: &mcp.CallToolParamsRaw{Name: "metadata_summary", Arguments: args},
		})
		if err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		answer := resultText(t, res)
		var summary dump.MetadataSummary
		if res.IsError {
			return summary, answer
		}
		_, body, _ := strings.Cut(answer, "```json\n")
		body, _, _ = strings.Cut(body, "\n```")
		if err := json.Unmarshal([]byte(body), &summary); err != nil {
			t.Fatalf("%s: the answer carries no summary: %v\n%s", args, err, answer)
		}
		return summary, ""
	}

	conf, refusal := call(dump.MetadataSelection{Kind: "configuration"})
	if refusal != "" || len(conf.ObjectCounts) != 3 {
		t.Fatalf("object_counts = %v, the fixture declares three kinds: %s", conf.ObjectCounts, refusal)
	}
	for kind := range conf.ObjectCounts {
		if got, refusal := call(dump.MetadataSelection{Kind: "object", ObjectType: kind, Name: "Объект"}); refusal != "" || got.Name != "Объект" {
			t.Errorf("the key %q of object_counts does not select an object: %s", kind, refusal)
		}
	}
	for _, spelling := range examples {
		got, refusal := call(dump.MetadataSelection{Kind: "object", ObjectType: spelling, Name: "Объект"})
		if refusal != "" || len(got.Sources) != 1 || got.Sources[0].Path != want[spelling] {
			t.Errorf("object_type %q from the description read %+v, want %s: %s", spelling, got.Sources, want[spelling], refusal)
		}
	}
}
