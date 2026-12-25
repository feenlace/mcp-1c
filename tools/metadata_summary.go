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
	return &mcp.Tool{Name: "metadata_summary", Title: "Краткая сводка XML метаданных", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}, Description: "Сводка XML-выгрузки без подключения к базе и без индекса кода. Читает --dump, а если он не задан, ищет выгрузку в --project-root. kind=configuration даёт сведения о конфигурации и количество объектов по видам (object_counts) без списка имён. Для состава одного объекта укажи kind=object, поддерживаемый object_type и name. Для подсистемы укажи name и выбери kind=subsystem или kind=object с object_type=Subsystem. В content входят только прямые ссылки выбранной подсистемы. В properties у неё могут быть синоним, комментарий, пояснение и признак «Включать в командный интерфейс». Без параметров страницы возвращается весь доступный состав. Для обоих вариантов запроса подсистемы можно задать subsystem_content_offset (с нуля) или subsystem_content_limit (от 1 до 500, по умолчанию 50). Для продолжения прибавляй длину content к subsystem_content_offset, пока смещение меньше subsystem_content_total. При изменении выгрузки начни сначала. Имена форм, макетов и команд указаны в forms, templates и commands, списки ссылок по именам свойств XML в reference_lists, дополнительные типы в type_properties. Реквизиты адресации задачи указаны в addressing_attributes (addressing_dimension — измерение регистра сведений, если задано), признаки учёта и признаки учёта субконто плана счетов в accounting_flags и ext_dimension_accounting_flags, графы журнала документов с их источниками (references) в columns, имена перерасчётов регистра расчёта в recalculations. У реквизитов объекта и табличных частей, реквизитов адресации, измерений, ресурсов, признаков учёта и табличных частей поле synonym содержит русский синоним или первый непустой перевод. Без синонима поле отсутствует. Для шрифта элемента стиля в properties указаны Value.faceName, Value.height и Value.bold, если они заданы. Для HTTPService возвращаются url_templates с методами и обработчиками, для WebService — operations с именами процедур. Для ExchangePlan возвращается exchange_content из Ext/Content.xml с metadata и auto_record. exchange_content_offset (с нуля) и exchange_content_limit (1–500, по умолчанию 50) задают страницу. При status=ok total содержит число всех записей. При смене пути или SHA-256 начни сначала. missing означает отсутствие файла, unavailable — недоступный путь, invalid — повреждённые данные, unsupported — неподдерживаемый формат. Для ScheduledJob возвращается schedule из Ext/Schedule.xml с теми же статусами: properties содержит параметры расписания под именами из XML, detailed_daily_schedules — вложенные дневные расписания с такими же properties, partial означает, что часть сведений не прочитана. Это расписание из выгрузки, в базе оно может отличаться. Для CommonAttribute поле common_content возвращается только при наличии Properties/Content в XML. Если раздел отсутствует, состав неизвестен. Пустой Content даёт status=ok и total=0. В каждой записи указаны metadata, use и, если задано, conditional_separation. use содержит значение из XML: Use — объект входит в состав, DontUse — исключён, Auto — решает свойство AutoUse из properties. common_content_offset (с нуля) и common_content_limit (1–500, по умолчанию 50) задают страницу. При status=ok или partial поле total содержит число прочитанных записей. partial означает, что часть сведений состава не прочитана. При status=unsupported не прочитана ни одна запись, поля total и items отсутствуют. Для Catalog, ChartOfAccounts, ChartOfCharacteristicTypes и ChartOfCalculationTypes запрос kind=object автоматически возвращает predefined с предопределёнными элементами, группами, непосредственными родителями и типами значений ПВХ. predefined_offset (с нуля) и predefined_limit (1–500, по умолчанию 50) задают страницу. При status=ok или partial total учитывает всё дерево; продолжай с offset + len(items), пока не достигнут total. При смене пути или SHA-256 начни сначала. missing означает отсутствие файла в выгрузке; unavailable — недоступный путь, invalid — повреждённые данные, unsupported — неподдерживаемый формат. partial означает, что известны все элементы, но не все поля. В warnings отмечены неподдержанные сведения, включая нераспознанные сложные свойства и дочерние узлы. Для таких узлов указаны имена, если они известны. Для реквизитов, измерений, ресурсов и признаков учёта каждое имя неподдержанного сложного свойства указано один раз. Возвращает относительный источник и SHA-256, не утверждает соответствие текущей базе. Не читает модули и не строит граф влияния.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"kind":{"type":"string","enum":["configuration","object","subsystem"]},"object_type":{"type":"string","description":"Вид объекта при kind=object: ключ object_counts из ответа на kind=configuration, например Catalog, CommonModule или DefinedType. Подходят только ключи поддерживаемых видов: часть коллекций, например Interface, object_counts только подсчитывает, и объект такого вида не открывается. Принимается и множественное число (Catalogs), и русское название вида (Справочник, Справочники)."},"name":{"type":"string","description":"Техническое имя объекта, например Заказ или Документ.Заказ. Вид в имени должен соответствовать object_type. Для подсистемы можно указать полный путь, например Подсистема.Продажи.Заказы. При совпадении по синониму проверьте предложенные имена и повторите запрос с нужным значением name."},` + subsystemContentPageSchema + `,"exchange_content_offset":{"type":"integer","minimum":0,"maximum":2147483647,"default":0},"exchange_content_limit":{"type":"integer","minimum":1,"maximum":500,"default":50},"common_content_offset":{"type":"integer","minimum":0,"maximum":2147483647,"default":0},"common_content_limit":{"type":"integer","minimum":1,"maximum":500,"default":50},"predefined_offset":{"type":"integer","minimum":0,"maximum":2147483647,"default":0},"predefined_limit":{"type":"integer","minimum":1,"maximum":500,"default":50}},"required":["kind"]}`)}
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
