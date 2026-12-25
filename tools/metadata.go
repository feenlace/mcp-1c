package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// metadataCategory maps a JSON key from 1C response to a human-readable title.
type metadataCategory struct {
	key     string // JSON key from 1C (e.g. "Справочники")
	title   string // Display name (e.g. "Справочники")
	xmlKind string // Configuration.xml ChildObjects kind
}

// metadataCategories defines all known 1C metadata categories in display order.
var metadataCategories = []metadataCategory{
	{"Справочники", "Справочники", "Catalog"},
	{"Документы", "Документы", "Document"},
	{"Перечисления", "Перечисления", "Enum"},
	{"Обработки", "Обработки", "DataProcessor"},
	{"Отчеты", "Отчёты", "Report"},
	{"РегистрыСведений", "Регистры сведений", "InformationRegister"},
	{"РегистрыНакопления", "Регистры накопления", "AccumulationRegister"},
	{"РегистрыБухгалтерии", "Регистры бухгалтерии", "AccountingRegister"},
	{"РегистрыРасчета", "Регистры расчёта", "CalculationRegister"},
	{"ПланыСчетов", "Планы счетов", "ChartOfAccounts"},
	{"ПланыВидовХарактеристик", "Планы видов характеристик", "ChartOfCharacteristicTypes"},
	{"ПланыВидовРасчета", "Планы видов расчёта", "ChartOfCalculationTypes"},
	{"ПланыОбмена", "Планы обмена", "ExchangePlan"},
	{"БизнесПроцессы", "Бизнес-процессы", "BusinessProcess"},
	{"Задачи", "Задачи", "Task"},
	{"ОпределяемыеТипы", "Определяемые типы", "DefinedType"},
	{"ЖурналыДокументов", "Журналы документов", "DocumentJournal"},
	{"Константы", "Константы", "Constant"},
	{"ОбщиеМодули", "Общие модули", "CommonModule"},
	{"ОбщиеФормы", "Общие формы", "CommonForm"},
	{"ОбщиеКоманды", "Общие команды", "CommonCommand"},
	{"ОбщиеМакеты", "Общие макеты", "CommonTemplate"},
	{"Роли", "Роли", "Role"},
	{"Подсистемы", "Подсистемы", "Subsystem"},
	{"РегламентныеЗадания", "Регламентные задания", "ScheduledJob"},
	{"WebСервисы", "Веб-сервисы", "WebService"},
	{"HTTPСервисы", "HTTP-сервисы", "HTTPService"},
}

// metadataWarningsKey is the /metadata response key the 1C extension uses to report
// collections it could not read (МетаданныеGET). It is a diagnostics channel, not a
// metadata category: it is lifted out of the tree before rendering so it can never be
// mistaken for an unknown category and listed as a filter value.
const metadataWarningsKey = "warnings"

// metadataErrorsKey is the OTHER name the same HTTP service uses for a
// diagnostics array, and lifting it is grounded rather than defensive:
// ПроверкаЗапросаPOST in the extension answers with a key called "errors"
// carrying ОписаниеОшибки() text. A /metadata response that ever carried the
// same key was rendered as a metadata CATEGORY: measured, a 200 answering
//
//	{"Справочники":[…],"errors":["потеряно 109 заданий","потеряно 16 веб-сервисов"]}
//
// produced «- **errors** (2) — filter="errors"» in the summary and, under that
// filter, a section headed «## errors» listing the two losses as though they
// were configuration objects, with IsError = false throughout. A report that
// data was lost must never be presented as the data.
const metadataErrorsKey = "errors"

// metadataDiagnosticKeys is the set lifted out of the tree before anything is
// rendered. It is a set rather than two ifs because the two are the same kind of
// thing and the next one must be added in one place.
var metadataDiagnosticKeys = []string{metadataWarningsKey, metadataErrorsKey}

const metadataSourceHint = "Нужно подключение к базе 1С. " + metadataDumpHint

const metadataDumpHint = "По XML-выгрузке metadata_summary с kind=configuration показывает количество объектов по видам (object_counts) без списка имён."

// MetadataTool returns the MCP tool definition for get_metadata_tree.
func MetadataTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "get_metadata_tree",
		Title:       "Дерево метаданных конфигурации",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: metadataSourceHint + " " +
			"get_metadata_tree без filter показывает категории и количество видимых объектов, с filter перечисляет объекты выбранной категории. " +
			"В сводке и в списке справочников число скрытых справочников присоединённых файлов указано отдельно, если они есть. " +
			"Имена объектов из результата используются в get_object_structure и в запросах.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"filter": {
					"type": "string",
					"description": "Ключ категории, например Справочники, Документы, Перечисления, Обработки, Отчеты, РегистрыСведений, РегистрыНакопления или ОбщиеМодули. Точное совпадение имеет приоритет. Можно указать название вида (Справочник, Catalog, Catalogs) или заголовок (Регистры сведений), если совпадение однозначно. Без filter возвращаются названия категорий и количество видимых объектов."
				}
			}
		}`),
	}
}

// metadataInput holds optional filter for metadata handler.
type metadataInput struct {
	Filter string `json:"filter"`
}

// noiseSuffixes lists name suffixes of the attached-files catalogs BSP generates
// for an owner object. The English spelling is what a configuration authored in
// English (e.g. 1C:ERP WE) names the same catalogs with. Only catalogs are noise:
// a common command, a defined type or a role whose name ends in the same word is
// an ordinary object (ОбщаяКоманда.ПрисоединенныеФайлы, ОбщаяКоманда.AttachedFiles).
var noiseSuffixes = []string{
	"ПрисоединенныеФайлы",
	"ПрисоединённыеФайлы",
	"AttachedFiles",
}

// noiseCategory is the get_metadata_tree key of the only kind noiseSuffixes
// apply to, and noiseKinds are its full-name prefixes: Russian after a dump, and
// English as ПолноеИмя() spells it in a configuration with ScriptVariant=English.
const noiseCategory = "Справочники"

var noiseKinds = []string{"Справочник", "Catalog"}

// hasNoiseSuffix reports whether a bare object name ends in one of noiseSuffixes.
func hasNoiseSuffix(name string) bool {
	for _, suffix := range noiseSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// isNoise reports whether a full metadata name ("Справочник.КонтрагентыПрисоединенныеФайлы")
// is an auto-generated attached-files catalog.
func isNoise(fullName string) bool {
	kind, name, ok := strings.Cut(fullName, ".")
	return ok && slices.Contains(noiseKinds, kind) && hasNoiseSuffix(name)
}

// filterNoise removes auto-generated attached-files catalogs and returns the number removed.
func filterNoise(tree map[string][]string) int {
	items, ok := tree[noiseCategory]
	if !ok {
		return 0
	}
	filtered := items[:0]
	for _, name := range items {
		if !hasNoiseSuffix(name) {
			filtered = append(filtered, name)
		}
	}
	tree[noiseCategory] = filtered
	return len(items) - len(filtered)
}

// NewMetadataHandler returns a ToolHandler that fetches the metadata tree from 1C.
func NewMetadataHandler(client *onec.Client) mcp.ToolHandler {
	return newMetadataHandler(func(ctx context.Context) (map[string][]string, error) {
		var tree map[string][]string
		if err := client.Get(ctx, "/metadata", &tree); err != nil {
			return nil, fmt.Errorf("fetching metadata from 1C: %w", err)
		}
		return tree, nil
	}, func(tree map[string][]string, filter string) string {
		return formatMetadataResponse(tree, filter, "")
	})
}

// NewMetadataHandlerWithSource renders the declarations of a selected XML
// configuration using the same filter argument as the live metadata tool.
func NewMetadataHandlerWithSource(read func(context.Context) (map[string][]string, error)) mcp.ToolHandler {
	return newMetadataHandler(read, FormatConfigurationMetadataTree)
}

func newMetadataHandler(read func(context.Context) (map[string][]string, error), render func(map[string][]string, string) string) mcp.ToolHandler {
	return WithToolErrors(headingMetadata, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		// The decode error is CHECKED, and that is the whole of this branch's
		// job. It used to be discarded, and the argument this tool takes is the
		// one that decides what the answer contains: {"filter":123} failed to
		// decode, left Filter at "", and produced the unfiltered summary, BYTE
		// IDENTICAL to a call that passed no filter at all. A caller could not
		// tell the answer to its question from the answer to a different one.
		//
		// The nil guard stays: no arguments at all is a legitimate call (the
		// filter is optional), while decoding a nil slice is an error.
		var input metadataInput
		if req.Params.Arguments != nil {
			if err := decodeToolArguments(req.Params.Arguments, &input); err != nil {
				return nil, InvalidParams(err)
			}
		}

		tree, err := read(ctx)
		if err != nil {
			return nil, err
		}
		return textResult(render(tree, input.Filter)), nil
	})
}

// FormatConfigurationMetadataTree projects already verified XML declarations
// onto the same categories and formatting used for a live tree.
func FormatConfigurationMetadataTree(declared map[string][]string, filter string) string {
	source := "Источник: объявленные объекты XML выбранной выгрузки.\n\n"
	tree := make(map[string][]string, len(metadataCategories))
	for _, cat := range metadataCategories {
		if items := declared[cat.xmlKind]; len(items) != 0 {
			tree[cat.key] = items
		}
	}
	if len(tree) < len(declared) {
		source += "Объявлены также виды объектов вне состава штатного дерева метаданных.\n\n"
	}
	if catalogs, ok := tree[noiseCategory]; ok {
		tree[noiseCategory] = slices.Clone(catalogs) // filterNoise compacts this slice in place.
	}
	return formatMetadataResponse(tree, filter, source)
}

func formatMetadataResponse(tree map[string][]string, filter, xmlSource string) string {
	var warnings []string
	for _, key := range metadataDiagnosticKeys {
		warnings = append(warnings, tree[key]...)
		delete(tree, key)
	}
	hiddenCatalogs := filterNoise(tree)
	if filter == "" {
		return formatMetadataSummaryFrom(tree, warnings, hiddenCatalogs, xmlSource)
	}
	filter = resolveMetadataFilter(tree, filter)
	filtered := make(map[string][]string)
	if items, ok := tree[filter]; ok {
		filtered[filter] = items
	}
	if filter != noiseCategory {
		hiddenCatalogs = 0
	}
	return formatMetadataTreeFrom(filtered, warnings, filter, hiddenCatalogs, xmlSource)
}

func resolveMetadataFilter(tree map[string][]string, filter string) string {
	if _, ok := tree[filter]; ok {
		return filter
	}
	want := metadataFilterKind(filter)
	if want == "" {
		return filter
	}
	match := ""
	for key := range tree {
		if metadataFilterKind(key) == want {
			if match != "" {
				return filter
			}
			match = key
		}
	}
	if match != "" {
		return match
	}
	return filter
}

func metadataFilterKind(name string) string {
	for _, category := range metadataCategories {
		if strings.EqualFold(name, category.title) {
			return kindKey(category.key)
		}
	}
	if dump.IsMetadataObjectKind(name) {
		return kindKey(name)
	}
	return ""
}

// writeMetadataWarnings emits a short RU diagnostics line when the 1C extension
// reported collections it could not read (МетаданныеGET catches the throw, skips
// the collection and records its name). Without it a wrong collection literal is
// invisible: the tree simply comes back short. Mirrors
// analyze_subsystems.writeForestWarnings. Customer-facing RU: no em/en dash.
func writeMetadataWarnings(b *strings.Builder, warnings []string) {
	if len(warnings) == 0 {
		return
	}
	fmt.Fprintf(b, "> Диагностика: дерево метаданных неполное, пропущено коллекций: %d. Причины: %s\n\n",
		len(warnings), diagnosticCauses(warnings))
}

// unknownKeyNotice introduces the keys this server does not recognise.
//
// Forward compatibility is why they are still shown: a later platform or a later
// extension can add a collection, and dropping it would hide real objects. What
// changed is the CLAIM made about them. They used to be rendered as ordinary
// sections, indistinguishable from «## Справочники», so anything the far side
// put in the response read as configuration content vouched for by this server.
//
// Customer-facing RU: no тире.
const unknownKeyNotice = "> Ключи ниже этот сервер не знает. Он не может подтвердить, " +
	"что в них перечислены объекты конфигурации, и категориями метаданных они не объявлены."

// emptyTreeNotice is what an answer with no categories at all says.
//
// It used to say nothing: the header was printed, the invitation to call with a
// filter was printed, and no category followed, which reads as «the
// configuration has no objects». Measured on three shapes that all produced it
// with IsError = false: a 200 carrying {}, a 200 carrying the JSON literal null,
// and a 200 whose only key was the diagnostics one. None of them is an empty
// configuration and none of them was distinguishable from one.
//
// Customer-facing RU: no тире.
const emptyTreeNotice = "В ответе 1С не оказалось ни одной категории метаданных. " +
	"Это не то же самое, что пустая конфигурация: так же выглядит ответ, из которого " +
	"дерево не попало в результат вовсе.\n\n" +
	"Проверьте:\n" +
	"1. Версию расширения MCP в базе: ответ метода /metadata мог измениться.\n" +
	"2. Права учётной записи из `--user`: коллекции, недоступные ей, расширение пропускает.\n"

// emptyCategoryNotice is what a filter that selected nothing says. The category
// name is quoted with %q so a name chosen by the caller cannot read as prose.
//
// Customer-facing RU: no тире.
const emptyCategoryNotice = "Категории %q в ответе 1С нет. Вызовите get_metadata_tree " +
	"без параметра filter, чтобы увидеть категории, которые в ответе есть.\n"

const emptyKeyNotice = "Ключ %q присутствует в ответе 1С, но список объектов пуст.\n"

const emptyKeysNotice = "В ответе 1С есть ключи, но объектов для показа нет.\n"

const filteredCatalogsNotice = "1С вернула справочники, но после исключения справочников присоединённых файлов объектов для показа нет.\n"

func writeHiddenCatalogs(b *strings.Builder, count int) {
	if count > 0 {
		fmt.Fprintf(b, "Скрыто справочников присоединённых файлов: %d\n\n", count)
	}
}

// formatMetadataTree formats the metadata tree as markdown text.
//
// warnings carries the collections 1C could not read; it is rendered right under
// the header so a partial tree cannot be read as a complete one.
func formatMetadataTree(tree map[string][]string, warnings []string, filter string, hiddenCatalogs int) string {
	return formatMetadataTreeFrom(tree, warnings, filter, hiddenCatalogs, "")
}

func formatMetadataTreeFrom(tree map[string][]string, warnings []string, filter string, hiddenCatalogs int, xmlSource string) string {
	var b strings.Builder
	b.WriteString("# Метаданные конфигурации 1С\n\n")
	b.WriteString(xmlSource)
	writeMetadataWarnings(&b, warnings)
	writeHiddenCatalogs(&b, hiddenCatalogs)

	// Track which keys have been rendered.
	rendered := make(map[string]bool, len(metadataCategories))
	shown := 0

	// Render known categories in defined order.
	for _, cat := range metadataCategories {
		items, ok := tree[cat.key]
		if !ok {
			continue
		}
		rendered[cat.key] = true
		if len(items) == 0 {
			continue
		}
		writeSection(&b, cat.title, items)
		shown++
	}

	// Collect the unknown keys (forward compatibility), and say what they are.
	var unknown []string
	for key := range tree {
		if !rendered[key] && len(tree[key]) > 0 {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)

	if len(unknown) > 0 {
		b.WriteString(unknownKeyNotice + "\n\n")
		for _, key := range unknown {
			// AN UNKNOWN KEY IS NOT OURS, and on the filtered path it is byte-identical
			// to the caller's own filter argument, so this heading is reflected exactly
			// as the search header was. The known categories a few lines above pass
			// cat.title, which is a compiled-in constant, and stay outside the span:
			// containment belongs at the call site that knows whose bytes these are,
			// not inside writeSection where the two would be indistinguishable.
			writeSection(&b, inlineCode(key), tree[key])
			shown++
		}
	}

	if shown == 0 {
		_, filterPresent := tree[filter]
		switch {
		case filter != "" && !filterPresent:
			if xmlSource == "" {
				fmt.Fprintf(&b, emptyCategoryNotice, filter)
				break
			}
			kind := metadataFilterKind(filter)
			if slices.ContainsFunc(metadataCategories, func(cat metadataCategory) bool {
				return cat.key == filter || kind != "" && metadataFilterKind(cat.key) == kind
			}) {
				fmt.Fprintf(&b, "В категории %q нет объявленных объектов.\n", filter)
			} else {
				fmt.Fprintf(&b, "Категория %q не поддерживается. Вызовите code_read.metadata_tree без filter для списка категорий.\n", filter)
			}
		case filter == noiseCategory && hiddenCatalogs > 0:
			b.WriteString(filteredCatalogsNotice)
		case filter != "":
			if !rendered[filter] {
				b.WriteString(unknownKeyNotice + "\n\n")
			}
			fmt.Fprintf(&b, emptyKeyNotice, filter)
		case len(tree) == 0:
			b.WriteString(emptyTreeNotice)
		case hiddenCatalogs > 0:
			b.WriteString(filteredCatalogsNotice)
		default:
			b.WriteString(emptyKeysNotice)
		}
	}

	return b.String()
}

// formatMetadataSummary returns a compact summary: category names with object counts.
// warnings carries the collections 1C could not read (see writeMetadataWarnings).
func formatMetadataSummary(tree map[string][]string, warnings []string, hiddenCatalogs int) string {
	return formatMetadataSummaryFrom(tree, warnings, hiddenCatalogs, "")
}

func formatMetadataSummaryFrom(tree map[string][]string, warnings []string, hiddenCatalogs int, xmlSource string) string {
	var b strings.Builder
	b.WriteString("# Метаданные конфигурации 1С (сводка)\n\n")
	b.WriteString(xmlSource)
	writeMetadataWarnings(&b, warnings)
	writeHiddenCatalogs(&b, hiddenCatalogs)
	// Unknown keys are counted first, because whether the invitation to call
	// with a filter is worth printing depends on there being something to
	// filter, and an answer with nothing in it must say so instead.
	rendered := make(map[string]bool, len(metadataCategories))
	for _, cat := range metadataCategories {
		rendered[cat.key] = true
	}
	var unknown []string
	for key := range tree {
		if !rendered[key] && len(tree[key]) > 0 {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)

	known := 0
	for _, cat := range metadataCategories {
		if items, ok := tree[cat.key]; ok && len(items) > 0 {
			known++
		}
	}

	if known == 0 && len(unknown) == 0 {
		switch {
		case xmlSource != "" && hiddenCatalogs == 0:
			b.WriteString("В выгрузке нет объектов поддерживаемых категорий.\n")
		case len(tree) == 0:
			b.WriteString(emptyTreeNotice)
		case hiddenCatalogs > 0:
			b.WriteString(filteredCatalogsNotice)
		default:
			b.WriteString(emptyKeysNotice)
		}
		return b.String()
	}

	if xmlSource == "" {
		b.WriteString("Для получения списка объектов вызови get_metadata_tree с параметром filter.\n\n")
	} else {
		b.WriteString("Для списка объектов укажите категорию в filter действия code_read.metadata_tree.\n\n")
	}

	for _, cat := range metadataCategories {
		items, ok := tree[cat.key]
		if !ok || len(items) == 0 {
			continue
		}
		fmt.Fprintf(&b, "- **%s** (%d) — filter=%q\n", cat.title, len(items), cat.key)
	}

	if len(unknown) > 0 {
		b.WriteString("\n" + unknownKeyNotice + "\n\n")
		for _, key := range unknown {
			// A LIST ITEM IS A LINE CONSTRUCT TOO. The heading census that fixed
			// formatMetadataTree asked which format literals OPEN a heading and could
			// not see this one, but a break in the key puts the rest of it at COLUMN
			// ZERO, where `## ` is a heading again. The %q at the end of this same line
			// is escaped by strconv and is why this row read as contained.
			//
			// The replacer and not inlineCode: the `- **` that opens the row is the
			// delimiter, and the end of the line is the one bound it does not survive.
			// Wrapping the key in a code span here would also duplicate the escaped
			// copy the same row already prints as filter=.
			fmt.Fprintf(&b, "- **%s** (%d) — filter=%q\n",
				headingBreakReplacer.Replace(key), len(tree[key]), key)
		}
	}

	return b.String()
}

// writeSection writes a markdown section with the given title and items.
//
// THE ITEMS ARE THE 1C RESPONSE'S, at both call sites, so the break replacer runs
// HERE rather than at the call site: the title is the one argument whose owner
// differs between callers (a compiled-in cat.title, or an unknown key already
// wrapped by its caller), and the items never are.
//
// This one needs no unknown key and no filter. An ordinary object name carrying a
// break ends its list item and writes free markdown into an answer a model reads
// as this server's own words. The replacer is a no-op on every name that does not,
// so an ordinary tree renders byte for byte as it did.
func writeSection(b *strings.Builder, title string, items []string) {
	fmt.Fprintf(b, "## %s\n", title)
	for _, name := range items {
		b.WriteString("- ")
		b.WriteString(headingBreakReplacer.Replace(name))
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
}
