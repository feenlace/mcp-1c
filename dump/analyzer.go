package dump

import (
	"slices"
	"strings"
	"sync"

	"github.com/blevesearch/bleve/v2/analysis"
	_ "github.com/blevesearch/bleve/v2/analysis/analyzer/custom"
	_ "github.com/blevesearch/bleve/v2/analysis/token/lowercase"
	_ "github.com/blevesearch/bleve/v2/analysis/tokenizer/unicode"
	_ "github.com/blevesearch/bleve/v2/analysis/tokenizer/whitespace"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/registry"

	"github.com/feenlace/mcp-1c/bsl"
)

const (
	analyzerBSL           = "bsl"
	tokenFilterBSLSynonym = "bsl_synonym"
)

// bslSynonymFilter expands tokens with BSL bilingual synonyms.
// For each token, if a synonym exists (e.g., "процедура" <-> "procedure"),
// both the original and the synonym are emitted at the same position.
type bslSynonymFilter struct {
	synonyms map[string]string
}

func newBSLSynonymFilter() *bslSynonymFilter {
	return &bslSynonymFilter{synonyms: buildSynonymMap()}
}

func (f *bslSynonymFilter) Filter(input analysis.TokenStream) analysis.TokenStream {
	output := make(analysis.TokenStream, 0, len(input)*2)
	for _, token := range input {
		output = append(output, token)
		term := string(token.Term)
		if syn, ok := f.synonyms[term]; ok {
			output = append(output, &analysis.Token{
				Term:     []byte(syn),
				Position: token.Position,
				Start:    token.Start,
				End:      token.End,
				Type:     token.Type,
			})
		}
	}
	return output
}

func init() {
	// Register the BSL synonym token filter in the global Bleve registry.
	// This allows referencing it by name in custom analyzer configs.
	err := registry.RegisterTokenFilter(tokenFilterBSLSynonym,
		func(config map[string]any, cache *registry.Cache) (analysis.TokenFilter, error) {
			return newBSLSynonymFilter(), nil
		},
	)
	if err != nil {
		panic("failed to register BSL synonym token filter: " + err.Error())
	}
}

var priorCodeSynonyms = map[string][2]string{
	"Log":   {"Лог", "Log"},
	"Log10": {"Лог10", "Log10"},
	"УникальныйИдентификатор":                       {"НовыйУникальныйИдентификатор", "NewUUID"},
	"КоллекцияКолонокТаблицыЗначений.Добавить":      {"ТаблицаЗначений.Колонки.Добавить", "ValueTable.Columns.Add"},
	"СправочникМенеджер.НайтиПоНаименованию":        {"Справочники.НайтиПоНаименованию", "Catalogs.FindByDescription"},
	"СправочникМенеджер.НайтиПоКоду":                {"Справочники.НайтиПоКоду", "Catalogs.FindByCode"},
	"СправочникМенеджер.ПустаяСсылка":               {"Справочники.ПустаяСсылка", "Catalogs.EmptyRef"},
	"СправочникМенеджер.СоздатьЭлемент":             {"Справочники.СоздатьЭлемент", "Catalogs.CreateItem"},
	"ДокументМенеджер.СоздатьДокумент":              {"Документы.СоздатьДокумент", "Documents.CreateDocument"},
	"ДокументМенеджер.НайтиПоНомеру":                {"Документы.НайтиПоНомеру", "Documents.FindByNumber"},
	"РежимЗаписиДокумента.Проведение":               {"ДокументОбъект.Провести", "DocumentObject.Post"},
	"РежимЗаписиДокумента.ОтменаПроведения":         {"ДокументОбъект.ОтменитьПроведение", "DocumentObject.UndoPosting"},
	"РегистрСведенийМенеджер.СоздатьМенеджерЗаписи": {"РегистрыСведений.СоздатьМенеджерЗаписи", "InformationRegisters.CreateRecordManager"},
	"РегистрСведенийМенеджер.СоздатьНаборЗаписей":   {"РегистрыСведений.СоздатьНаборЗаписей", "InformationRegisters.CreateRecordSet"},
	"РегистрСведенийМенеджерЗаписи.Записать":        {"МенеджерЗаписи.Записать", "RecordManager.Write"},
	"РегистрСведенийМенеджерЗаписи.Прочитать":       {"МенеджерЗаписи.Прочитать", "RecordManager.Read"},
	"РегистрСведенийНаборЗаписей.Записать":          {"НаборЗаписей.Записать", "RecordSet.Write"},
	"ВидДвиженияНакопления.Приход":                  {"ВидДвиженияНакопления.Приход", "AccumulationMovementType.Receipt"},
	"ВидДвиженияНакопления.Расход":                  {"ВидДвиженияНакопления.Расход", "AccumulationMovementType.Expense"},
	"ДокументОбъект.Движения":                       {"Движения", "Movements"},
}

// The persisted analyzer uses the historical heading pairs. Preserve these
// pairs and their order when correcting or removing help articles, so existing
// generations keep their vocabulary and query expansion.
func codeSynonymPairs() [][2]string {
	removedBefore := map[string][2]string{
		"КаталогВременныхФайлов":   {"ОбъединитьПути", "CombinePath"},
		"ТекущаяУниверсальнаяДата": {"Спать", "Sleep"},
		"ДокументОбъект.Движения":  {"ОбщегоНазначения.СообщитьПользователю", "CommonModule.MessageToUser"},
	}
	pairs := make([][2]string, 0, len(bsl.PersistedFunctions)+len(removedBefore))
	for _, f := range bsl.PersistedFunctions {
		if pair, ok := removedBefore[f.Name]; ok {
			pairs = append(pairs, pair)
		}
		pair, ok := priorCodeSynonyms[f.Name]
		if !ok {
			pair = [2]string{f.Name, f.NameEn}
		}
		pairs = append(pairs, pair)
	}
	return pairs
}

// buildSynonymMap returns a bidirectional map of BSL synonyms (lowercase).
// Sources: ~40 hardcoded language keyword pairs + built-in function pairs.
func buildSynonymMap() map[string]string {
	// BSL language keywords (Russian <-> English).
	keywords := map[string]string{
		"процедура":          "procedure",
		"конецпроцедуры":     "endprocedure",
		"функция":            "function",
		"конецфункции":       "endfunction",
		"если":               "if",
		"тогда":              "then",
		"иначе":              "else",
		"иначеесли":          "elsif",
		"конецесли":          "endif",
		"для":                "for",
		"каждого":            "each",
		"из":                 "in",
		"по":                 "to",
		"цикл":               "do",
		"пока":               "while",
		"конеццикла":         "enddo",
		"возврат":            "return",
		"попытка":            "try",
		"исключение":         "except",
		"конецпопытки":       "endtry",
		"новый":              "new",
		"перем":              "var",
		"экспорт":            "export",
		"знач":               "val",
		"не":                 "not",
		"и":                  "and",
		"или":                "or",
		"истина":             "true",
		"ложь":               "false",
		"неопределено":       "undefined",
		"выбрать":            "select",
		"где":                "where",
		"как":                "as",
		"левое":              "left",
		"внутреннее":         "inner",
		"соединение":         "join",
		"сгруппировать":      "group",
		"упорядочить":        "order",
		"имеющие":            "having",
		"различные":          "distinct",
		"объединить":         "union",
		"выразить":           "cast",
		"количество":         "count",
		"сумма":              "sum",
		"максимум":           "max",
		"минимум":            "min",
		"среднее":            "avg",
		"добавитьобработчик": "addhandler",
		"вызватьисключение":  "raise",
		"выполнить":          "execute",
		"перейти":            "goto",
		"продолжить":         "continue",
		"прервать":           "break",
	}

	m := make(map[string]string, len(keywords)*2+len(bsl.PersistedFunctions)*2)

	for ru, en := range keywords {
		if ru == en {
			continue
		}
		m[ru] = en
		m[en] = ru
	}

	// Built-in pairs, including historical headings used by existing indexes.
	// Skip the pair entirely if either key already exists (avoids broken
	// bidirectional chains when a keyword and a built-in share an English name).
	for _, pair := range codeSynonymPairs() {
		ru := strings.ToLower(pair[0])
		en := strings.ToLower(pair[1])
		if ru == "" || en == "" || ru == en {
			continue
		}
		_, ruExists := m[ru]
		_, enExists := m[en]
		if ruExists || enExists {
			continue
		}
		m[ru] = en
		m[en] = ru
	}

	return m
}

// searchSynonyms adds built-in pairs omitted from the persisted index analyzer.
func searchSynonyms(indexed map[string]string) map[string][]string {
	missing := make(map[string][]string)
	for _, pair := range codeSynonymPairs() {
		ru, en := strings.ToLower(pair[0]), strings.ToLower(pair[1])
		if ru == "" || en == "" || ru == en || indexed[ru] == en && indexed[en] == ru {
			continue
		}
		missing[ru] = append(missing[ru], en)
		missing[en] = append(missing[en], ru)
	}
	return missing
}

var (
	synonymMapOnce   sync.Once
	cachedSynonymMap map[string]string
	missingSynonyms  map[string][]string
	aliasSpellings   map[string]string
)

func initSearchSynonyms() {
	synonymMapOnce.Do(func() {
		cachedSynonymMap = buildSynonymMap()
		missingSynonyms = searchSynonyms(cachedSynonymMap)
		aliasSpellings = make(map[string]string)
		remember := func(spelling string) string {
			key := NFC(strings.ToLower(spelling))
			if _, present := aliasSpellings[key]; !present {
				aliasSpellings[key] = spelling
			}
			return key
		}
		for _, pair := range codeSynonymPairs() {
			remember(pair[0])
			remember(pair[1])
		}
		add := func(term, alias string) {
			if term != "" && alias != "" && term != alias &&
				cachedSynonymMap[term] != alias && !slices.Contains(missingSynonyms[term], alias) {
				missingSynonyms[term] = append(missingSynonyms[term], alias)
			}
		}
		addPair := func(ru, en string) {
			ru, en = remember(ru), remember(en)
			add(ru, en)
			add(en, ru)
		}
		for _, function := range bsl.BuiltinFunctions {
			addPair(function.Name, function.NameEn)
		}
		// Use full names of standard object and form events.
		for _, pair := range [][2]string{
			{"ПередЗаписью", "BeforeWrite"},
			{"ПриЗаписи", "OnWrite"},
			{"ОбработкаПроведения", "Posting"},
			{"ПриСозданииНаСервере", "OnCreateAtServer"},
			{"ПриОткрытии", "OnOpen"},
		} {
			addPair(pair[0], pair[1])
		}
	})
}

// BSLSearchAliases returns a fresh slice of direct aliases for a full BSL term.
// The lookup is case-insensitive and keeps dotted identifiers whole. The
// returned spellings preserve case so tokenizers can find compound boundaries.
func BSLSearchAliases(term string) []string {
	initSearchSynonyms()
	term = NFC(strings.ToLower(term))
	var aliases []string
	if indexed := cachedSynonymMap[term]; indexed != "" {
		aliases = append([]string{indexed}, missingSynonyms[term]...)
	} else {
		aliases = slices.Clone(missingSynonyms[term])
	}
	for i, alias := range aliases {
		if spelling := aliasSpellings[alias]; spelling != "" {
			aliases[i] = spelling
		}
	}
	return aliases
}

// buildBSLMapping creates the Bleve index mapping for BSL module documents.
// Fields: name (keyword), namespace (keyword), category (keyword), module (keyword),
// content (full-text with bsl analyzer).
// Default mapping is disabled; only "module" document type is indexed.
//
// A field added or removed here changes the LOGICAL index schema, so it must move
// dumpIndexSchemaVersion with it — otherwise a warm generation built without the
// field is adopted as current and every filter over that field silently selects
// nothing. See the BUMP PROTOCOL in generation.go.
func buildBSLMapping() *mapping.IndexMappingImpl {
	im := mapping.NewIndexMapping()

	// Register custom BSL analyzer: unicode tokenizer -> lowercase -> bsl_synonym.
	err := im.AddCustomAnalyzer(analyzerBSL, map[string]any{
		"type":          "custom",
		"tokenizer":     "unicode",
		"token_filters": []any{"to_lower", tokenFilterBSLSynonym},
	})
	if err != nil {
		// Programming error — analyzer config is static, should never fail.
		panic("failed to register BSL analyzer: " + err.Error())
	}

	// Keyword fields (exact match, no analysis).
	// Store=false: we never read these back from Bleve (content served from contentByName).
	nameField := mapping.NewKeywordFieldMapping()
	nameField.Store = false
	nameField.DocValues = false
	namespaceField := mapping.NewKeywordFieldMapping()
	namespaceField.Store = false
	namespaceField.DocValues = false
	categoryField := mapping.NewKeywordFieldMapping()
	categoryField.Store = false
	categoryField.DocValues = false
	moduleField := mapping.NewKeywordFieldMapping()
	moduleField.Store = false
	moduleField.DocValues = false

	// Full-text content field with BSL analyzer.
	// Store=false: full text served from contentByName, not from Bleve stored fields.
	contentField := mapping.NewTextFieldMapping()
	contentField.Analyzer = analyzerBSL
	contentField.Store = false
	contentField.IncludeInAll = false
	contentField.IncludeTermVectors = false
	contentField.DocValues = false

	// The application emits only the supplementary terms, already normalized.
	smartField := mapping.NewTextFieldMapping()
	if err := im.AddCustomAnalyzer(smartTermsField, map[string]any{
		"type": "custom", "tokenizer": "whitespace",
	}); err != nil {
		panic("failed to register supplementary smart analyzer: " + err.Error())
	}
	smartField.Analyzer = smartTermsField
	smartField.Store = false
	smartField.DocValues = true
	smartField.IncludeInAll = false
	smartField.IncludeTermVectors = false

	exactField := *smartField
	exactField.DocValues = false
	exactField.SkipFreqNorm = true
	positionsField := *smartField
	positionsField.Index = false
	positionsField.Store = true
	positionsField.DocValues = false

	// Document mapping for BSL modules.
	docMapping := mapping.NewDocumentMapping()
	docMapping.AddFieldMappingsAt("name", nameField)
	docMapping.AddFieldMappingsAt("namespace", namespaceField)
	docMapping.AddFieldMappingsAt("category", categoryField)
	docMapping.AddFieldMappingsAt("module", moduleField)
	docMapping.AddFieldMappingsAt("content", contentField)
	docMapping.AddFieldMappingsAt(smartTermsField, smartField)
	docMapping.AddFieldMappingsAt(smartExactField, &exactField)
	docMapping.AddFieldMappingsAt(smartPositionsField, &positionsField)

	im.AddDocumentMapping("module", docMapping)
	im.DefaultMapping.Enabled = false

	return im
}
