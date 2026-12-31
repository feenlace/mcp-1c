package dump

import (
	"crypto/sha256"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestSmartQuestionStatement(t *testing.T) {
	const question = "Где при отборе маршрута проверяют свободное место в выбранном отсеке?"
	const check = "Если Вагон.ОтсекПогрузки <> НашОтсек\n   Или Вагон.СвободныхЯчеек <= 0 Тогда"
	fn := func(name, body string) string {
		return "Функция " + name + "(Вагон, НашОтсек)\n " + body + "\nКонецФункции\n"
	}
	for _, tc := range []struct {
		name, code string
		want       bool
	}{
		{"joint", fn("Допускается", check+"\n   Возврат Ложь;\n КонецЕсли;"), true},
		{"reversed", fn("Допускается", "Возврат Вагон.ЧислоСвободных > 0 И НашОтсек = Вагон.ОтсекПогрузки;"), true},
		{"separate", fn("Выбрать", "Возврат Вагон.ОтсекПогрузки;") + fn("Занят", "Возврат Вагон.СвободныхЯчеек = 0;"), false},
		{"name", fn("СвободныйОтсек", "Возврат Ложь;"), false},
		{"same word", fn("Доступность", "Возврат Вагон.СвободныхЯчеек > Вагон.СвободныеЯчейки;"), false},
		{"note", fn("Проверить", "// СвободнаяЯчейка и ОтсекПогрузки\n Возврат Ложь;"), false},
		{"unrelated", fn("Проверить", "Х = Вагон.ОтсекПогрузки;\n Возврат Вагон.СвободныхЯчеек;"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", tc.code)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, q := range []string{question, "Путь изменился. Где проверяют наличие свободных позиций в нужном отсеке?"} {
				p := SearchParams{Query: q, Limit: 1}
				rows, st, _, err := idx.SearchWithSelection(p)
				if err != nil || len(rows) != st.Total || tc.want != (len(rows) == 1) {
					t.Errorf("%s want %t total=%d err=%v", q, tc.want, st.Total, err)
					continue
				}
				if !tc.want {
					continue
				}
				l, ls, s, _, err := idx.SearchHybridWithSelection(p, false)
				if err != nil || ls != st || len(l) != 1 || l[0] != rows[0] || rows[0].Line != 2 || st.ScopedModules != 0 || rows[0].LinesMatched == 0 || !strings.Contains(rows[0].Context, "ОтсекПогрузки") {
					t.Fatal(err, st, rows)
				}
				if v := s.LexicalVotes(l); len(v) != 1 || v[0].Protected || v[0].Linked || v[0].ProposedRemoval || v[0].Strength != 0 || v[0].Method.Source == nil || v[0].Method.StartLine != 1 {
					t.Fatal(v)
				}
				p.Category = "CommonModule"
				if _, st, _, err := idx.SearchWithSelection(p); err != nil || st.Total != 0 || st.ScopedModules != 1 {
					t.Fatal(st, err)
				}
			}
		})
	}
}

func TestSmartQuestionGrammar(t *testing.T) {
	const write = "Где ограничивают новую ширину при изменении длины корпуса?"
	const both = "Где при загрузке товара сравнивают ширину и длину коробки?"
	const another = "Где при загрузке товара сравнивают ширину или длину коробки?"
	const create = "Где при загрузке товара выбирают новый контейнер?"
	const junk = "Если А > 0 И Б > 0 Тогда\n Возврат Истина;\n КонецЕсли;"
	const constructor = "Возврат Новый Структура(\"Текст\", Б.ДлинаДетали);"
	for _, tc := range []struct {
		name, query, body string
		keep              bool
	}{
		{"adjective without constructor", "Где ограничивают новую дату закрытия?", "ИтогНовойДаты = ДатаОплаты;\n Возврат ИтогНовойДаты;", true},
		{"adjective with constructor", "Где ограничивают новую дату закрытия?", "Результат = Новый Структура();\n ИтогНовойДаты = ДатаОплаты;\n Возврат ИтогНовойДаты;", true},
		{"keyword", write, constructor, false},
		{"component", write, "НовыйРазмер = Б.ДлинаДетали;", true},
		{"conjunction", both, junk, false},
		{"return", both, "Возврат А > 0\n И Б > 0;", false},
		{"unrelated method", both, "Возврат А > 0 И Б > 0;\nКонецФункции\nФункция Вид(Т)\nВозврат Т.НомерТовара;", false},
		{"comment advice", both, junk + "\n // Ищите ширину и длину в модуле расчёта.", true},
		{"dotted", both, "Если А.И > Б И Б > 0 Тогда\n Возврат Истина;\n КонецЕсли;", true},
		{"component and constructor", create, "НовыйРазмер = Новый Структура();", true},
		{"english", both, "If A > 0 And B > 0 Then\n Return True;\n EndIf;", false},
		{"alternative", another, strings.Replace(junk, " И ", " Или ", 1), false},
		{"combined", both, "Если А.ШиринаПоля = Б.ДлинаПоля И Б > 0 Тогда\n Возврат Истина;\n КонецЕсли;", true},
		{"constructor", create, constructor, false},
		{"english constructor", create, "Return New Structure();", false},
		{"substantive", create, "Возврат Новый Контейнер();", true},
		{"comment", both, junk + "\n // Ширина и длина проверяются отдельно.", true},
		{"quoted", both, "Возврат \"И\";", true},
		{"logic request", "Где логическое и объединяет проверки условий?", junk, true},
		{"logic alternative", "Где логическое или объединяет проверки условий?", strings.Replace(junk, " И ", " Или ", 1), true},
		{"keyword request", "Где применяют логический оператор и для проверки двух параметров?", junk, true},
		{"constructor request", "Где в коде вызывают конструктор новый при создании структуры?", constructor, true},
		{"quoted request", "Где для двух условий используют «И»?", junk, true},
		{"negative", "Где товар не проверяют и пропускают размеры?", junk, true},
		{"direct", "И", junk, true},
		{"code", "Новый Структура(", constructor, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Калибровка/Ext/Module.bsl", "Функция Проверить(А, Б)\n "+tc.body+"\nКонецФункции\n")
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			p := SearchParams{Query: tc.query, Limit: 1}
			rows, st, _, err := idx.SearchWithSelection(p)
			if err != nil || len(rows) != st.Total || tc.keep != (len(rows) == 1) || len(rows) == 0 && st.ScopedModules != 1 {
				t.Errorf("%s want keep=%t total=%d scope=%d err=%v", tc.name, tc.keep, st.Total, st.ScopedModules, err)
			}
			l, ls, s, _, err := idx.SearchHybridWithSelection(p, false)
			if err != nil || st != ls || len(l) != len(rows) || len(l) > 0 && l[0] != rows[0] || len(s.LexicalVotes(l)) != len(l) {
				t.Fatalf("hybrid %v %v %v", st, ls, err)
			}
		})
	}
}

func TestSmartQuestionWindow(t *testing.T) {
	const service = "Функция Вид(Х, У)\n Если Х > 0 И У > 0 Тогда\n  Возврат Истина;\n КонецЕсли;\nКонецФункции\n"
	p := SearchParams{Query: "Где при загрузке товара сравнивают ширину и длину коробки?"}
	for _, n := range []int{4, 5} {
		dir := t.TempDir()
		for i := range n {
			mkBSLFile(t, dir, "CommonModules/Маршрут"+string(rune('А'+i))+"/Ext/Module.bsl", service)
		}
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		for _, k := range []int{1, 2, 40} {
			p.Limit = k
			rows, st, _, err := idx.SearchWithSelection(p)
			if err != nil || len(rows) != n-4 || st.Total != n-4 || n == 4 && st.ScopedModules != n || n == 5 && st.ScopedModules != 0 {
				t.Errorf("%d,%d %v %v", n, k, err, st)
			}
			l, ls, s, _, err := idx.SearchHybridWithSelection(p, false)
			visited := s.LexicalVerificationMatches(l)
			if err != nil || ls != st || len(l) != len(rows) || len(visited) != n {
				t.Errorf("verification %d,%d %v %v %d", n, k, err, ls, len(visited))
			}
			p.Category = "CommonModule"
			if _, st, _, err := idx.SearchWithSelection(p); err != nil || st.Total != n {
				t.Fatal("filtered", st, err)
			}
			p.Category = ""
		}
	}
}

func TestSmartQuestionComparisonLine(t *testing.T) {
	const question = "Где при передаче товара через склад или подрядчика сверяют артикул поставщика?"
	const head = "Функция Допуск(Форма, ВведенныйАртикул)\n"
	const body = "Если Форма.Пусто Или Форма.Удалено Тогда\n Возврат Ложь;\nКонецЕсли;\n"
	for _, tc := range []struct {
		name, expr string
		want       int
	}{
		{"comparison", "Возврат СокрЛП(ВведенныйАртикул) = Форма.АртикулИзделия;", 5},
		{"reversed", "Возврат Форма.АртикулИзделия <> ВведенныйАртикул;", 5},
		{"other", "Возврат Форма.Отказ;", 0},
		{"same", "Возврат ВведенныйАртикул = ВведенныйАртикул;", 0},
		{"assignment", "ВведенныйАртикул = Форма.АртикулИзделия;\n Возврат Ложь;", 0},
		{"assign field", "Форма.АртикулИзделия = ВведенныйАртикул;\n Возврат Истина;", 0},
		{"if", "Если ВведенныйАртикул = Форма.АртикулИзделия Тогда\n Возврат Истина;\n КонецЕсли;", 5},
		{"elsif", "Если Форма.Пропуск Тогда\n Возврат Ложь;\n ИначеЕсли ВведенныйАртикул = Форма.АртикулИзделия Тогда\n Возврат Истина;\n КонецЕсли;", 7},
		{"return assignment", "Если Форма.Пропуск Тогда\n Возврат Ложь;\n КонецЕсли;\n ВведенныйАртикул = Форма.АртикулИзделия;", 0},
		{"same field", "Возврат Форма.АртикулИзделия = Форма.АртикулИзделия;", 0},
		{"call", "Возврат СравнитьАртикулы(Форма, ВведенныйАртикул);", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", head+body+tc.expr+"\nКонецФункции\n")
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, k := range []int{1, 2, 40} {
				p := SearchParams{Query: question, Limit: k}
				a, sa, _, err := idx.SearchWithSelection(p)
				b, sb, sel, _, errb := idx.SearchHybridWithSelection(p, false)
				if err != nil || errb != nil || sa != sb || sa.Total != len(a) || len(a) != len(b) || tc.want == 0 && len(a) != 0 || tc.want != 0 && (len(b) != 1 || a[0] != b[0] || a[0].Line != tc.want || !strings.Contains(a[0].Context, splitLines(tc.expr)[tc.want-5])) {
					t.Fatalf("k=%d want %d got %v %v %v %v", k, tc.want, a, sa, err, errb)
				}
				for _, v := range sel.LexicalVotes(b) {
					if v.Strength != 0 || v.Linked || v.ProposedRemoval || v.Supplemental {
						t.Fatal(v)
					}
				}
			}
		})
	}
}

func TestSmartQuestionJointSelection(t *testing.T) {
	const question = "Где в каталоге выбирают отгрузку по серии и номеру партии?"
	const first = "Строка.Серия = Серия"
	const second = "Строка.НомерПартии = НомерПартии"
	const kind = `Строка.Операция = "Отгрузка"`
	const prefix = "Функция Найти(Каталог, Серия, НомерПартии) Экспорт\n Для Каждого Строка Из Каталог Цикл\n  Если "
	const suffix = " Тогда\n   Возврат Строка;\n  КонецЕсли;\n КонецЦикла;\n Возврат Неопределено;\nКонецФункции"
	for _, tc := range []struct {
		name, condition, tail string
		ok                    bool
	}{
		{"one line", first + " И " + second + " И " + kind, suffix, true},
		{"other order", kind + "\n И НомерПартии = Строка.НомерПартии\n И Серия = Строка.Серия", suffix, true},
		{"or", first + " Или " + second + " И " + kind, suffix, false},
		{"different rows", first + " И Заказ.НомерПартии = НомерПартии И " + kind, suffix, false},
		{"type alone", first + " И " + second + ` И Строка.Тип = "Отгрузка"`, suffix, false},
		{"kind alone", first + " И " + second + ` И Строка.Вид = "Отгрузка"`, suffix, false},
		{"type of operation", first + " И " + second + ` И "Отгрузка" = Строка.ТипОперации`, suffix, true},
		{"previous", first + " И " + second + ` И Строка.ПредыдущаяОперация = "Отгрузка"`, suffix, false},
		{"comment", first + " И " + second + ` И Строка.Комментарий = "Отгрузка"`, suffix, false},
		{"qualified", first + " И " + second + ` И Строка.ВидОперацииСклада = "Отгрузка"`, suffix, false},
		{"wrong value", first + " И " + second + ` И Строка.Операция = "Приёмка"`, suffix, false},
		{"missing", first + " И " + kind, suffix, false},
		{"cross", "Строка.Серия = НомерПартии И Строка.НомерПартии = Серия И " + kind, suffix, false},
		{"separate", first + " Тогда\n Продолжить;\n КонецЕсли;\n Если " + second + " И " + kind, suffix, false},
		{"another result", first + " И " + second + " И " + kind, strings.Replace(suffix, "Возврат Строка", "Возврат Серия", 1), false},
		{"mutation", first + " И " + second + " И " + kind, strings.Replace(suffix, "Возврат Строка", "Строка = Другая; Возврат Строка", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := splitLines(prefix + tc.condition + tc.tail)
			e, b := AnalyzeMethods(t.Context(), question, lines)
			got := b != nil && len(e) == 1 && e[0].QuestionProof() && e[0].Confirmed
			if got != tc.ok || got && (e[0].Anchor != 3 || e[0].Name != "Найти" || e[0].Weak || e[0].GenericEvidence() != (MethodEvidence{}) || len(QuestionConcepts(question)) < 3 || len(MethodConcepts(question)) > 0) {
				t.Fatalf("expected proof=%t got %+v", tc.ok, e)
			}
		})
	}
	original := prefix + first + " И " + second + " И " + kind + suffix
	for _, tc := range []struct {
		name, query, pre string
		want             bool
	}{
		{"early return", question, "Возврат Неопределено;", false},
		{"overwritten", question, "Серия = НомерПартии;", false},
		{"validated", question, "Если Не ЗначениеЗаполнено(Серия) Тогда\n Возврат Неопределено;\n КонецЕсли;", true},
		{"another action", strings.Replace(question, "выбирают", "удаляют", 1), "", false},
		{"alternative", strings.Replace(question, " и ", " или ", 1), "", false},
		{"not", strings.Replace(question, "выбирают", "не выбирают", 1), "", false},
		{"extra qualification", strings.Replace(question, "номеру", "уникальному номеру", 1), "", true},
		{"too many", strings.Replace(question, "серии", "серии модели автомобиля выбранного поставщика марки", 1), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := splitLines(strings.Replace(original, " Для Каждого", tc.pre+"\n Для Каждого", 1))
			es, _ := AnalyzeMethods(t.Context(), tc.query, lines)
			got := len(es) == 1 && es[0].QuestionProof() && es[0].Confirmed
			if got != tc.want || got && es[0].Concepts != 3 {
				t.Fatalf("expected operation=%t got %+v", tc.want, es)
			}
		})
	}
}

func TestSmartQuestionModifier(t *testing.T) {
	const question = "Где при пересчёте рейса уменьшают ширину в прежнем звене и прибавляют в новом?"
	const body = "Функция Вид(Х, У)\n Если Х > 0 И У > 0 Тогда\n  Возврат Истина;\n КонецЕсли;\nКонецФункции\n"
	const falsePair = "Функция ГруппаПоШирине()\n Возврат Новый Структура();\nКонецФункции\n"
	const change = "Процедура Изменить(ТекущееЗвено, НовоеЗвено)\nЕсли НовоеЗвено.ШиринаПартии <= 0 Тогда\n Возврат;\nКонецЕсли;\nТекущееЗвено.ШиринаПартии = ТекущееЗвено.ШиринаПартии - 2;\nНовоеЗвено.ШиринаПартии = НовоеЗвено.ШиринаПартии + 2;\nКонецПроцедуры\n"
	dir := t.TempDir()
	for i, src := range []string{body, body, body, falsePair, change} {
		mkBSLFile(t, dir, "CommonModules/Маршрут"+string(rune('А'+i))+"/Ext/Module.bsl", src)
	}
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, k := range []int{1, 2, 40} {
		p := SearchParams{Query: question, Limit: k}
		a, sa, _, err := idx.SearchWithSelection(p)
		b, sb, sel, _, errb := idx.SearchHybridWithSelection(p, false)
		if err != nil || errb != nil || sa != sb || sa.Total != 1 || len(a) != 1 || len(b) != 1 || a[0] != b[0] || a[0].Line != 6 || a[0].Module != "ОбщийМодуль.МаршрутД.Модуль" || len(sel.LexicalVerificationMatches(b)) != 4 {
			t.Fatalf("k=%d got %v %v %v %v", k, sa, a, err, errb)
		}
	}
}

func TestSmartQuestionIndependentUpdate(t *testing.T) {
	const q = "Где в каталоге выбирают отгрузку по серии и номеру партии?"
	const find = `Функция ПодобратьЗапись(Каталог, Серия, НомерПартии) Экспорт
 Для Каждого Запись Из Каталог Цикл
  Если Запись.Серия = Серия
   И Запись.НомерПартии = НомерПартии
   И Запись.Операция = "Отгрузка" Тогда
   Возврат Запись;
  КонецЕсли;
 КонецЦикла;
 Возврат Неопределено;
КонецФункции`
	const update = `Процедура ПометитьЗаявки(ЗаявкиНаОтгрузку, Дата) Экспорт
 Для Каждого ЗаявкаНаОтгрузку Из ЗаявкиНаОтгрузку Цикл
  Если ЗаявкаНаОтгрузку.Статус <> "Входящая"
   Или ЗаявкаНаОтгрузку.Срок > Дата Тогда
   Продолжить;
  КонецЕсли;
  ЗаявкаНаОтгрузку.Статус = "Просрочена";
  ЗаявкаНаОтгрузку.Причина = "Опоздание";
 КонецЦикла;
КонецПроцедуры`
	const id = "ОбщийМодуль.График.Модуль"
	const source = find + "\n\n" + update
	for _, tc := range []struct {
		name, from, to string
	}{
		{"second result", "Возврат Неопределено", "Возврат Каталог"},
		{"after loop", "Возврат Неопределено", "ПометитьЗаявки(Каталог, Серия); Возврат Неопределено"},
		{"other method", "ПометитьЗаявки", "ПодобратьЗапись"},
		{"another selection", update, strings.Replace(find, "ПодобратьЗапись", "ДругойОтбор", 1)},
		{"output", "ЗаявкаНаОтгрузку.Статус =", "Дата ="},
		{"wrong row", "ЗаявкаНаОтгрузку.Срок", "Другой.Срок"},
		{"wrong recipient", "ЗаявкаНаОтгрузку.Причина", "Объект.Причина"},
		{"common criterion", ".Срок", ".Серия"},
		{"same classifier", `.Статус <> "Входящая"`, `.ВидОперации <> "Отгрузка"`},
		{"same selector", ".Срок", ".Операция"},
		{"different output", "ЗаявкаНаОтгрузку.Статус =", "ЗаявкиНаОтгрузку ="},
		{"same receiver as argument", "Каждого ЗаявкаНаОтгрузку", "Каждого Дата"},
		{"result handler", "КонецЦикла;", "КонецЦикла; Обработать(Запись);"},
		{"inline reference", "Продолжить;", "Продолжить; // см. ПодобратьЗапись"},
		{"another criterion", "ЗаявкаНаОтгрузку.Срок", "ЗаявкаНаОтгрузку.номеруказателя"},
		{"qualifier", ".Причина", ".РазмерПартии"},
		{"call", `"Опоздание"`, "ПодобратьЗапись(Каталог, Серия, НомерПартии)"},
		{"literal hint", `"Опоздание"`, `"См. ПодобратьЗапись"`},
		{"tail hint", `"Опоздание"`, `"Проверить заявки"`},
		{"header hint", "Дата) Экспорт", "Дата) Экспорт // см. ПодобратьЗапись"},
		{"outside", "КонецПроцедуры", "КонецПроцедуры\n// Вместе с ПометитьЗаявки"},
		{"between", "КонецФункции", "КонецФункции\n// Для заявок нужен отбор"},
		{"after statement", "КонецПроцедуры", "Передать(Дата); КонецПроцедуры"},
		{"incomplete", "КонецПроцедуры", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := strings.Replace(source, tc.from, tc.to, 1)
			if text == source {
				t.Fatal("unchanged control")
			}
			for _, e := range AssessMethods(t.Context(), q, splitLines(text)) {
				if e.Weak {
					t.Fatalf("unproven rival %+v", e)
				}
			}
		})
	}
	for _, tail := range []string{"СБП", "Заявки"} {
		base := strings.Replace(source, "ПометитьЗаявки", "Пометить"+tail, 1)
		for _, word := range []string{"Каталог", "Опоздание"} {
			t.Run(tail+"/"+word, func(t *testing.T) {
				text := strings.ReplaceAll(base, word, word+tail)
				es, _ := AnalyzeMethods(t.Context(), q, splitLines(text))
				if len(es) != 1 || !es[0].Confirmed || es[0].Weak {
					t.Fatalf("unresolved mention: %+v", es)
				}
			})
		}
	}
	// An unrelated consumer can occur before or after the pair.
	var many strings.Builder
	for i := range 64 {
		many.WriteString("Функция Вид" + strconv.Itoa(i) + "()\n Возврат Истина;\nКонецФункции\n")
	}
	for _, extra := range []string{"Процедура Связь()\n ПометитьЗаявки(Список, Момент);\nКонецПроцедуры", many.String()} {
		for _, text := range []string{source + "\n" + extra, extra + "\n" + source} {
			es, _ := AnalyzeMethods(t.Context(), q, splitLines(text))
			if len(es) != 1 || !es[0].Confirmed || es[0].Weak {
				t.Fatal("unexamined context", es)
			}
		}
	}
	for _, text := range []string{source, update + "\n\n" + find} {
		es, body := AnalyzeMethods(t.Context(), q, splitLines(text))
		if len(es) != 2 || !es[0].Confirmed || !es[0].QuestionProof() || !es[1].Weak || !es[1].QuestionProof() || es[1].Confirmed || es[1].GenericEvidence() != (MethodEvidence{}) {
			t.Errorf("expected a bound pair, got %+v", es)
			continue
		}
		key := sha256.Sum256([]byte(text))
		method := func(e MethodEvidence) RankedMethod {
			return RankedMethod{Module: id, StartLine: e.StartLine, EndLine: e.EndLine, Source: &key}
		}
		c := MethodCheck{Target: method(es[0]), Candidate: method(es[1]), TargetName: es[0].Name, CandidateName: es[1].Name}
		bad := c
		bad.Candidate.EndLine--
		if got := MethodRemovalVetoes(t.Context(), q, []MethodCheck{c, bad}, map[string]*MethodBody{id: body}); got[0] || !got[1] {
			t.Errorf("pair veto: %v", got)
		}
	}
	// Exercise complete and truncated direct rows without moving the real vote.
	es, body := AnalyzeMethods(t.Context(), q, splitLines(source))
	if len(es) != 2 {
		t.Fatal(es)
	}
	bodies := map[string]*MethodBody{id: body}
	proofs := map[string][]MethodEvidence{id: es}
	key := sha256.Sum256([]byte(source))
	pair := MethodCheck{Target: RankedMethod{Module: id, StartLine: 1, EndLine: 10, Source: &key}, Candidate: RankedMethod{Module: id, StartLine: 12, EndLine: 21, Source: &key}, TargetName: es[0].Name, CandidateName: es[1].Name}
	for _, external := range []bool{false, true} {
		dir := t.TempDir()
		const module = "CommonModules/График/Ext/Module.bsl"
		const control = "CommonModules/Сводка/Ext/Module.bsl"
		other := "Функция Сводка()\n Возврат \"серии\";\nКонецФункции"
		if external {
			other += "\n// См. График.ПометитьЗаявки"
		}
		mkBSLFile(t, dir, module, source)
		mkBSLFile(t, dir, control, other)
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		scope := idx.BindLiteralScope(idx.ModuleNames())
		keys := map[string][32]byte{id: key, "ОбщийМодуль.Сводка.Модуль": sha256.Sum256([]byte(other))}
		sources := []RankedMethod{pair.Target}
		for _, k := range []int{0, 1, 2, 40} {
			var s SearchSelection
			var votes []LexicalVote
			c := pair
			if k != 0 {
				p := SearchParams{Query: q, Limit: k}
				rows, stats, sel, _, err := idx.SearchHybridWithSelection(p, false)
				plain, st, smartErr := idx.SearchWithStats(p)
				s = sel
				votes = s.LexicalVotes(rows)
				if err != nil || smartErr != nil || stats.Total != 2 || stats != st || !slices.Equal(plain, rows) || len(votes) != min(k, 2) {
					t.Fatalf("direct group k=%d: %v %v %v", k, err, smartErr, stats)
				}
				for _, v := range votes {
					if v.Match.Module == id {
						if v.Method.Source != nil || v.Method.StartLine != 0 || v.Method.EndLine != 0 {
							t.Fatal("expected a direct line")
						}
						c.Target.LexicalLine = v.Match.Line
					}
				}
			}
			role, err := scope.ConfirmMethodRole(t.Context(), s, idx.gensig, q, c, bodies, votes...)
			if err != nil || (role != nil) != (k != 1) {
				t.Fatalf("k=%d line=%d role=%t err=%v", k, c.Target.LexicalLine, role != nil, err)
			}
			if k == 1 {
				continue
			}
			checks := []MethodCheck{c}
			verify := func(roles ...*MethodRole) (bool, error) {
				bound, v, e := idx.CheckScopedMethodVotes(t.Context(), s, scope, idx.gensig, q, sources, keys, checks, proofs, roles...)
				if e == nil && (!bound || len(v) != 1) {
					t.Fatal("lost source agreement")
				}
				if !bound || len(v) != 1 || !v[0].Allowed {
					return false, e
				}
				if k > 0 && (v[0].LexicalVote == nil || *v[0].LexicalVote) {
					t.Fatal("missing proof of no vote in rival")
				}
				return true, e
			}
			ok, denied, e := idx.CheckScopedMethodVotes(t.Context(), s, scope, idx.gensig, q, sources, keys, checks, proofs)
			if !ok || e != nil || len(denied) != 1 || denied[0].Allowed || denied[0].LexicalVote != nil {
				t.Errorf("unbound proposal changed scope k=%d bound=%v err=%v", k, ok, e)
			}
			if allowed, err := verify(role); allowed == external || err != nil {
				t.Fatal("external veto", external, allowed, err)
			}
			if k == 40 && !external {
				checkRole(t, idx, q, id, id, 0, 1, true)
				mkBSLFile(t, dir, module, source+"\n// Изменение")
				if raw, ok := idx.GetContent(id); !ok || raw == source {
					t.Fatal("source unchanged")
				}
				if allowed, err := verify(role); allowed || err != ErrDumpSourceChanged {
					t.Fatal("stale role", err)
				}
				mkBSLFile(t, dir, module, source)
				if raw, ok := idx.GetContent(id); !ok || raw != source {
					t.Fatal("not restored")
				}
				checkRole(t, idx, q, id, id, 0, 1, true)
			}
		}
	}
}

func TestSmartQuestionContinuation(t *testing.T) {
	const service = "Функция Вид()\n Возврат Новый Структура();\nКонецФункции\n"
	for _, n := range []int{4, 5, 8, 9} {
		dir := t.TempDir()
		for i := range n {
			mkBSLFile(t, dir, "CommonModules/Маршрут"+strconv.Itoa(i)+"/Ext/Module.bsl", service)
		}
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		for _, k := range []int{1, 2, 40} {
			p := SearchParams{Query: "Где при загрузке товара выбирают новый контейнер?", Limit: k}
			m, s, sel, _, err := idx.SearchHybridWithSelection(p, false)
			want, scope := 0, n
			if n == 9 {
				want, scope = 5, 0
			}
			if err != nil || s.Total != want || len(m) != min(k, want) || s.ScopedModules != scope || len(sel.methods.sources) != n-want {
				t.Errorf("n=%d k=%d total=%d visible=%d scope=%d sources=%d err=%v", n, k, s.Total, len(m), s.ScopedModules, len(sel.methods.sources), err)
			}
		}
	}
}

func TestSmartQuestionRareDirect(t *testing.T) {
	const q = "Где при загрузке груза ключ Cerulean добавляют в пакет и переносят высоту из формы в строку кузова?"
	const mark = "Пакет.Вставить(\"Ключ\", \"ВидCeruleanАкта\");"
	const action = "СтрокаАкта.Высота = Форма;"
	const other = "Функция Вид()\n Возврат \"Ключ\";\nКонецФункции\n"
	const id = "ОбщийМодуль.Якорь.Модуль"
	for _, tc := range []struct {
		name, marker, action string
		second               bool
		want                 bool
	}{
		{"literal", mark, action, false, true},
		{"called inline", mark, "ОпределениеВысоты(Форма);", false, false},
		{"called broken", mark, "ОпределениеВысоты\n(Форма);", false, false},
		{"region", "#Область ВидCeruleanАкта\nПакет.Вставить(\"Ключ\", 0);\n#КонецОбласти", action, false, false},
		{"code", "Ключ = ВидCeruleanАкта;", action, false, true},
		{"call", "Пакет.Вставить(\"Ключ\", ВидCeruleanАкта());", action, false, true},
		{"substring", strings.Replace(mark, "Cerulean", "Ceruleanway", 1), action, false, false},
		{"comment", "Пакет.Вставить(\"Ключ\", 0); // ВидCeruleanАкта", action, false, false},
		{"header", "Пакет.Вставить(\"Ключ\", 0);", action, false, false},
		{"two unique IDs", mark, action, false, false},
		{"without direct", "Пакет.Вставить(\"Тема\", \"ВидCeruleanАкта\");", action, false, false},
		{"different methods", mark, "КонецПроцедуры\nПроцедура Другая()\n" + action, false, false},
		{"one operand", mark, "Высота = ВидCerulean;", false, false},
		{"two modules", mark, action, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			for i := range 10 {
				content := other
				if i == 1 && tc.name == "two unique IDs" {
					content = strings.Replace(content, "Ключ", "Ключ НомерКузова", 1)
				}
				if i == 0 && tc.second {
					content = strings.Replace(content, "Ключ", "Ключ ВидCeruleanАкта", 1)
				}
				rel := "CommonModules/Маршрут" + strconv.Itoa(i) + "/Ext/Module.bsl"
				if i == 0 && tc.second {
					rel = "Расширения/Склад/" + rel
				}
				mkBSLFile(t, d, rel, content)
			}
			body := "Процедура Провести()\n" + tc.marker + "\n" + tc.action + "\nКонецПроцедуры\n"
			if tc.name == "header" {
				body = strings.Replace(body, "Провести", "ПровестиCeruleanАкт", 1)
			}
			mkBSLFile(t, d, "CommonModules/Якорь/Ext/Module.bsl", body)
			idx := newReadOnlyGenIndex(t, d, t.TempDir())
			for _, written := range []string{q, "Где при загрузке груза переносят высоту из формы в строку кузова, добавляют в пакет ключ cerulean?"} {
				wantTotal := 11
				if tc.name == "without direct" {
					wantTotal = 10
				}
				var score float64
				for _, k := range []int{1, 2, 50} {
					p := SearchParams{Query: written, Limit: k}
					rows, st, _, err := idx.SearchWithSelection(p)
					if err != nil || st.Total != wantTotal || len(rows) != min(k, wantTotal) {
						t.Fatalf("k=%d %v %v", k, st, err)
					}
					l, ls, s, _, err := idx.SearchHybridWithSelection(p, false)
					if err != nil || st != ls || !slices.Equal(l, rows) {
						t.Fatal(k, err, ls)
					}
					v := s.LexicalVotes(l)
					if len(v) != len(rows) || v[0].Rank != 1 || v[0].Match != rows[0] || v[0].Protected || v[0].Supplemental || v[0].ProposedRemoval {
						t.Fatal(k, v)
					}
					hit := rows[0]
					if tc.want {
						if score != 0 && score != hit.Score {
							t.Fatal("score changed", score, hit.Score)
						}
						score = hit.Score
						if k == 50 {
							for i, r := range rows[1:] {
								if r.Module != "ОбщийМодуль.Маршрут"+strconv.Itoa(i)+".Модуль" {
									t.Fatal("direct order", i, r)
								}
							}
						}
					}
					if (hit.Module == id) != tc.want || tc.want && (hit.Line != 3 || hit.Score <= 0 || hit.LinesMatched < 2 || !strings.Contains(hit.Context, action)) {
						t.Errorf("k=%d want=%t got=%s L%d matches=%d", k, tc.want, hit.Module, hit.Line, hit.LinesMatched)
					}
				}
			}
			if tc.second {
				// A live replacement masks the duplicate component on the file shard.
				if err := idx.IndexDocWithMeta("ext.Склад.ОбщийМодуль.Маршрут0.Модуль", other, "ОбщийМодуль", "Модуль"); err != nil {
					t.Fatal(err)
				}
				for _, ns := range []string{"", "ext"} {
					m, stats, _, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: 1, Namespace: ns})
					if err != nil || len(m) != 1 || (m[0].Module == id) != (ns == "") || ns == "" && stats.Total != 11 || ns == "ext" && stats.Total != 1 {
						t.Fatal(ns, err, stats, m)
					}
				}
			}
		})
	}
}

func TestSmartQuestionContinuationEvidence(t *testing.T) {
	for _, line := range []string{
		"Возврат Новый Структура(\"НовыйОтсек\");",
		"Возврат Новый Структура(); // Используйте НовыйОтсек",
		"Возврат Новый Структура(Справка.Отсек());",
		"Возврат Новый Структура(Запись.\nИ);",
		"Возврат Новый Структура(Запись.И);",
		"НовыйНомер = Новый Структура();",
		"Возврат Новый Структура(); // новый путь указан в справке",
		"Возврат Новый Структура(\"Новый\");",
		"Возврат Новый Структура(Запись.Новый);",
		"Возврат Новый Структура(Новый.Состояние);",
		"Возврат Новый Структура(Новый());",
	} {
		dir := t.TempDir()
		for i := range 5 {
			body := "Возврат Новый Структура();"
			if strings.Contains(line, "Запись.") {
				body = "Возврат Новый Структура(А И Б);"
			}
			if i == 4 {
				body = line + "\n// " + strings.Repeat("заметка ", 100)
			}
			mkBSLFile(t, dir, "CommonModules/Маршрут"+strconv.Itoa(i)+"/Ext/Module.bsl", "Функция Вид()\n"+body+"\nКонецФункции\n")
		}
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		p := SearchParams{Query: "Где при загрузке груза выбирают новый отсек?", Limit: 1}
		if strings.Contains(line, "Запись.") {
			p.Query = "Где при загрузке груза выбирают новый отсек и проверяют длину?"
		}
		rows, st, _, err := idx.SearchWithSelection(p)
		if err != nil {
			t.Fatal(err)
		}
		m, s, sel, _, err := idx.SearchHybridWithSelection(p, false)
		if err != nil || s != st || !slices.Equal(m, rows) || s.Total != 1 || len(m) != 1 || m[0].Module != "ОбщийМодуль.Маршрут4.Модуль" || len(sel.LexicalVerificationMatches(m)) != 5 {
			t.Errorf("%s total=%d visible=%d err=%v", line, s.Total, len(m), err)
		}
	}
}
