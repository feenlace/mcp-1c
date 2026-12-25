package tools

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/feenlace/mcp-1c/dump"
)

// TestSearchCodeAnswerWithLongLineStaysSmall drives the published tool over a module
// with a picture in one line: the answer stays short, says how much is left out, and
// the description names the same limit.
func TestSearchCodeAnswerWithLongLineStaysSmall(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "CommonModules/Картинки/Ext/Module.bsl",
		"Функция Логотип() Экспорт\n\tДанные = \""+strings.Repeat("A", 200000)+"\";\n\tВозврат Данные;\nКонецФункции\n")
	index, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	waitReady(t, index, 30*time.Second)

	for _, args := range []map[string]any{
		{"query": "Возврат Данные", "mode": "exact", "limit": 1},
		{"query": "Возврат", "mode": "regex", "limit": 1},
		{"query": "Логотип", "limit": 1},
	} {
		text := searchCodeText(t, index, args)
		if n := utf8.RuneCountInString(text); n > 2000 {
			t.Errorf("%v: the answer holds %d characters", args, n)
		}
		for _, want := range []string{"Функция Логотип() Экспорт", "Данные = \"AAA", "[... пропущено символов: ", "Возврат Данные;"} {
			if !strings.Contains(text, want) {
				t.Errorf("%v: no %q in the answer:\n%.2000s", args, want, text)
			}
		}
	}

	if want := fmt.Sprintf("длиннее %d символов", dump.MaxContextLineLength); !strings.Contains(SearchCodeTool().Description, want) {
		t.Errorf("the description does not say %q", want)
	}
}
