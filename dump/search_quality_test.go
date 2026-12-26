package dump

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestSearchQualitySmartBSLAliases(t *testing.T) {
	dir := t.TempDir()
	cache := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/PostTarget/Ext/Module.bsl", "Procedure PostingDryRun()\nEndProcedure\nProcedure Posting()\nEndProcedure\n")
	mkBSLFile(t, dir, "CommonModules/WriteTarget/Ext/Module.bsl", "Процедура ПередЗаписьюФайла()\nКонецПроцедуры\nПроцедура ПередЗаписью()\nКонецПроцедуры\n")
	mkBSLFile(t, dir, "CommonModules/ColumnTarget/Ext/Module.bsl", "КоллекцияКолонокТаблицыЗначений.ДобавитьВсе();\nПакет = 1;\nКоллекцияКолонокТаблицыЗначений.Добавить();\n")
	mkBSLFile(t, dir, "CommonModules/TableTarget/Ext/Module.bsl", "ValueTable.AddAll();\nBatch = 1;\nValueTable.Add();\n")
	mkBSLFile(t, dir, "CommonModules/Legacy/Ext/Module.bsl", "ТаблицаЗначений.Колонки.Добавить();\n")
	mkBSLFile(t, dir, "CommonModules/Competitor/Ext/Module.bsl", "Procedure BeforeWriteHook()\n	ValueTableColumnCollection.AddAll();\nEndProcedure\nОрганизация = 1;\n")

	cases := []struct {
		name, query, module, body string
		mode                      SearchMode
		line                      int
	}{
		{"event_ru_en", "ОБРАБОТКАПРОВЕДЕНИЯ", "PostTarget", "Procedure Posting()", SearchModeSmart, 3},
		{"event_en_ru", "beforewrite", "WriteTarget", "Процедура ПередЗаписью()", SearchModeSmart, 3},
		{"method_en_ru", "ValueTableColumnCollection.Add", "ColumnTarget", "КоллекцияКолонокТаблицыЗначений.Добавить();", SearchModeSmart, 3},
		{"method_ru_en", "ТаблицаЗначений.Добавить", "TableTarget", "ValueTable.Add();", SearchModeSmart, 3},
		{"historic_dotted", "ValueTable.Columns.Add", "Legacy", "ТаблицаЗначений.Колонки.Добавить();", SearchModeSmart, 1},
		{"direct_event", "ПередЗаписью", "WriteTarget", "Процедура ПередЗаписью()", SearchModeSmart, 3},
		{"direct_exact", "ПередЗаписью()", "WriteTarget", "Процедура ПередЗаписью()", SearchModeExact, 3},
		{"direct_exact_dotted", "ValueTable.Add()", "TableTarget", "ValueTable.Add();", SearchModeExact, 3},
		{"exact_stays_literal", "ОбработкаПроведения", "", "", SearchModeExact, 0},
		{"inflection_smart", "Организации", "Competitor", "Организация = 1;", SearchModeSmart, 4},
		{"inflection_exact_stays_literal", "Организации", "", "", SearchModeExact, 0},
		{"prefix_event", "BeforeWrit", "", "", SearchModeSmart, 0},
		{"prefix_dotted", "ValueTableColumnCollection.Ad", "", "", SearchModeSmart, 0},
		{"dotted_component", "ValueTableColumnCollection", "", "", SearchModeSmart, 0},
		{"unknown", "UnlistedProcess", "", "", SearchModeSmart, 0},
		{"empty", "", "", "", SearchModeSmart, 0},
	}
	check := func(t *testing.T, idx *Index) {
		t.Helper()
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				matches, stats, err := idx.SearchWithStats(SearchParams{Query: tc.query, Mode: tc.mode})
				if err != nil {
					t.Fatal(err)
				}
				if tc.module == "" {
					if stats.Total != 0 || len(matches) != 0 {
						t.Errorf("%q: want no result, got total=%d and %v", tc.query, stats.Total, matches)
					}
					return
				}
				id := "ОбщийМодуль." + tc.module + ".Модуль"
				if stats.Total != 1 || len(matches) != 1 {
					t.Fatalf("%q: want only %s:%d, got total=%d and %v", tc.query, id, tc.line, stats.Total, matches)
				}
				got := matches[0]
				if got.Module != id || got.Line != tc.line || (tc.mode == SearchModeSmart && got.LinesMatched != 1) || !strings.Contains(got.Context, tc.body) {
					t.Errorf("%q: want %s:%d with %q, got %+v", tc.query, id, tc.line, tc.body, got)
				}
			})
		}
	}
	sig := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cache, sig); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"published_generation", "reopened_generation"} {
		t.Run(name, func(t *testing.T) {
			idx, err := OpenGenerationReadOnly(dir, cache, sig)
			if err != nil {
				t.Fatal(err)
			}
			defer idx.Close()
			<-idx.Done()
			if err := idx.BuildError(); err != nil {
				t.Fatal(err)
			}
			check(t, idx)
		})
	}
}

func TestSearchQualityAllowedIDsShareSmartGeneration(t *testing.T) {
	dir := t.TempDir()
	const (
		hit         = "Документ.Hit.МодульОбъекта"
		before      = "Документ.Before.МодульОбъекта"
		after       = "Документ.After.МодульОбъекта"
		extension   = "ext.Addon.Документ.Hit.МодульОбъекта"
		relBefore   = "Documents/Before/Ext/ObjectModule.bsl"
		relAfter    = "Documents/After/Ext/ObjectModule.bsl"
		queryMarker = "РанговыйМаркер"
	)
	mkBSLFile(t, dir, "Documents/Hit/Ext/ObjectModule.bsl", queryMarker+"();\n")
	mkBSLFile(t, dir, relBefore, "ДругойМетод();\n")
	mkBSLFile(t, dir, "Documents/Hit/Forms/Item/Ext/Form/Module.bsl", queryMarker+"();\n")
	mkBSLFile(t, dir, "DocumentArchive/Hit/Ext/ObjectModule.bsl", queryMarker+"();\n")
	mkExtensionDump(t, filepath.Join(dir, "ExtensionSource"), extManifestClassic, "Addon")
	mkBSLFile(t, dir, "ExtensionSource/Documents/Hit/Ext/ObjectModule.bsl", "МетодРасширения();\n")
	idx := openReloadableIndex(t, dir, t.TempDir())

	checkIDs := func(got []string, want ...string) {
		t.Helper()
		ids := slices.Clone(got)
		slices.Sort(ids)
		slices.Sort(want)
		if !slices.Equal(ids, want) {
			t.Errorf("allowed IDs = %v, want %v", ids, want)
		}
	}

	params := SearchParams{Query: queryMarker, Category: "Document", Module: "ObjectModule", Limit: 1}
	zero := params
	zero.Query = "РедкийМаркерКоторогоНет"
	matches, stats, _, ids, err := idx.SearchWithAllowedModuleIDs(zero)
	if err != nil || len(matches) != 0 || stats.Total != 0 || stats.ScopedModules != 3 {
		t.Fatalf("zero lexical matches: matches=%v, stats=%+v, err=%v", matches, stats, err)
	}
	checkIDs(ids, before, hit, extension)

	zero.Namespace = "ext"
	_, stats, _, ids, err = idx.SearchWithAllowedModuleIDs(zero)
	if err != nil || stats.ScopedModules != 1 {
		t.Fatalf("extension-filtered scope: stats=%+v, err=%v", stats, err)
	}
	checkIDs(ids, extension)

	zero.Category = "Catalog"
	_, stats, _, ids, err = idx.SearchWithAllowedModuleIDs(zero)
	if err != nil || stats.ScopedModules != 0 {
		t.Fatalf("empty intersection: stats=%+v, err=%v", stats, err)
	}
	checkIDs(ids)

	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(relBefore))); err != nil {
		t.Fatal(err)
	}
	mkBSLFile(t, dir, relAfter, "ЗаменаМетода();\n")
	reloaded := make(chan error, 1)
	orig := beforeSmartSearch
	t.Cleanup(func() { beforeSmartSearch = orig })
	var once sync.Once
	beforeSmartSearch = func() {
		once.Do(func() {
			go func() {
				_, err := idx.Reload()
				reloaded <- err
			}()
		})
	}
	matches, stats, selection, ids, err := idx.SearchWithAllowedModuleIDs(params)
	if err := <-reloaded; err != nil {
		t.Fatalf("Reload: %v", err)
	}
	beforeSmartSearch = orig
	if err != nil || len(matches) != 1 || matches[0].Module != hit || stats.Total != 1 {
		t.Fatalf("BM25 during reload: matches=%v, stats=%+v, err=%v", matches, stats, err)
	}
	if got := idx.SearchSelectionFreshness(selection); got != SearchRetired {
		t.Fatalf("BM25 selection after reload = %v, want retired", got)
	}
	checkIDs(ids, before, hit, extension)

	_, _, _, current, err := idx.SearchWithAllowedModuleIDs(params)
	if err != nil {
		t.Fatal(err)
	}
	checkIDs(current, after, hit, extension)
	current[0] = "caller edit"
	_, _, _, next, err := idx.SearchWithAllowedModuleIDs(params)
	if err != nil {
		t.Fatal(err)
	}
	checkIDs(next, after, hit, extension)
}

// The public lookup is shared with the vector search, where it must stay exact.
func TestSearchQualityBSLSearchAliases(t *testing.T) {
	for _, tc := range []struct {
		term string
		want []string
	}{
		{"ПередЗаписью", []string{"BeforeWrite"}},
		{"bEfOrEwRiTe", []string{"ПередЗаписью"}},
		{"ValueTableColumnCollection.Add", []string{"КоллекцияКолонокТаблицыЗначений.Добавить"}},
		{"КоллекцияКолонокТаблицыЗначений.Добавить", []string{"ValueTableColumnCollection.Add"}},
		{"ValueTable.Columns.Add", []string{"ТаблицаЗначений.Колонки.Добавить"}},
		{"AccumulationRecordType.Receipt", []string{"ВидДвиженияНакопления.Приход"}},
		{"Число", []string{"Number"}},
		{"Number", []string{"Число"}},
		{"ДокументОбъект.Записать", []string{"DocumentObject.Write"}},
		{"ТаблицаЗначении\u0306.НайтиСтроки", []string{"ValueTable.FindRows"}},
		{"Если", []string{"if"}},
		{"ValueTableColumnCollection.Ad", nil},
		{"ValueTableColumnCollection", nil},
		{"", nil},
	} {
		if got := BSLSearchAliases(tc.term); !slices.Equal(got, tc.want) {
			t.Errorf("BSLSearchAliases(%q) = %v, want %v", tc.term, got, tc.want)
		}
	}
	aliases := BSLSearchAliases("BeforeWrite")
	if len(aliases) > 0 {
		aliases[0] = "caller edit"
	}
	if got := BSLSearchAliases("BeforeWrite"); !slices.Equal(got, []string{"ПередЗаписью"}) {
		t.Errorf("caller changed shared aliases: %v", got)
	}
}
