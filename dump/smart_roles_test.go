package dump

import (
	"os"
	"strings"
	"testing"

	"github.com/blevesearch/bleve/v2/search"
)

func TestPartialCalculationRoles(t *testing.T) {
	const question = "свободный запас палеты после приемки груза"
	const leader = "Функция Объем(Вид) Экспорт\n// Загрузка палеты.\nСвободныйЗапас = Макс(0, Вид.Количество - Вид.Резерв);\nВозврат Цел(СвободныйЗапас / Вид.КратностьПалеты);\nКонецФункции"
	for _, tc := range []struct {
		name, note, expression, extra string
		keep                          bool
	}{
		{"operand", "Количество палеты", "Вид.Количество", "", true},
		{"missing", "Запас топлива на складе", "Смена.Топливо", "", true},
		{"different", "Запас топлива на складе", "Смена.Топливо", "", false},
		{"otherRole", "Размер палеты на чертеже", "Смена.Размер", "", false},
		{"uncertain", "Запас товара на складе", "Смена.Топливо", "", true},
		{"compound", "Запас топлива после ПриемкиГруза", "Смена.Топливо", "", true},
		{"qualifier", "Запас топлива после приемки", "Смена.Топливо", "", true},
		{"instruction", "Запас топлива, учитывать при расчетах", "Смена.Топливо", "", true},
		{"directive", "Запас топлива не менять", "Смена.Топливо", "", true},
		{"calculation", "Запас топлива на складе", "Смена.Топливо + Смена.Резерв", "", true},
		{"otherHit", "Запас топлива на складе", "Смена.Топливо", "\n// Уточнить размеры палеты.", true},
		{"reference", "Запас топлива на складе", "Смена.Топливо", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			body := "Функция Отчет(Смена) Экспорт\n// " + tc.note + ".\nВозврат " + tc.expression + ";\nКонецФункции" + tc.extra
			if tc.name == "operand" {
				body = strings.Replace(body, "Отчет(Смена)", "Отчет(Вид)", 1)
			}
			var missing string
			if tc.name == "missing" {
				missing = writeBSLTB(t, dir, "CommonModules/Третий/Ext/Module.bsl", "// Резервный запас.\n")
			}
			mkBSLFile(t, dir, "CommonModules/Вычисления/Ext/Module.bsl", leader)
			mkBSLFile(t, dir, "CommonModules/Сводки/Ext/Module.bsl", body)
			if tc.name == "reference" {
				mkBSLFile(t, dir, "CommonModules/Сайт/Ext/Module.bsl", "Значение = Сводки.Отчет(Данные);")
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			if missing != "" {
				if err := os.Rename(missing, missing+".moved"); err != nil {
					t.Fatal(err)
				}
				rows, st, err := idx.SearchWithStats(SearchParams{Query: question, Limit: 40})
				if err != nil || st.Total != 3 || st.Unreadable != 1 || len(rows) != 2 {
					t.Fatal(err, st, len(rows))
				}
				return
			}
			want := 1
			if tc.keep {
				want = 2
			}
			p := SearchParams{Query: question, Limit: 2}
			rows, st, s, err := idx.SearchWithSelection(p)
			if err != nil || st.Total != want || len(rows) != want || rows[0].Line != 4 || !strings.Contains(rows[0].Module, "Вычисления") || len(s.LexicalVerificationMatches(rows)) != 2 {
				t.Fatalf("%v: total=%d rows=%d", err, st.Total, len(rows))
			}
			l, stats, sel, _, err := idx.SearchHybridWithSelection(p, false)
			if err != nil || stats.Total != 2 || len(l) != 2 {
				t.Fatal(err, stats)
			}
			for _, v := range sel.LexicalVotes(l) {
				if v.ProposedRemoval {
					t.Fatal("unexpected removal in fusion")
				}
			}
			if tc.name == "different" || tc.name == "operand" {
				checkRole(t, idx, question, "ОбщийМодуль.Вычисления.Модуль", "ОбщийМодуль.Сводки.Модуль", 0, 0, !tc.keep)
			}
		})
	}
}

func TestCatalogAttributeRoles(t *testing.T) {
	const question = "собрать наименование датчика"
	const target = `Функция СобратьНаименование(Датчик) Экспорт
    Вид = СокрЛП(Датчик.Вид);
    Если ПустаяСтрока(Вид) Тогда
        Возврат "";
    КонецЕсли;
    Подпись = Вид + "/" + СокрЛП(Датчик.Размер);
    Если СтрДлина(Подпись) > 60 Или ЗначениеЗаполнено(НайтиПоНаименованию(Подпись)) Тогда
        Возврат "";
    КонецЕсли;
    Возврат Подпись;
КонецФункции

Функция НайтиПоНаименованию(Значение) Экспорт
    Возврат Справочники.Сырье.НайтиПоНаименованию(Значение, Истина);
КонецФункции
`
	const other = `Процедура ПередЗаписью(Отказ)
    Если ПустаяСтрока(Наименование) Тогда
        Отказ = Истина;
        Возврат;
    КонецЕсли;
    Если ПустаяСтрока(Метка) Тогда
        Метка = Лев(Наименование, 7) + "!";
    КонецЕсли;
КонецПроцедуры

Функция НайтиПоНаименованию(Ключ) Экспорт
    Поиск = Новый Запрос;
    Поиск.Текст = "ВЫБРАТЬ Ссылка ИЗ Справочник.Адреса ГДЕ Наименование = &Ключ";
    Поиск.УстановитьПараметр("Ключ", Ключ);
    Строки = Поиск.Выполнить().Выгрузить();
    Если Строки.Количество() = 0 Тогда
        Возврат Справочники.Адреса.ПустаяСсылка();
    КонецЕсли;
    Возврат Строки[0].Ссылка;
КонецФункции
`
	const external = "Процедура ПередЗаписью(Отказ)\nНомер = 1;\nКонецПроцедуры\n"
	for _, tc := range []struct{ name, from, to string }{
		{"independent", "", ""},
		{"otherOwner", "Справочники.Сырье.", "Справочники.Адреса."},
		{"differentArgument", "(Подпись)) Тогда", "(Вид)) Тогда"},
		{"write", "Метка = Лев", "Наименование = Лев"},
		{"differentBinding", "&Ключ", "&Другой"},
		{"extra", "Строки[0].Ссылка", "Строки[0].Наименование"},
		{"dynamic", "Строки[0].Ссылка;\nКонецФункции", "Строки[0].Ссылка;\nКонецФункции\n\nПроцедура Изменить(Текст)\nЭтотОбъект[Текст] = Текст;\nКонецПроцедуры"},
		{"instruction", "Отказ = Истина;", "Сообщить(\"Наименование задавайте по модели и размеру\");\n        Отказ = Истина;"},
		{"prefix", "Поиск = Новый Запрос;", "// Обязательно учтите размер при составлении (Найти по наименованию).\n    Поиск = Новый Запрос;"},
		{"setter", "Строки[0].Ссылка;\nКонецФункции", "Строки[0].Ссылка;\nКонецФункции\n\nПроцедура Назначить(Текст)\nНаИменование = Текст;\nКонецПроцедуры"},
		{"queryVariable", "Поиск", "НаИменование"},
		{"resultVariable", "Строки", "НаИменование"},
		{"caption", "Поиск = Новый Запрос;", "// Find Адреса by label (Найти по наименованию).\n    Поиск = Новый Запрос;"},
		{"directiveCaption", "Поиск = Новый Запрос;", "// Call Адреса by label (Найти по наименованию).\n    Поиск = Новый Запрос;"},
		{"foreignCaption", "Поиск = Новый Запрос;", "// Find Сырье by label (Найти по наименованию).\n    Поиск = Новый Запрос;"},
		{"differentTable", "Справочник.Адреса", "Справочник.Районы"},
		{"otherOccurrence", "Процедура ПередЗаписью(Отказ)\n    Если", "// Собрать наименование запрещено.\nПроцедура ПередЗаписью(Отказ)\n    Если"},
		{"alias", "Номер = 1;", "BeforeWrite(Отказ);"},
		{"ambiguous", "Функция НайтиПоНаименованию(Значение)", "Функция НайтиПоНаименованию(Значение)\nКонецФункции\nФункция НайтиПоНаименованию(Значение)"},
		{"hint", "Номер = 1;", "// Вызвать Адреса.ПередЗаписью."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			change := func(raw string) string {
				if strings.HasSuffix(tc.name, "Variable") {
					return strings.ReplaceAll(raw, tc.from, tc.to)
				}
				return strings.Replace(raw, tc.from, tc.to, 1)
			}
			mkBSLFile(t, dir, "Catalogs/Сырье/Ext/ObjectModule.bsl", change(target))
			mkBSLFile(t, dir, "Catalogs/Адреса/Ext/ObjectModule.bsl", change(other))
			mkBSLFile(t, dir, "Catalogs/Цены/Ext/ObjectModule.bsl", change(external))
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			want := 2
			if tc.name == "independent" || tc.name == "caption" {
				want = 1
			}
			p := SearchParams{Query: question, Limit: 2}
			rows, st, s, err := idx.SearchWithSelection(p)
			if err != nil || st.Total != want || len(rows) != want || !strings.Contains(rows[0].Module, "Сырье") || rows[0].Line != 1 {
				t.Fatalf("%v: total=%d rows=%d", err, st.Total, len(rows))
			}
			if want == 1 && len(s.LexicalVerificationMatches(rows)) != 3 {
				t.Fatal("missing external source")
			}
			l, stats, sel, _, err := idx.SearchHybridWithSelection(p, false)
			if err != nil || stats.Total != 2 || len(l) != 2 {
				t.Fatal(err, stats)
			}
			for _, v := range sel.LexicalVotes(l) {
				if v.ProposedRemoval {
					t.Fatal("unexpected removal in fusion")
				}
			}
			if tc.name == "independent" || tc.name == "otherOwner" || tc.name == "alias" {
				checkRole(t, idx, question, "Справочник.Сырье.МодульОбъекта", "Справочник.Адреса.МодульОбъекта", 0, 0, want == 1)
			}
			if tc.name == "independent" {
				mq, _ := originalSmartQuery(addComposedWords(question))
				words := smartExtraWords(question)
				order := search.SortOrder{&search.SortScore{Desc: true}, &search.SortDocID{}}
				rank, err := idx.smartRanks(SearchParams{Limit: 6}, mq, order, words, question, smartOperation{})
				if err != nil {
					t.Fatal(err)
				}
				list, err := idx.methodCandidates(&rank, mq, order)
				if err != nil {
					t.Fatal(err)
				}
				w, err := idx.resolveMethods(list, &rank, words, question, 2, &s, nil)
				if err != nil || w == nil || len(w.checks) != 3 || rank.total != 1 {
					t.Fatal("missing checked declaration", err)
				}
				mkBSLFile(t, dir, "Catalogs/Цены/Ext/ObjectModule.bsl", external+"// BeforeWrite(Отказ)\n")
				if w.current(idx) {
					t.Fatal("accepted changed declaration")
				}
			}
		})
	}
}
