package dump

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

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
		// The index found the module by the word in the comment, not by the longer directive.
		{"longer directive and the word without the sign", "&НаСервере", "Х = 1;\n&НаСервереБезКонтекста\nПроцедура А()\n// насервере\n", 4, 1},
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
		{"word of a part before a synonym inside a name", "StrLen = &НаСервере()", "МояСтрДлина(1);\nХ = МояСтрДлина(1);\n//НаСервере\n", 3, 1},
		// The index spells the last sigma of a word in its own way.
		{"final sigma", "ΟΣ", "ΟΣ = 1;\nοσ = 2;\n", 1, 1},
		{"final sigma, the other order", "ΟΣ", "οσ = 2;\nΟΣ = 1;\n", 2, 1},
		{"plain sigma", "οσ", "ΟΣ = 1;\nοσ = 2;\n", 2, 1},
		{"lowercase final sigma", "ος", "οσ = 1;\nΟΣ = 2;\n", 2, 1},
		{"final sigma beside a sign", "ΟΣ(", "οσ(1);\nΟΣ(2);\n", 2, 1},
		{"short I and IO are other letters", "Ёлка Район", "Елка = 1;\nРаион = 1;\nРайон = 2;\nЁЛКА = 3;\n", 3, 2},
		// No line holds the part as written: a line with its word is what the index found.
		{"space before the bracket", "Печать(", "Объект.Печать(1);\nПечать (2);\n", 2, 1},
		{"space before the bracket, the other order", "Печать(", "Печать (2);\nОбъект.Печать(1);\n", 1, 1},
		{"word in a comment", "Печать(", "Объект.Печать(1);\n// Печать формы\n", 2, 1},
		{"word in a comment, the other order", "Печать(", "// Печать формы\nОбъект.Печать(1);\n", 1, 1},
		{"longer name and the word", "Печать(", "НоваяПечать(1);\nПечать (2);\n", 2, 1},
		{"two lines with the word", "Печать(", "Объект.Печать(1);\nПечать (2);\n// печать\n", 2, 2},
		{"word twice on a line", "Печать(", "Объект.Печать(1);\nПечать (Печать (2));\n", 2, 1},
		{"more words of a part win", "Товары[Код]", "МоиТовары[Код] = 1;\nТовары = 1;\nТовары [Код] = 1;\n", 3, 3},
		{"part as written after a dot", "Товары[Код]", "Товары [Код] = 1;\nМоиТовары[Код] = Объект.Товары[Код];\n", 2, 1},
		{"part of another word earlier", "Код Печать()", "Х = 1;\nКодировка = 1;\nПечать(Бланк);\n", 3, 1},
		{"part of another word later", "Код Печать()", "Печать(Бланк);\nКодировка = 1;\n", 1, 1},
		{"sign beside the word of a part", "Печать( =", "Х = Объект.Печать(1);\nПечать (2);\nХ = Печать (3);\n", 3, 2},
		{"final sigma of a part", "ΟΣ(", "Х.ΟΣ(1);\nοσ (1);\nΟΣ (2);\n", 3, 1},
		{"part as written before its word", "Печать(", "Печать = 0;\nОбъект.Печать(1);\nПечать(2);\n", 3, 1},
		// The text of the query inside a dotted call decides between lines with as many words of it.
		{"call through an object with an argument", "Записать(Отказ)", "Процедура ПередЗаписью(Отказ)\n\tОбъект.Записать(Отказ);\nКонецПроцедуры\n", 2, 1},
		{"call through an object with an argument, the other order", "Записать(Отказ)", "Объект.Записать(Отказ);\nПроцедура ПередЗаписью(Отказ)\nКонецПроцедуры\n", 1, 1},
		{"call with a quoted argument", "УстановитьПараметр(\"Ссылка\", Ссылка)", "Процедура Заполнить(Ссылка)\n\tЗапрос.УстановитьПараметр(\"Ссылка\", Ссылка);\nКонецПроцедуры\n", 2, 2},
		{"call with a quoted argument, the other order", "УстановитьПараметр(\"Ссылка\", Ссылка)", "Запрос.УстановитьПараметр(\"Ссылка\", Ссылка);\nПроцедура Заполнить(Ссылка)\nКонецПроцедуры\n", 1, 2},
		{"more of the query through a dotted call", "Выборка Запрос Выполнить()", "Выборка = Запрос;\nВыборка = Запрос.Выполнить();\n", 2, 2},
		// A repeated word is one part of the query, and one place of a dotted name is not two.
		{"repeated word", "Код = Код", "Объект.Код = 2;\nСообщить(Код);\n", 2, 1},
		{"repeated word, the other order", "Код = Код", "Сообщить(Код);\nОбъект.Код = 2;\n", 1, 1},
		{"repeated word in another case", "Код = код", "Объект.Код = 2;\nСообщить(Код);\n", 2, 1},
		{"two parts in one place", "Записать( Записать()", "Объект.Записать();\nЗаписать = 1;\n", 2, 1},
		// A lone sign decides only between lines that hold the words equally well.
		{"sign beside a call with an argument", "= СтрДлина(Имя)", "Сообщить(СтрДлина(Имя));\nДлина = СтрДлина(Текст);\n", 1, 1},
		{"sign beside a call with an argument, the other order", "= СтрДлина(Имя)", "Длина = СтрДлина(Текст);\nСообщить(СтрДлина(Имя));\n", 2, 1},
		{"sign beside a call", "Печать() =", "Печать();\nХ = Печать(Бланк);\n", 1, 1},
		{"sign beside a call, the other order", "Печать() =", "Х = Печать(Бланк);\nПечать();\n", 2, 1},
		{"sign beside a word of a call", "СтрДлина =", "Сообщить(СтрДлина(Имя));\nДлина = СтрДлина(Текст);\n", 2, 2},
		{"repeated word beside a sign", "Код = Код;", "Объект.Код = Ссылка.Код;\nСообщить(Код);\n", 2, 1},
		{"two spellings of a final sigma", "ΟΣ οσ", "ΟΣ = 1;\nΧ = ΟΣ + οσ;\n", 2, 2},
		// With as many words of the query as written, the sign decides before the dot does.
		{"sign beside a dotted name", "Код = Отказ", "Записать(Отказ, Код);\nОбъект.Код = Отказ;\n", 2, 2},
		{"sign beside a dotted name, the other order", "Код = Отказ", "Объект.Код = Отказ;\nЗаписать(Отказ, Код);\n", 1, 2},
		{"sign beside a dotted call", "= Записать(Код)", "Сообщить(Записать(Код));\nХ = Объект.Записать(Код);\n", 2, 2},
		{"sign beside a dotted call, the other order", "= Записать(Код)", "Х = Объект.Записать(Код);\nСообщить(Записать(Код));\n", 1, 2},
		{"call without an object beside the same sign", "= Записать(Код)", "Х = Объект.Записать(Код);\nХ = Записать(Код);\n", 2, 2},
		{"sign beside a longer name", "Код = Отказ", "НовыйКод(Отказ);\nОтказ = Истина;\n", 2, 2},
		{"sign beside a longer name, the other order", "Код = Отказ", "Отказ = Истина;\nНовыйКод(Отказ);\n", 1, 2},
		// The whole query decides before the dot does too.
		{"whole query after a dot", "Код = Отказ", "Результат = Проверить(Код, Отказ);\nОбъект.Код  = Отказ;\n", 2, 2},
		{"whole query after a dot, the other order", "Код = Отказ", "Объект.Код  = Отказ;\nРезультат = Проверить(Код, Отказ);\n", 1, 2},
		{"whole query with a dot for its space", "Объект Записать()", "Х = Объект + Записать();\nОбъект.Записать();\n", 2, 2},
		{"whole query inside a longer name", "Код Отказ", "Записать(Отказ, Код);\nНовыйКод Отказ + Объект.Код;\n", 1, 2},
		// One word of a part does not outweigh a call that is there as written.
		{"argument of another call", "Печать(Бланк) Закрыть()", "Закрыть(Бланк);\nПечать(Бланк);\n", 2, 1},
		{"argument of another call, the other order", "Печать(Бланк) Закрыть()", "Печать(Бланк);\nЗакрыть(Бланк);\n", 1, 1},
		{"words of a call apart", "Заполнить(Отказ)", "Процедура Заполнить(Ссылка, Отказ)\nКонецПроцедуры\nОбъект.Заполнить(Отказ);\n", 3, 1},
		{"one argument of two calls", "Печать(Код) Записать(Код) Закрыть()", "Сообщить(Код);\nЗакрыть();\n", 2, 1},
		{"object and method of a dotted call", "Объект Записать()", "Объект = Ссылка.ПолучитьОбъект();\nОбъект.Записать();\n", 2, 2},
		{"object and method of a dotted call, the other order", "Записать() Объект", "Объект.Записать();\nОбъект = Ссылка.ПолучитьОбъект();\n", 1, 2},
		{"object, method and arguments", "Структура Вставить(\"Ссылка\", Ссылка)", "Структура = Новый Структура(\"Ссылка, Дата\", Ссылка, Дата);\nСтруктура.Вставить(\"Ссылка\", Ссылка);\n", 2, 2},
		{"object, method and arguments, the other order", "Структура Вставить(\"Ссылка\", Ссылка)", "Структура.Вставить(\"Ссылка\", Ссылка);\nСтруктура = Новый Структура(\"Ссылка, Дата\", Ссылка, Дата);\n", 1, 2},
		{"call without an object before the same one with it", "Сообщить( Текст", "ОбщегоНазначения.Сообщить(Текст);\nСообщить(Текст);\n", 2, 2},
		{"word of the query beside a dotted call", "Номенклатура НайтиПоКоду(Код)", "Номенклатура = 1;\nХ = Справочники.Номенклатура.НайтиПоКоду(Код);\n", 2, 2},
		{"longer name with an argument", "Заполнить(Отказ)", "Процедура ПередЗаписью(Отказ)\n\tПерезаполнить(Отказ);\nКонецПроцедуры\n", 2, 2},
		{"more words of a part by a synonym the index lacks", "Макс(Сумма, 0)", "Сообщить(0);\nХ = Макс(Итог, 0);\n", 2, 2},
		// The synonym of a word with punctuation beside it, after the word itself.
		{"synonym of a word of a part", "StrLen(", "МойStrLen(1);\nСтрДлина(Имя);\n", 2, 1},
		{"synonym of a word of a part, the other order", "StrLen(", "СтрДлина(Имя);\nМойStrLen(1);\n", 1, 1},
		// Lines with the synonym alone are not counted beside one that holds a part as written.
		{"synonym and a word after a dot", "StrLen Код", "СтрДлина(Имя);\nХ = СтрДлина(Объект.Код);\n", 2, 1},
		{"synonym and a word after a dot, the other order", "StrLen Код", "Х = СтрДлина(Объект.Код);\nСтрДлина(Имя);\n", 1, 1},
		{"word of a part before its synonym", "StrLen(", "СтрДлина(Имя);\nМойStrLen(1);\nStrLen (Имя);\n", 3, 1},
		// The part is nowhere in the module, not even inside a name: no line is claimed.
		{"part that is nowhere", "Печать(", "Печать (2);\n", 0, 0},
		{"signs alone do not choose", "Печать() =", "Х = 1;\nПечать(Бланк);\n", 0, 0},
		// Synonyms the index lacks follow the same order.
		{"call by a synonym the index lacks", "Макс(", "Макс = 0;\nХ = Макс(1, 2);\n", 2, 1},
		{"call by a synonym the index lacks, the other order", "Макс(", "Х = Макс(1, 2);\nМакс = 0;\n", 1, 1},
		{"call by a synonym the index lacks, the other language", "Макс(", "Max = 0;\nХ = Max(1, 2);\n", 2, 1},
		{"call by a synonym the index lacks, no such call", "Max()", "Х = 1;\nХ = Макс(1, 2);\n", 2, 1},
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

// TestChooseLineSubstringIsLast: a substring chooses the line only when no line holds
// a word of the query or its synonym, which the text the index was built from does not
// allow. So the lines are given directly.
func TestChooseLineSubstringIsLast(t *testing.T) {
	dir := t.TempDir()
	writeSearchFixture(t, dir, "CommonModules/Отчеты/Ext/Module.bsl", "Код = 1;\n")
	if _, _, err := openBuiltIndex(t, dir).Search(SearchParams{Query: "Код"}); err != nil { // loads the synonyms
		t.Fatal(err)
	}
	for _, tt := range []struct {
		query         string
		lines         []string
		line, matched int
	}{
		{"Код", []string{"Х = 1;", "Кодировка = 1;"}, 2, 1},
		{"Печать(", []string{"Х = 1;", "НоваяПечать(1);", "Объект.Печать(2);"}, 2, 2},
		{"&НаСервере", []string{"Х = 1;", "&НаСервереБезКонтекста"}, 2, 1},
		{"Печать( =", []string{"НоваяПечать(1);", "Х = НоваяПечать(1);"}, 2, 2},
		{"StrLen", []string{"Х = 1;", "МояСтрДлина(1);"}, 2, 1},
		{"StrLen", []string{"МояСтрДлина(1);", "MyStrLen(1);"}, 2, 1},
		{"=", []string{"Х = 1;"}, 0, 0},
	} {
		if got := chooseLine(smartSourceLines(tt.lines, nil), newSmartQuery(tt.query, false), false); got.line != tt.line || got.matched != tt.matched {
			t.Errorf("%q in %q: line %d, matched %d, want %d, %d", tt.query, tt.lines, got.line, got.matched, tt.line, tt.matched)
		}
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

// TestSearchSmartLineForTwoRuneLetters: a query that spells short I or IO as two runes
// finds the modules of both spellings, and the line is chosen as for the letter itself.
func TestSearchSmartLineForTwoRuneLetters(t *testing.T) {
	const (
		shortI, twoShortI = "\u0439", "\u0438\u0306"
		io, twoIO         = "\u0451", "\u0435\u0308"
	)
	for _, word := range []struct{ name, letter, two, first, second string }{
		{"short I", shortI, twoShortI, "Ра" + shortI + "он", "НовыйРайон"},
		{"IO", io, twoIO, "Расч" + io + "т", "НовыйРасчёт"},
	} {
		apart := strings.ReplaceAll(word.first, word.letter, word.two)
		for _, spelling := range []struct{ name, query, code string }{
			{"two runes in the query", apart, word.first},
			{"two runes in both", apart, apart},
			{"one rune in both", word.first, word.first},
		} {
			code, second := spelling.code, word.second
			call := "\tПроверить" + code + "();\n"
			for _, tt := range []struct {
				name, query   string
				lines         []string
				line, matched int
			}{
				{"whole phrase", spelling.query + " = " + second, []string{
					"Процедура Выбрать(Объект, " + code + ", " + second + ")\n",
					"\tОбъект." + code + " = " + second + ";\n",
					"\tИзменился = Отличается(" + code + ", " + second + ");\n"}, 2, 3},
				{"brackets", "Проверить" + spelling.query + "()", []string{
					"// Проверить" + code + " до записи\n", "\tПроверить" + code + "(Отказ);\n", call}, 3, 1},
				{"brackets after a dot", "Модуль Проверить" + spelling.query + "()", []string{
					"\tМодуль = 1;\n", "\tМодуль.Проверить" + code + "();\n"}, 2, 2},
				{"sign", "= " + spelling.query, []string{
					"\tСообщить(" + code + ");\n", "\tХ = " + code + ";\n"}, 2, 2},
				{"longer name", spelling.query, []string{
					"\t" + code + "ы = 1;\n", "\tНовый" + code + " = 1;\n", "\tХ = " + code + ";\n"}, 3, 1},
			} {
				reversed := slices.Clone(tt.lines)
				slices.Reverse(reversed)
				for _, order := range []struct {
					name  string
					lines []string
					line  int
				}{{"", tt.lines, tt.line}, {", the other order", reversed, len(tt.lines) + 1 - tt.line}} {
					t.Run(word.name+"/"+spelling.name+"/"+tt.name+order.name, func(t *testing.T) {
						dir := t.TempDir()
						writeSearchFixture(t, dir, "CommonModules/Отчеты/Ext/Module.bsl", strings.Join(order.lines, ""))
						matches, total, err := openBuiltIndex(t, dir).Search(SearchParams{Query: tt.query})
						if err != nil || total != 1 || len(matches) != 1 {
							t.Fatalf("total=%d matches=%+v err=%v, want the one module", total, matches, err)
						}
						if got := matches[0]; got.Line != order.line || got.LinesMatched != tt.matched {
							t.Errorf("line %d, matched %d, want line %d, matched %d", got.Line, got.LinesMatched, order.line, tt.matched)
						}
					})
				}
			}
		}
	}
}

// TestSearchSmartCountsOnlyAskedSpellings: a query with short I or IO as one rune is not
// given the lines of the other spelling, the index does not look for it either.
func TestSearchSmartCountsOnlyAskedSpellings(t *testing.T) {
	for _, tt := range []struct {
		name, query   string
		line, matched int
	}{
		{"one rune", "Ра\u0439он", 2, 1},
		{"two runes", "Ра\u0438\u0306он", 1, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeSearchFixture(t, dir, "CommonModules/Отчеты/Ext/Module.bsl", "Ра\u0438\u0306он = 1;\nРа\u0439он = 2;\n")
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

// TestSearchSmartKeepsEverySpellingOfARepeatedWord: a name the query has twice, each time
// with another letter in two runes, is one word, and every spelling the query has finds
// its line. The spelling with both letters in two runes is not in the query.
func TestSearchSmartKeepsEverySpellingOfARepeatedWord(t *testing.T) {
	const (
		first  = "Новы\u0438\u0306Ра\u0439он"
		second = "Новы\u0439Ра\u0438\u0306он"
		letter = "Новы\u0439Ра\u0439он"
		both   = "Новы\u0438\u0306Ра\u0438\u0306он"
	)
	for _, tt := range []struct {
		name, first, second string
		lines               []string
		line, matched       int
	}{
		{"the first one", first, second, []string{"// шапка\n", first + " = 2;\n"}, 2, 1},
		{"the second one", first, second, []string{"// шапка\n", second + " = 2;\n"}, 2, 1},
		{"all in one module", first, second, []string{both + " = 1;\n", second + " = 2;\n", first + " = 3;\n", letter + " = 4;\n"}, 2, 3},
		{"brackets beside one of them", first, second + "()", []string{first + " = 1;\n", "\t" + first + "();\n"}, 2, 2},
		{"a word between them", first + " Сообщить", second, []string{first + " = 1;\n", "\tСообщить(" + second + ");\n"}, 2, 2},
	} {
		for _, query := range []string{tt.first + " " + tt.second, tt.second + " " + tt.first} {
			t.Run(tt.name+"/"+strconv.QuoteToASCII(query), func(t *testing.T) {
				dir := t.TempDir()
				writeSearchFixture(t, dir, "CommonModules/Отчеты/Ext/Module.bsl", strings.Join(tt.lines, ""))
				matches, total, err := openBuiltIndex(t, dir).Search(SearchParams{Query: query})
				if err != nil || total != 1 || len(matches) != 1 {
					t.Fatalf("total=%d matches=%+v err=%v, want the one module", total, matches, err)
				}
				if got := matches[0]; got.Line != tt.line || got.LinesMatched != tt.matched {
					t.Errorf("line %d, matched %d, want line %d, matched %d", got.Line, got.LinesMatched, tt.line, tt.matched)
				}
			})
		}
	}
}
