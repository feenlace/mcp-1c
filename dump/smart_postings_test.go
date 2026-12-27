package dump

import (
	"context"
	"errors"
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
	for _, filter := range []SearchParams{{}, {Namespace: "ext", Category: "Документ", Module: "МодульОбъекта"}} {
		o, err := idx.searchSmartRequest(idx.filteredQuery(original, filter), 10, order)
		if err != nil || o.Total != 3 {
			t.Fatalf("direct count: %#v %v", o, err)
		}
		scores := map[string]float64{}
		for _, hit := range o.Hits {
			scores[hit.ID] = hit.Score
		}
		for _, limit := range []int{0, 1, 2, 5, 10} {
			filter.Limit = limit
			ranked, err := idx.smartRanks(filter, original, order, terms, written)
			if err != nil || ranked.total != 5 || ranked.direct != 3 {
				t.Fatalf("limit=%d all=%d direct=%d error=%v", limit, ranked.total, ranked.direct, err)
			}
			var ids []string
			for class, group := range ranked.groups {
				if group == nil || group.Total != 1 || group.Status.Total != 2 {
					t.Fatalf("limit=%d class=%d does not count exactly across two shards: %+v", limit, class, group)
				}
				if filter.Namespace != "" && limit == 1 {
					t.Logf("class=%d query_wall=%s total=%d hits=%d", class, group.Took, group.Total, len(group.Hits))
				}
				if len(group.Hits) != 0 {
					hit := group.Hits[0]
					ids = append(ids, hit.ID)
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
	// Use the runtime field dictionary and term vectors from real read-only
	// shards, including position zero and a term in another array element.
	positionTerm := smartTerm(smartTermsField, "s_договор")
	request := bleve.NewSearchRequestOptions(positionTerm, 20, 0, false)
	request.IncludeLocations = true
	positions, err := idx.alias.Search(request)
	if err != nil {
		t.Fatal(err)
	}
	var matchingGroups int
	for _, hit := range positions.Hits {
		locations := hit.Locations[smartTermsField]["s_договор"]
		for _, loc := range locations {
			if len(loc.ArrayPositions) != 1 || loc.Pos == 0 {
				t.Fatal(hit.ID, loc)
			}
			matchingGroups++
		}
	}
	if matchingGroups < 2 {
		t.Fatalf("actual group positions=%d", matchingGroups)
	}
	groups, regionTerms, phrasePositions := 0, 0, 0
	for _, doc := range documents {
		values := (*smartTermMemo)(nil).indexedTerms(doc)
		groups += len(values)
		for _, value := range values {
			for _, term := range strings.Fields(value) {
				if strings.HasPrefix(term, smartPhrasePrefix) {
					phrasePositions++
				} else if term != smartPhraseBreak {
					regionTerms++
				}
			}
		}
	}
	t.Logf("shards=2 smart_fields=1 group_values=%d region_terms=%d phrase_positions=%d witnessed_group_vectors=%d counts=1,1,1,1,1", groups, regionTerms, phrasePositions, matchingGroups)
	boom := errors.New("synthetic posting failure")
	for _, create := range []bool{false, true} {
		q := smartPostingQuery{source: original, include: errPostingQuery{Query: original, err: boom, create: create}}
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
