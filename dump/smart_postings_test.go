package dump

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search"
	"github.com/blevesearch/bleve/v2/search/query"
	index "github.com/blevesearch/bleve_index_api"
)

func TestSmartRankedPostingClasses(t *testing.T) {
	const (
		literal  = "ext.Test.Документ.Literal.МодульОбъекта"
		declared = "ext.Test.Документ.Declared.МодульОбъекта"
		compound = "ext.Test.Документ.Compound.МодульОбъекта"
		direct   = "ext.Test.Документ.Direct.МодульОбъекта"
		joint    = "ext.Test.Документ.Joint.МодульОбъекта"
		split    = "ext.Test.Документ.Split.МодульОбъекта"
	)
	documents := map[string]string{
		literal:  "Строка = \"Договор Скидка\";\n",
		declared: "// договор\nПроцедура ДоговорСкидка()\nКонецПроцедуры\n",
		compound: "Процедура ДоговорСкидка()\nКонецПроцедуры\n",
		direct:   "Строка = \"Скидка. Договор\";\n",
		joint:    "Процедура Пример()\nДоговорами();\nСкидками();\nКонецПроцедуры\n",
		split:    "Процедура Первый()\nДоговорами();\nКонецПроцедуры\nПроцедура Второй()\nСкидками();\nКонецПроцедуры\n",
	}
	first, err := buildIndexBuilder(filepath.Join(t.TempDir(), "first"), []string{literal, compound, split}, documents)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	second, err := buildIndexBuilder(filepath.Join(t.TempDir(), "second"), []string{declared, direct, joint}, documents)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	idx := &Index{alias: bleve.NewIndexAlias(first, second)}
	const written = "Договор Скидка"
	original := bleve.NewMatchQuery(written)
	original.SetField("content")
	original.Analyzer = analyzerBSL
	order := search.SortOrder{&search.SortScore{Desc: true}, &search.SortDocID{Desc: false}}
	terms := smartExtraWords(written)
	want := []string{literal, declared, compound, direct, joint}
	// Captured on the same two offline shards and file inventory on C4.
	wantScore := map[string][5]float64{
		"":    {0.99381390866436725, 0.1183386650920745, 0.40572282196943033, 0.86245755984127914, 0.31855825937663468},
		"ext": {1.495042617134386, 0.81401662380379058, 1.1188414415834222, 1.4192507130412675, 1.1571487179715239},
	}
	for _, filter := range []SearchParams{{}, {Namespace: "ext", Category: "Документ", Module: "МодульОбъекта"}} {
		o, err := idx.searchSmartRequest(idx.smartFilter(filter)(original), 10, order)
		if err != nil || o.Total != 3 {
			t.Fatalf("direct count: %#v %v", o, err)
		}
		scores := map[string]float64{}
		for _, hit := range o.Hits {
			scores[hit.ID] = hit.Score
		}
		for _, limit := range []int{0, 1, 2, 5, 10} {
			filter.Limit = limit
			ranked, err := idx.smartRanks(filter, original, order, terms, written, smartOperation{})
			if err != nil || ranked.total != 5 || ranked.direct != 3 {
				t.Fatalf("limit=%d all=%d direct=%d error=%v", limit, ranked.total, ranked.direct, err)
			}
			var ids []string
			if ranked.groups[smartEvent] != nil {
				t.Fatal("ordinary search acquired a document event group")
			}
			for i, class := range [...]smartClass{smartLiteral, smartDirectDeclaration, smartOtherDeclaration, smartDirect, smartSupplemental} {
				group := ranked.groups[class]
				if group == nil || group.Total != 1 || group.Status.Total != 2 {
					t.Fatalf("limit=%d class=%d does not count exactly across two shards: %+v", limit, class, group)
				}
				if filter.Namespace != "" && limit == 1 {
					t.Logf("class=%d query_wall=%s total=%d hits=%d", class, group.Took, group.Total, len(group.Hits))
				}
				if len(group.Hits) != 0 {
					hit := group.Hits[0]
					ids = append(ids, hit.ID)
					if hit.Score != wantScore[filter.Namespace][i] {
						t.Errorf("class=%d id=%s: rank %.17g != C4 %.17g", class, hit.ID, hit.Score, wantScore[filter.Namespace][i])
					}
					if score, ok := scores[hit.ID]; ok && hit.Score != score {
						t.Errorf("class=%d id=%s: rank %.17g != original score %.17g", class, hit.ID, hit.Score, score)
					}
				}
			}
			if !slices.Equal(ids, want[:min(limit, len(want))]) {
				t.Fatal(limit, ids, want)
			}
		}
	}
	// The native reader returns the historical frequencies without positions.
	var postingCount, frequency uint64
	for _, shard := range []bleve.Index{first, second} {
		native, err := shard.Advanced()
		if err != nil {
			t.Fatal(err)
		}
		reader, err := native.Reader()
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		postings, err := reader.TermFieldReader(t.Context(), []byte("s_договор"), smartTermsField, true, true, true)
		if err != nil {
			t.Fatal(err)
		}
		defer postings.Close()
		for {
			hit, err := postings.Next(nil)
			if err != nil {
				t.Fatal(err)
			}
			if hit == nil {
				break
			}
			if len(hit.Vectors) != 0 {
				t.Fatal("compact score field carries term vectors")
			}
			postingCount++
			frequency += hit.Freq
		}
	}
	if postingCount != 6 || frequency != 7 {
		t.Fatalf("historical stem postings=%d freq=%d", postingCount, frequency)
	}
	boom := errors.New("synthetic posting failure")
	for _, create := range []bool{false, true} {
		q := smartPostingQuery{source: original, include: smartPostingFilter{query: errPostingQuery{Query: original, err: boom, create: create}}}
		result, err := idx.searchSmartRequest(q, 1, order)
		if !errors.Is(err, boom) || result != nil {
			t.Fatalf("create=%t: did not surface shard failure: %v / %v", create, result, err)
		}
	}
	idx.alias = bleve.NewIndexAlias(first, errPostingIndex{postingIndex: second, err: boom})
	result, err := idx.searchSmartRequest(original, 1, order)
	if !errors.Is(err, boom) || result != nil {
		t.Fatalf("one failed shard returned partial success: %v / %v", result, err)
	}
}

type postingIndex = bleve.Index

type errPostingIndex struct {
	postingIndex
	err error
}

func (idx errPostingIndex) SearchInContext(context.Context, *bleve.SearchRequest) (*bleve.SearchResult, error) {
	return nil, idx.err
}

type errPostingQuery struct {
	query.Query
	err    error
	create bool
}

func (q errPostingQuery) Searcher(ctx context.Context, reader index.IndexReader, m mapping.IndexMapping, options search.SearcherOptions) (search.Searcher, error) {
	if q.create {
		return nil, q.err
	}
	child, err := q.Query.Searcher(ctx, reader, m, options)
	if err != nil {
		return nil, err
	}
	return errPostingSearcher{Searcher: child, err: q.err}, nil
}

type errPostingSearcher struct {
	search.Searcher
	err error
}

func (s errPostingSearcher) Advance(*search.SearchContext, index.IndexInternalID) (*search.DocumentMatch, error) {
	return nil, s.err
}

func TestSmartRelevanceVerificationWindow(t *testing.T) {
	dir := t.TempDir()
	const rel = "CommonModules/Routes/Ext/Module.bsl"
	const code = "Процедура Сосед()\nСоседняяСтрока();\nКонецПроцедуры\nПроцедура\nМаршрут()\nПроверка();\nКонецПроцедуры // закрытие\n"
	mkBSLFile(t, dir, rel, code)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	matches, stats, selection, err := idx.SearchWithSelection(SearchParams{Query: "Маршрут", Limit: 1})
	if err != nil || stats.Total != 1 || len(matches) != 1 || matches[0].Line != 5 || selection.ProtectedMatches() != 1 {
		t.Fatalf("multi-line declaration: %v %+v %v", matches, stats, err)
	}
	const expected = "Процедура\nМаршрут()\nПроверка();\nКонецПроцедуры // закрытие"
	if matches[0].Context != expected {
		t.Fatalf("visible context %q", matches[0].Context)
	}
	verification := selection.LexicalVerificationMatches(matches)
	if verification[0].Context != "КонецПроцедуры\n"+expected || matches[0].Context != expected {
		t.Fatalf("verification=%q, visible=%q", verification[0].Context, matches[0].Context)
	}
	if start := selection.ClippedContextStart(matches[0].Module); start != 4 {
		t.Fatalf("clipped context starts at %d, want 4 for line 5", start)
	}
	var visited []string
	WalkConfirmedMethods(t.Context(), code+"Функция Готово()\nКонецФункции\nФункция БезКонца()", func(name string, function bool, first, last int) {
		if function {
			name += "()"
		}
		visited = append(visited, name)
	})
	if !slices.Equal(visited, []string{"Сосед", "Маршрут", "Готово()"}) {
		t.Fatal(visited)
	}
}

func TestSmartClippedContextStartsFollowShownModules(t *testing.T) {
	dir := t.TempDir()
	const left = "ОбщийМодуль.Left.Модуль"
	const right = "ОбщийМодуль.Right.Модуль"
	const full = "ОбщийМодуль.Full.Модуль"
	const unlocatable = "ОбщийМодуль.Unlocatable.Модуль"
	const removed = "ОбщийМодуль.Removed.Модуль"
	const leftVisible = "Процедура Другая()\nДоговор = 1; // Договор.\n\nДоговор = 1; // Договор."
	const rightVisible = "Процедура Договор()\nКонецПроцедуры"
	const fullVisible = "// начало\n// выше\nДоговор = 1; // Договор.\n// ниже\n// конец"
	mkBSLFile(t, dir, "CommonModules/Left/Ext/Module.bsl",
		"Процедура Сосед()\nСоседняяСтрока();\nКонецПроцедуры // СкрытаяЛеваяСтрока\n"+leftVisible+"\nКонецПроцедуры")
	mkBSLFile(t, dir, "CommonModules/Right/Ext/Module.bsl",
		rightVisible+"\n// Договор. СкрытаяПраваяСтрока\n"+strings.Repeat("// Остальной код метода здесь не показывается\n", 12))
	mkBSLFile(t, dir, "CommonModules/Full/Ext/Module.bsl", fullVisible)
	mkBSLFile(t, dir, "CommonModules/Unlocatable/Ext/Module.bsl", "Договор = 1;")
	const removedFile = "CommonModules/Removed/Ext/Module.bsl"
	mkBSLFile(t, dir, removedFile, fullVisible)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	if err := os.Remove(filepath.Join(dir, removedFile)); err != nil {
		t.Fatal(err)
	}
	// A dotted query leaves the direct class to its within-class row ranking.
	matches, stats, selection, err := idx.SearchWithSelection(SearchParams{Query: "Договор.", Limit: 50})
	if err != nil || len(matches) != 4 || stats.Total != 5 || stats.Unreadable != 1 || selection.ProtectedMatches() != 0 || selection.SupplementalMatches() != 0 {
		t.Fatalf("direct matches=%+v stats=%+v err=%v", matches, stats, err)
	}
	if matches[0].Module != right || matches[0].Score >= matches[1].Score {
		t.Fatalf("expected the closed declaration to move ahead of a higher-score module: %+v", matches)
	}
	want := map[string]struct {
		line, start   int
		visible, full string
	}{
		left:        {5, 4, leftVisible, "КонецПроцедуры // СкрытаяЛеваяСтрока\n" + leftVisible},
		right:       {1, 1, rightVisible, rightVisible + "\n// Договор. СкрытаяПраваяСтрока"},
		full:        {3, 0, fullVisible, fullVisible},
		unlocatable: {},
	}
	verification := selection.LexicalVerificationMatches(matches)
	for i, m := range matches {
		expected, ok := want[m.Module]
		start := selection.ClippedContextStart(m.Module)
		if !ok || m.Line != expected.line || start != expected.start || m.Context != expected.visible || verification[i].Context != expected.full {
			t.Fatalf("%s: line=%d start=%d, visible=%q, verification=%q", m.Module, m.Line, start, m.Context, verification[i].Context)
		}
		delete(want, m.Module)
	}
	if len(want) != 0 || selection.ClippedContextStart(removed) != 0 || (SearchSelection{}).ClippedContextStart(right) != 0 {
		t.Fatal("an omitted or unknown module obtained a clipped context")
	}
	payload, err := json.Marshal(matches)
	if err != nil || strings.Contains(string(payload), "Скрытая") || strings.Contains(string(payload), "ContextStart") {
		t.Fatalf("public match JSON exposes verification or positioning metadata: %s (%v)", payload, err)
	}
}

func TestSmartRelevancePhraseLiveAndHiddenBodies(t *testing.T) {
	dir := t.TempDir()
	const phraseRel = "CommonModules/Literal/Ext/Module.bsl"
	const extraRel = "CommonModules/Hidden/Ext/Module.bsl"
	const hidden = "ОбщийМодуль.Hidden.Модуль"
	const phrase = "договор скидка"
	body := "Процедура Печать()\nТ = \"" + strings.Repeat("описание ", 90) + phrase + "\";\nКонецПроцедуры\n"
	mkBSLFile(t, dir, phraseRel, body)
	mkBSLFile(t, dir, extraRel, "Договорами(); Скидками();\n")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	params := SearchParams{Query: phrase, Limit: 1}
	matches, stats, selection, err := idx.SearchWithSelection(params)
	if err != nil || stats.Total != 2 || len(matches) != 1 || selection.ProtectedMatches() != 1 || selection.SupplementalMatches() != 0 ||
		!strings.Contains(matches[0].Context, phrase) {
		t.Fatalf("long selected phrase: %+v %+v protection=%d extra=%d err=%v", matches, stats, selection.ProtectedMatches(), selection.SupplementalMatches(), err)
	}
	idx.contentMu.RLock()
	_, touched := idx.contentByName[hidden]
	idx.contentMu.RUnlock()
	if touched {
		t.Fatal("an omitted supplemental body was read")
	}
	mkBSLFile(t, dir, phraseRel, "Процедура Печать()\nТ = \"скидка\";\nКонецПроцедуры\n")
	matches, stats, selection, err = idx.SearchWithSelection(params)
	if err != nil || stats.Total != 2 || len(matches) != 1 || matches[0].Line != 0 || matches[0].Context != "" || selection.ProtectedMatches() != 0 {
		t.Fatalf("old phrase awarded a live confirmation: %+v %+v protection=%d err=%v", matches, stats, selection.ProtectedMatches(), err)
	}
	mkBSLFile(t, dir, phraseRel, body)
	matches, stats, selection, err = idx.SearchWithSelection(params)
	if err != nil || stats.Total != 2 || len(matches) != 1 || matches[0].Line != 2 || selection.ProtectedMatches() != 1 {
		t.Fatalf("phrase failed to recover: %+v %+v protection=%d err=%v", matches, stats, selection.ProtectedMatches(), err)
	}
}

func TestSmartMissingParameter(t *testing.T) {
	const base = "Функция СравнитьПоКлючу(Эталон, Подпись) Экспорт\nВозврат Подпись.Ключ = Эталон.Ключ;\nКонецФункции\n"
	const queryText = "сравнить подписи по ключам"
	const mix = "Функция ПроверитьПоПартии(Примесь, Образец) Экспорт\nВозврат Примесь.Партия = Образец.Партия;\nКонецФункции\n"
	const suspended = "Функция ПробыПоПартиям(Взвесь)\nВозврат Взвесь.Партия;\nКонецФункции\n"
	const record = `Функция СверитьПоДоговору(Запись, Образец) Экспорт
    Договор = Запись.Договор;
    Если Не ЗначениеЗаполнено(Договор) Тогда
        Возврат Ложь;
    КонецЕсли;
    Совпадает = Договор = Образец.Договор;
    Возврат Совпадает;
КонецФункции
`
	const recordQuery = "сверить записи по договорам"
	body := func(expr string) string {
		return strings.Replace(base, "Возврат Подпись.Ключ = Эталон.Ключ;", expr, 1)
	}
	for _, tc := range []struct {
		name, q, word, parameter, code string
		want                           bool
	}{
		{"record", recordQuery, "записи", "запись", record, true},
		{"signature", queryText, "подписи", "подпись", base, true},
		{"mixture", "проверить примеси по партиям", "примеси", "примесь", mix, true},
		{"verb", "взвеси пробы по партиям", "взвеси", "взвесь", suspended, false},
		{"verb-late", "пробы взвеси по партиям", "взвеси", "взвесь", suspended, false},
		{"read", queryText, "подписи", "подпись", body("Возврат Подпись.Ключ;"), false},
		{"replaced", recordQuery, "записи", "запись", strings.Replace(record, "    Договор =", "    Запись = Образец;\n    Договор =", 1), false},
		{"field", queryText, "подписи", "подпись", strings.Replace(base, "Эталон.Ключ", "Эталон.Номер", 1), false},
		{"write", queryText, "подписи", "подпись", body("Подпись.Ключ = Эталон.Ключ;"), false},
		{"comment", queryText, "подписи", "подпись", body("// Возврат Подпись.Ключ = Эталон.Ключ;"), false},
		{"literal", queryText, "подписи", "подпись", body("Возврат \"Подпись.Ключ = Эталон.Ключ\";"), false},
		{"neighbor", queryText, "подписи", "подпись", body("Возврат Ложь;") + strings.Replace(base, "СравнитьПоКлючу", "Другая", 1), false},
		{"method", queryText, "подписи", "подпись", strings.ReplaceAll(base, "Подпись", "Акт") + "Функция Подпись()\nВозврат 1;\nКонецФункции\n", false},
		{"duplicate", queryText, "подписи", "подпись", base + base, false},
		{"compound", queryText, "подписи", "подпись", strings.ReplaceAll(base, "Подпись", "ЭлПодпись"), false},
		{"mixed", queryText, "подписи", "подпись", strings.ReplaceAll(base, "Подпись", "Пoдпись"), false},
		{"unattested", queryText, "подписи", "подпись", base, false},
		{"fragment", "сверить запис по договорам", "запис", "запись", record, false},
		{"short", "сверить си по договорам", "си", "сь", strings.ReplaceAll(record, "Запись", "Сь"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Target/Ext/Module.bsl", tc.code)
			witness := tc.word
			if tc.name == "unattested" {
				witness = "документы"
			}
			mkBSLFile(t, dir, "CommonModules/Other/Ext/Module.bsl", "// Сохранить "+witness+" в архив.\n")
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			words := smartExtraWords(tc.q)
			terms, err := idx.smartCoverage(words, true, idx.smartFilter(SearchParams{}))
			if err != nil {
				t.Fatal(err)
			}
			var pair []string
			for i, w := range words {
				if w.term != tc.word && i < len(terms) {
					pair = append(pair, terms[i])
				}
			}
			if len(pair) == 2 {
				both := bleve.NewConjunctionQuery(smartTerm(smartTermsField, pair[0]), smartTerm(smartTermsField, pair[1]))
				intersection, err := idx.searchSmartRequest(smartQueryWithPostings(both, smartPostingFilter{}, nil, smartGroup{terms: pair}), 1, search.SortOrder{&search.SortDocID{}})
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("terms=%v n-1=%v same-region=%d query=%s parameter=%s", terms, pair, intersection.Total, BSLWordStem(tc.word), BSLWordStem(tc.parameter))
				if tc.want || strings.HasPrefix(tc.name, "verb") {
					if intersection.Total != 1 || intersection.Hits[0].ID != "ОбщийМодуль.Target.Модуль" || !slices.Contains(terms, "s_"+BSLWordStem(tc.word)) {
						t.Fatal("precondition missing")
					}
				}
			} else if tc.want || strings.HasPrefix(tc.name, "verb") {
				t.Fatalf("terms=%v", terms)
			}
			for _, limit := range []int{1, 2, 40} {
				got, st, _, err := idx.SearchWithSelection(SearchParams{Query: tc.q, Limit: limit})
				if err != nil {
					t.Fatal(err)
				}
				top := len(got) > 0 && got[0].Module == "ОбщийМодуль.Target.Модуль" && got[0].Line == 1
				if tc.want != top {
					t.Errorf("k=%d target first=%t total=%d", limit, top, st.Total)
				}
				if limit == 40 && !tc.want && slices.ContainsFunc(got, func(m Match) bool { return m.Module == "ОбщийМодуль.Target.Модуль" }) {
					t.Error("unconfirmed target admitted")
				}
			}
		})
	}
}

func TestSmartRareShards(t *testing.T) {
	const a = "ОбщийМодуль.Рама.Модуль"
	const b = "ОбщийМодуль.Обод.Модуль"
	const text = "Результат = ДетальЛевогоКолеса;"
	const question = "Где при проверке партии находят дефекты левого колеса?"
	docs := map[string]string{a: text, b: text}
	idx := &Index{}
	var shards []bleve.Index
	for _, id := range []string{a, b} {
		shard, err := buildIndexBuilder(filepath.Join(t.TempDir(), "index"), []string{id}, docs)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = shard.Close() })
		shards = append(shards, shard)
		idx.alias = bleve.NewIndexAlias(shards...)
		q, exp := originalSmartQuery(question)
		p := proseWords(question, newSmartQuery(question, exp))
		p.original = q
		direct := &bleve.SearchResult{Hits: search.DocumentMatchCollection{&search.DocumentMatch{ID: a}}}
		hit, err := idx.rareDirect(p, direct)
		if err != nil || (hit != nil) != (id == a) {
			t.Fatalf("shards=%d hit=%v err=%v", len(shards), hit, err)
		}
	}
}
