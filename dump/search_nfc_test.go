package dump

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// The letters are spelled as escapes: both forms render identically.
const (
	districtNFC = "Ра\u0439он"
	districtNFD = "Ра\u0438\u0306он"
	volumeNFC   = "\u0401мкость"
	volumeNFD   = "\u0415\u0308мкость"
)

// nfcSearchModules are the modules nfcSearchIndex holds. Plain spells the word
// with the base letter alone and is the control.
var nfcSearchModules = []string{"Composed", "Decomposed", "Extension", "Plain"}

func nfcSearchIndex(t *testing.T) *Index {
	t.Helper()
	dir := t.TempDir()
	for path, line := range map[string]string{
		"CommonModules/Composed/Ext/Module.bsl":                   districtNFC + " = " + volumeNFC + ";",
		"CommonModules/Decomposed/Ext/Module.bsl":                 districtNFD + " = " + volumeNFD + ";",
		"CommonModules/Plain/Ext/Module.bsl":                      "Раион = Емкость;",
		"Расширения/Addon/CommonModules/Extension/Ext/Module.bsl": districtNFC + " = " + volumeNFC + ";",
	} {
		writeBSLTB(t, dir, path, "Процедура Обновить() Экспорт\n"+line+"\nКонецПроцедуры\n")
	}
	idx, err := NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	waitReadyTB(t, idx, 30*time.Second)
	return idx
}

// nfcSearchNames maps module keys to the names of nfcSearchModules, sorted.
func nfcSearchNames(keys []string) string {
	var names []string
	for _, name := range nfcSearchModules {
		if slices.ContainsFunc(keys, func(key string) bool { return strings.Contains(key, "."+name+".") }) {
			names = append(names, name)
		}
	}
	return strings.Join(names, ",")
}

// TestSearchDecomposedQuery: a query spelling short I and IO as two runes finds
// modules spelling them as one, and still finds the ones spelling them as two.
func TestSearchDecomposedQuery(t *testing.T) {
	idx := nfcSearchIndex(t)
	const all = "Composed,Decomposed,Extension"
	lineModes := []SearchMode{SearchModeExact, SearchModeRegex}
	allModes := []SearchMode{SearchModeExact, SearchModeRegex, SearchModeSmart}

	for _, tc := range []struct {
		name   string
		modes  []SearchMode
		params SearchParams
		want   string
	}{
		{"short I", allModes, SearchParams{Query: districtNFD}, all},
		{"IO", allModes, SearchParams{Query: volumeNFD}, all},
		{"both letters", lineModes, SearchParams{Query: districtNFD + " = " + volumeNFD}, all},
		{"upper case", []SearchMode{SearchModeExact, SearchModeSmart}, SearchParams{Query: strings.ToUpper(districtNFD)}, all},
		{"regex keeps case", []SearchMode{SearchModeRegex}, SearchParams{Query: strings.ToUpper(districtNFD)}, ""},
		{"regex ignores case", []SearchMode{SearchModeRegex}, SearchParams{Query: "(?i)" + strings.ToUpper(districtNFD)}, all},
		{"category", allModes, SearchParams{Query: districtNFD, Category: "ОбщийМодуль"}, all},
		{"namespace", allModes, SearchParams{Query: districtNFD, Namespace: "ext"}, "Extension"},
		{"absent word", allModes, SearchParams{Query: "Кра\u0438\u0306"}, ""},
		{"composed query is unchanged", allModes, SearchParams{Query: districtNFC}, "Composed,Extension"},
		{"base letter is another word", allModes, SearchParams{Query: "Раион"}, "Plain"},
	} {
		for _, mode := range tc.modes {
			t.Run(tc.name+"/"+string(mode), func(t *testing.T) {
				params := tc.params
				params.Mode = mode
				matches, total, err := idx.Search(params)
				if err != nil {
					t.Fatal(err)
				}
				var keys []string
				for _, m := range matches {
					keys = append(keys, m.Module)
					if m.Line != 2 {
						t.Errorf("%s: line %d, want 2", m.Module, m.Line)
					}
				}
				if got := nfcSearchNames(keys); got != tc.want || total != len(matches) {
					t.Errorf("found %q (total %d, matches %d), want %q", got, total, len(matches), tc.want)
				}
			})
		}
	}
}

// TestSearchDecomposedRegexKeepsThePattern: the composed letter is another spelling
// of two literal runes standing side by side. Anywhere else, in a class or under a
// quantifier of its own, the pattern means what it says.
func TestSearchDecomposedRegexKeepsThePattern(t *testing.T) {
	const i, mark = "\u0438", "\u0306"
	dir := t.TempDir()
	for name, word := range map[string]string{
		"Composed": districtNFC, "Decomposed": districtNFD, "Plain": "Раион", "Short": "Раон",
		"Twice": "Ра\u0439\u0439он", "Sign": "Ра\u0439?он", "SignDecomposed": districtNFD[:len(districtNFD)-4] + "?он",
	} {
		writeSearchFixture(t, dir, "CommonModules/"+name+"/Ext/Module.bsl", word+"\n")
	}
	idx := openBuiltIndex(t, dir)
	for _, tc := range []struct{ name, query, want string }{
		{"literal", "^Ра" + i + mark + "он$", "Composed,Decomposed"},
		{"negated class", "^Ра[^" + i + mark + "]он$", "Composed"},
		{"class", "^Ра[" + i + mark + "]он$", "Plain"},
		{"class with a leading bracket", "^Ра[]" + i + mark + "]он$", "Plain"},
		{"class with an escaped bracket", `^Ра[\]` + i + mark + "]он$", "Plain"},
		{"class with a named class", "^Ра[[:digit:]" + i + mark + "]он$", "Plain"},
		// As a composed letter this range would run backwards and not compile.
		{"range", "^Ра[" + i + mark + "-" + i + "]он$", "Plain"},
		{"literal after a class", "^[Р]а" + i + mark + "он$", "Composed,Decomposed"},
		{"optional mark", "^Ра" + i + mark + "?он$", "Decomposed,Plain"},
		{"optional mark, lazy", "^Ра" + i + mark + "??он$", "Decomposed,Plain"},
		{"any number of marks", "^Ра" + i + mark + "*он$", "Decomposed,Plain"},
		{"several marks", "^Ра" + i + mark + "+он$", "Decomposed"},
		{"counted marks", "^Ра" + i + mark + "{0,1}он$", "Decomposed,Plain"},
		{"open count", "^Ра" + i + mark + "{0,}он$", "Decomposed,Plain"},
		{"exact count", "^Ра" + i + mark + "{1}он$", "Decomposed"},
		{"quantifier after flags", "^Ра" + i + mark + "(?i)?он$", "Decomposed,Plain"},
		{"optional group", "^Ра(" + i + mark + ")?он$", "Composed,Decomposed,Short"},
		{"repeated group", "^Ра(?:" + i + mark + "){1,2}он$", "Composed,Decomposed,Twice"},
		{"named group", "^Ра(?P<x>" + i + mark + ")он$", "Composed,Decomposed"},
		{"alternation", "^Ра" + i + mark + "он|нет$", "Composed,Decomposed"},
		{"escaped sign", "^Ра" + i + mark + `\?он$`, "Sign,SignDecomposed"},
		{"quoted sign", `^\QРа` + i + mark + `?он\E$`, "Sign,SignDecomposed"},
		{"quoted, not closed", `^\QРа` + i + mark + "он", "Composed,Decomposed"},
		{"quoted, then a quantifier", `^\QРа` + i + mark + `\E?он$`, "Decomposed,Plain"},
		{"empty quote, then a quantifier", "^Ра" + i + mark + `\Q\E?он$`, "Decomposed,Plain"},
		{"code points", `^Ра\x{0438}\x{0306}он$`, "Decomposed"},
		{"mark as a code point", "^Ра" + i + `\x{0306}он$`, "Decomposed"},
		{"another case", "(?i)^РА\u0418" + mark + "ОН$", "Composed,Decomposed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			matches, _, err := idx.Search(SearchParams{Query: tc.query, Mode: SearchModeRegex})
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, m := range matches {
				names = append(names, strings.Split(m.Module, ".")[1])
			}
			slices.Sort(names)
			if got := strings.Join(names, ","); got != tc.want {
				t.Errorf("%+q found %q, want %q", tc.query, got, tc.want)
			}
		})
	}
	if _, _, err := idx.Search(SearchParams{Query: districtNFD + "(", Mode: SearchModeRegex}); err == nil {
		t.Error("an invalid pattern was accepted")
	}
}

// TestSearchSmartDecomposedRanking: only the words that change are added to the
// query, split the way the index splits them. A neighbour joined to such a word by
// punctuation must not weigh twice.
func TestSearchSmartDecomposedRanking(t *testing.T) {
	dir := t.TempDir()
	for name, word := range map[string]string{"RankA": "ТестКод", "RankB": "ТестЦена", "RankC": "Тест" + districtNFC} {
		writeSearchFixture(t, dir, "CommonModules/"+name+"/Ext/Module.bsl", word+" = 123;\n")
	}
	idx := openBuiltIndex(t, dir)
	order := func(query string, limit int) string {
		t.Helper()
		matches, _, err := idx.Search(SearchParams{Query: query, Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, m := range matches {
			names = append(names, strings.Split(m.Module, ".")[1])
		}
		return strings.Join(names, ",")
	}
	for _, query := range []string{
		"Тест%s(ТестЦена) ТестКод",
		"Тест%s ТестЦена ТестКод",
		"ТестКод ТестЦена;Тест%s",
		"ТестЦена,Тест%s,ТестКод",
	} {
		decomposed, composed := strings.Replace(query, "%s", districtNFD, 1), strings.Replace(query, "%s", districtNFC, 1)
		if got := order(decomposed, 1); got != "RankA" {
			t.Errorf("%+q: first is %q, want RankA", decomposed, got)
		}
		if got, want := order(decomposed, 3), order(composed, 3); got != want {
			t.Errorf("%+q: order %q, the composed query gives %q", decomposed, got, want)
		}
	}
}

// TestSearchMethodsKeepsEverySpelling: spellings of one term that differ from NFC
// and from each other are all looked for, in any order, and stay one term.
func TestSearchMethodsKeepsEverySpelling(t *testing.T) {
	const (
		firstNFD  = districtNFD + " \u0401лка"
		secondNFD = districtNFC + " \u0415\u0308лка"
		bothNFD   = districtNFD + " \u0415\u0308лка"
		bothNFC   = districtNFC + " \u0401лка"
		beacon    = "ПолеМаяк"
	)
	for _, text := range []string{firstNFD, secondNFD, bothNFC} {
		dir := t.TempDir()
		writeSearchFixture(t, dir, "CommonModules/Общий/Ext/Module.bsl",
			"Процедура Обновить() Экспорт\nЗначение = \""+text+"\";\n"+beacon+" = 1;\nКонецПроцедуры\n")
		idx := openBuiltIndex(t, dir)
		for _, raw := range [][]string{
			{firstNFD, secondNFD, beacon},
			{secondNFD, firstNFD, beacon},
			{bothNFC, bothNFD, secondNFD, firstNFD, beacon},
			{beacon, bothNFD, firstNFD, secondNFD},
		} {
			terms := methodTerms(t, raw...)
			if terms.Count() != 2 {
				t.Errorf("%+q: %d terms, want 2", raw, terms.Count())
			}
			r, err := idx.SearchMethods(context.Background(), terms, SearchParams{})
			if err != nil {
				t.Fatal(err)
			}
			if r.Full != 1 || r.Partial != 0 {
				t.Errorf("text %+q, terms %+q: full %d, partial %d, want one full match", text, raw, r.Full, r.Partial)
			}
		}
	}
}

// TestSearchMethodsDecomposedTerms is the all_of side of the same rule.
func TestSearchMethodsDecomposedTerms(t *testing.T) {
	idx := nfcSearchIndex(t)
	terms := methodTerms(t, strings.ToUpper(districtNFD), volumeNFD)
	for namespace, want := range map[string]string{"": "Composed,Decomposed,Extension", "ext": "Extension"} {
		r, err := idx.SearchMethods(context.Background(), terms, SearchParams{Namespace: namespace})
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, m := range r.Matches {
			keys = append(keys, m.Module)
		}
		if got := nfcSearchNames(keys); got != want || r.Full != len(r.Matches) {
			t.Errorf("namespace %q: found %q (full %d), want %q", namespace, got, r.Full, want)
		}
	}

	r, err := idx.SearchMethods(context.Background(), methodTerms(t, districtNFD, "Кра\u0438\u0306"), SearchParams{})
	if err != nil || r.Full != 0 || r.Partial != 3 {
		t.Fatalf("one absent term: %+v, %v", r, err)
	}
	if missing := methodTerms(t, districtNFD, "Кра\u0438\u0306").Missing(r.Matches[0]); !slices.Equal(missing, []string{"Кра\u0438\u0306"}) {
		t.Errorf("missing = %+q, want the term as typed", missing)
	}

	// Both spellings of one word are one term, whichever comes first.
	for _, raw := range [][]string{{districtNFC, districtNFD, volumeNFD}, {districtNFD, districtNFC, volumeNFD}} {
		r, err := idx.SearchMethods(context.Background(), methodTerms(t, raw...), SearchParams{})
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, m := range r.Matches {
			keys = append(keys, m.Module)
		}
		if got := nfcSearchNames(keys); got != "Composed,Decomposed,Extension" || r.Full != 3 {
			t.Errorf("terms %+q: found %q (full %d)", raw, got, r.Full)
		}
	}
	for _, pair := range [][]string{{districtNFC, districtNFD}, {volumeNFC, volumeNFD}} {
		if _, err := PrepareMethodTerms(pair); err == nil || !strings.Contains(err.Error(), "й и ё") {
			t.Errorf("expected an explanation for duplicate spellings %q, got %v", pair, err)
		}
	}
}
