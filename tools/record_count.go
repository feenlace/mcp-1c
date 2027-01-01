package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func RecordCountTool() *mcp.Tool {
	return &mcp.Tool{Name: "count_records", Title: "Количество доступных записей", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}, Description: "Посчитать записи выбранного Catalog или Document, доступные текущему пользователю. Не выгружает данные. В period.field укажите имя поля даты. Границы period.start и period.end задайте в формате YYYY-MM-DDTHH:MM:SS по времени базы без часового пояса. Начало входит в период, конец исключается. Для отбора по организации получите ссылку на элемент справочника через execute_query с include_references=true по HTTP или через совместимую внешнюю обработку EPF. Передайте reference целиком в organization.reference, если этот справочник допустим для поля organization.field. Произвольные запросы, поля-выражения и расширенная платная статистика не поддерживаются.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"object_type":{"type":"string","enum":["Catalog","Document"]},"object_name":{"type":"string","description":"Техническое имя без префикса вида, например Товары для object_type=Catalog."},"period":{"type":"object","additionalProperties":false,"properties":{"field":{"type":"string"},"start":{"type":"string"},"end":{"type":"string"}},"required":["field","start","end"]},"organization":{"type":"object","additionalProperties":false,"properties":{"field":{"type":"string"},"reference":{"type":"object","additionalProperties":false,"properties":{"catalog_name":{"type":"string"},"uuid":{"type":"string"}},"required":["catalog_name","uuid"]}},"required":["field","reference"]}},"required":["object_type","object_name"]}`)}
}
func NewRecordCountHandler(client *onec.Client) mcp.ToolHandler {
	return NewRecordCountHandlerWithErrorMapper(client, nil)
}

// NewRecordCountHandlerWithErrorMapper can translate a typed live error before
// the common MCP error wrapper renders it.
func NewRecordCountHandlerWithErrorMapper(client *onec.Client, mapError func(error) error) mcp.ToolHandler {
	if mapError == nil {
		mapError = countRecordsError
	}
	return WithToolErrors("Количество доступных записей не получено", func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input onec.RecordCountRequest
		if err := json.Unmarshal(req.Params.Arguments, &input); err != nil {
			return nil, InvalidParams(argumentDecodeError(err))
		}
		// Metadata names go to 1C composed, as the other tools send them: a name
		// typed with a decomposed «й» is not an identifier to the check before /count.
		input.ObjectName = dump.NFC(input.ObjectName)
		if input.Period != nil {
			input.Period.Field = dump.NFC(input.Period.Field)
		}
		if input.Organization != nil {
			input.Organization.Field = dump.NFC(input.Organization.Field)
			input.Organization.Reference.CatalogName = dump.NFC(input.Organization.Reference.CatalogName)
		}
		result, err := client.CountRecords(ctx, input)
		if err != nil {
			return nil, mapError(err)
		}
		return textResult(FormatRecordCount(result)), nil
	})
}
func countRecordsError(err error) error {
	var status *onec.StatusError
	if errors.As(err, &status) && ((status.StatusCode == 404 && status.BodyKind == onec.BodyKindForeign) || status.StatusCode == 405 || status.StatusCode == 501) {
		err = fmt.Errorf("POST /count недоступен (HTTP %d). Проверьте публикацию MCPService и наличие обработчика /count. Обновите расширение командой mcp-1c --install с путём своей базы и учётными данными установки; затем повторите вызов", status.StatusCode)
	}
	return err
}

func FormatRecordCount(result *onec.RecordCountResult) string {
	return fmt.Sprintf("# Количество доступных записей\n\nРезультат текущей сессии 1С. Период полуоткрытый; лимит возвращаемых строк не ограничивает сканирование COUNT.\n\n```json\n%s\n```", readableJSON(result))
}
