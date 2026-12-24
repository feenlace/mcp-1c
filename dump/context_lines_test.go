package dump

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// clipped is the mark for n characters that are not shown.
func clipped(n int) string { return fmt.Sprintf(clipMark, n) }

// TestSearchCutsLongContextLines pins that one long line of a module does not fill
// the answer: it is cut whether it holds the match or stands next to it, the cut is
// marked, and the match itself stays in view.
func TestSearchCutsLongContextLines(t *testing.T) {
	const max = MaxContextLineLength
	data := strings.Repeat("Ж", 20*max)
	for _, tt := range []struct {
		name, body, query string
		modes             []SearchMode
		line              int
		want              string
	}{
		{
			"long line next to the match", "Функция Логотип() Экспорт\nДанные = \"" + data + "\";\nВозврат Данные;\nКонецФункции",
			"Возврат", []SearchMode{SearchModeSmart, SearchModeExact, SearchModeRegex}, 3,
			"Функция Логотип() Экспорт\nДанные = \"" + data[:2*(max-10)] + clipped(20*max+12-max) + "\nВозврат Данные;\nКонецФункции",
		},
		{
			"match at the start of a long line", "Маркер = \"" + data + "\";",
			"Маркер", []SearchMode{SearchModeSmart, SearchModeExact, SearchModeRegex}, 1,
			"Маркер = \"" + data[:2*(max-10)] + clipped(20*max+12-max),
		},
		{
			"match in the middle of a long line", data + " Маркер " + data,
			"маркер", []SearchMode{SearchModeSmart, SearchModeExact}, 1,
			clipped(20*max+1-(max-6)/2) + data[:2*((max-6)/2-1)] + " Маркер " + data[:2*((max-6)/2-1)] + clipped(20*max+1-(max-6)/2),
		},
		{
			"match at the end of a long line", data + " Маркер",
			"Маркер$", []SearchMode{SearchModeRegex}, 1,
			clipped(20*max+7-max) + data[:2*(max-7)] + " Маркер",
		},
		{
			"line of the greatest length", "Маркер;" + data[:2*(max-7)],
			"Маркер", []SearchMode{SearchModeSmart, SearchModeExact, SearchModeRegex}, 1,
			"Маркер;" + data[:2*(max-7)],
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeSearchFixture(t, dir, "CommonModules/Картинки/Ext/Module.bsl", tt.body)
			idx := openBuiltIndex(t, dir)
			for _, mode := range tt.modes {
				matches, total, err := idx.Search(SearchParams{Query: tt.query, Mode: mode})
				if err != nil || total != 1 || len(matches) != 1 || matches[0].Line != tt.line {
					t.Fatalf("%s: total=%d, %d matches, err=%v, want one match on line %d", mode, total, len(matches), err, tt.line)
				}
				if got := matches[0].Context; got != tt.want {
					t.Errorf("%s: context of %d characters, want %d:\n%.2000s", mode,
						utf8.RuneCountInString(got), utf8.RuneCountInString(tt.want), got)
				}
			}
		})
	}
}

// TestClipLineKeepsCharactersWhole covers the window itself: characters of one to
// four bytes are never split, broken bytes are not rewritten, and a match longer
// than the window is shown from its start.
func TestClipLineKeepsCharactersWhole(t *testing.T) {
	const max = MaxContextLineLength
	for _, char := range []string{"A", "Ж", "€", "😀"} {
		line := strings.Repeat(char, 3*max)
		for _, first := range []int{0, 1, max, 3*max - 1} {
			got := clipLine(line, first, 1)
			if !utf8.ValidString(got) || strings.Count(got, char) != max {
				t.Errorf("%q, match at %d: %d characters kept, valid=%v, want %d", char, first,
					strings.Count(got, char), utf8.ValidString(got), max)
			}
		}
	}

	broken := strings.Repeat("\xff", 2*max)
	if got, want := clipLine(broken, 0, 0), broken[:max]+clipped(max); got != want {
		t.Errorf("broken bytes were rewritten: %q", got)
	}

	line := strings.Repeat("A", 10) + strings.Repeat("Ж", 2*max)
	if got, want := clipLine(line, 10, 2*max), clipped(10)+strings.Repeat("Ж", max)+clipped(max); got != want {
		t.Errorf("a match longer than the window: got %q", got)
	}
}

// TestSearchSmartKeepsTheFoundWordInView pins the place a long line is cut around in
// the smart mode: the word the index found the module by, whatever the order of the
// query, and not a longer name that only holds another part of the query.
func TestSearchSmartKeepsTheFoundWordInView(t *testing.T) {
	far := " + \"" + strings.Repeat("А", 720) + "\" + "
	for _, tt := range []struct {
		name, line string
		words      [2]string // of the query, tried in both orders
		want       string
	}{
		{"sign beside a word", "Кодировка = 0" + far + "Печать(1);", [2]string{"Код", "Печать("}, "Печать(1)"},
		{"another case", "Кодировка = 0" + far + "печать(1);", [2]string{"КОД", "ПЕЧАТЬ("}, "печать(1)"},
		{"sign on its own", "Кодировка = 0" + far + "Печать = 1;", [2]string{"=", "Печать"}, "Печать = 1"},
		{"longer name earlier", "НоваяПечать(0)" + far + "Печать(1);", [2]string{"Нов", "Печать("}, " Печать(1)"},
		{"dotted name earlier", "Объект.Печать(0)" + far + "Печать(1);", [2]string{"Код", "Печать("}, " Печать(1)"},
		{"synonym", "Кодировка = 0" + far + "СтрНайти(А, Б);", [2]string{"Код", "StrFind("}, "СтрНайти(А, Б)"},
		{"synonym, the other way", "Кодировка = 0" + far + "StrFind(А, Б);", [2]string{"Код", "СтрНайти"}, "StrFind(А, Б)"},
		{"synonym the index lacks", "Кодировка = 0" + far + "Макс(1, 2);", [2]string{"Код", "Max("}, "Макс(1, 2)"},
		{"final sigma", "МаксЦена = 0" + far + "ΚΌΣΜΟΣ;", [2]string{"Макс", "κόσμος"}, "ΚΌΣΜΟΣ"},
		{"final sigma in the query", "МаксЦена = 0" + far + "κόσμος;", [2]string{"Макс", "ΚΌΣΜΟΣ"}, "κόσμος"},
		{"short I is another letter", "Раион(0)" + far + "Район(1);", [2]string{"Ра", "Район("}, "Район(1)"},
		{"IO is another letter", "Елка(0)" + far + "Ёлка(1);", [2]string{"Ел", "Ёлка("}, "Ёлка(1)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeSearchFixture(t, dir, "CommonModules/Общий/Ext/Module.bsl", tt.line)
			idx := openBuiltIndex(t, dir)
			for _, query := range []string{tt.words[0] + " " + tt.words[1], tt.words[1] + " " + tt.words[0]} {
				matches, _, err := idx.Search(SearchParams{Query: query})
				if err != nil || len(matches) != 1 || matches[0].Line != 1 {
					t.Fatalf("%q: matches=%+v err=%v, want line 1", query, matches, err)
				}
				if got := matches[0].Context; !strings.Contains(got, tt.want) {
					t.Errorf("%q: %q is not in view:\n%s", query, tt.want, got)
				}
			}
		})
	}
}

// TestSearchSmartKeepsASubstringInView: a line chosen for a part of a longer name
// is cut around that part when it holds no whole word of the query.
func TestSearchSmartKeepsASubstringInView(t *testing.T) {
	dir := t.TempDir()
	writeSearchFixture(t, dir, "CommonModules/Общий/Ext/Module.bsl",
		"Х = \""+strings.Repeat("А", 720)+"\" + Кодировка;\nПечать(Бланк);\n")
	matches, _, err := openBuiltIndex(t, dir).Search(SearchParams{Query: "Код Печать()"})
	if err != nil || len(matches) != 1 || !strings.Contains(matches[0].Context, "Кодировка;") {
		t.Errorf("matches=%+v err=%v, want Кодировка in view", matches, err)
	}

	// Two parts of longer names: the longer one is shown whatever the order of the query.
	dir = t.TempDir()
	writeSearchFixture(t, dir, "CommonModules/Общий/Ext/Module.bsl",
		"Кодировка = \""+strings.Repeat("А", 720)+"\" + Форма.Печать(1);\nПечать = 0;\n")
	idx := openBuiltIndex(t, dir)
	for _, query := range []string{"Код Печать(", "Печать( Код"} {
		matches, _, err := idx.Search(SearchParams{Query: query})
		if err != nil || len(matches) != 1 || matches[0].Line != 1 || !strings.Contains(matches[0].Context, "Форма.Печать(1)") {
			t.Errorf("%q: matches=%+v err=%v, want Форма.Печать(1) in view", query, matches, err)
		}
	}
}
