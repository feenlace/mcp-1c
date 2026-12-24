package dump

import "testing"

// TestSearchSmartShowsWholeWordLine pins which line of a found module is shown and
// how many lines are counted. The index finds a module by whole words, so a line
// where the word is only a part of a longer name must not stand for the module
// while another line holds the word itself.
func TestSearchSmartShowsWholeWordLine(t *testing.T) {
	for _, tt := range []struct {
		name, query, body string
		line, matched     int
	}{
		{"longer name earlier", "Код",
			"Процедура Вывести() Экспорт\n\tКодировка = \"UTF-8\";\n\tЯзык = \"ru\";\n\tФормат = \"xml\";\n\tКод = 2;\nКонецПроцедуры\n", 5, 1},
		{"case does not matter", "КОД", "Кодировка = 1;\nкод = 2;\n", 2, 1},
		{"short word of a phrase", "при расчёте",
			"#Если ТолстыйКлиентОбычноеПриложение Тогда\nХ = 1; // считаем при закрытии\n#КонецЕсли\n", 2, 1},
		{"word inside a dotted name", "Товары", "Х = Справочники.Товары;\nУ = 1;\nТовары = 2;\n", 3, 1},
		{"synonym as a whole word", "Procedure", "ProcedureName = 1;\nПроцедура Тест()\nКонецПроцедуры\n", 2, 1},
		{"line with more words wins", "Код Номер", "Код = 1;\nНомер = 2;\nКод = Номер;\n", 3, 3},
		// A token with punctuation is not one word of the index and is still looked
		// for as written, alone and beside a plain word.
		{"token with punctuation", "Отказ)", "Отказать = 1;\nПроцедура ПередЗаписью(Отказ)\nКонецПроцедуры\n", 2, 1},
		{"punctuation beside a word", "Код Печать(", "Кодировка = 1;\nПечать(Бланк);\nКод = 2;\n", 2, 2},
		{"directive inside a longer one", "&НаСервере", "&НаСервереБезКонтекста\nПроцедура А()\nКонецПроцедуры\n&НаСервере\n", 4, 1},
		{"call inside a longer name", "Печать(", "НоваяПечать(1);\nНоваяПечать(Печать(2));\n", 2, 1},
		{"longer directive as the fallback", "&НаСервере", "Х = 1;\n&НаСервереБезКонтекста\nПроцедура А()\n// насервере\n", 2, 1},
		// A lone sign does not make a line match, but it helps to choose among matching ones.
		{"sign without the word", "Код =", "Кодировка = 1;\nСообщить(Код);\nХ = 2;\n", 2, 1},
		{"sign beside the word", "Код =", "Сообщить(Код);\nКод = 2;\n", 2, 2},
		// No line holds a token whole, so a substring is what is left to show.
		{"substring as the fallback", "Код Печать()", "Х = 1;\nКодировка = 1;\nПечать(Бланк);\n", 2, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeSearchFixture(t, dir, "CommonModules/Отчеты/Ext/Module.bsl", tt.body)
			matches, total, err := openBuiltIndex(t, dir).Search(SearchParams{Query: tt.query})
			if err != nil || total != 1 || len(matches) != 1 {
				t.Fatalf("total=%d matches=%+v err=%v, want the one module", total, matches, err)
			}
			if got := matches[0]; got.Line != tt.line || got.LinesMatched != tt.matched {
				t.Errorf("line %d, matched %d, want line %d, matched %d", got.Line, got.LinesMatched, tt.line, tt.matched)
			}
		})
	}
}

// TestSearchSmartStillSelectsByWholeWord is the control: the line choice does not
// change which modules are found.
func TestSearchSmartStillSelectsByWholeWord(t *testing.T) {
	dir := t.TempDir()
	writeSearchFixture(t, dir, "CommonModules/Отчеты/Ext/Module.bsl", "Кодировка = 1;\nКод = 2;\n")
	writeSearchFixture(t, dir, "CommonModules/Печать/Ext/Module.bsl", "Кодировка = 1;\n")
	matches, total, err := openBuiltIndex(t, dir).Search(SearchParams{Query: "Код"})
	if err != nil || total != 1 || len(matches) != 1 || matches[0].Module != "ОбщийМодуль.Отчеты.Модуль" {
		t.Errorf("total=%d matches=%+v err=%v, want only ОбщийМодуль.Отчеты.Модуль", total, matches, err)
	}
}
