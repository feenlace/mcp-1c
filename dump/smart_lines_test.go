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
		// A dotted name is one word of the index, so a call through it is not the call asked for.
		{"call through an object earlier", "Печать(", "Объект.Печать(1);\nПечать(2);\n", 2, 1},
		{"call through an object later", "Печать(", "Печать(2);\nОбъект.Печать(1);\n", 1, 1},
		{"dotted call as written", "Объект.Печать(", "Печать(2);\nОбъект.Печать(1);\nМойОбъект.Печать(3);\n", 2, 1},
		{"word before a dot", "Код.", "Код.Имя = 1;\nКод. Имя = 2;\n", 2, 1},
		{"sign inside the part", "Товары[Код]", "Товары[КодСтроки] = 1;\nМоиТовары[Код] = 1;\nТовары[Код] = 1;\n", 3, 1},
		{"sign that is not there", "Печать(", "Печать = 1;\nПечать(2);\n", 2, 1},
		{"part in another case", "ПЕЧАТЬ(", "объект.печать(1);\nпечать(2);\n", 2, 1},
		// A line with a synonym is chosen the way a line with the word itself is.
		{"synonym beside a sign", "StrLen =", "Сообщить(СтрДлина(Имя));\nДлина = СтрДлина(Имя);\n", 2, 2},
		{"the word itself beside a sign", "СтрДлина =", "Сообщить(СтрДлина(Имя));\nДлина = СтрДлина(Имя);\n", 2, 2},
		{"synonym beside a sign, English code", "СтрДлина =", "Message(StrLen(Name));\nLength = StrLen(Name);\n", 2, 2},
		{"the word itself beside a sign, English code", "StrLen =", "Message(StrLen(Name));\nLength = StrLen(Name);\n", 2, 2},
		{"two synonyms on a line", "StrLen StrFind", "А = СтрДлина(Б);\nА = СтрДлина(Б) + СтрНайти(Б, В);\n", 2, 2},
		{"synonym the index lacks beside a sign", "Max =", "Сообщить(Макс(1, 2));\nХ = Макс(1, 2);\n", 2, 2},
		{"synonym as a substring beside a sign", "StrLen = &НаСервере()", "МояСтрДлина(1);\nХ = МояСтрДлина(1);\n//НаСервере\n", 2, 2},
		// The index spells the last sigma of a word in its own way.
		{"final sigma", "ΟΣ", "ΟΣ = 1;\nοσ = 2;\n", 1, 1},
		{"final sigma, the other order", "ΟΣ", "οσ = 2;\nΟΣ = 1;\n", 2, 1},
		{"plain sigma", "οσ", "ΟΣ = 1;\nοσ = 2;\n", 2, 1},
		{"lowercase final sigma", "ος", "οσ = 1;\nΟΣ = 2;\n", 2, 1},
		{"final sigma beside a sign", "ΟΣ(", "οσ(1);\nΟΣ(2);\n", 2, 1},
		{"short I and IO are other letters", "Ёлка Район", "Елка = 1;\nРаион = 1;\nРайон = 2;\nЁЛКА = 3;\n", 3, 2},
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

// TestSearchSmartLineIsOneTheIndexFinds ties the line to the index: a module that
// holds only the line passed over is not found by the same query.
func TestSearchSmartLineIsOneTheIndexFinds(t *testing.T) {
	for _, tt := range []struct{ query, line string }{
		{"Печать(", "Объект.Печать(1);\n"},
		{"ΟΣ", "οσ = 2;\n"},
		{"οσ", "ΟΣ = 1;\n"},
	} {
		dir := t.TempDir()
		writeSearchFixture(t, dir, "CommonModules/Отчеты/Ext/Module.bsl", tt.line)
		if matches, total, err := openBuiltIndex(t, dir).Search(SearchParams{Query: tt.query}); err != nil || total != 0 || len(matches) != 0 {
			t.Errorf("%q found a module with only %q: total=%d matches=%+v err=%v", tt.query, tt.line, total, matches, err)
		}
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
