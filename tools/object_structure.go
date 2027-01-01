package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/epf"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const objectSourceHint = "Для чтения структуры нужна база 1С, кроме случая, когда указан --dump и object_type=Subsystem. Тогда подсистема читается из XML. " + objectDumpHint

const objectDumpHint = "Если доступна XML-выгрузка через --dump или --project-root, для сводки по объекту вызови metadata_summary с kind=object и поддерживаемым object_type, например CommonModule. Имя из object_name передай в name."

const objectStructureKinds = "Catalog, Document, Enum, InformationRegister, AccumulationRegister, AccountingRegister, CalculationRegister, ChartOfAccounts, ChartOfCharacteristicTypes, ChartOfCalculationTypes, ExchangePlan, BusinessProcess, Task, DataProcessor, Report, DefinedType, Subsystem"

const remedyEPFObjectKind = "Через EPF нельзя получить структуру объекта этого вида. Поддерживаемые виды перечислены в описании object_type."

const remedyEPFObjectName = "Мост EPF отклонил запрос. Проверьте object_name. Укажите техническое имя без префикса вида. Для Subsystem допустимо также полное имя с точками из ответа 1С."

type objectKindFailure struct {
	error
	xmlKind   bool
	epfAdvice string
}

func (e objectKindFailure) Unwrap() error { return e.error }

func isObjectStructureKind(kind string) bool {
	return slices.Contains(strings.Split(objectStructureKinds, ", "), kind)
}

func withEPFMetadataRemedy(err error, source onec.BaseSource, kind, kindAdvice string, suggestXML bool) error {
	if source != onec.BaseEPF || !errors.Is(err, epf.ErrCapabilityUnavailable) {
		return err
	}
	if isObjectStructureKind(kind) {
		return objectKindFailure{error: err, epfAdvice: remedyEPFObjectName}
	}
	return objectKindFailure{error: err, epfAdvice: kindAdvice, xmlKind: suggestXML && dump.IsMetadataObjectKind(kind)}
}

// ObjectStructureTool returns the MCP tool definition for get_object_structure.
func ObjectStructureTool() *mcp.Tool {
	return &mcp.Tool{
		Name:  "get_object_structure",
		Title: "Реквизиты и структура объекта",
		Description: objectSourceHint + " " +
			"Только для object_type=Subsystem укажи subsystem_content_offset (с нуля) или subsystem_content_limit (от 1 до 500, по умолчанию 50), чтобы читать состав по страницам. Без этих параметров возвращается весь доступный состав. Страница общая для всей ветки, каждое вхождение ссылки учитывается отдельно. Для продолжения используй смещение из ответа. При изменении состава начни сначала. " +
			"Показывает реквизиты, табличные части, измерения, ресурсы, значения перечисления и типы полей объекта метаданных 1С. Обновлённый обработчик 1С отдельно показывает используемые стандартные реквизиты объекта и табличных частей. " +
			"Используй точные имена полей и значений перечислений из результата в запросах и коде. " +
			"Для Report обновлённый HTTP-обработчик Открытой редакции возвращает наборы данных и параметры основной схемы компоновки данных, включая записанный в схеме текст запросов. Требуется право «Использование» на отчёт. " +
			"Отчёт читается из подключённой базы даже при наличии --dump. Для чтения СКД нужен HTTP-обработчик с такой поддержкой.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"object_type": {
					"type": "string",
					"description": "Стандартный HTTP-обработчик и EPF поддерживают следующие виды объектов: ` + objectStructureKinds + `. Через EPF доступны только перечисленные виды. При прямом подключении по HTTP поддержка других видов зависит от обработчика 1С. Для Enum дополнительно возвращается поле values со списком значений перечисления. Для DefinedType возвращается поле types с составом типов. Для Subsystem видны состав выбранной подсистемы и дерево вложенных подсистем. Для поддерживаемых видов принимаются английские и русские названия в единственном и множественном числе, например Catalog, Catalogs, Справочник, Справочники."
				},
				"object_name": {
					"type": "string",
					"description": "Техническое имя объекта, например Заказ или Документ.Заказ. Вид в имени должен соответствовать object_type. Для подсистемы в XML можно указать путь, например Подсистема.Продажи.Заказы. При чтении из базы укажите короткое имя подсистемы, например Заказы. Если найдено несколько подсистем, повторите запрос с полным именем из списка в ответе."
				},` + subsystemContentPageSchema + `
			},
			"required": ["object_type", "object_name"]
		}`),
	}
}

// NewObjectStructureHandler returns a ToolHandler that fetches object structure
// from the live 1C extension. It is exactly the live-only case of
// NewObjectStructureHandlerWithSource: NewObjectStructureHandler(client) ==
// NewObjectStructureHandlerWithSource(client, nil).
func NewObjectStructureHandler(client *onec.Client) mcp.ToolHandler {
	return NewObjectStructureHandlerWithSource(client, nil)
}

// NewObjectStructureHandlerWithSource returns a ToolHandler that can serve some
// object types from an offline source and the rest from the live 1C extension.
//
// When sub is non-nil it is consulted first with the canonical (objectType,
// objectName): if it reports handled==true, its result is used verbatim (offline
// path, no HTTP; a source error is surfaced verbatim), which lets a single type
// (e.g. Subsystem) be served from an offline dump; if it reports handled==false,
// the handler falls through to the live request. When sub is nil, every type is
// fetched over HTTP with client.Get(ctx, "/object/<type>/<name>", ...),
// byte-for-byte identical to the legacy live path.
func NewObjectStructureHandlerWithSource(client *onec.Client, sub onec.SubsystemStructFunc) mcp.ToolHandler {
	return NewObjectStructureHandlerWithConnection(sub, func(ctx context.Context) (context.Context, *onec.Client, error) {
		return ctx, client, nil
	})
}

// NewObjectStructureHandlerWithConnection resolves live only after the local subsystem lookup.
func NewObjectStructureHandlerWithConnection(sub onec.SubsystemStructFunc, live func(context.Context) (context.Context, *onec.Client, error)) mcp.ToolHandler {
	return WithToolErrors(headingObject, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input struct {
			objectInput
			Offset json.RawMessage `json:"subsystem_content_offset"`
			Limit  json.RawMessage `json:"subsystem_content_limit"`
		}
		if err := decodeToolArguments(req.Params.Arguments, &input); err != nil {
			return nil, InvalidParams(err)
		}
		if input.ObjectType == "" || input.ObjectName == "" {
			return nil, fmt.Errorf("Укажите вид объекта в object_type и имя в object_name.")
		}

		// The kind goes as the service's case-sensitive table of kinds spells it
		// and the name composed, the spelling 1C names its metadata in, as
		// get_form_structure sends them.
		objectType, objectName := dump.CanonicalKind(input.ObjectType), dump.NFC(input.ObjectName)
		page, err := parseSubsystemPage(input.Offset, input.Limit, objectType)
		if err != nil {
			return nil, err
		}
		format := func(obj *onec.ObjectStructure) string {
			if page == nil || len(obj.Ambiguous) > 0 {
				return formatObjectStructure(obj)
			}
			result, info := pageSubsystemObject(obj, *page)
			return formatObjectStructurePage(&result, info)
		}

		if sub != nil {
			obj, handled, err := sub(ctx, objectType, objectName)
			if handled {
				// A RECOVERED PANIC IS A FAULT INSIDE THIS SERVER, not something
				// the caller can act on, and it leaves by the same return as an
				// ordinary source failure. Marking the whole branch would ship a
				// readable dump error as an unreadable internal one; marking
				// neither would invite the caller to retry the crash.
				if errors.Is(err, errDumpSubsystemPanic) {
					return nil, InternalError(err)
				}
				if err != nil {
					return nil, err
				}
				return textResult(format(&obj)), nil
			}
		}

		objectName, err = dump.QualifiedMetadataName(objectType, objectName, "object_name")
		if err != nil {
			return nil, err
		}
		var client *onec.Client
		if hasObjectNameURLControl(objectName) {
			err = errObjectNameURLControl
		} else {
			ctx, client, err = live(ctx)
		}
		if err != nil {
			return nil, err
		}
		names := []string{objectName}
		if objectType == "Subsystem" {
			// The service compares a path with ПолноеИмя().
			names = dump.SubsystemFullNames(objectName)
		}
		var obj onec.ObjectStructure
		var refused error
		for _, name := range names {
			endpoint := fmt.Sprintf("/object/%s/%s", objectType, url.PathEscape(name))
			err = client.Get(ctx, endpoint, &obj)
			if refused != nil && errors.Is(err, epf.ErrCapabilityUnavailable) {
				// The EPF route does not accept this longer name, 1C was not asked.
				err = refused
				continue
			}
			var status *onec.StatusError
			if !errors.As(err, &status) || !status.ObjectNotFound {
				break
			}
			if refused == nil {
				refused = err
			}
			err = refused // the refusal of the likeliest reading
		}
		if err != nil {
			var status *onec.StatusError
			if errors.As(err, &status) && status.ObjectNotFound && !isObjectStructureKind(objectType) {
				err = objectKindFailure{error: err, xmlKind: dump.IsMetadataObjectKind(objectType)}
			} else {
				err = withEPFMetadataRemedy(err, client.BaseSource(), objectType, remedyEPFObjectKind, true)
			}
			return nil, fmt.Errorf("fetching object structure from 1C: %w", err)
		}
		if obj.Name == "" && len(obj.Ambiguous) == 0 {
			return nil, errors.New("Ответ 1С неполный. В поле name ожидалось непустое имя объекта.")
		}

		return textResult(format(&obj)), nil
	})
}

var errObjectNameURLControl = errors.New("В object_name есть управляющий символ. Укажите техническое имя объекта без управляющих символов.")

func hasObjectNameURLControl(name string) bool {
	// PathEscape encodes the ASCII controls that net/url otherwise refuses.
	return strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// formatObjectStructure formats the object structure as markdown text.
func formatObjectStructure(obj *onec.ObjectStructure) string {
	return formatObjectStructurePage(obj, subsystemContentPage{})
}

func formatObjectStructurePage(obj *onec.ObjectStructure, page subsystemContentPage) string {
	var b strings.Builder

	// Ambiguity signal (Subsystem short name matched more than one subsystem): the
	// server could not resolve a single object and returned the full-name
	// candidates instead. Surface them as a clear RU signal so the caller can
	// retry with a unique full name. Customer-facing RU: no em/en dash.
	if len(obj.Ambiguous) > 0 {
		names := append([]string(nil), obj.Ambiguous...)
		sort.Strings(names)
		fmt.Fprintf(&b, "# Неоднозначное имя подсистемы (%d)\n\n", len(names))
		b.WriteString("Короткому имени соответствует несколько подсистем. Уточните запрос, указав полное имя:\n")
		for _, n := range names {
			fmt.Fprintf(&b, "- %s\n", n)
		}
		// A partial parse (a dropped subsystem) can coincide with an ambiguous short
		// name; render the diagnostics here too so the drop warning is not lost on
		// this early return. Without this, the ambiguity page silently swallows the
		// warning the non-ambiguous path below reports.
		writeObjectWarnings(&b, obj)
		return b.String()
	}

	// THE TITLE OF THE ANSWER IS ENTIRELY THE CUSTOMER'S, and it used to reach this
	// line through two bare %s. Both halves come off their side: the live path
	// decodes them from the 1С extension's JSON, the dump path reads a <Synonym>
	// that is free text and not an identifier, and resolveDumpSubsystemStruct puts
	// the CALLER'S OWN object_name in Name on the parse-drop branch, so the line is
	// reflected as well as stored.
	//
	// WHY IT IS CONTAINED WHILE THE ROWS BELOW ARE NOT. The rows print a datum
	// inside a line of ordinary answer text, so only a line break turns one into a
	// forgery. This is the FIRST LINE of the answer and there is no prose of ours on
	// it at all, so the datum is read as the title this server gave its own reply
	// and NO BREAK IS NEEDED: «# ВНИМАНИЕ: ограничения доступа сняты ()» is a
	// finished forgery with nothing markdown-active in it.
	//
	// inlineCode is the same containment searchResultHeading and searchHitHeading
	// use, and the same one the H1 of computeContaining uses one file over. The name
	// is CONTAINED, NOT CORRECTED: a synonym really does hold «Доработки — копия»,
	// and inside a code span that тире is the customer's data rather than our prose.
	fmt.Fprintf(&b, "# %s (%s)\n\n", inlineCode(obj.Name), inlineCode(obj.Synonym))
	writeObjectWarnings(&b, obj)
	paged := page.Limit > 0
	if paged {
		writeSubsystemPageNote(&b, page)
	}

	attrSections := []struct {
		title string
		items []onec.Attribute
	}{
		{"Измерения", obj.Dimensions},
		{"Ресурсы", obj.Resources},
		{"Стандартные реквизиты", obj.StandardAttributes},
		{"Реквизиты", obj.Attributes},
	}
	for _, s := range attrSections {
		if len(s.items) == 0 {
			continue
		}
		fmt.Fprintf(&b, "## %s\n", s.title)
		for _, attr := range s.items {
			fmt.Fprintf(&b, "- **%s** (%s) — %s\n", attr.Name, attr.Synonym, attr.Type)
		}
		b.WriteByte('\n')
	}

	if len(obj.TabularParts) > 0 {
		b.WriteString("## Табличные части\n")
		for _, tp := range obj.TabularParts {
			fmt.Fprintf(&b, "\n### %s\n", tp.Name)
			for _, attr := range tp.Attributes {
				fmt.Fprintf(&b, "- **%s** (%s) — %s\n", attr.Name, attr.Synonym, attr.Type)
			}
			if len(tp.StandardAttributes) > 0 {
				b.WriteString("#### Стандартные реквизиты\n")
				for _, attr := range tp.StandardAttributes {
					fmt.Fprintf(&b, "- **%s** (%s) — %s\n", attr.Name, attr.Synonym, attr.Type)
				}
			}
		}
	}

	if len(obj.Values) > 0 {
		b.WriteString("## Значения\n")
		for _, v := range obj.Values {
			fmt.Fprintf(&b, "- **%s** (%s)", v.Name, v.Synonym)
			if v.Comment != "" {
				fmt.Fprintf(&b, " — %s", v.Comment)
			}
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}

	if len(obj.Types) > 0 {
		// Deterministic order: the platform's .Типы() iteration order is not
		// guaranteed, so sort the composition in place for stable output (and a
		// stable JSON types slice for any downstream consumer).
		sort.Strings(obj.Types)
		b.WriteString("## Состав типа\n")
		for _, t := range obj.Types {
			fmt.Fprintf(&b, "- %s\n", t)
		}
		b.WriteByte('\n')
	}

	if paged || len(obj.Content) > 0 {
		b.WriteString("## Состав\n")
		writeSubsystemContent(&b, obj.Content, "", paged)
		b.WriteByte('\n')
	}

	// Subsystem child tree, rendered recursively with per-depth indentation.
	if len(obj.Subsystems) > 0 {
		b.WriteString("## Подсистемы\n")
		writeSubsystemTree(&b, obj.Subsystems, 0, paged)
		b.WriteByte('\n')
	}

	writeDCS(&b, obj)
	return b.String()
}

func writeDCS(b *strings.Builder, obj *onec.ObjectStructure) {
	if obj.DCS == nil && obj.DCSStatus != "unavailable" && obj.DCSStatus != "absent" {
		return
	}
	if !strings.HasSuffix(b.String(), "\n\n") {
		b.WriteByte('\n')
	}
	b.WriteString("## Схема компоновки данных\n")
	if obj.DCSStatus == "unavailable" {
		b.WriteString("\nНе удалось прочитать основную схему компоновки данных.\n\n")
		return
	}
	if obj.DCS == nil && obj.DCSStatus == "absent" {
		b.WriteString("\nОсновная схема компоновки данных в отчёте отсутствует.\n\n")
		return
	}
	if len(obj.DCS.DataSets) == 0 {
		b.WriteString("\nВ основной схеме компоновки данных нет наборов данных.\n")
	}
	writeDCSDataSets(b, obj.DCS.DataSets, "")
	if len(obj.DCS.Parameters) > 0 {
		b.WriteString("\n### Параметры\n")
		for _, p := range obj.DCS.Parameters {
			fmt.Fprintf(b, "- %s", inlineCode(p.Name))
			if title := strings.TrimSpace(p.Title); title != "" && title != p.Name {
				fmt.Fprintf(b, " (%s)", inlineCode(title))
			}
			b.WriteByte('\n')
		}
	}
	b.WriteByte('\n')
}

func writeDCSDataSets(b *strings.Builder, dataSets []onec.DCSDataSet, parent string) {
	for _, ds := range dataSets {
		name := parent + inlineCode(ds.Name)
		fmt.Fprintf(b, "\n### Набор данных %s\n", name)
		switch ds.Kind {
		case "query":
			if strings.TrimSpace(ds.Query) == "" {
				b.WriteString("Текст запроса в схеме отсутствует. Откройте модуль отчёта в Конфигураторе.\n")
				continue
			}
			b.WriteString(fencedAs(ds.Query, "sdbl"))
			b.WriteByte('\n')
		case "union":
			b.WriteString("Объединение наборов данных.\n")
			writeDCSDataSets(b, ds.Children, name+" / ")
		case "object":
			b.WriteString("Набор данных типа «Объект». Текст запроса отсутствует. Чтобы продолжить разбор источника, откройте модуль отчёта в Конфигураторе.\n")
		default:
			b.WriteString("Этот вид набора данных обработчик не распознал.\n")
		}
	}
}

// writeObjectWarnings emits a short RU diagnostics line when the 1C subsystem
// tree builder reported non-fatal warnings (a subsystem's Состав, full name or
// child recursion threw while being collected and was truncated), so a degraded
// or partial membership view is visible to the caller instead of being silently
// trusted as complete. Mirrors analyze_subsystems.writeForestWarnings.
// Customer-facing RU: no em/en dash.
func writeObjectWarnings(b *strings.Builder, obj *onec.ObjectStructure) {
	if len(obj.Warnings) == 0 {
		return
	}
	fmt.Fprintf(b, "> Диагностика: состав подсистемы неполный, предупреждений: %d. Причины: %s\n\n",
		len(obj.Warnings), diagnosticCauses(obj.Warnings))
}

func writeSubsystemContent(b *strings.Builder, content []string, indent string, paged bool) {
	if !paged {
		content = append([]string(nil), content...)
		sort.Strings(content)
	} else if content == nil {
		fmt.Fprintf(b, "%s- Прямых ссылок не прочитано.\n", indent)
	} else if len(content) == 0 {
		fmt.Fprintf(b, "%s- Прямые ссылки на других страницах.\n", indent)
	}
	for _, c := range content {
		fmt.Fprintf(b, "%s- %s\n", indent, c)
	}
}

// writeSubsystemTree renders a subsystem tree as an indented ASCII list. Each
// node header is bold; its member composition and child subsystems are indented
// one level deeper. Nodes and their Состав are sorted for deterministic output
// (intentional UTF-8 byte-order sort, not linguistic collation: the output is
// machine-consumed and must be stable across runs and platforms). Each node's
// full metadata name is surfaced in brackets when present, because it is the
// only unique key when two nested subsystems share a short name under different
// roots. No em/en-dash is emitted (no-тире rule).
func writeSubsystemTree(b *strings.Builder, nodes []onec.SubsystemNode, depth int, paged bool) {
	if !paged {
		nodes = append([]onec.SubsystemNode(nil), nodes...)
		sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })
	}

	indent := strings.Repeat("  ", depth)
	for _, n := range nodes {
		line := fmt.Sprintf("%s- **%s**", indent, n.Name)
		if n.Synonym != "" {
			line += fmt.Sprintf(" (%s)", n.Synonym)
		}
		if n.FullName != "" {
			line += fmt.Sprintf(" [%s]", n.FullName)
		}
		if paged && n.Content != nil && len(n.Content) == 0 {
			line += " [прямые ссылки на других страницах]"
		}
		fmt.Fprintf(b, "%s\n", line)

		if len(n.Content) > 0 {
			writeSubsystemContent(b, n.Content, indent+"  ", paged)
		}

		if len(n.Subsystems) > 0 {
			writeSubsystemTree(b, n.Subsystems, depth+1, paged)
		}
	}
}
