package dump

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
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
			for _, group := range path.indexedTerms(text) {
				for _, term := range strings.Fields(group) {
					if strings.HasPrefix(term, "p_") || strings.HasPrefix(term, "s_") {
						got[term] = true
					}
				}
			}
			if !maps.Equal(got, want) {
				t.Errorf("auxiliary term union for %q: got %v, want %v", text, got, want)
			}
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
