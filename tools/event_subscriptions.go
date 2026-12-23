package tools

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func FindEventSubscriptionsTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "find_event_subscriptions",
		Title:       "Подписки на события по объекту",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: "Найти в выбранной XML-выгрузке подписки на события объекта. Раскрывает определяемые типы и наборы по виду объекта. Учитывает источники-объекты, наборы записей, менеджеры значений констант и менеджеры объекта. Возвращает событие, обработчик и основания совпадения. При сбое отдельной подписки возможен частичный результат (complete=false, warnings). На выгрузке расширения complete всегда false: подписок основной конфигурации в ней нет. Для проверки полноты используйте complete=true. Индекс кода и подключение к базе не требуются.",
		InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"name":{"type":"string","description":"Имя объекта метаданных в XML. Для перерасчёта РегистрРасчета.Перерасчет."},"object_type":{"type":"string","description":"Вид объекта, например Document, Документ или InformationRegister. Укажите его, если у нескольких объектов одинаковое имя."}},"required":["name"]}`),
	}
}

func NewFindEventSubscriptionsHandler(root string) mcp.ToolHandler {
	return WithToolErrors("Подписки на события не получены", func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var selection dump.EventSubscriptionSelection
		decoder := json.NewDecoder(bytes.NewReader(req.Params.Arguments))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&selection); err != nil {
			return nil, InvalidParams(argumentDecodeError(err))
		}
		result, err := dump.ReadEventSubscriptions(ctx, root, selection)
		if err != nil {
			return nil, err
		}
		data, _ := json.MarshalIndent(result, "", "  ")
		heading := "# Подписки на события по объекту\n\nИсточник: XML-выгрузка.\n\n"
		if !result.Complete {
			heading += "**Внимание: результат неполный.** count учитывает только подтверждённые совпадения. Следуйте рекомендациям из warnings и повторите вызов.\n\n"
		}
		return textResult(heading + "```json\n" + string(data) + "\n```"), nil
	})
}
