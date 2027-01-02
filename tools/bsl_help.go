package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/feenlace/mcp-1c/bsl"
	"github.com/feenlace/mcp-1c/dump"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// BSLHelpInput is the input schema for the bsl_syntax_help tool.
type BSLHelpInput struct {
	Query string `json:"query" jsonschema:"Название функции на русском или английском, например СтрНайти или StrFind"`
}

const bslHelpToolName = "bsl_syntax_help"

// BSLHelpTool returns the Tool definition for bsl_syntax_help.
func BSLHelpTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "bsl_syntax_help",
		Title:       "Справочник функций языка 1С",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: "200 статей о функциях, методах, свойствах, перечислениях и шаблонах BSL. " +
			"Поиск по русскому или английскому имени. " + bslHelpScope,
	}
}

const bslHelpScope = "В статической подборке часть имён и форм сверена по справке платформы 8.3.27.2130 и 8.5.1.1150. Подборка не подтверждает применимость во всех версиях и контекстах. Формы могут быть сокращёнными. Сверяйте версию и контекст в своём синтакс-помощнике."

// HandleBSLHelp is the handler for the bsl_syntax_help tool.
func HandleBSLHelp(_ context.Context, _ *mcp.CallToolRequest, input BSLHelpInput) (*mcp.CallToolResult, any, error) {
	name := bslHelpName(input.Query)
	if name == "" {
		return textResult("Укажите в query название функции, например СтрНайти или StrFind."), nil, nil
	}
	results := bsl.SearchHelp(name)

	if len(results) == 0 {
		return textResult(fmt.Sprintf("Запись %q не найдена в подборке BSL. Подборка неполная, отсутствие записи не означает отсутствие функции в платформе.", name)), nil, nil
	}

	var sb strings.Builder
	for i, f := range results {
		if i > 0 {
			sb.WriteString("\n---\n\n")
		}
		fmt.Fprintf(&sb, "## %s / %s\n\n", f.Name, f.NameEn)
		fmt.Fprintf(&sb, "**Описание:** %s\n\n", f.Description)
		fmt.Fprintf(&sb, "**Синтаксис:** `%s`\n\n", f.Syntax)
		fmt.Fprintf(&sb, "**Параметры:** %s\n\n", f.Parameters)
		fmt.Fprintf(&sb, "**Возвращает:** %s\n\n", f.ReturnType)
		fmt.Fprintf(&sb, "**Пример:**\n```bsl\n%s\n```\n", f.Example)
	}

	fmt.Fprintf(&sb, "\n%s\n", bslHelpScope)
	return textResult(sb.String()), nil, nil
}

// bslHelpName returns the function name a query asks about, as a caller writes
// it: composed (NFC), without the spaces around it and without a call's
// parentheses ("СтрНайти(", "Count()"), since no function name holds one.
// An empty name would match every function, so the caller refuses it.
func bslHelpName(query string) string {
	name := dump.NFC(query)
	if i := strings.IndexByte(name, '('); i >= 0 {
		name = name[:i]
	}
	return strings.TrimSpace(name)
}

func bslHelpArgumentRejection(args json.RawMessage) string {
	var fields map[string]json.RawMessage
	if len(args) != 0 && (json.Unmarshal(args, &fields) != nil || fields == nil) {
		return `передайте аргументы в виде объекта JSON с полем "query"`
	}
	var unknown string
	hasUnknown := false
	for field := range fields {
		if field != "query" && (!hasUnknown || field < unknown) {
			unknown, hasUnknown = field, true
		}
	}
	if hasUnknown {
		return fmt.Sprintf("неизвестный аргумент %q", unknown)
	}
	query, ok := fields["query"]
	if !ok {
		return `отсутствует обязательный аргумент "query". Укажите название функции, например «СтрНайти».`
	}
	var value *string
	if json.Unmarshal(query, &value) != nil || value == nil {
		return `передайте аргумент "query" строкой, например "СтрНайти"`
	}
	return ""
}

// RegisterBSLHelp registers the bsl_syntax_help tool on the given server.
func RegisterBSLHelp(s *mcp.Server) {
	RegisterTypedTool(s, BSLHelpTool(), HandleBSLHelp)
}
