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

// TestLocateWordsPrefersWholeWord pins the place a long line is cut around in the
// smart mode: the word itself, then a longer name that holds it.
func TestLocateWordsPrefersWholeWord(t *testing.T) {
	for _, tt := range []struct {
		line          string
		words         []string
		first, length int
	}{
		{"Кодировка = 1; Код = 2;", []string{"код"}, 15, 3},
		{"Кодировка = 1;", []string{"код"}, 0, 3},
		{"Х = 1; Макс(1, 2);", []string{"max", "макс"}, 7, 4},
		{"Х = Печать(1);", []string{"печать("}, 4, 7},
		{"Х = 1;", []string{"код"}, 0, 0},
	} {
		if first, length := locateWords(tt.line, tt.words); first != tt.first || length != tt.length {
			t.Errorf("%q in %q: %d, %d, want %d, %d", tt.words, tt.line, first, length, tt.first, tt.length)
		}
	}
}
