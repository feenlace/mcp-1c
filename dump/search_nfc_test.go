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

// TestSearchDecomposedRegexKeepsThePattern: the composed pattern only adds
// matches. What the pattern matches as written, it still matches.
func TestSearchDecomposedRegexKeepsThePattern(t *testing.T) {
	idx := nfcSearchIndex(t)
	for _, tc := range []struct{ name, query, want string }{
		// As written the mark is optional, composed the whole letter is.
		{"quantifier", "^Ра\u0438\u0306?он", "Composed,Decomposed,Extension,Plain"},
		{"class", "^Ра[\u0438\u0306]он", "Composed,Extension,Plain"},
		// Composed, this range runs backwards and does not compile.
		{"range", "^Ра[\u0438\u0306-\u0438]он", "Plain"},
		{"code points are not composed", `\x{0438}\x{0306}`, "Decomposed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			matches, _, err := idx.Search(SearchParams{Query: tc.query, Mode: SearchModeRegex})
			if err != nil {
				t.Fatal(err)
			}
			var keys []string
			for _, m := range matches {
				keys = append(keys, m.Module)
			}
			if got := nfcSearchNames(keys); got != tc.want {
				t.Errorf("found %q, want %q", got, tc.want)
			}
		})
	}
	if _, _, err := idx.Search(SearchParams{Query: districtNFD + "(", Mode: SearchModeRegex}); err == nil {
		t.Error("an invalid pattern was accepted")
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
	if _, err := PrepareMethodTerms([]string{districtNFC, districtNFD}); err == nil {
		t.Error("two spellings of one word were counted as two terms")
	}
}
