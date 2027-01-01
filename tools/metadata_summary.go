package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func MetadataSummaryTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "metadata_summary",
		Title:       "Краткая сводка XML метаданных",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: "Сводка XML из --dump. Если он не задан, используется --project-root. База и индекс не нужны. Не читает модули и не строит граф влияния. Ответ с относительным путём и SHA-256 может отличаться от базы.\n" +
			"kind=configuration даёт сведения о конфигурации и object_counts по видам без имён. Для kind=object нужны object_type и name. Для подсистемы задайте name и kind=subsystem либо kind=object с object_type=Subsystem. В properties возможны синоним, комментарий, пояснение и признак «Включать в командный интерфейс». Без параметров страницы content содержит все прямые ссылки.\n" +
			"Имена форм, макетов и команд в forms, templates и commands. Списки ссылок по свойствам XML в reference_lists, дополнительные типы в type_properties. У задач есть addressing_attributes и иногда addressing_dimension, у планов счетов accounting_flags и ext_dimension_accounting_flags, у журналов документов графы columns с источниками references, у регистров расчёта имена перерасчётов recalculations. У граф, реквизитов, табличных частей, реквизитов адресации, измерений, ресурсов и признаков учёта synonym даёт русский или первый непустой перевод, иначе отсутствует. У шрифта в properties возможны Value.faceName, Value.height и Value.bold. HTTPService даёт url_templates с методами и обработчиками, WebService даёт operations с именами процедур.\n" +
			"ExchangePlan читает exchange_content из Ext/Content.xml (metadata, auto_record). ScheduledJob читает schedule из Ext/Schedule.xml. Параметры XML в properties, дневные расписания с их properties в detailed_daily_schedules. Статус partial означает неполные данные.\n" +
			"CommonAttribute даёт common_content лишь при наличии Properties/Content, иначе состав неизвестен. Пустой раздел даёт ok и total=0. В записи есть metadata, use и иногда conditional_separation. Use включает объект, DontUse исключает, при Auto решает AutoUse из properties. При ok и partial total считает прочитанные записи, при unsupported нет items и total.\n" +
			"Для Catalog, ChartOfAccounts, ChartOfCharacteristicTypes и ChartOfCalculationTypes поле predefined содержит элементы, группы, прямых родителей и типы значений ПВХ. При ok и partial total охватывает всё дерево. При partial известны все элементы, часть полей пропущена. В warnings указаны неподдержанные свойства и дочерние узлы с известными именами. Имена сложных свойств реквизитов, измерений, ресурсов и признаков учёта указаны однократно.\n" +
			"Для subsystem_content, exchange_content, common_content и predefined добавляйте к имени _offset (с 0) и _limit (от 1 до 500, по умолчанию 50). Для подсистемы это subsystem_content_offset и subsystem_content_limit. Увеличивайте offset на len(items) до total, для подсистемы на len(content) до subsystem_content_total. При изменении выгрузки, пути или SHA-256 начните сначала. Статус missing означает отсутствие файла, unavailable сообщает о недоступном пути, invalid о повреждённых данных, unsupported о неподдерживаемом формате.",
		InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"kind":{"type":"string","enum":["configuration","object","subsystem"]},"object_type":{"type":"string","description":"Для kind=object возьмите поддерживаемый ключ object_counts из kind=configuration, например Catalog, CommonModule или DefinedType. Подходят множественное число (Catalogs) и русские имена (Справочник, Справочники). Некоторые виды, например Interface, доступны лишь для подсчёта."},"name":{"type":"string","description":"Техническое имя (Заказ или Документ.Заказ). Вид должен совпадать с object_type. Для подсистемы допустим путь Подсистема.Продажи.Заказы. При совпадении по синониму повторите запрос с нужным именем из подсказки."},` + subsystemContentPageSchema + `,"exchange_content_offset":{"type":"integer","minimum":0,"maximum":2147483647,"default":0},"exchange_content_limit":{"type":"integer","minimum":1,"maximum":500,"default":50},"common_content_offset":{"type":"integer","minimum":0,"maximum":2147483647,"default":0},"common_content_limit":{"type":"integer","minimum":1,"maximum":500,"default":50},"predefined_offset":{"type":"integer","minimum":0,"maximum":2147483647,"default":0},"predefined_limit":{"type":"integer","minimum":1,"maximum":500,"default":50}},"required":["kind"]}`),
	}
}
func decodeMetadataSummaryInput(data []byte, known map[string]json.RawMessage, sel *dump.MetadataSelection) error {
	input := struct {
		*dump.MetadataSelection
		SubsystemOffset json.RawMessage `json:"subsystem_content_offset"`
		SubsystemLimit  json.RawMessage `json:"subsystem_content_limit"`
		Offset          json.RawMessage `json:"predefined_offset"`
		ExchangeOffset  json.RawMessage `json:"exchange_content_offset"`
		ExchangeLimit   json.RawMessage `json:"exchange_content_limit"`
		Limit           json.RawMessage `json:"predefined_limit"`
		CommonOffset    json.RawMessage `json:"common_content_offset"`
		CommonLimit     json.RawMessage `json:"common_content_limit"`
	}{MetadataSelection: sel}
	if err := decodeKnownArguments(data, known, &input); err != nil {
		return err
	}
	for _, field := range []struct {
		name string
		raw  json.RawMessage
		dest **int
	}{{"subsystem_content_offset", input.SubsystemOffset, &sel.SubsystemContentOffset}, {"subsystem_content_limit", input.SubsystemLimit, &sel.SubsystemContentLimit}, {"predefined_offset", input.Offset, &sel.PredefinedOffset}, {"predefined_limit", input.Limit, &sel.PredefinedLimit}, {"exchange_content_offset", input.ExchangeOffset, &sel.ExchangeContentOffset}, {"exchange_content_limit", input.ExchangeLimit, &sel.ExchangeContentLimit}, {"common_content_offset", input.CommonOffset, &sel.CommonContentOffset}, {"common_content_limit", input.CommonLimit, &sel.CommonContentLimit}} {
		if field.raw == nil {
			continue
		}
		if bytes.Equal(bytes.TrimSpace(field.raw), []byte("null")) {
			return argumentDecodeError(fmt.Errorf("%s must not be null", field.name))
		}
		var value JSONInteger
		if err := value.unmarshalJSON(field.raw, field.name); err != nil {
			return argumentDecodeError(err)
		}
		n := int(value)
		*field.dest = &n
	}
	return nil
}

func NewMetadataSummaryHandler(root string) mcp.ToolHandler {
	return NewMetadataSummaryHandlerWithSource(func(ctx context.Context, sel dump.MetadataSelection) (dump.MetadataSummary, error) {
		return dump.ReadMetadataSummary(ctx, root, sel)
	})
}

// NewMetadataSummaryHandlerWithSource uses the common metadata contract with a
// caller-selected typed XML reader.
func NewMetadataSummaryHandlerWithSource(read func(context.Context, dump.MetadataSelection) (dump.MetadataSummary, error)) mcp.ToolHandler {
	known := schemaArguments(MetadataSummaryTool())
	return WithToolErrors("Сводка XML метаданных не получена", func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var sel dump.MetadataSelection
		if err := decodeMetadataSummaryInput(req.Params.Arguments, known, &sel); err != nil {
			return nil, InvalidParams(err)
		}
		if sel.Kind == "" {
			return nil, fmt.Errorf("В kind укажите configuration, object или subsystem.")
		}
		summary, err := read(ctx, sel)
		if err != nil {
			return nil, err
		}
		var data string
		if summary.SubsystemContentTotal != nil {
			content := summary.Content
			if content == nil {
				content = []string{}
			}
			data = readableJSON(struct {
				dump.MetadataSummary
				Content []string `json:"content"`
			}{summary, content})
		} else {
			data = readableJSON(summary)
		}
		return textResult("# Сводка XML метаданных\n\nИсточник: XML-выгрузка, без обращения к базе.\n\n```json\n" + data + "\n```"), nil
	})
}
