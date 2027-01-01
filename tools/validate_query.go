package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type validateQueryInput struct {
	Query string `json:"query"`
}

const validateQuerySourceHint = "Для проверки синтаксиса запроса нужно подключение к базе 1С. " + validateQueryDumpHint

const validateQueryDumpHint = "По XML-выгрузке проверить запрос нельзя."

// ValidateQueryTool returns the MCP tool definition for validate_query.
func ValidateQueryTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "validate_query",
		Title:       "Проверка синтаксиса запроса",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: validateQuerySourceHint + " Проверяет ВЫБРАТЬ/SELECT без выполнения запроса. Если в ответе 1С нет значения true или false в поле valid, результат проверки неизвестен.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"query": {
					"type": "string",
					"description": "Текст запроса на языке 1С. MCP передаёт его для проверки целиком, включая начальные строки комментариев //."
				}
			},
			"required": ["query"]
		}`),
	}
}

// NewValidateQueryHandler returns a ToolHandler that validates a 1C query syntax.
func NewValidateQueryHandler(client *onec.Client) mcp.ToolHandler {
	return WithToolErrors(headingValidateQuery, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input validateQueryInput
		if err := decodeToolArguments(req.Params.Arguments, &input); err != nil {
			return nil, InvalidParams(err)
		}
		if input.Query == "" {
			return nil, fmt.Errorf("Укажите в query текст запроса.")
		}

		body := onec.ValidateQueryRequest{Query: input.Query}
		var result struct {
			Valid  *bool    `json:"valid"`
			Errors []string `json:"errors,omitempty"`
		}
		if err := client.Post(ctx, "/validate-query", body, &result); err != nil {
			return nil, fmt.Errorf("validating query in 1C: %w", err)
		}
		if result.Valid == nil {
			return nil, errors.New("Ответ 1С неполный. В поле valid ожидалось значение true или false. По этому ответу нельзя судить о корректности запроса.")
		}

		return textResult(formatValidateResult(&onec.ValidateQueryResult{Valid: *result.Valid, Errors: result.Errors})), nil
	})
}

func formatValidateResult(r *onec.ValidateQueryResult) string {
	var b strings.Builder

	if r.Valid {
		b.WriteString("## Результат проверки\n\n✅ Запрос корректен.\n")
		return b.String()
	}

	if len(r.Errors) == 0 {
		return "## Результат проверки\n\n❌ Запрос содержит ошибки. 1С не передала подробности.\n"
	}
	b.WriteString("## Результат проверки\n\n❌ Запрос содержит ошибки:\n\n")
	for _, e := range r.Errors {
		fmt.Fprintf(&b, "- %s\n", e)
	}

	return b.String()
}
