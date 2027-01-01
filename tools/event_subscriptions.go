package tools

import (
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
		InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"name":{"type":"string","description":"Имя объекта метаданных, например ЗаказПокупателя или Документ.ЗаказПокупателя. Для перерасчёта РегистрРасчета.Перерасчет."},"object_type":{"type":"string","description":"Вид объекта, например Document, Документ или InformationRegister. Для короткого имени укажите его, если у нескольких объектов одинаковое имя."}},"required":["name"]}`),
	}
}

func NewFindEventSubscriptionsHandler(root string) mcp.ToolHandler {
	return NewFindEventSubscriptionsHandlerWithSource(func(ctx context.Context, selection dump.EventSubscriptionSelection) (dump.EventSubscriptions, error) {
		return dump.ReadEventSubscriptions(ctx, root, selection)
	})
}

// NewFindEventSubscriptionsHandlerWithSource uses the same tool contract with a
// caller-selected XML source.
func NewFindEventSubscriptionsHandlerWithSource(read func(context.Context, dump.EventSubscriptionSelection) (dump.EventSubscriptions, error)) mcp.ToolHandler {
	known := schemaArguments(FindEventSubscriptionsTool())
	return WithToolErrors("Подписки на события не получены", func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var selection dump.EventSubscriptionSelection
		if err := decodeKnownArguments(req.Params.Arguments, known, &selection); err != nil {
			return nil, InvalidParams(err)
		}
		result, err := read(ctx, selection)
		if err != nil {
			return nil, err
		}
		heading := "# Подписки на события по объекту\n\nИсточник: XML-выгрузка.\n\n"
		if !result.Complete {
			heading += "**Внимание: результат неполный.** count учитывает только подтверждённые совпадения. Следуйте рекомендациям из warnings и повторите вызов.\n\n"
		}
		return textResult(heading + "```json\n" + readableJSON(result) + "\n```"), nil
	})
}
