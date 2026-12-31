package dump

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search/query"
	index "github.com/blevesearch/bleve_index_api"
)

func TestSmartCompactProofDoesNotJoinBlocks(t *testing.T) {
	const left, right = "p_договор", "p_скидка"
	var proof smartProofReader
	for _, joint := range []bool{false, true} {
		var content strings.Builder
		for i := 0; i < 66; i++ {
			fmt.Fprintf(&content, "Процедура Место%d()\nОбработка();\n", i)
			if i == 0 || joint && i == 64 {
				content.WriteString("ПодписатьДоговор();\n")
			}
			if i == 64 {
				content.WriteString("УчестьСкидка();\n")
			}
			content.WriteString("КонецПроцедуры\n")
		}
		fields := (*smartTermMemo)(nil).indexedSmartFields(content.String())
		var terms, phraseWords []string
		for _, term := range strings.Fields(fields.terms) {
			if strings.HasPrefix(term, "p_") || strings.HasPrefix(term, "s_") {
				terms = append(terms, term)
			}
			if strings.HasPrefix(term, smartPhrasePrefix) {
				phraseWords = append(phraseWords, term)
			}
		}
		slices.Sort(terms)
		slices.Sort(phraseWords)
		terms, phraseWords = slices.Compact(terms), slices.Compact(phraseWords)
		found, err := proof.checkSmartPositions([]byte(fields.positions), terms, phraseWords, smartGroup{terms: []string{left, right}}, nil)
		if err != nil || found != joint {
			t.Fatalf("joint across the 64 boundary %t: found=%t err=%v", joint, found, err)
		}
		// A missing posting is not proof of separation. Two present
		// terms, on the other hand, must actually share a region.
		for _, tc := range []struct {
			keys []string
			want bool
		}{
			{[]string{left, "p_сумма", right}, joint},
			{[]string{left, "p_сумма"}, true},
		} {
			found, err = proof.checkSmartPositions([]byte(fields.positions), terms, phraseWords, smartGroup{terms: tc.keys, anyTwo: true}, nil)
			if err != nil || found != tc.want {
				t.Fatalf("joint pair %t: found=%t err=%v", joint, found, err)
			}
		}
		alternative := smartGroup{terms: []string{left, "p_сумма", right}, alternative: true}
		found, err = proof.checkSmartPositions([]byte(fields.positions), terms, phraseWords, alternative, nil)
		if err != nil || found != joint {
			t.Fatalf("alternative at block boundary: joint=%t, found=%t err=%v", joint, found, err)
		}
		_, err = proof.checkSmartPositions([]byte(fields.positions[:len(fields.positions)-1]), terms, phraseWords, smartGroup{terms: []string{left, right}}, nil)
		if !errors.Is(err, errSmartProof) {
			t.Fatalf("truncated entry accepted: %v", err)
		}
	}
}

func TestSmartCompactLongPhraseUsesOneExactSeries(t *testing.T) {
	dir := t.TempDir()
	fixtures := map[string]string{
		"ASeparate": "Процедура Первый()\nТ = \"архивировать команды\";\nКонецПроцедуры\nПроцедура Второй()\nТ = \"команды проекта\";\nКонецПроцедуры\n",
		"BSame":     "Процедура Первый()\nТ = \"архивировать команды\";\nТ = \"команды проекта\";\nКонецПроцедуры\n",
		"CComment":  "Процедура Первый()\n// сравнить архивировать команды проекта\nКонецПроцедуры\n",
		"ZExact":    "Процедура Первый()\nТ = \"сначала // архивировать архивировать команды проекта затем\";\nКонецПроцедуры\n",
	}
	for name, source := range fixtures {
		mkBSLFile(t, dir, "CommonModules/"+name+"/Ext/Module.bsl", source)
	}
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, limit := range []int{1, 2, 20} {
		params := SearchParams{Query: "архивировать команды проекта", Limit: limit}
		matches, stats, selection, err := idx.SearchWithSelection(params)
		if err != nil || stats.Total != 4 || len(matches) != min(4, limit) || selection.ProtectedMatches() != 1 ||
			matches[0].Module != "ОбщийМодуль.ZExact.Модуль" || matches[0].Line != 2 {
			t.Fatalf("limit=%d: %v / %+v / %v / %d", limit, matches, stats, err, selection.ProtectedMatches())
		}
	}
	for _, text := range []string{"архивировать архивировать команды", "архивировать команды"} {
		_, _, selection, err := idx.SearchWithSelection(SearchParams{Query: text, Limit: 20})
		if err != nil || selection.ProtectedMatches() == 0 {
			t.Fatalf("missing exact sequence %q: %v", text, err)
		}
	}
}

type smartNoValuesReader struct{ index.IndexReader }
type smartNoValues struct{}

func (smartNoValues) BytesRead() uint64 { return 0 }

func (smartNoValuesReader) DocValueReader([]string) (index.DocValueReader, error) {
	return smartNoValues{}, nil
}

func (smartNoValues) VisitDocValues(index.IndexInternalID, index.DocValueVisitor) error { return nil }

func TestSmartCompactProofReadFailureIsNotAnEmptyCount(t *testing.T) {
	shard, err := bleve.NewMemOnly(buildBSLMapping())
	if err != nil {
		t.Fatal(err)
	}
	defer shard.Close()
	const id = "ОбщийМодуль.Проверка.Модуль"
	record := bslDocumentFor(parseModuleName(id), "ПроверитьДоговор(); ИсправитьСкидка();\n")
	record.SmartPositions = record.SmartPositions[:len(record.SmartPositions)-1]
	if err := shard.Index(id, record); err != nil {
		t.Fatal(err)
	}
	idx := &Index{alias: bleve.NewIndexAlias(shard)}
	terms := []string{"p_договор", "p_скидка"}
	q := smartPostingQuery{source: query.NewConjunctionQuery([]query.Query{
		smartTerm(smartTermsField, terms[0]), smartTerm(smartTermsField, terms[1]),
	}), grouped: smartGroup{terms: terms}}
	got, err := idx.searchSmartRequest(q, 0, nil)
	if got != nil || !errors.Is(err, errSmartProof) {
		t.Fatalf("count-only malformed proof: %v %v", got, err)
	}

	record = bslDocumentFor(parseModuleName(id), "ПроверитьДоговор(); ИсправитьСкидка();\n")
	if err := shard.Index(id, record); err != nil {
		t.Fatal(err)
	}
	native, err := shard.Advanced()
	if err != nil {
		t.Fatal(err)
	}
	reader, err := native.Reader()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	internal, err := reader.InternalID(id)
	if err != nil {
		t.Fatal(err)
	}
	proof := smartProofReader{reader: smartNoValuesReader{reader}}
	if got, err := proof.matches(internal, smartGroup{terms: terms}, nil); got || !errors.Is(err, errSmartProof) {
		t.Fatalf("missing term callback masqueraded as an empty result: %v %v", got, err)
	}
}

func TestSmartCompactProofReusesReader(t *testing.T) {
	shard, err := bleve.NewMemOnly(buildBSLMapping())
	if err != nil {
		t.Fatal(err)
	}
	defer shard.Close()
	const source = "Процедура Расчет()\nПодписатьДоговор(); УчестьСкидка();\nТ = \"проверить условия договора\";\nКонецПроцедуры\n"
	names := []string{"Большой", "Поврежденный", "Малый"}
	for i, name := range names {
		text := source
		if i == 0 {
			text += "Процедура Архив()\nЗагрузитьДокументы();\nТ = \"показать список изменений\";\nКонецПроцедуры\n"
		}
		id := "ОбщийМодуль." + name + ".Модуль"
		record := bslDocumentFor(parseModuleName(id), text)
		if i == 1 {
			// A region already matches. Repeat the penultimate word of the
			// trailing series, leaving a dictionary entry unaccounted for.
			p := record.SmartPositions
			record.SmartPositions = p[:len(p)-1] + p[len(p)-2:len(p)-1]
		}
		if err := shard.Index(id, record); err != nil {
			t.Fatal(err)
		}
	}
	native, err := shard.Advanced()
	if err != nil {
		t.Fatal(err)
	}
	reader, err := native.Reader()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	proof := smartProofReader{reader: reader}
	group := smartGroup{terms: []string{"p_договор", "p_скидка"}}
	for i, name := range names {
		id, err := reader.InternalID("ОбщийМодуль." + name + ".Модуль")
		if err != nil {
			t.Fatal(err)
		}
		found, err := proof.matches(id, group, nil)
		if i == 1 {
			if found || !errors.Is(err, errSmartProof) {
				t.Fatalf("malformed series after region match: matched=%v, error=%v", found, err)
			}
		} else if !found || err != nil {
			t.Fatalf("%s: matched=%v, error=%v", name, found, err)
		}
	}
}
