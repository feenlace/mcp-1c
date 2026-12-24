package prompts

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// promptText renders one prompt with every argument any of them takes.
func promptText(t *testing.T, name string) string {
	t.Helper()
	for _, p := range allPrompts {
		if p.prompt.Name != name {
			continue
		}
		result, err := p.handler(t.Context(), &mcp.GetPromptRequest{Params: &mcp.GetPromptParams{
			Name: name,
			Arguments: map[string]string{
				"object_type": "Catalog", "object_name": "Товары", "document_name": "Заказ",
				"query": "ВЫБРАТЬ 1", "error_text": "Поле не найдено", "description": "Остатки товаров", "task": "Новый реквизит",
			},
		}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return result.Messages[0].Content.(*mcp.TextContent).Text
	}
	t.Fatalf("no prompt %s", name)
	return ""
}

// TestPromptStepsNameWhatWorksWithoutBase pins that a step leading to a tool that
// refuses without a 1C base also says what to do there, as the steps with
// search_code do for a server without --dump.
func TestPromptStepsNameWhatWorksWithoutBase(t *testing.T) {
	for _, name := range []string{"review_module", "write_posting", "explain_config", "analyze_error", "find_duplicates", "explain_object", "optimize_query", "write_report"} {
		steps := 0
		for line := range strings.SplitSeq(promptText(t, name), "\n") {
			if !strings.Contains(line, "get_object_structure") && !strings.Contains(line, "get_metadata_tree") && !strings.Contains(line, "validate_query") {
				continue
			}
			steps++
			if !strings.Contains(line, "Без подключения к базе 1С") {
				t.Errorf("%s: the step does not say what to do without a base: %s", name, line)
			}
		}
		if steps == 0 {
			t.Errorf("%s: no step leads to a tool of the base, so nothing was checked", name)
		}
	}

	// metadata_summary rejects object_name, the argument of get_object_structure.
	object := "metadata_summary с kind=object, object_type и именем объекта в name, если доступна XML-выгрузка"
	tree := "metadata_summary с kind=configuration, если доступна XML-выгрузка"
	for name, wants := range map[string][]string{
		"review_module":   {object},
		"write_posting":   {object, "reference_lists.RegisterRecords", "Если списка нет, запроси имена регистров"},
		"explain_config":  {tree, object, "запроси у пользователя имена объектов", "только то, что есть в ответах"},
		"analyze_error":   {object},
		"find_duplicates": {object},
		"explain_object":  {object, tree},
		"optimize_query":  {object},
		"write_report":    {object},
	} {
		text := promptText(t, name)
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not name %q", name, want)
			}
		}
	}
}

// TestPromptsAskMetadataTreeForWhatItGives pins the order get_metadata_tree works
// in: without filter it counts the objects of each category, with filter it lists
// the objects of one.
func TestPromptsAskMetadataTreeForWhatItGives(t *testing.T) {
	config := promptText(t, "explain_config")
	summary, list := strings.Index(config, "get_metadata_tree без filter"), strings.Index(config, "get_metadata_tree с filter")
	if summary < 0 || list < summary {
		t.Errorf("explain_config must ask for the summary and then for a category:\n%s", config)
	}
	if strings.Contains(config, "полное дерево") {
		t.Errorf("explain_config promises a full tree, which one call does not give:\n%s", config)
	}

	posting := promptText(t, "write_posting")
	for _, category := range []string{"РегистрыНакопления", "РегистрыСведений", "РегистрыБухгалтерии"} {
		if !strings.Contains(posting, category) {
			t.Errorf("write_posting does not name the filter %s", category)
		}
	}
	if object := promptText(t, "explain_object"); !strings.Contains(object, "с filter") {
		t.Errorf("explain_object does not say how to list objects:\n%s", object)
	}
}

// TestAnalyzeErrorChecksTheQueryWithoutRunningIt pins the tool for a failed query.
func TestAnalyzeErrorChecksTheQueryWithoutRunningIt(t *testing.T) {
	text := promptText(t, "analyze_error")
	if !strings.Contains(text, "validate_query") || strings.Contains(text, "execute_query") {
		t.Errorf("analyze_error must check a query with validate_query and not run it:\n%s", text)
	}
}

// TestPromptsAreRenderedWhole is the control over the edited texts: every argument
// is in its place and the steps are numbered in a row.
func TestPromptsAreRenderedWhole(t *testing.T) {
	step := regexp.MustCompile(`(?m)^(\d+)\. `)
	for _, p := range allPrompts {
		name := p.prompt.Name
		text := promptText(t, name)
		if strings.Contains(text, "%!") {
			t.Errorf("%s: the arguments do not match the text:\n%s", name, text)
		}
		_, steps, ok := strings.Cut(text, "Шаги:\n")
		if !ok {
			continue
		}
		for i, m := range step.FindAllStringSubmatch(steps, -1) {
			if m[1] != fmt.Sprint(i+1) {
				t.Errorf("%s: step %s stands where %d is expected", name, m[1], i+1)
			}
		}
	}
}
