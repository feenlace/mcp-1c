package dump

import (
	"strings"
	"testing"
	"time"
)

func TestSearchSmartConflictingSynonyms(t *testing.T) {
	dir := t.TempDir()
	fixtures := map[string]string{
		"MaxRU": "Макс(1, 2)", "MaxEN": "Max(1, 2)", "MaxQuery": "МАКСИМУМ(Поле)",
		"MinRU": "Мин(1, 2)", "MinEN": "Min(1, 2)", "MinQuery": "МИНИМУМ(Поле)",
		"LeftRU": "Лев(Текст, 1)", "LeftEN": "Left(Текст, 1)", "LeftQuery": "ЛЕВОЕ СОЕДИНЕНИЕ",
		"LengthRU": "СтрДлина(Текст)", "LengthEN": "StrLen(Текст)",
	}
	for name, call := range fixtures {
		mkBSLFile(t, dir, "CommonModules/"+name+"/Ext/Module.bsl", "// fixture\nЗначение = "+call+";\n")
	}
	idx, err := NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	waitReady(t, idx, 30*time.Second)

	tests := []struct {
		query string
		mode  SearchMode
		want  []string
	}{
		{"Макс", SearchModeSmart, []string{"MaxRU", "MaxEN", "MaxQuery"}},
		{"Max", SearchModeSmart, []string{"MaxRU", "MaxEN", "MaxQuery"}},
		{"МАКС(", SearchModeSmart, []string{"MaxRU", "MaxEN", "MaxQuery"}},
		{"max(", SearchModeSmart, []string{"MaxRU", "MaxEN", "MaxQuery"}},
		{"Максимум", SearchModeSmart, []string{"MaxEN", "MaxQuery"}},
		{"Мин", SearchModeSmart, []string{"MinRU", "MinEN", "MinQuery"}},
		{"Min", SearchModeSmart, []string{"MinRU", "MinEN", "MinQuery"}},
		{"Минимум", SearchModeSmart, []string{"MinEN", "MinQuery"}},
		{"Лев", SearchModeSmart, []string{"LeftRU", "LeftEN", "LeftQuery"}},
		{"Left", SearchModeSmart, []string{"LeftRU", "LeftEN", "LeftQuery"}},
		{"Левое", SearchModeSmart, []string{"LeftEN", "LeftQuery"}},
		{"СтрДлина", SearchModeSmart, []string{"LengthRU", "LengthEN"}},
		{"StrLen", SearchModeSmart, []string{"LengthRU", "LengthEN"}},
		{"НетТакогоСлова", SearchModeSmart, nil},
		{"Max.Other", SearchModeSmart, nil},
		{"МаксOther", SearchModeSmart, nil},
		{"Max StrLen", SearchModeSmart, []string{"MaxRU", "MaxEN", "MaxQuery", "LengthRU", "LengthEN"}},
		{"Макс(", SearchModeExact, []string{"MaxRU"}},
		{`Макс\(`, SearchModeRegex, []string{"MaxRU"}},
		{"Max", "", []string{"MaxRU", "MaxEN", "MaxQuery"}},
	}
	for _, tc := range tests {
		t.Run(string(tc.mode)+"/"+tc.query, func(t *testing.T) {
			matches, total, err := idx.Search(SearchParams{Query: tc.query, Mode: tc.mode, Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			if total != len(tc.want) || len(matches) != len(tc.want) {
				t.Errorf("total=%d matches=%d, want %d: %+v", total, len(matches), len(tc.want), matches)
			}
			for _, match := range matches {
				found := false
				for _, name := range tc.want {
					if strings.Contains(match.Module, "."+name+".") {
						found = true
						if match.Line != 2 || !strings.Contains(match.Context, fixtures[name]) {
							t.Errorf("%s: expected matching line 2 containing %q, got %+v", name, fixtures[name], match)
						}
						break
					}
				}
				if !found {
					t.Errorf("unexpected module %q", match.Module)
				}
			}
		})
	}
	for _, pair := range [][2]string{{"Макс", "Max"}, {"Мин", "Min"}, {"Лев", "Left"}} {
		a, _, err := idx.Search(SearchParams{Query: pair[0], Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		b, _, err := idx.Search(SearchParams{Query: pair[1], Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		if len(a) != 2 || len(b) != 2 || a[0].Module != b[0].Module || a[1].Module != b[1].Module {
			t.Errorf("limited ranking %s/%s differs: %+v / %+v", pair[0], pair[1], a, b)
		}
	}
	for _, filter := range []struct {
		category string
		want     int
	}{{"CommonModule", 3}, {"ОбщиеМодули", 3}, {"общиемодули", 3}, {"Document", 0}} {
		_, total, err := idx.Search(SearchParams{Query: "Макс", Category: filter.category})
		if err != nil || total != filter.want {
			t.Errorf("category %s: total=%d err=%v, want %d", filter.category, total, err, filter.want)
		}
	}
	if _, _, err := idx.Search(SearchParams{Query: "(", Mode: SearchModeRegex}); err == nil {
		t.Error("invalid regex must fail")
	}
	if _, total, err := idx.Search(SearchParams{Query: "Max"}); err != nil || total != 3 {
		t.Errorf("search after invalid regex: total=%d err=%v, want 3", total, err)
	}
}

func TestSearchSmartConflictingSynonymLineIsWholeToken(t *testing.T) {
	dir := t.TempDir()
	fixtures := []struct{ name, earlier, call, ru, en string }{
		{"MaxRU", "МаксимальнаяСумма", "Макс(1, 2)", "Макс", "Max"},
		{"MaxEN", "MaximumValue", "Max(1, 2)", "Макс", "Max"},
		{"MinRU", "Минута(Дата)", "Мин(1, 2)", "Мин", "Min"},
		{"MinEN", "MinimumValue", "Min(1, 2)", "Мин", "Min"},
		{"LeftRU", "ЛевыйПараметр", "Лев(Текст, 1)", "Лев", "Left"},
		{"LeftEN", "LeftSide", "Left(Текст, 1)", "Лев", "Left"},
	}
	for _, f := range fixtures {
		mkBSLFile(t, dir, "CommonModules/"+f.name+"/Ext/Module.bsl", f.earlier+";\n"+f.call+";\n")
	}
	idx, err := NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	waitReady(t, idx, 30*time.Second)
	for _, f := range fixtures {
		for _, q := range []string{f.ru, f.en} {
			matches, total, err := idx.Search(SearchParams{Query: q})
			if err != nil || total != 2 || len(matches) != 2 {
				t.Errorf("%s: total=%d matches=%+v err=%v", q, total, matches, err)
				continue
			}
			for _, match := range matches {
				if match.Line != 2 || match.LinesMatched != 1 {
					t.Errorf("%s: want line 2 and one matching line, got %+v", q, match)
				}
			}
		}
	}
}

func TestSearchSmartConflictingSynonymsUseIndexedWordsForLines(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Dotted/Ext/Module.bsl", "A = Объект.Макс(1, 2);\nB = 1;\nC = 2;\nD = Max(1, 2);\n")
	mkBSLFile(t, dir, "CommonModules/Both/Ext/Module.bsl", "A = Макс(1, 2);\nB = Max(1, 2);\n")
	idx, err := NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	waitReady(t, idx, 30*time.Second)
	for _, q := range []string{"Макс", "Макс(", "Max", "Max("} {
		t.Run(q, func(t *testing.T) {
			matches, total, err := idx.Search(SearchParams{Query: q})
			if err != nil || total != 2 || len(matches) != 2 {
				t.Fatalf("total=%d matches=%+v err=%v", total, matches, err)
			}
			for _, match := range matches {
				switch {
				case strings.Contains(match.Module, ".Dotted."):
					if match.Line != 4 || match.LinesMatched != 1 {
						t.Errorf("dotted name is not an indexed match: %+v", match)
					}
				case strings.Contains(match.Module, ".Both."):
					if match.Line != 1 || match.LinesMatched != 2 {
						t.Errorf("both synonymous calls must count: %+v", match)
					}
				default:
					t.Errorf("unexpected module: %+v", match)
				}
			}
		})
	}
}

func TestSearchSmartConflictingSynonymCompoundRanking(t *testing.T) {
	for _, pair := range []struct{ ru, en, ruCall, enCall, keyword string }{
		{"Макс", "Max", "Макс(1, 2)", "Max(1, 2)", "МАКСИМУМ(Поле)"},
		{"Мин", "Min", "Мин(1, 2)", "Min(1, 2)", "МИНИМУМ(Поле)"},
		{"Лев", "Left", "Лев(Текст, 1)", "Left(Текст, 1)", "ЛЕВОЕ СОЕДИНЕНИЕ"},
	} {
		t.Run(pair.ru, func(t *testing.T) {
			dir := t.TempDir()
			fixtures := map[string]string{
				"Alpha": pair.ruCall, "Bravo": pair.enCall, "Charlie": pair.keyword,
				"Delta": "СтрДлина(Текст)", "Echo": pair.ruCall + "; СтрДлина(Текст)",
				"Foxtrot": pair.enCall + "; StrLen(Текст)", "Golf": pair.ruCall + "; " + pair.ruCall,
				"Hotel": pair.enCall + "; " + pair.keyword,
			}
			for name, content := range fixtures {
				mkBSLFile(t, dir, "CommonModules/"+name+"/Ext/Module.bsl", content+";\n")
			}
			idx, err := NewIndex(dir, t.TempDir(), false)
			if err != nil {
				t.Fatal(err)
			}
			defer idx.Close()
			waitReady(t, idx, 30*time.Second)
			ru, ruTotal, ruErr := idx.Search(SearchParams{Query: pair.ru + " СтрДлина", Limit: 1})
			en, enTotal, enErr := idx.Search(SearchParams{Query: pair.en + " СтрДлина", Limit: 1})
			if ruErr != nil || enErr != nil || ruTotal != 8 || enTotal != 8 || len(ru) != 1 || len(en) != 1 {
				t.Fatalf("ru=%+v total=%d err=%v, en=%+v total=%d err=%v", ru, ruTotal, ruErr, en, enTotal, enErr)
			}
			if ru[0].Module != en[0].Module || ru[0].Score != en[0].Score {
				t.Errorf("equivalent queries must rank the same module first: ru=%+v en=%+v", ru[0], en[0])
			}
		})
	}
}

func TestSearchSmartConflictingSynonymMixedQueryLines(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Mixed/Ext/Module.bsl", "СтрДлина(Текст);\nМакс(1, 2); СтрДлина(Текст);\nMax(1, 2);\nОбъект.Макс(1, 2);\n")
	idx, err := NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	waitReady(t, idx, 30*time.Second)
	for _, q := range []string{"Макс СтрДлина", "Max СтрДлина"} {
		matches, total, err := idx.Search(SearchParams{Query: q})
		if err != nil || total != 1 || len(matches) != 1 || matches[0].Line != 2 || matches[0].LinesMatched != 3 {
			t.Errorf("%q: want line 2 and three matching lines, got total=%d matches=%+v err=%v", q, total, matches, err)
		}
	}
}
