package dump

import (
	"fmt"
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
		if matches[0].Line != 6 || !strings.Contains(matches[0].Context, "\nПроцедура Маршрут()\n") {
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
