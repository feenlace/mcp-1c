package dump

import (
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"
)

func TestSmartAdditionalWindowKeepsDirect(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/ZDirect/Ext/Module.bsl", "Процедура Согласовать()\n    Количество = Договор;\nКонецПроцедуры\n")
	for i := 0; i < 8; i++ {
		mkBSLFile(t, dir, fmt.Sprintf("CommonModules/Additional%d/Ext/Module.bsl", i), "Процедура Отправить()\n    Количество = Договорами;\nКонецПроцедуры\n")
	}
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, limit := range []int{1, 2, 50} {
		matches, stats, selection, err := idx.SearchWithSelection(SearchParams{Query: "Договор", Limit: limit})
		if err != nil || stats.Total != 9 || len(matches) != min(9, limit) || selection.SupplementalMatches() != len(matches)-1 {
			t.Fatalf("limit=%d: total=%d shown=%d extra=%d err=%v", limit, stats.Total, len(matches), selection.SupplementalMatches(), err)
		}
		if matches[0].Module != "ОбщийМодуль.ZDirect.Модуль" || matches[0].Line != 2 {
			t.Errorf("limit=%d: first result is %+v", limit, matches[0])
		}
	}
}

func TestSmartChoosesMethodOverMention(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Route/Ext/Module.bsl", "Процедура ТехническийОбход()\n    // маршрут проверка\n    Точка = Маршрут();\nКонецПроцедуры\n\nПроцедура Маршрут()\n    Проверка = Истина;\nКонецПроцедуры\n")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, query := range []string{"маршрут проверка", "Маршрут"} {
		matches, stats, err := idx.SearchWithStats(SearchParams{Query: query})
		if err != nil || stats.Total != 1 || len(matches) != 1 {
			t.Fatalf("%q: total=%d matches=%v err=%v", query, stats.Total, matches, err)
		}
		if matches[0].Line != 6 || !strings.HasPrefix(matches[0].Context, "Процедура Маршрут()\n") || strings.Count(matches[0].Context, "КонецПроцедуры") != 1 {
			t.Errorf("%q: want definition on line 6, got %+v", query, matches[0])
		}
	}
}

func TestSmartOverlayCountsCurrentOwners(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "Расширения/Precision/Documents/Repeated/Ext/ObjectModule.bsl", "Маркер = 1;\n")
	mkBSLFile(t, dir, "Расширения/Precision/Documents/Peer/Ext/ObjectModule.bsl", "Маркер = 2;\n")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	const liveID = "ext.Precision.Документ.Repeated.МодульОбъекта"
	if _, ok := idx.GetContent(liveID); !ok {
		t.Fatalf("fixture missing %q in %v", liveID, idx.ModuleNames())
	}
	if err := idx.IndexDocWithMeta(liveID, "ПерваяСтрока = 0;\nМаркер = 3;\n", "Документ", "МодульОбъекта"); err != nil {
		t.Fatal(err)
	}
	for _, ns := range []string{"", "ext"} {
		for _, limit := range []int{1, 10} {
			matches, stats, err := idx.SearchWithStats(SearchParams{Query: "Маркер", Namespace: ns, Limit: limit})
			if err != nil || stats.Total != 2 || len(matches) != min(2, limit) {
				t.Fatalf("namespace=%q limit=%d: total=%d matches=%v err=%v", ns, limit, stats.Total, matches, err)
			}
			if limit == 10 && matches[0].Module == matches[1].Module {
				t.Errorf("duplicate owner: %v", matches)
			}
			for _, m := range matches {
				if m.Module == liveID && (m.Line != 2 || !strings.Contains(m.Context, "Маркер = 3;")) {
					t.Errorf("wrong live owner: %+v", m)
				}
			}
		}
	}
}

func TestSmartAdditionalFormsRespectBoundaries(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Morph/Ext/Module.bsl", "Контроль = Проведения;\nShipment = 0;\n")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, tc := range []struct {
		query string
		line  int
	}{
		{"проведении?", 1},
		{"проведени", 0},
		{"shipments", 2},
		{"shipmen", 0},
	} {
		matches, stats, err := idx.SearchWithStats(SearchParams{Query: tc.query})
		if err != nil {
			t.Fatal(err)
		}
		if tc.line == 0 && (stats.Total != 0 || len(matches) != 0) || tc.line != 0 && (stats.Total != 1 || len(matches) != 1 || matches[0].Line != tc.line) {
			t.Errorf("query %q: want line %d, total=%d matches=%v", tc.query, tc.line, stats.Total, matches)
		}
	}
}

func TestSmartIndexTermsMatchMaterializedTokenStream(t *testing.T) {
	docs := []string{
		"Договор договорами ДОГОВОР ПередЗаписью ОбменHTTP ValueTable.Columns.Add ",
		"Район Раи\u0306он Ёлка Е\u0308лка Data_Store HTTPClient HTTP Пять5 Основание",
		"Catalogs.Items.FindByCode _Имя Срок1 Сертификаты СвязанныхДокументов \xff",
		"Процедура Процедура procedure ENDIF // Организация Организации",
	}
	memo := &smartTermMemo{}
	for _, text := range append(docs, docs...) {
		want := map[string]bool{}
		add := func(term string) { want[term] = true }
		for _, token := range tokens(text) {
			raw := string(token.Term)
			if parts := SplitBSLIdentifier(raw); len(parts) != 0 {
				for _, part := range parts {
					word := strings.ToLower(part)
					if smartComponent(word) {
						add("p_" + word)
					}
					if stem := BSLWordStem(word); stem != "" {
						add("s_" + stem)
					}
				}
			} else if stem := BSLWordStem(strings.ToLower(raw)); stem != "" {
				add("s_" + stem)
			}
		}
		for _, path := range []*smartTermMemo{nil, memo} {
			got := map[string]bool{}
			for _, term := range strings.Fields(path.indexedSmartFields(text).terms) {
				if strings.HasPrefix(term, "p_") || strings.HasPrefix(term, "s_") {
					got[term] = true
				}
			}
			if !maps.Equal(got, want) {
				t.Errorf("auxiliary term union for %q: got %v, want %v", text, got, want)
			}
		}
	}
}

func TestCodeLineGuard(t *testing.T) {
	lines := []string{
		"",
		"\t   ",
		"a / b / c",
		"И\u0306од = Проба.Расче\u0308т;",
		"Код // здесь",
		"//",
		" |продолжение\"; // пояснение",
		" |слово в строке",
		"a=\"https://адрес.рф\"; // комментарий",
		"a=\"начало\"\" // внутри\";",
		"Строка.ΣςİK",
		"x=\"начало",
		"\xff/\x80",
		"\xef\xbb\xbf//x",
	}
	for i, line := range lines {
		str := false
		_, end, ok := methodTokens(line, &str, nil)
		want := line
		if ok {
			want = line[:end]
		}
		if smartCodeLine(line) != want {
			t.Fatalf("different code span %d", i)
		}
	}
}

func TestSmartPrimaryPrefilterKeepsNormalizedEvidence(t *testing.T) {
	initSearchSynonyms()
	for _, query := range []string{"Район", "ёлка", "ЁЛКА", "ΟΣ", "МАКС", "BeforeWrite", "ОбменHTTP", "ёж"} {
		s := newSmartLineSelector(smartExtraWords(query), nil)
		scratch := make([]bool, len(s.words))
		for _, line := range []string{
			"Процедура ПередЗаписью()",
			"Раи\u0306он = ОбменHTTP(ЁЛКА);",
			"район = 1",
			"Е\u0308лка = 1",
			"ОС = OΣ + ΟΣ;",
			"Х = Максимум(1, 2);",
			"// ёж",
		} {
			code := smartCodeLine(line)
			if evidence := s.evidence(code, scratch); evidence.end != 0 && !s.mayHoldPrimary(strings.ToLower(line)) {
				t.Errorf("query %q lost evidence in %q", query, line)
			}
		}
	}
}

func TestSmartRowMemoKeepsOccurrencesAndScope(t *testing.T) {
	initSearchSynonyms()
	index := &Index{ctx: t.Context()}
	contents := []string{
		"Процедура Чужой()\n// маршрут проверка\n\tМаршрут();\nКонецПроцедуры\nПроцедура Маршрут()\n\tПроверка = Истина;\nКонецПроцедуры\n",
		"Процедура Маршрут()\n\tПроверка = Истина;\nКонецПроцедуры\nПроцедура Чужой()\n// маршрут проверка\n\tМаршрут();\nКонецПроцедуры\n",
		"Процедура Текст()\n\tЗначение = \"начало\n\t|Количество = Договорами;\";\nКонецПроцедуры\n",
		"Процедура Незавершённая()\n\t|Количество = Договорами;\";\n",
		"#Если Сервер Тогда\nПроцедура Пример()\n    Количество = Договорами;\nКонецПроцедуры\n#КонецЕсли\n// Количество = Договорами;\n",
	}
	for _, query := range []string{"маршрут проверка", "договорами"} {
		smart := newSmartQuery(query, false)
		words := smartExtraWords(query)
		for _, extra := range []bool{false, true} {
			var coverage []string
			class := smartDirect
			if extra {
				class = smartSupplemental
				for _, word := range words {
					coverage = append(coverage, "s_"+word.stem)
				}
			}
			control := newSmartLineSelector(words, coverage)
			for _, limit := range []int{1, 128} {
				cached := newSmartLineSelector(words, coverage)
				cached.memo = newSmartRowMemo(limit, 32*1024)
				for _, content := range append(contents, contents...) {
					lines := splitLines(content)
					layout := func() *smartMethodIndex { return index.scanSmartMethods(content, len(lines), smartContentRead{}) }
					want := control.classLine(lines, smart, false, true, class, smartRankedSearch{}, layout)
					got := cached.classLine(lines, smart, false, true, class, smartRankedSearch{}, layout)
					if got != want {
						t.Errorf("%q extra=%v budget=%d: memo changed result %+v, want %+v", query, extra, limit, got, want)
					}
				}
			}
		}
	}
}

func TestSmartParallelWindowsMatchSerial(t *testing.T) {
	dir := t.TempDir()
	cache := t.TempDir()
	for _, name := range []string{"DirectA", "DirectB", "DirectC"} {
		mkBSLFile(t, dir, "CommonModules/"+name+"/Ext/Module.bsl", "Процедура Срочно()\n    Сумма = Договор;\nКонецПроцедуры\n")
	}
	for _, name := range []string{"ExtraA", "ExtraB"} {
		mkBSLFile(t, dir, "CommonModules/"+name+"/Ext/Module.bsl", "Процедура Согласовать()\n    Сумма = Договорами;\nКонецПроцедуры\n")
	}
	idx := newReadOnlyGenIndex(t, dir, cache)
	if err := os.Remove(filepath.Join(dir, "CommonModules/DirectB/Ext/Module.bsl")); err != nil {
		t.Fatal(err)
	}
	prior := runtime.GOMAXPROCS(0)
	defer runtime.GOMAXPROCS(prior)
	for _, limit := range []int{1, 50} {
		params := SearchParams{Query: "Договор", Category: "ОбщийМодуль", Limit: limit}
		runtime.GOMAXPROCS(1)
		want, wantStats, wantSelection, wantAllowed, err := idx.SearchWithAllowedModuleIDs(params)
		if err != nil {
			t.Fatal(err)
		}
		if limit == 50 && (len(want) != 4 || wantStats.Unreadable != 1 || wantSelection.SupplementalMatches() != 2 || wantStats.Total != 5) {
			t.Fatalf("bad fixture at full window: %v, %+v, additions=%d", want, wantStats, wantSelection.SupplementalMatches())
		}
		runtime.GOMAXPROCS(2)
		got, gotStats, gotSelection, gotAllowed, err := idx.SearchWithAllowedModuleIDs(params)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) || gotStats != wantStats || gotSelection.SupplementalMatches() != wantSelection.SupplementalMatches() || !slices.Equal(gotAllowed, wantAllowed) {
			t.Errorf("limit=%d parallel %v %+v, want %v %+v", limit, got, gotStats, want, wantStats)
		}
	}
}

func TestSmartCountOnlyKeepsFilteredSupplementAndCurrentOwner(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "Расширения/Precision/Documents/Direct/Ext/ObjectModule.bsl", "Договор = Скидка;\n")
	mkBSLFile(t, dir, "Расширения/Precision/Documents/Repeated/Ext/ObjectModule.bsl", "Количество = Договорами + Скидками;\n")
	mkBSLFile(t, dir, "Documents/Outside/Ext/ObjectModule.bsl", "Количество = Договорами + Скидками;\n")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())

	const liveID = "ext.Precision.Документ.Repeated.МодульОбъекта"
	if err := idx.IndexDocWithMeta(liveID, "Итого = Договорами + Скидками;\n", "Документ", "МодульОбъекта"); err != nil {
		t.Fatal(err)
	}
	for namespace, want := range map[string]int{"ext": 2, "": 3} {
		query := SearchParams{Query: "Договор Скидка", Namespace: namespace, Category: "Документ", Limit: 10}
		ranked, wide, selection, err := idx.SearchWithSelection(query)
		if err != nil || wide.Total != want || len(ranked) != want || selection.SupplementalMatches() != want-1 {
			t.Fatalf("namespace %q wide: total=%d matches=%v extra=%d err=%v", namespace, wide.Total, ranked, selection.SupplementalMatches(), err)
		}
		var currentOwners int
		for _, match := range ranked {
			if match.Module == liveID && strings.Contains(match.Context, "Итого") {
				currentOwners++
			}
		}
		if currentOwners != 1 {
			t.Fatalf("namespace %q: want one current overlay owner, got %v", namespace, ranked)
		}
		query.Limit = 1
		shown, narrow, selection, err := idx.SearchWithSelection(query)
		if err != nil || narrow.Total != want || selection.SupplementalMatches() != 0 ||
			!slices.Equal(shown, ranked[:1]) {
			t.Fatalf("namespace %q count only: total=%d matches=%v extra=%d err=%v", namespace, narrow.Total, shown, selection.SupplementalMatches(), err)
		}
	}

	const directID = "ext.Precision.Документ.Direct.МодульОбъекта"
	if err := idx.IndexDocWithMeta(directID, "Скидка = 1;\n", "Документ", "МодульОбъекта"); err != nil {
		t.Fatal(err)
	}
	if err := idx.IndexDocWithMeta("Документ.OutsideWitness.МодульОбъекта", "Договор = 1;\n", "Документ", "МодульОбъекта"); err != nil {
		t.Fatal(err)
	}
	query := SearchParams{Query: "Договор Скидка", Namespace: "ext", Category: "Документ", Limit: 1}
	shown, stats, selection, err := idx.SearchWithSelection(query)
	if err != nil || len(shown) != 1 || shown[0].Module != directID ||
		stats.Total != 1 || selection.SupplementalMatches() != 0 {
		t.Fatalf("out-of-scope or replaced witness changed the count: %+v, %v, %v", stats, shown, err)
	}
}

func TestSmartMethodPacketDeclaration(t *testing.T) {
	const mention = "Процедура Подготовить()\nРазмер = 1;\nРазмер = 2;\nКонецПроцедуры\n"
	const query = "проверить размер пакета"
	const id = "ОбщийМодуль.Packet.Модуль"
	const file = "CommonModules/Packet/Ext/Module.bsl"
	longName := strings.Repeat(" ", MaxContextLineLength*2)
	method := func(signature string) string {
		return longName + "Функция " + signature + "\nВозврат Истина;\nКонецФункции\n"
	}
	declared := method("ПроверитьРазмер(Пакет)")
	cases := []struct {
		name, input, query string
		line, count        int
		heading            bool
	}{
		{"declaration", mention + declared, query, 5, 3, true},
		{"local-form", mention + method("ПроверитьРазмер(Папка)"), "проверить размер папки", 5, 3, true},
		{"bare-stem", mention + method("ПроверитьРазмер(Папка)"), "проверить размер папк", 2, 2, false},
		{"duplicate-name", mention + method("ПроверитьРазмер(Папка)") + method("ПРОВЕРИТЬРАЗМЕР(Блок)"), "проверить размер папки", 2, 2, false},
		{"two-parameters", mention + method("ПроверитьРазмер(Папка, Файл)"), "проверить размер папки", 2, 2, false},
		{"reordered", declared + mention, query, 1, 3, true},
		{"one-written-line", strings.Replace(mention, "Размер = 2;", "Повтор = 2;", 1) + declared, query, 2, 1, false},
		{"two-words-in-old-method", strings.Replace(mention, "Размер = 2;", "Проверить();", 1) + declared, query, 2, 2, false},
		{"wrong-parameter", mention + method("ПроверитьРазмер(Блок)"), query, 2, 2, false},
		{"parameter-component", mention + method("ПроверитьРазмер(НовыйПакет)"), query, 2, 2, false},
		{"parameter-in-comment", mention + method("ПроверитьРазмер(Блок) // Пакет"), query, 2, 2, false},
		{"parameter-in-literal", mention + method("ПроверитьРазмер(Блок = \"Пакет\")"), query, 2, 2, false},
		{"unclosed", mention + strings.TrimSuffix(declared, "КонецФункции\n"), query, 2, 2, false},
		{"ambiguous", mention + declared + declared, query, 2, 2, false},
		{"shared-line", strings.TrimSuffix(mention, "\n") + " " + declared, query, 2, 2, false},
		{"partial-name", mention + method("ПерепроверитьРазмер(Пакет)"), query, 2, 2, false},
		{"call", mention + declared, "проверить размер пакета()", 2, 2, false},
		{"stop-word", mention + declared, "проверить размер и пакета", 2, 2, false},
		{"repeated", mention + declared, "проверить размер размер пакета", 2, 2, false},
		{"already-counted", mention + method("ПроверитьРазмер(Пакета)"), query, 5, 3, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, file, c.input)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			got, stats, selection, err := idx.SearchWithSelection(SearchParams{Query: c.query, Limit: 1})
			if err != nil || len(got) != 1 || stats.Total != 1 || stats.Unreadable != 0 ||
				got[0].Module != id || got[0].Line != c.line || got[0].LinesMatched != c.count {
				t.Fatalf("want %s:%d and %d lines, got %+v %+v %v", id, c.line, c.count, got, stats, err)
			}
			wantStart := c.line
			if c.line == 1 {
				wantStart = 0 // The uncut window already starts at line 1.
			}
			if c.heading && (!strings.Contains(got[0].Context, "ПроверитьРазмер(") ||
				strings.Contains(got[0].Context, "Размер =") || selection.ClippedContextStart(id) != wantStart) {
				t.Fatalf("incorrect declaration window at line %d: %q", selection.ClippedContextStart(id), got[0].Context)
			}
		})
	}
}

func TestSmartDocumentOperationScope(t *testing.T) {
	const query = "отмена проведения документа и StockBalance"
	const id = "Документ.Order.МодульОбъекта"
	const printID = "ОбщийМодуль.НаПечать.Модуль"
	const mention = "Процедура Печать()\n// Шапка документа\nКонецПроцедуры\n"
	const posting = "Процедура ОбработкаПроведения(Отказ, РежимПроведения)\nStockBalance = 1;\nStockBalance = 2;\nКонецПроцедуры\n"
	const undo = "Процедура ОбработкаУдаленияПроведения(Отказ)\nВозврат;\nКонецПроцедуры\n"
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/НаПечать/Ext/Module.bsl", mention)
	mkBSLFile(t, dir, "Documents/Order/Ext/ObjectModule.bsl", posting+undo)
	mkBSLFile(t, dir, "Catalogs/Other/Ext/ObjectModule.bsl", undo)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())

	check := func(params SearchParams, total int, wantID string, line, count int) []Match {
		t.Helper()
		got, stats, selection, err := idx.SearchWithSelection(params)
		if err != nil || len(got) != min(total, params.Limit) || stats.Total != total || stats.Unreadable != 0 ||
			selection.ProtectedMatches() != 0 || selection.SupplementalMatches() != 0 {
			t.Fatalf("%+v: got %+v %+v %v", params, stats, got, err)
		}
		if wantID != "" {
			i := slices.IndexFunc(got, func(m Match) bool { return m.Module == wantID })
			if i < 0 || got[i].Line != line || got[i].LinesMatched != count {
				t.Fatalf("%+v: missing %s:%d with %d lines in %+v", params, wantID, line, count, got)
			}
		}
		if len(got) == 2 && !slices.ContainsFunc(got, func(m Match) bool { return m.Module == printID && m.Line == 2 }) {
			t.Fatalf("expected preserved direct module, got %+v", got)
		}
		return got
	}
	params := SearchParams{Query: query, Limit: 1}
	check(params, 1, id, 5, 3)
	params.Limit = 40
	check(params, 1, id, 5, 3)
	filtered := params
	filtered.Category = "Документ"
	check(filtered, 1, id, 2, 2)
	filtered.Namespace = "ext"
	check(filtered, 0, "", 0, 0)
	explicit := params
	explicit.Query = "отмена проведения документа Order"
	check(explicit, 1, printID, 2, 1)

	replace := func(docID, body string) {
		t.Helper()
		if err := idx.IndexDocWithMeta(docID, body, "Документ", "МодульОбъекта"); err != nil {
			t.Fatal(err)
		}
	}
	replace("Документ.Invoice.МодульОбъекта", undo)
	check(params, 2, id, 2, 2)
	replace("Документ.Invoice.МодульОбъекта", "Сообщить(\"Новое тело\");\n")
	check(params, 1, id, 5, 3)
	replace(id, posting)
	check(params, 2, id, 2, 2)
	replace(id, undo+posting)
	check(params, 1, id, 1, 3)
	replace(id, undo)
	check(params, 1, id, 1, 1)
	for _, limit := range []int{1, 40} {
		params.Limit = limit
		for _, broken := range []string{undo + undo, undo + "Процедура Незавершенная()\n", posting} {
			replace(id, broken)
			check(params, 2, "", 0, 0)
			replace(id, posting+undo)
			check(params, 1, id, 5, 3)
		}
	}
}

func TestSmartDocumentOperationScore(t *testing.T) {
	const document = "Документ.Order.МодульОбъекта"
	queries := []struct {
		written, handler string
		line             int
	}{
		{"проведение документа и запись движений", documentPosting, 1},
		{"отмена проведения документа и запись движений", documentUndoPosting, 5},
	}
	for _, casing := range []struct {
		name  string
		apply func(string) string
	}{
		{"usual", func(s string) string { return s }},
		{"lowercase", strings.ToLower},
		{"uppercase", strings.ToUpper},
	} {
		t.Run(casing.name, func(t *testing.T) {
			dir := t.TempDir()
			body := ""
			for _, q := range queries {
				body += fmt.Sprintf("Процедура %s(Отказ)\nВозврат;\nКонецПроцедуры\n\n", casing.apply(q.handler))
			}
			mkBSLFile(t, dir, "Documents/Order/Ext/ObjectModule.bsl", body)
			mkBSLFile(t, dir, "Documents/Caller/Ext/ObjectModule.bsl", documentPosting+"();\n"+documentUndoPosting+"();\n")
			mkBSLFile(t, dir, "CommonModules/Printing/Ext/Module.bsl", "Процедура Печать()\nПерем Номер;\nНомер = 1;\n// Шапка документа\nКонецПроцедуры\n")
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, q := range queries {
				reference, err := idx.alias.Search(bleve.NewSearchRequestOptions(smartTerm("content", strings.ToLower(q.handler)), 3, 0, false))
				if err != nil {
					t.Fatal(err)
				}
				source := slices.IndexFunc(reference.Hits, func(hit *search.DocumentMatch) bool { return hit.ID == document })
				if source < 0 {
					t.Fatalf("no single-term score for %q", q.handler)
				}
				wantScore := reference.Hits[source].Score
				for _, limit := range []int{1, 40, 40} {
					got, stats, selection, err := idx.SearchWithSelection(SearchParams{Query: q.written, Limit: limit})
					if err != nil || len(got) != 1 || stats.Total != 1 || stats.Unreadable != 0 ||
						selection.ProtectedMatches() != 0 || selection.SupplementalMatches() != 0 ||
						got[0].Module != document || got[0].Line != q.line {
						t.Fatalf("limit=%d %q: unexpected selection %+v, %+v, %v", limit, q.written, got, stats, err)
					}
					if score := got[0].Score; math.IsNaN(score) || math.IsInf(score, 0) || score <= 0 || score != wantScore {
						t.Errorf("limit=%d %s:%d: E score=%g, single content term=%g", limit, document, q.line, score, wantScore)
					}
				}
			}
		})
	}
}

func TestSearchDocumentOperation(t *testing.T) {
	for _, c := range []struct {
		query, handler, opposite string
		natural                  bool
	}{
		{"ПРОВЕДЕНИЕ документа", documentPosting, documentUndoPosting, true},
		{"отмена проведения документ и движения", documentUndoPosting, documentPosting, true},
		{"обработкапроведения", documentPosting, documentUndoPosting, false},
		{"ОбработкаУдаленияПроведения", documentUndoPosting, documentPosting, false},
		{"проведение", "", "", false},
		{"проведение отчёта", "", "", false},
		{"проведение документа Order", "", "", false},
		{"проведение документа и пересчёт документа", "", "", false},
		{"проведение документа и без записи", "", "", false},
		{"проведение документа и движения либо отмена", "", "", false},
		{"проведение документа и отмена проведения", "", "", false},
		{"проведение и отмена проведения документа", "", "", false},
		{"Отмена.Проведения документа", "", "", false},
		{"ОбработкаПроведения()", "", "", false},
		{"Документ.ОбработкаПроведения", "", "", false},
	} {
		handler, opposite, natural := SearchDocumentOperation(c.query)
		if handler != c.handler || opposite != c.opposite || natural != c.natural {
			t.Errorf("%q: got %q %q %t", c.query, handler, opposite, natural)
		}
	}
}

func TestSmartExplicitAlternative(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Clients/Ext/Module.bsl", "// Найти по наименованию\n")
	mkBSLFile(t, dir, "CommonModules/Products/Ext/Module.bsl", "Функция НайтиПоКоду()\nКонецФункции\n")
	mkBSLFile(t, dir, "CommonModules/Separate/Ext/Module.bsl", "НайтиОбъект();\nЗаписатьКод();\n")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, q := range []string{"найти по наименованию или по кодам", "найти по кодам или по наименованию", "найти по наименованию и по кодам", "не найти по наименованию или по кодам"} {
		want := 1
		if strings.HasPrefix(q, "найти ") && strings.Contains(q, " или ") {
			want = 2
		}
		got, stats, sel, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: 2})
		if err != nil || stats.Total != want || len(got) != want || got[0].Module != "ОбщийМодуль.Clients.Модуль" || sel.SupplementalMatches() != want-1 || want == 2 && (got[1].Module != "ОбщийМодуль.Products.Модуль" || got[1].Line != 1 || got[1].LinesMatched != 1) {
			t.Errorf("%q: %+v %+v %v", q, got, stats, err)
		}
	}
}

func TestSmartOperationEvidence(t *testing.T) {
	dir := t.TempDir()
	const create = "Функция СоздатьЭлемент()\nКонецФункции\n"
	const target = "ОбщийМодуль.Target.Модуль"
	for module, body := range map[string]string{
		"Target": create, "Plain": "Элемент = 1;\n", "Alias": "// Элемент\nОбъект = Данные.CreateItem();\n",
		"Comment": "// Создать\n", "Action": "// Элемент\nСоздатьНабор();\n",
	} {
		mkBSLFile(t, dir, "CommonModules/"+module+"/Ext/Module.bsl", body)
	}
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	check := func(total int, plain bool) {
		t.Helper()
		for _, limit := range []int{1, 40} {
			got, stats, _, err := idx.SearchWithSelection(SearchParams{Query: "создать элемент", Limit: limit})
			if err != nil || stats.Total != total || len(got) != min(total, limit) || limit == 40 && slices.ContainsFunc(got, func(m Match) bool { return m.Module == "ОбщийМодуль.Plain.Модуль" }) != plain {
				t.Fatalf("limit=%d: %+v %+v %v", limit, got, stats, err)
			}
		}
	}
	replace := func(id, body string) {
		t.Helper()
		if err := idx.IndexDocWithMeta(id, body, "ОбщийМодуль", "Модуль"); err != nil {
			t.Fatal(err)
		}
	}
	check(4, false)
	replace(target, create+create)
	check(5, true)
	replace(target, create)
	const peer = "ОбщийМодуль.Peer.Модуль"
	const literal = "Сообщить(\"Создать элемент\");\n"
	replace(peer, create+literal)
	check(6, true)
	replace(peer, literal)
	check(5, false)
	replace(target, "Возврат;\n")
	check(5, true)
}

func TestMethodMaskSpelling(t *testing.T) {
	// Same byte length and suffix, different component boundaries.
	lines := []string{"Функция Проба()", " тарифзона;", " ТарифЗона;", " тарифзона;", "КонецФункции"}
	layout, _ := parseSmartMethods(t.Context(), strings.Join(lines, "\n"), len(lines))
	for _, q := range []string{"тариф зона", "размер ячейки", "тариф зона"} {
		got := assessMethods(smartExtraWords(q), lines, layout, nil)
		if len(got) != 1 {
			t.Fatal(q, got)
		}
		if q == "тариф зона" {
			if got[0].Anchor != 3 || got[0].Strength != 2 {
				t.Fatal(q, got)
			}
		} else if got[0].Concepts != 0 {
			t.Fatal(q, got)
		}
	}
}

func TestSmartPhraseFirstSeparator(t *testing.T) {
	prefix, match := "свет.свет луч.свет ", "СВЕТ\u2003свет\tлуч"
	phrase, _ := smartPositionQueries("свет свет луч")
	if a, b := findSmartPhrase(prefix+match, phrase); a != len(prefix) || b != len(prefix+match) {
		t.Fatal(a, b)
	}
	if a, b := findSmartPhrase("свет", [][]string{{"свет"}}); a != 0 || b != len("свет") {
		t.Fatal(a, b)
	}
}
