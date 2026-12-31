package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	defaultSearchLimit = 50
	maxSearchLimit     = 500
)

// extNamespaceValue is the only value search_code's namespace filter accepts. It
// is the namespace TOKEN every extension key carries, not the name of any one
// extension, and it is declared in the schema enum and enforced by the handler
// from this one constant so the two cannot drift apart.
const extNamespaceValue = "ext"

// SearchCodeTool returns the MCP tool definition for search_code.
func SearchCodeTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "search_code",
		Title:       "Поиск по коду модулей",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: "Полнотекстовый поиск по коду всех модулей конфигурации 1С. " +
			"По умолчанию smart ищет по словам. Для регулярного выражения выберите regex, для точной подстроки — exact, для поиска всех признаков в одном методе — all_of. " +
			"Фильтрация по типу метаданных (category), типу модуля (module) и " +
			"пространству имён (namespace: 'ext' отбирает только модули расширений). " +
			"Только для явно заданных exact и regex: path ограничивает поиск файлом или каталогом выгрузки, offset пропускает совпавшие строки. " +
			"В smart учитываются синонимы BSL в обоих направлениях (StrFind и СтрНайти, Procedure и Процедура). " +
			"Если в query или terms буква й или ё записана с отдельным надстрочным знаком, поиск учитывает и запись одним символом. Обратного преобразования нет. " +
			"В regex это правило действует только для буквальных пар вне классов символов и без квантификатора у знака. " +
			"В all_of вместо query передайте в terms от 2 до 16 строк по 1–256 символов. Нужно хотя бы два разных признака. При подсчёте не учитываются регистр и способ записи й и ё. " +
			"Поиск буквальный по строкам тела метода, включая строковые литералы и текст всех ветвей препроцессора, исключая комментарии и директивы. " +
			"Если при полном просмотре совпадений всех признаков нет, возвращаются ближайшие методы и недостающие признаки. При неполном просмотре ближайшие не выдаются. " +
			"Работает по локальной выгрузке конфигурации (DumpConfigToFiles). " +
			"Если для совпадения удалось однозначно определить файл, под именем модуля указан путь относительно каталога --dump с разделителем «/» (в all_of путь указан рядом с диапазоном строк метода). " +
			"Строка отрывка длиннее 500 символов обрезается, на месте пропуска указано число пропущенных символов. " +
			"Для совпадения может хватить одного значимого слова запроса или его синонима BSL. Комментарии тоже участвуют в поиске. " +
			"В вопросах без фильтров важна роль слова. Без прямого ответа и подходящего метода smart может найти два разных понятия в одном методе. Проверьте остальные условия. " +
			"Для запросов без фильтров вроде «проведение документа», «отмена проведения документа» и «создать элемент» при однозначном выборе обработчика или метода создания пропускаются модули, где совпал только вид объекта. " +
			"При неоднозначности сохраняется обычный поиск. Для поиска отдельного упоминания запросите одно слово или используйте exact. " +
			"Первой идёт точная фраза в коде или строковом литерале в пределах одной строки. Затем идут объявления методов, если запрос повторяет все части имени в том же порядке. " +
			"При поиске по полному имени метода первым идёт его объявление. Среди остальных совпадений выше могут оказаться модули, где ключевые слова запроса встречаются в одном методе. " +
			"Если найден подходящий метод, поиск может отбросить совпадение по одному слову в коде для другой задачи. При неоднозначности такие совпадения сохраняются. Поиск учитывает разные реализации, связанные вызовы и поясняющие комментарии. " +
			"smart считает каждый отобранный модуль один раз. limit ограничивает число показанных модулей. Число строк с совпадениями относится к одному модулю. Показана одна строка, если её удалось определить. " +
			"Дополнительно smart ищет целые части составных имён, например Скидка в ДоговорСкидка и Договор_Скидка. " +
			"В запросе «найти по наименованию или по кодам» для дополнительных совпадений по частям имён и словоформам достаточно действия и одного варианта в одном методе или на одной строке вне методов. " +
			"Регистр не важен. Режим может находить другие формы русских и английских слов от четырёх букв, но смысл фразы он не ищет. Для поиска по части слова выбери exact. " +
			"Точка между двумя буквами русского или латинского алфавита слово не делит: модуль, где Номенклатура стоит только внутри имён вроде Справочники.Номенклатура.НайтиПоКоду, по запросу Номенклатура этот режим не находит, а такие вхождения находит режим exact.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"additionalProperties": false,
			"properties": {
				"terms": {
					"type": "array", "minItems": 2, "maxItems": 16,
					"items": {"type": "string", "minLength": 1, "maxLength": 256},
					"description": "Только в режиме all_of, вместо query. Буквальные признаки без перевода строки. Нужно хотя бы два разных признака. При подсчёте не учитываются регистр и способ записи й и ё. Сохраняются пробелы, кавычки и знаки."
				},
    "query": {
					"type": "string",
					"description": "Поисковый запрос. Для поиска обоих написаний й или ё введите букву с отдельным надстрочным знаком. В regex такая пара должна быть записана буквально вне класса символов, без квантификатора у знака. В режиме smart — слова для полнотекстового поиска. В режиме regex — регулярное выражение (Go regexp), ^ и $ означают начало и конец строки. \\b и \\w учитывают только ASCII-слова, для Unicode используйте классы \\p{L} и \\p{N}. В режиме exact — буквальная подстрока без учёта регистра, ^ и $ ищутся как обычные символы. В режимах regex и exact запрос сравнивается с каждой строкой модуля отдельно, совпадение не может переходить на соседнюю строку."
				},
				"limit": {
					"type": "integer",
					"description": "Максимальное количество результатов (по умолчанию 50, максимум 500)"
				},
				"path": {
					"type": "string", "minLength": 1,
					"description": "Только exact и regex. Путь относительно --dump: файл .bsl или каталог с завершающим /. Сохраняйте регистр, пробелы, папки-обёртки и разделитель /. Сравнение буквальное, без шаблонов. Сочетается с category, module и namespace."
				},
				"offset": {
					"type": "integer", "minimum": 0,
					"description": "Только exact и regex. Число пропускаемых совпавших строк от начала отфильтрованной выдачи (по умолчанию 0). Для следующей страницы сохраняйте запрос, режим, фильтры и неизменную выгрузку. После обновления выгрузки начните с 0."
				},
				"namespace": {
					"type": "string",
					"enum": ["ext"],
					"description": "Фильтр по пространству имён ключа. Единственное значение 'ext' отбирает только модули, принадлежащие расширениям конфигурации. Без этого параметра поиск идёт и по конфигурации, и по расширениям. Не задаёт конкретное расширение по имени. Комбинируется с category и module."
				},
				"category": {
					"type": "string",
					"description": "Фильтр по виду метаданных. Русское имя вида (Документ, Справочник, ОбщийМодуль, Обработка, Отчет, РегистрСведений, РегистрНакопления и другие; Конфигурация для модулей самой конфигурации) сравнивается с учётом регистра: 'Документ', не 'документ'. Английское имя вида в единственном числе (Document, CommonModule, Configuration) или во множественном, как каталог выгрузки (Documents, CommonModules), и русское во множественном, как коллекция метаданных (Документы, Справочники, ОбщиеМодули), принимаются без учёта регистра. Русское и английское написания одного вида отбирают одни и те же модули, в том числе в выгрузке старого формата, где каталог вида назван в единственном числе (Document). Действует и в конфигурации, и в расширениях, вместе с namespace отбирает их пересечение. Пробелы по краям не учитываются только у распознанного имени вида; любое другое значение сравнивается буквально, как написано, с учётом регистра и пробелов. Форма из каталога Forms вне структуры выгрузки отбирается значением Форма, но не Form и не Forms. Исключение: модуль расширения в выгрузке старого формата (Расширения/Имя/Document/...) по виду не отбирается, только через namespace."
				},
				"module": {
					"type": "string",
					"description": "Фильтр по типу модуля: МодульОбъекта, МодульМенеджера, МодульФормы, МодульНабораЗаписей, МодульКоманды, МодульМенеджераЗначения, Модуль. Русское имя сравнивается с учётом регистра ('МодульОбъекта', не 'модульобъекта'). Английское имя модуля принимается без учёта регистра и отбирает те же модули, что и русское: ObjectModule, ManagerModule, RecordSetModule, CommandModule, ValueManagerModule. Английское Module - имя файла Module.bsl, поэтому отбирает оба его типа, и МодульФормы, и Модуль, а с ними и модули конфигурации (Ext/SessionModule.bsl и другие): сузить можно русским именем или фильтром category. Тип модуля определяется по пути, а не по написанию имени файла: регистр имени файла не важен, module.bsl в форме - МодульФормы, в общем модуле - Модуль, в том числе в каталоге старого формата CommonModule у корня выгрузки. Пробелы по краям не учитываются только у распознанного имени. Буквально, как написано, значение сравнивается с модулями без типа: с файлом, который не является файлом модуля (по имени без .bsl), и с именем, записанным в индекс при добавлении модуля, например с именем расширения: такое имя - не тип и находится только своим написанием. FormModule найдёт только файл FormModule.bsl, для модулей форм указывай МодульФормы. Модули конфигурации (модуль сеанса, приложения, внешнего соединения) отдельного типа не имеют, их тип Модуль, как у общих модулей: чтобы выбрать только их, указывай category Конфигурация."
				},
				"mode": {
					"type": "string",
					"enum": ["smart", "regex", "exact", "all_of"],
					"description": "Режим поиска. smart (по умолчанию) ищет по словам и синонимам BSL. После точных совпадений преимущество могут получить модули, где ключевые слова запроса встречаются в одном методе. Если найден подходящий метод, поиск может отбросить совпадение по одному слову в коде для другой задачи. При неоднозначности такие совпадения сохраняются. Поиск учитывает разные реализации, связанные вызовы и поясняющие комментарии. Без явного ответа поиск идёт по значимым словам. В вопросе из нескольких слов без фильтров союз «и» может не совпасть с оператором И, а определение «новый» — с конструктором Новый. Сами конструкции BSL можно искать. Без прямого ответа и подходящего метода smart может дополнительно найти два разных понятия из такого вопроса в одном методе. Это не гарантирует совпадения всех условий. smart считает каждый отобранный модуль один раз. limit ограничивает число показанных модулей. Число строк с совпадениями относится к одному модулю. Показана одна строка, если её удалось определить. regex — регулярное выражение. exact — точная подстрока. all_of — все буквальные признаки в теле одного метода, вместо query используется terms."
				}
			},
			"if": {"required": ["mode"], "properties": {"mode": {"const": "all_of"}}},
			"then": {"required": ["terms"], "not": {"required": ["query"]}},
			"else": {"required": ["query"], "not": {"required": ["terms"]}},
			"allOf": [{
				"if": {"anyOf": [{"required": ["path"]}, {"required": ["offset"]}]},
				"then": {"required": ["mode"], "properties": {"mode": {"enum": ["exact", "regex"]}}}
			}]
		}`),
	}
}

// emptyIndexMessage is what search_code answers when the index holds no modules at
// all. It is a named constant because it is the FIRST thing a new user sees when they
// make the commonest first mistake, and because all three search modes must give the
// same answer to the same question.
//
// WHAT IT HAS TO DO. An empty index is not an error and not a failed search: it is a
// configuration that has not been dumped, or a --dump pointing somewhere else. Both
// are things the user can check, so both are named. What it must NOT do is read as a
// malfunction, which is exactly how «bleve search: cannot perform operation on empty
// alias» read, and that was the shipped behaviour of the smart mode.
//
// It says «пуст» about the INDEX and not about the configuration, because an empty
// index is all the server observed. A configuration that exists and was never dumped
// produces the same empty index as a path that points at nothing.
//
// Customer-facing RU: no тире.
const emptyIndexMessage = "Индекс пуст: в каталоге, указанном в --dump, не найдено ни одного " +
	"файла .bsl.\n\nПроверьте два момента:\n" +
	"1. Указан ли в --dump путь к каталогу выгрузки конфигурации.\n" +
	"2. Выполнена ли сама выгрузка: Конфигуратор, Конфигурация -> Выгрузить конфигурацию в файлы."

// noModulesForFiltersMessage replaces «Ничего не найдено» when the filters select
// no module: the query was compared with nothing, so the answer is about the filters.
const noModulesForFiltersMessage = "По выбранным фильтрам модули в индексе не найдены. " +
	"Проверьте написание, регистр и сочетание фильтров category, module и namespace.\n"

// noExtensionModulesMessage answers namespace=ext over an index without extension
// modules, where no spelling of the other filters would help.
const noExtensionModulesMessage = "В индексе нет модулей расширений. Уберите фильтр namespace.\n"

type indexOpening struct {
	waited time.Duration
}

func (e *indexOpening) Error() string {
	msg := "После запуска сервер ещё готовит индекс. Поиск по выгрузке пока не отвечает."
	if e.waited > 0 {
		msg += fmt.Sprintf(" Время ожидания: %.0f с.", e.waited.Seconds())
	}
	return msg + " Повторите вызов через несколько секунд."
}

func waitForInitialIndex(ctx context.Context, index *dump.Index) error {
	if index.Ready() || index.BuildError() != nil {
		return nil
	}
	start := time.Now()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-index.Done():
	case <-ctx.Done():
	case <-timer.C:
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The timer may fire alongside Done. Let SearchWithSelection report a
	// completed build failure or use the newly attached generation.
	if !index.Ready() && index.BuildError() == nil {
		return &indexOpening{waited: time.Since(start)}
	}
	return nil
}

// schemaArguments returns the argument names the published schema of a tool lists.
func schemaArguments(tool *mcp.Tool) map[string]json.RawMessage {
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(tool.InputSchema.(json.RawMessage), &schema); err != nil {
		// Programming error: the schema is a literal, should never fail.
		panic("failed to read the schema of " + tool.Name + ": " + err.Error())
	}
	return schema.Properties
}

// decodeKnownArguments decodes the arguments of a tool and refuses a top-level name
// that is not in known. The names are compared exactly, as the schema compares them.
// json.Decoder.DisallowUnknownFields is not enough: it takes "Path" for "path", and
// the later of the two replaces the filter. Arguments that are not a JSON object
// hold no names, the decode itself reports them.
func decodeKnownArguments(raw json.RawMessage, known map[string]json.RawMessage, input any) error {
	var given map[string]json.RawMessage
	if json.Unmarshal(raw, &given) == nil {
		for _, name := range slices.Sorted(maps.Keys(given)) {
			if _, ok := known[name]; !ok {
				return fmt.Errorf("неизвестный аргумент %q", name)
			}
		}
	}
	if err := json.Unmarshal(raw, input); err != nil {
		return argumentDecodeError(err)
	}
	return nil
}

// NewSearchCodeHandler returns a ToolHandler that searches BSL code in a local dump.
//
// The handler is wrapped so every answer it gives carries the index-protection
// notice while the served generation is unprotected. search_code IS the index, so
// this is the surface where that state has to be visible; see index_notice.go.
func NewSearchCodeHandler(index *dump.Index) mcp.ToolHandler {
	return withIndexProtectionNotice(index, WithToolErrors(headingSearch, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var response *mcp.CallToolResult
		result, err := ExecuteSearchCode(ctx, index, req.Params.Arguments, SearchCodeOptions{})
		if err == nil {
			response = textResult(result.Text)
		}
		return response, err
	}))
}

// SearchCodeOptions controls presentation and optional evidence for an empty selection.
type SearchCodeOptions struct {
	ExtensionSmart bool // Caller resolved an explicit extensions category.
	DisplayMatch   MatchDisplayFunc
	DisplayQuery   func(string) string
	RetiredNotice  string // Optional caller-specific message for a retired index.
}

// SearchCodeResult exposes the same rendered answer as search_code and the
// measurements needed by callers that require a complete read.
type SearchCodeResult struct {
	SmartEmpty *dump.SmartEmptyEvidence // nil if unavailable. Incomplete still applies.
	Text       string
	Mode       dump.SearchMode
	Stats      dump.SearchStats // Counts from smart, exact and regex.
	Shown      int
	Freshness  dump.SearchFreshness
	Incomplete bool
}

func (opts SearchCodeOptions) freshnessNotice(freshness dump.SearchFreshness) string {
	if freshness == dump.SearchRetired && opts.RetiredNotice != "" {
		return opts.RetiredNotice
	}
	return searchFreshnessNotice(freshness)
}

// ExecuteSearchCode runs the search_code contract against the caller's index.
// It returns typed protocol errors and operational errors for the caller's
// tool wrapper. The caller owns index-protection notices.
func ExecuteSearchCode(ctx context.Context, index *dump.Index, raw json.RawMessage, opts SearchCodeOptions) (*SearchCodeResult, error) {
	known := schemaArguments(SearchCodeTool())
	var input searchCodeInput
	// A misspelled filter must be refused: dropped in silence, it turns a
	// filtered search into a search over the whole dump.
	if err := decodeKnownArguments(raw, known, &input); err != nil {
		return nil, InvalidParams(err)
	}
	var path string
	var offset JSONInteger
	if input.Path != nil {
		if err := json.Unmarshal(input.Path, &path); err != nil || string(input.Path) == "null" {
			return nil, InvalidParams(fmt.Errorf("аргумент path должен быть: строка"))
		}
		if path == "" {
			return nil, fmt.Errorf("path: укажите непустой путь")
		}
	}
	if input.Offset != nil {
		if string(input.Offset) == "null" {
			return nil, InvalidParams(fmt.Errorf("аргумент offset должен быть: целое число"))
		}
		if err := offset.unmarshalJSON(input.Offset, "offset"); err != nil {
			return nil, InvalidParams(argumentDecodeError(err))
		}
	}
	if (input.Path != nil || input.Offset != nil) && input.Mode != "exact" && input.Mode != "regex" {
		return nil, fmt.Errorf("path и offset доступны только в режимах exact и regex")
	}
	terms, err := validateSearchTerms(raw, input)
	if err != nil {
		return nil, err
	}

	limit := clampLimit(int(input.Limit), defaultSearchLimit, maxSearchLimit)
	var mode dump.SearchMode
	switch input.Mode {
	case "regex":
		mode = dump.SearchModeRegex
	case "exact":
		mode = dump.SearchModeExact
	case "all_of":
	case "smart", "":
		mode = dump.SearchModeSmart
	default:
		return nil, fmt.Errorf("unknown mode: %q (allowed: smart, regex, exact, all_of)", input.Mode)
	}

	// A namespace outside the declared enum is REFUSED rather than filtered
	// with. The filter selects by exact term, so an unrecognised value selects
	// nothing and would come back as «Ничего не найдено» — a sentence about the
	// configuration, answering a question that was never asked. Refusing says
	// which value was not understood, which is the difference between an empty
	// configuration and a misspelled filter.
	if input.Namespace != "" && input.Namespace != extNamespaceValue {
		return nil, fmt.Errorf("unknown namespace: %q (allowed: %s)", input.Namespace, extNamespaceValue)
	}

	if err := waitForInitialIndex(ctx, index); err != nil {
		return nil, err
	}
	params := dump.SearchParams{
		Query:     input.Query,
		Namespace: input.Namespace,
		Category:  input.Category,
		Module:    input.Module,
		Mode:      mode,
		Limit:     limit,
	}
	if input.Mode == "all_of" {
		return searchAllOf(ctx, index, terms, params, opts)
	}
	extension := opts.ExtensionSmart && mode == dump.SearchModeSmart && input.Namespace == extNamespaceValue
	var matches []dump.Match
	var stats dump.SearchStats
	var selection dump.SearchSelection
	if extension {
		matches, stats, selection, err = index.SearchExtensionSmart(params)
	} else {
		matches, stats, selection, err = index.SearchPageWithSelection(params, path, int(offset))
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	query := input.Query
	if opts.DisplayQuery != nil {
		query = opts.DisplayQuery(query)
	}

	paths := index.SearchResultPaths(selection, matches)
	var freshness dump.SearchFreshness
	if mode != dump.SearchModeSmart {
		freshness = index.SearchSelectionFreshness(selection)
		if freshness == dump.SearchRetired {
			paths = nil
		}
	}
	var observation dump.SmartEmptyEvidence
	var verified bool
	empty := stats.Total == 0 && len(matches) == 0 && stats.Unreadable == 0 && stats.Unscanned == 0
	emptyExtension := extension && stats.ScopedModules > 0 && empty
	if emptyExtension {
		observation, verified, err = index.ExtensionSmartEvidence(ctx, selection)
		if err != nil {
			return nil, fmt.Errorf("search: %w", err)
		}
	}
	body := emptyIndexMessage
	if stats.Total != 0 || !selection.Empty() {
		page := searchPageOutput{emptyExtension: emptyExtension, limit: limit, offset: int(offset), filtered: path != "", noExtensions: input.Namespace != "" && selection.NoExtensions(), freshness: freshness}
		body = formatSearchResultWithPaths(matches, stats, query, mode, opts.DisplayMatch, paths, &page)
		if mode != dump.SearchModeSmart {
			freshness = index.SearchSelectionFreshness(selection)
			if freshness != page.freshness {
				page.freshness = freshness
				if freshness == dump.SearchRetired {
					paths = nil
				}
				body = formatSearchResultWithPaths(matches, stats, query, mode, opts.DisplayMatch, paths, &page)
			}
		}
	}
	var evidence *dump.SmartEmptyEvidence
	if emptyExtension {
		freshness = index.SearchSelectionFreshness(selection)
		if verified && freshness == dump.SearchCurrent {
			evidence = &observation
		}
	} else if mode == dump.SearchModeSmart {
		freshness = selection.Freshness()
	}
	if freshness == dump.SearchCurrent && !selection.Empty() && empty {
		age, known := selection.CheckAge()
		if observation.Incomplete {
			body += "\n" + searchCheckAge(age, known) + "\n"
		} else {
			body += "\n" + searchCheckHint(age, known)
		}
	}
	if notice := opts.freshnessNotice(freshness); notice != "" {
		body = noticedBody(body, notice, false)
	}
	return &SearchCodeResult{
		Text: body, Mode: mode, Stats: stats, Shown: len(matches),
		SmartEmpty: evidence, Freshness: freshness, Incomplete: stats.Unreadable != 0 || stats.Unscanned != 0 || observation.Incomplete,
	}, nil
}

func searchCheckAge(age time.Duration, known bool) string {
	message := "Время последней сверки индекса с выгрузкой неизвестно."
	if known {
		if age < time.Second {
			message = "Состав выгрузки сверяли с индексом менее секунды назад."
		} else {
			message = fmt.Sprintf("Состав выгрузки сверяли с индексом %d с назад.", age/time.Second)
		}
	}
	return message
}

func searchCheckHint(age time.Duration, known bool) string {
	return searchCheckAge(age, known) + " Если выгрузку недавно обновили, после завершения выгрузки вызовите reload_dump и повторите поиск.\n"
}

func searchFreshnessNotice(status dump.SearchFreshness) string {
	switch status {
	case dump.SearchRefreshing:
		return "> Внимание: выгрузка изменилась. Поиск использует прежний индекс, пока готовится новый. Повторите поиск позже.\n"
	case dump.SearchStale:
		return "> Внимание: выгрузка изменилась, а индекс ещё не обновлён. После завершения выгрузки вызовите reload_dump. Если обновление не удаётся, проверьте доступ к выгрузке и возможность записи в каталог кэша.\n"
	case dump.SearchRetired:
		return "> Внимание: ответ получен по предыдущему индексу. Новый индекс уже подключён, повторите search_code.\n"
	case dump.SearchUnsigned:
		return "> Диагностика: для этого индекса автоматическая проверка выгрузки недоступна. После повторной выгрузки перезапустите сервер. Для автоматических обновлений укажите доступный для записи --cache-dir.\n"
	default:
		return ""
	}
}

// MatchDisplay holds the display name and optional prefix for a search match.
type MatchDisplay struct {
	Prefix      string // e.g. "[Расш] " for extension modules
	DisplayName string // module name shown to the user
}

// MatchDisplayFunc transforms a module name into a display name with an
// optional prefix. When nil is passed to FormatSearchResult, the module
// name is used as-is with no prefix (default community behavior).
type MatchDisplayFunc func(moduleName string) MatchDisplay

// FormatSearchResult formats search matches into markdown text.
//
// displayFn is optional. When nil, each match's Module field is used as the
// display name with no prefix (community behavior). Callers that need to
// decorate module names (e.g. marking extension modules) can pass a custom
// MatchDisplayFunc.
//
// It carries no shortfall information, so it renders every answer as one whose
// count the body can support. Callers that obtain their count from
// dump.Index.SearchWithStats should call FormatSearchResultWithStats instead;
// this signature is kept for callers outside this module.
func FormatSearchResult(matches []dump.Match, total int, query string, mode dump.SearchMode, displayFn MatchDisplayFunc) string {
	return FormatSearchResultWithStats(matches,
		dump.SearchStats{Total: total, Unit: dump.SearchUnitFor(mode)}, query, mode, displayFn)
}

// countNoun is the RU genitive-plural noun for what a search counted, used
// wherever the number is printed.
//
// THE HEADER USED ONE WORD FOR THREE DIFFERENT QUANTITIES. «(N совпадений)» meant
// modules in smart and lines in regex/exact, and the reader had no way to tell.
// Measured on a 13575-file dump, one query «Процедура», limit 500: smart 11788,
// regex 203718, exact 204795, all rendered by that one sentence. A customer read
// 2150 off it and went looking for 2150 lines.
//
// The unit comes from the SearchStats the engine stamped. A stats value built by
// hand and never filled in resolves through dump.SearchUnitFor, the single mapping
// the engine itself uses, rather than through a default here: a default here is the
// assumption that produced the shared label.
//
// Customer-facing RU: no тире.
func countNoun(unit dump.SearchUnit, mode dump.SearchMode) string {
	if unit == "" {
		unit = dump.SearchUnitFor(mode)
	}
	switch unit {
	case dump.SearchUnitLines:
		return "строк"
	case dump.SearchUnitFragments:
		return "фрагментов"
	}
	return "модулей"
}

// smartOneLinePerModuleNote is the route to the results smart cannot give.
//
// Smart ranks modules by match class and TF-IDF. This formatter
// shows one line from each. That is why a customer searching «Процедура» saw line
// numbers that never went past twenty. They were first occurrences, and the
// definition he wanted, on line 1198 of a module whose first hit is on line 199,
// was not in the answer and nothing said it existed.
//
// The note is printed only when at least one shown module HAS more matching lines
// than the one shown, so it appears exactly when it is actionable and an answer
// that is already complete stays quiet.
//
// Customer-facing RU: no тире.
const smartOneLinePerModuleNote = "> Режим smart ранжирует модули и показывает по одной строке " +
	"из каждого, поэтому число в заголовке считает модули, а не строки. Для построчного поиска " +
	"используйте exact отдельно для каждого нужного слова или написания либо regex с выражением, " +
	"перечисляющим нужные варианты. При необходимости сузьте поиск фильтрами category и module.\n"

// FormatSearchResultWithStats formats search matches into markdown text and
// keeps the answer consistent with its own count.
//
// The count and the matches come from different halves of the search: the count
// from the index, the matches from a render path that re-reads each hit's module
// and drops the ones whose file has changed or vanished (dump.Index.GetContent).
// The drop is right, but silently it produces «(386 совпадений)» over
// «Ничего не найдено». So when a hit was dropped, the header stops presenting the
// number as a plain result count and names it as the index's, next to what the
// body actually holds, and the footer says how many are missing and why.
//
// The two causes of a short answer are reported separately because their
// remedies are opposite: a limit that truncated is fixed by a bigger limit, a
// module that cannot be re-read is fixed by re-running the dump and calling
// reload_dump. Neither remedy does anything for the other cause.
//
// WHAT AN ORDINARY ANSWER LOOKS LIKE MOVED, IN MORE THAN ONE PLACE, and this list
// is here because a shorter account of it was written first and was false. It is
// not a summary «except for X»: every entry below changes a rendered answer that
// carries nothing hostile at all, and each one is named with the test that pins
// it, so reverting any of them turns that test red rather than editing this list.
//
//   - The query in the header lost its ASCII quotes and gained a code span
//     (searchResultHeading; TestSearchResultHeaderKeepsTheCallersQuery).
//   - The module key in each hit heading gained a code span
//     (searchHitHeading; TestSearchHeadingKeepsTheCustomerText).
//   - The count label stopped saying «совпадений» and now names its unit, as
//     «модулей с совпадениями: N» or «строк с совпадениями: N»
//     (countNoun; TestSearchHeaderNamesWhatItCounted).
//   - The shortfall note carries the SAME unit noun instead of «совпадений»
//     (searchShortfallNote; TestSearchShortfallNoteNamesTheSameUnitAsTheHeader).
//   - A hit whose module matched on more than one line gained a field,
//     «, строк с совпадениями в модуле: K»
//     (TestSmartHitSaysHowManyLinesOfTheModuleMatched).
//
// The fenced module body is the one change that is NOT in this list, because it is
// byte-identical on a body carrying no backtick; see tools/toolerror.go:fencedAs.
func FormatSearchResultWithStats(matches []dump.Match, stats dump.SearchStats, query string, mode dump.SearchMode, displayFn MatchDisplayFunc) string {
	return formatSearchResultWithPaths(matches, stats, query, mode, displayFn, nil, nil)
}

type searchPageOutput struct {
	emptyExtension bool
	limit, offset  int
	filtered       bool
	noExtensions   bool // namespace=ext over an index without extension modules
	freshness      dump.SearchFreshness
}

func (p searchPageOutput) requiresRestart() bool {
	return p.freshness == dump.SearchRetired || p.freshness == dump.SearchRefreshing || p.freshness == dump.SearchStale
}

func formatSearchResultWithPaths(matches []dump.Match, stats dump.SearchStats, query string, mode dump.SearchMode, displayFn MatchDisplayFunc, paths map[string]string, page *searchPageOutput) string {
	linePage := page != nil && (mode == dump.SearchModeExact || mode == dump.SearchModeRegex)
	limit := 0
	if page != nil {
		limit = page.limit
	}
	var b strings.Builder
	noun := countNoun(stats.Unit, mode)
	fragments := stats.Unit == dump.SearchUnitFragments

	if fragments {
		b.WriteString(searchResultHeading(query, fmt.Sprintf("%s в выдаче: %d", noun, stats.Total)))
	} else if stats.Unreadable > 0 {
		b.WriteString(searchResultHeading(query, fmt.Sprintf(
			"%s с совпадениями в индексе: %d, показано %d", noun, stats.Total, len(matches))))
	} else {
		b.WriteString(searchResultHeading(query, fmt.Sprintf(
			"%s с совпадениями: %d", noun, stats.Total)))
	}

	if linePage && stats.Unscanned > 0 {
		fmt.Fprintf(&b, "> Просмотр неполный: непросмотренных модулей %d. Счёт и offset относятся только к прочитанным модулям. Продолжение применимо при неизменном составе прочитанных модулей. После восстановления доступа вызовите reload_dump и начните с offset=0.\n", stats.Unscanned)
	}
	if linePage && page.requiresRestart() {
		b.WriteString("> После обновления индекса повторите поиск с offset=0.\n")
	}
	if len(matches) == 0 {
		if linePage && stats.Total > 0 && page.offset >= stats.Total {
			fmt.Fprintf(&b, "Для offset=%d результатов больше нет. Начните с offset=0.\n", page.offset)
			return b.String()
		}
		if linePage && stats.Unscanned > 0 {
			b.WriteString("В прочитанных модулях совпадений нет.\n")
			return b.String()
		}
		if stats.Unreadable == 0 {
			if page != nil && page.noExtensions {
				b.WriteString(noExtensionModulesMessage)
			} else if linePage && page.filtered && stats.ScopedModules == 0 {
				// The advice on reload_dump depends on the state of the index and is
				// given once, by searchCheckHint or searchFreshnessNotice.
				b.WriteString("По указанному path и выбранным фильтрам модули в индексе не найдены. Проверьте путь, регистр и фильтры.\n")
			} else if page != nil && stats.ScopedModules == 0 {
				b.WriteString(noModulesForFiltersMessage)
			} else if page == nil || !page.emptyExtension {
				b.WriteString("Ничего не найдено.\n")
			}
			return b.String()
		}
		// «Ничего не найдено» answers about the QUERY: it says the code does not
		// contain what was asked for. Here the code did contain it and the files
		// are gone, which is a different fact with a different remedy, so the
		// sentence must not be reused for it.
		b.WriteString("Ни одного совпадения показать не удалось.\n\n")
		b.WriteString(searchShortfallNote(stats, 0, noun, limit))
		return b.String()
	}

	moreLinesHidden := false
	for _, m := range matches {
		prefix := ""
		displayName := m.Module
		if displayFn != nil {
			d := displayFn(m.Module)
			prefix = d.Prefix
			displayName = d.DisplayName
		}

		// Line 0 means the module matched but no line of its current content
		// could be identified as the hit. Print neither a line number nor a code
		// block: quoting source that does not contain the query would present it
		// as the match.
		lineLabel := fmt.Sprintf("строка %d", m.Line)
		if m.Line == 0 {
			lineLabel = "строка не определена"
		}
		// One line is shown; say how many there are when there are more. A module
		// with a single matching line has nothing further to offer, and printing
		// «1» for it would put a number on every row of every ordinary answer.
		if !fragments && m.LinesMatched > 1 {
			moreLinesHidden = true
			lineLabel += fmt.Sprintf(", строк с совпадениями в модуле: %d", m.LinesMatched)
		}

		// NO SCORE IS PRINTED, and the reason is the row SHAPE rather than the
		// number's usefulness.
		//
		// It used to be appended under `mode == smart && m.Score > 0`. Score is
		// filled in by the engine window and by nothing else, so a row that reached
		// this loop by any other route carried 0 and rendered a different shape from
		// the row above it: same tool, same answer, same mode, two layouts. A
		// renderer whose row shape follows the retrieval path publishes an
		// implementation detail as though it were a fact about the code, and it was
		// the last thing keeping one question answerable several ways after the
		// result set and its order had both been made stable.
		//
		// MADE UNCONDITIONAL THE OTHER WAY IT WOULD LIE. Printing «score: 0.000» for
		// a row the engine never scored states a measurement that was not taken, and
		// makes an unscored row indistinguishable from a genuinely worst-ranked one.
		// Gating on the whole set's provenance instead would only move the same
		// conditionality from the row up to the answer.
		//
		// Scores are only comparable within a match class for the same query.
		// The order of the rows conveys the overall ranking.
		b.WriteString(searchHitHeading(prefix, displayName, lineLabel))
		if path := paths[m.Module]; path != "" {
			b.WriteString("Файл в выгрузке " + inlineCode(path) + "\n")
		}

		if m.Line == 0 {
			b.WriteString("Модуль найден полнотекстовым поиском, точная строка в текущем содержимом файла не определена.\n\n")
			continue
		}

		// THE BODY IS THE CUSTOMER'S TOO, and it was the one thing in this loop that
		// was not contained. searchHitHeading, called at the top of this same
		// iteration, runs the module NAME through inlineCode, whose delimiter is
		// measured from the payload; the body went between a FIXED three backticks. A .bsl line that is three backticks at the
		// left margin closes that block, and everything after it in the answer is free
		// markdown in a channel the model reads as this server's own words. It is not
		// hypothetical content: of the 13575 modules of dumps/dump_bsl exactly one
		// carries ```, on two lines inside a 1C multi-line string literal, so the shape
		// occurs in real sources. That file is harmless TODAY for reasons that belong
		// to it and not to this renderer: both lines open with eight tabs and a «|»
		// continuation marker, and a closing fence must hold nothing but backticks.
		// The corpus has no backticks-only line at all and its longest run is three.
		b.WriteString(fencedAs(m.Context, "bsl"))
		b.WriteString("\n\n")
	}

	if linePage {
		b.WriteString(searchPageNote(stats, len(matches), *page))
	} else if stats.Total > len(matches) {
		b.WriteString(searchShortfallNote(stats, len(matches), noun, limit))
	}
	if moreLinesHidden {
		b.WriteString(smartOneLinePerModuleNote)
	}

	return b.String()
}

// searchResultHeading renders the `## ` line that opens a search answer.
//
// THE QUERY IN IT IS THE CALLER'S, AND IT REACHED THIS LINE THROUGH A BARE %s
// BETWEEN TWO ASCII QUOTES. Quotes are not a container: they are two ordinary
// characters that no renderer treats as a boundary. Measured on the real binary,
// against a two module dump, ALL EIGHT of the break spellings headingBreakReplacer
// knows escaped this heading, each of them putting the rest of the query on its own
// line as free markdown:
//
//	## Результаты поиска "Процедура
//	## ВНИМАНИЕ QCRINJECT" (строк с совпадениями: 0)
//
// THIS ONE IS REFLECTED, which is what makes it worse than the module name beside
// it. searchHitHeading renders a name that had to be created on the customer's disk
// first; this line renders whatever arrived in the tool call, so it needs no index
// content at all and the same request produces the forgery on any server.
//
// WHY inlineCode AND NOT ONLY THE BREAK REPLACER. The replacer answers the end of
// the line and nothing else, and the query is the one argument in this package most
// likely to carry live markup for entirely innocent reasons: in regex mode it IS a
// pattern, so `*`, `[`, `]`, `#` and a backtick are ordinary content of a correct
// query. Measured on the same binary, all three went through raw:
//
//	## Результаты поиска "**QCRINJECT**" (...)
//	## Результаты поиска "[QCRINJECT](http://x)" (...)
//
// A lone backtick is the sharpest of them: it opens a span this file never closes,
// and the answer below is built of fenced blocks. So the query is contained by the
// SAME mechanism the module name is, for the same reason, and inlineCode explains
// which bound each half of it answers.
//
// THE ASCII QUOTES ARE GONE WITH IT, deliberately, and this changes what an
// ordinary answer looks like: `## Результаты поиска "Процедура" (...)` becomes
// `## Результаты поиска ` + "`Процедура`" + ` (...)`. Keeping both would delimit the
// datum twice and would leave a reader unable to tell which pair is ours. The code
// span is the quoting, exactly as it is in searchHitHeading.
//
// AN EMPTY QUERY RENDERS AS NOTHING, since inlineCode("") is "". search_code cannot
// produce that (the handler rejects an empty query before this is reached), but
// FormatSearchResult is exported for callers outside this module, so the behaviour
// is pinned by a test rather than left to be discovered.
//
// ONE SEAM. This used to be two Fprintf calls carrying two copies of the query, and
// two copies is how one of them keeps the old behaviour after the other is fixed.
// counts is what goes in the parentheses and is built by the caller from numbers and
// from countNoun, all of them ours.
//
// Customer-facing RU: no тире.
func searchResultHeading(query, counts string) string {
	return fmt.Sprintf("## Результаты поиска %s (%s)\n\n", inlineCode(query), counts)
}

// searchHitHeading renders the `### ` line for one rendered match.
//
// THE NAME IN IT IS THE CUSTOMER'S, NOT OURS. A module key is built from the
// DIRECTORY NAMES in the dump, so every rune of displayName came off the
// customer's disk, and it reached this heading through a bare %s. A name that
// ends its line writes free markdown into an answer a model reads as this
// server's own words: measured, «Справочник.А\n### ВНИМАНИЕ: индекс исправен»
// renders as a second heading and a paragraph of instructions, outside every
// block this file opened.
//
// SO THE NAME IS CONTAINED, NOT CORRECTED, and inlineCode explains which bound
// each half of it answers. The distinction is the one index_notice.go already
// drew for these same keys when the collapse notice was fenced: a real customer
// tree holds «Доработки — копия», the тире in it is the CUSTOMER'S DATA and not
// prose this project wrote, and inside a code context a dash is data. Stripping
// it would be corruption dressed as compliance. The house rule about тире
// governs the sentences around the name, and those are still ours: this line's
// own words are «строка», «строка не определена» and «строк с совпадениями в
// модуле», all of them outside the span. («score» was a fourth until the label
// stopped carrying one; see FormatSearchResultWithStats for why it went.)
//
// THE PREFIX IS THE CALLER'S DECORATOR (nil displayFn in this module, so it is
// always empty here; an importer uses it for markers like «[Расш] »). It stays
// OUTSIDE the span, because putting a label inside the code marks would present
// it as part of the name, and it goes through the break replacer because a
// break in it ends this line exactly as one in the name would.
//
// ONE SEAM, deliberately. This used to be two Fprintf calls with two copies of
// the format string, differing only in a trailing score, and two copies is how
// one of them keeps the old behaviour after the other is fixed. Folding the score
// into the label left ONE place a name can enter a heading, and that is why the
// score could later be dropped by editing a single caller: the seam outlived the
// thing it was opened for.
func searchHitHeading(prefix, displayName, label string) string {
	return fmt.Sprintf("### %s%s (%s)\n",
		headingBreakReplacer.Replace(prefix), inlineCode(displayName), label)
}

func searchPageNote(stats dump.SearchStats, shown int, page searchPageOutput) string {
	var b strings.Builder
	if page.offset > 0 {
		fmt.Fprintf(&b, "> Позиции выдачи %d–%d из %d строк.\n", page.offset+1, page.offset+shown, stats.Total)
	}
	if !page.requiresRestart() && page.offset < stats.Total && shown < stats.Total-page.offset {
		if page.offset == 0 {
			fmt.Fprintf(&b, "> Показано %d из %d строк. ", shown, stats.Total)
		} else {
			b.WriteString("> ")
		}
		fmt.Fprintf(&b, "Повторите тот же поиск с offset=%d.", page.offset+shown)
		if !page.filtered {
			b.WriteString(" Чтобы сузить поиск, укажите path и начните с offset=0.")
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// searchShortfallNote explains why the body carries fewer matches than the index
// counted, per cause and with the remedy that belongs to it.
//
// shown is the number of matches rendered. stats.Unreadable of the hits the limit
// selected were dropped as unreadable; whatever the index counts beyond those two
// never left the index at all and is the ordinary limit truncation.
// noun is what stats.Total counted, in the genitive plural, and it is the SAME
// word the header used: a reader who is told «модулей» above and «совпадений»
// below has been given two labels for one number and learnt nothing from either.
//
// IT NAMES NO CAUSE FOR THE DROPPED HITS, and it used to name two. The clause read
// «эти модули не удалось перечитать, файлы изменились или удалены уже после того,
// как построен индекс», and dump.SearchStats.Unreadable does not carry a cause at
// all: its one producer is searchSmart, which receives `false` from
// dump.Index.GetContent and nothing else. GetContent has five ways of answering
// false; the first, an index that is not ready, cannot be one of them because
// SearchWithStats refuses before it reaches a mode. That leaves FOUR, and the
// sentence was false of most of them:
//
//	!hasPath              no file is recorded behind the key
//	!pathWithinRoot       the real path does not resolve, OR resolves outside the
//	                      dump root. A DELETED file lands here and so does a file
//	                      that is present and readable and reached through a
//	                      symlink leaving the root, which is the planted-dump
//	                      containment refusal working exactly as designed
//	refusedAsUnreadable   the per-generation negative set holds the key whatever
//	                      the file is doing now, until a reload drops the set
//	a read error          including EMFILE / ENFILE, which
//	                      readFailureSaysSomethingAboutTheFile documents as facts
//	                      about the process and the machine and not about the file
//
// «Удалены» is true of one arm of the second. «Изменились» is true of NONE of
// them: a file whose (mtime, size) stamp has moved is not refused, it is re-read
// and served, so a merely changed file cannot produce this note. What shipped told
// a customer their file had been deleted while this product was declining to
// follow a link out of the dump root, and sent them to rebuild the whole dump over
// it. The wording now states the one thing the search observed, which is that the
// content did not arrive.
//
// THE REMEDY STAYS, because it is the one action that clears the state on all four:
// a fresh dump has no stale path, no escaping link and no missing file, and
// reload_dump drops the negative set with the generation.
func searchShortfallNote(stats dump.SearchStats, shown int, noun string, limit int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "> Показано %d из %d %s.", shown, stats.Total, noun)

	if stats.Unreadable == 0 {
		// Nothing was dropped, so the only cause is the caller's own limit.
		if limit == maxSearchLimit {
			b.WriteString(" Уточните запрос или фильтры.\n")
		} else {
			b.WriteString(" Уточните поиск или увеличьте limit.\n")
		}
		return b.String()
	}

	fmt.Fprintf(&b, " Ещё %d отобрано, но не показано: получить содержимое этих модулей "+
		"не удалось. Число в заголовке взято из индекса и их всё ещё учитывает. "+
		"Выполните выгрузку конфигурации заново и вызовите reload_dump.", stats.Unreadable)

	if stats.Total > shown+stats.Unreadable {
		if limit == maxSearchLimit {
			b.WriteString(" Остальные совпадения в limit не поместились. Уточните запрос или фильтры.")
		} else {
			b.WriteString(" Остальные совпадения в limit не поместились: уточните поиск или увеличьте limit.")
		}
	}

	b.WriteString("\n")
	return b.String()
}
