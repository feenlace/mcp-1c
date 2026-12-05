package tools

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHandleBSLHelp_Found(t *testing.T) {
	input := BSLHelpInput{Query: "СтрНайти"}
	result, _, err := HandleBSLHelp(context.Background(), nil, input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}
	text := result.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "СтрНайти") {
		t.Fatalf("expected result to contain СтрНайти, got: %s", text)
	}
	if !strings.Contains(text, "StrFind") {
		t.Fatalf("expected result to contain StrFind, got: %s", text)
	}
}

func TestHandleBSLHelp_NotFound(t *testing.T) {
	input := BSLHelpInput{Query: "НесуществующаяФункция"}
	result, _, err := HandleBSLHelp(context.Background(), nil, input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result for not-found case")
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content for not-found case")
	}
	text := result.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "не найдена") {
		t.Fatalf("expected not-found message, got: %s", text)
	}
}

func TestHandleBSLHelp_EnglishQuery(t *testing.T) {
	input := BSLHelpInput{Query: "Format"}
	result, _, err := HandleBSLHelp(context.Background(), nil, input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	text := result.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "Формат") {
		t.Fatalf("expected result to contain Формат, got: %s", text)
	}
}

// TestHandleBSLHelp_QueryAsWritten: a name with spaces or a line break around
// it, decomposed, or with a call's parentheses finds the same function as the
// bare name; an empty query is refused instead of listing the whole reference.
func TestHandleBSLHelp_QueryAsWritten(t *testing.T) {
	text := func(query string) string {
		t.Helper()
		result, _, err := HandleBSLHelp(context.Background(), nil, BSLHelpInput{Query: query})
		if err != nil || result == nil || len(result.Content) == 0 {
			t.Fatalf("query %q: %v %v", query, result, err)
		}
		return result.Content[0].(*mcp.TextContent).Text
	}
	want := text("СтрНайти")
	if !strings.HasPrefix(want, "## СтрНайти / StrFind") {
		t.Fatalf("bare name: %s", want)
	}
	for _, query := range []string{" СтрНайти ", "СтрНайти\n", "СтрНаи\u0306ти", "СтрНайти(", "СтрНайти()", "StrFind(Строка, Подстрока)"} {
		if got := text(query); got != want {
			t.Errorf("query %q: %s", query, got)
		}
	}
	for _, query := range []string{"", "   ", "()"} {
		if got := text(query); strings.Contains(got, "## ") {
			t.Errorf("query %q listed functions: %.80s", query, got)
		}
	}
}

// TestHandleBSLHelp_NamedFunctionFirst: the article of the function the query
// names in full opens the answer, also when the name of an earlier function
// contains that name (Окр in СокрЛП), and every other article follows it in
// the order of the reference.
func TestHandleBSLHelp_NamedFunctionFirst(t *testing.T) {
	heading := regexp.MustCompile(`(?m)^## ([^/
]+) / `)
	for _, tc := range []struct {
		query    string
		articles []string
	}{
		{"Окр", []string{"Окр", "СокрЛП", "СокрЛ", "СокрП"}},
		{"СокрЛ", []string{"СокрЛ", "СокрЛП"}},
		{"Число", []string{"Число", "СтрЧислоВхождений", "СтрЧислоСтрок"}},
		{"Дата", []string{"Дата", "ТекущаяДата", "ТекущаяУниверсальнаяДата"}},
		{"date", []string{"Дата", "ТекущаяДата", "ТекущаяУниверсальнаяДата"}},
		{"Тип(Значение)", []string{"Тип", "ТипЗнч", "ОписаниеТипов", "Справочники.НайтиПоНаименованию", "Справочники.НайтиПоКоду", "Документы.НайтиПоНомеру", "ТипУзлаXML"}},
	} {
		result, _, err := HandleBSLHelp(context.Background(), nil, BSLHelpInput{Query: tc.query})
		if err != nil || result == nil || len(result.Content) == 0 {
			t.Fatalf("query %q: %v %v", tc.query, result, err)
		}
		var got []string
		for _, m := range heading.FindAllStringSubmatch(result.Content[0].(*mcp.TextContent).Text, -1) {
			got = append(got, m[1])
		}
		if !slices.Equal(got, tc.articles) {
			t.Errorf("query %q: the articles are %q, want %q", tc.query, got, tc.articles)
		}
	}
}

func TestBSLHelpTool(t *testing.T) {
	tool := BSLHelpTool()
	if tool.Name != "bsl_syntax_help" {
		t.Fatalf("expected tool name bsl_syntax_help, got %s", tool.Name)
	}
	if tool.Description == "" {
		t.Fatal("expected non-empty description")
	}
}

func TestRegisterBSLHelp(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.0.1"}, nil)
	// Should not panic.
	RegisterBSLHelp(s)
}
