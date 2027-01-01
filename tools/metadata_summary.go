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
	return &mcp.Tool{Name: "metadata_summary", Title: "Краткая сводка XML метаданных", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}, Description: "Сводка XML-выгрузки без базы и индекса кода. Читает --dump, иначе ищет выгрузку в --project-root. kind=configuration возвращает сведения о конфигурации и object_counts по видам, но без имён объектов. Для состава объекта укажи kind=object, поддерживаемый object_type и name. Для подсистемы укажи name и kind=subsystem либо kind=object с object_type=Subsystem. Content содержит прямые ссылки подсистемы. В properties могут быть её синоним, комментарий, пояснение и признак «Включать в командный интерфейс». Без параметров страницы возвращается весь состав.\n\nДля kind=subsystem и kind=object с object_type=Subsystem доступны subsystem_content_offset и subsystem_content_limit (1–500, по умолчанию 50). Продолжай со смещением offset + len(content), пока оно меньше subsystem_content_total. При изменении выгрузки начни сначала.\n\nСостав и особые данные объекта возвращаются в отдельных полях. forms, templates и commands содержат имена форм, макетов и команд. reference_lists содержит списки ссылок по именам свойств XML, type_properties — дополнительные типы. Для задачи возвращаются addressing_attributes и, если задано, addressing_dimension. Для планов счетов есть accounting_flags и ext_dimension_accounting_flags. columns содержит графы журнала документов и references с их источниками. recalculations содержит имена перерасчётов регистра расчёта. У реквизитов и табличных частей, реквизитов адресации, измерений, ресурсов и признаков учёта поле synonym содержит русский синоним или первый непустой перевод. Без синонима поле отсутствует. Для шрифта элемента стиля properties может содержать Value.faceName, Value.height и Value.bold. Для HTTPService возвращаются url_templates с методами и обработчиками, для WebService — operations с именами процедур.\n\nДля ExchangePlan возвращается exchange_content из Ext/Content.xml с metadata и auto_record. exchange_content_offset и exchange_content_limit задают страницу (1–500, по умолчанию 50). Для ScheduledJob возвращается schedule из Ext/Schedule.xml: properties содержит параметры XML, detailed_daily_schedules — вложенные дневные расписания с properties. partial означает, что прочитаны не все сведения. Расписание может отличаться от базы.\n\nДля CommonAttribute common_content возвращается только при наличии Properties/Content в XML. Если раздела нет, его состав неизвестен. Пустой Content имеет status=ok и total=0. Записи содержат metadata, use и при наличии conditional_separation. use сохраняет XML-значение: Use включает объект, DontUse исключает, Auto передаёт решение свойству AutoUse из properties. common_content_offset и common_content_limit задают страницу (1–500, по умолчанию 50). При status=ok или partial total — число прочитанных записей. partial означает неполные сведения о составе. При status=unsupported записи не читаются, total и items отсутствуют.\n\nДля Catalog, ChartOfAccounts, ChartOfCharacteristicTypes и ChartOfCalculationTypes kind=object автоматически возвращает predefined: предопределённые элементы, группы, непосредственных родителей и типы значений ПВХ. predefined_offset и predefined_limit задают страницу (1–500, по умолчанию 50). При status=ok или partial total считает всё дерево. Продолжай со смещением offset + len(items), пока оно меньше total. partial означает, что все элементы известны, но не все поля. В warnings перечислены неподдержанные сведения, включая сложные свойства и дочерние узлы, с их именами, если они известны. Для реквизитов, измерений, ресурсов и признаков учёта каждое имя неподдержанного сложного свойства указано один раз.\n\nmissing означает отсутствие файла, unavailable — недоступный путь, invalid — повреждённые данные, unsupported — неподдерживаемый формат. Ответ содержит относительный источник и SHA-256, но не подтверждает соответствие текущей базе. При смене пути или SHA-256 начни сначала. Инструмент не читает модули и не строит граф влияния.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"kind":{"type":"string","enum":["configuration","object","subsystem"]},"object_type":{"type":"string","description":"Вид объекта при kind=object: ключ object_counts из ответа на kind=configuration, например Catalog, CommonModule или DefinedType. Подходят только ключи поддерживаемых видов: часть коллекций, например Interface, object_counts только подсчитывает, и объект такого вида не открывается. Принимается и множественное число (Catalogs), и русское название вида (Справочник, Справочники)."},"name":{"type":"string","description":"Техническое имя объекта, например Заказ или Документ.Заказ. Вид в имени должен соответствовать object_type. Для подсистемы можно указать полный путь, например Подсистема.Продажи.Заказы. При совпадении по синониму проверьте предложенные имена и повторите запрос с нужным значением name."},` + subsystemContentPageSchema + `,"exchange_content_offset":{"type":"integer","minimum":0,"maximum":2147483647,"default":0},"exchange_content_limit":{"type":"integer","minimum":1,"maximum":500,"default":50},"common_content_offset":{"type":"integer","minimum":0,"maximum":2147483647,"default":0},"common_content_limit":{"type":"integer","minimum":1,"maximum":500,"default":50},"predefined_offset":{"type":"integer","minimum":0,"maximum":2147483647,"default":0},"predefined_limit":{"type":"integer","minimum":1,"maximum":500,"default":50}},"required":["kind"]}`)}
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
