package dump

import (
	"context"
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
			if tc.name == "literal" {
				const bound = "Где ограничивают высоту кузова при загрузке из формы через ключ Cerulean?"
				rows, stats, sel, _, err := idx.SearchHybridWithSelection(SearchParams{Query: bound, Limit: 1}, false)
				votes := sel.LexicalVotes(rows)
				if err != nil || stats.Total != 11 || len(votes) != 1 || votes[0].Match.Module != id || votes[0].Match.Line != 3 || sel.methods.rareQuery == nil || sel.methods.rareQuery.required == 0 {
					t.Fatal("lost direct vote or marker", stats, votes, err)
				}
				b := AnalyzeOperation(t.Context(), bound, splitLines(body))
				a, other := b.Operation(1, 4)
				tie, ok := sel.TieOperation(bound, b, 1, 4)
				if !ok || a != 0 || other || tie != 0 || sel.ProvesOperation(bound, votes[0]) {
					t.Errorf("unbounded copy local=%d tie=%d,%t lexical=%t", a, tie, ok, sel.ProvesOperation(bound, votes[0]))
				}
			}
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
					if tc.name == "literal" {
						raw, _ := idx.GetContent(id)
						body := AnalyzeOperation(t.Context(), written, splitLines(raw))
						anchor, other := body.Operation(1, 4)
						if !s.ProvesOperation(written, v[0]) || anchor != 3 || other {
							t.Errorf("k%d no bound operation %d %v", k, anchor, other)
						}
						if a, ok := s.TieOperation(written, body, 1, 4); !ok || a != anchor {
							t.Fatal("same operation and marker", a, ok)
						}
						different := strings.Replace(raw, "Cerulean", "Cobalt", 1)
						competitor := AnalyzeOperation(t.Context(), written, splitLines(different))
						if a, other := competitor.Operation(1, 4); a != anchor || other {
							t.Fatal("ordinary operation", a, other)
						}
						if a, ok := s.TieOperation(written, competitor, 1, 4); !ok || a != 0 {
							t.Fatal("wrong marker", a, ok)
						}
						adjacent := different + strings.Replace(raw, "Провести", "Сосед", 1)
						two := AnalyzeOperation(t.Context(), written, splitLines(adjacent))
						if a, ok := s.TieOperation(written, two, 1, 4); !ok || a != 0 {
							t.Fatal("marker in another interval", a, ok)
						}
						if a, ok := s.TieOperation(written, two, 5, 8); !ok || a != 7 {
							t.Fatal("matching interval", a, ok)
						}
						if len(v) > 1 && s.ProvesOperation(written, v[1]) {
							t.Fatal("non-answer at the second lexical position")
						}
						incomplete := AnalyzeOperation(t.Context(), written, splitLines(raw+"\nКонецФункции"))
						if _, ok := s.TieOperation(written, incomplete, 1, 4); ok {
							t.Fatal("incomplete body")
						}
						if _, ok := s.TieOperation(written, body, 1, 3); ok {
							t.Fatal("unbound interval")
						}
						if _, ok := s.TieOperation(" "+written, body, 1, 4); ok {
							t.Fatal("different query")
						}
						changed := v[0]
						changed.Match.Context += " "
						if s.ProvesOperation(written, changed) || s.ProvesOperation("иное", v[0]) {
							t.Errorf("k%d stale operation", k)
						}
						changed = v[0]
						changed.Rank++
						if s.ProvesOperation(written, changed) {
							t.Errorf("k%d wrong rank", k)
						}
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

func TestSmartQuestionCondition(t *testing.T) {
	const query = "Где переводят партию в резерв, если нарушена пломба?"
	const single = "Процедура Разместить(Груз)\n Если Груз.ПломбаНарушена Тогда\n  Груз.Участок = \"Резерв\";\n КонецЕсли;\nКонецПроцедуры\n"
	action := strings.Replace(single, "КонецЕсли;", "Иначе\n  Груз.Участок = \"Склад\";\n КонецЕсли;", 1)
	for _, tc := range []struct {
		q    string
		want int
	}{{query, 3}, {strings.Replace(query, "переводят", "удаляют", 1), 0}} {
		if got := AnalyzeOperation(t.Context(), tc.q, splitLines(action)).SemanticOperation(1, 7); got != tc.want {
			t.Errorf("%s anchor %d", tc.q, got)
		}
	}
	const noise = "Функция Вид(Х)\n Если Х.Готов Тогда\n  Возврат Истина;\n КонецЕсли;\nКонецФункции\n"
	const advice = "// Если нарушена пломба, используйте Разместить.\n"
	for _, tc := range []struct {
		name, question, target, second string
		count, want                    int
	}{
		{"branch", query, action, noise, 2, 1},
		{"scalar limit", query, action, strings.Replace(noise, "Возврат Истина;", "Возврат Мин(Х.Размер, Х.Предел);", 1), 2, 1},
		{"builtin effect", query, action, strings.Replace(noise, "Возврат Истина;", "Сообщить(Х);", 1), 2, 2},
		{"third caller", query, action, strings.Replace(noise, "Вид(Х)", "Вид(Х) Экспорт", 1), 3, 3},
		{"unnamed", query, single, noise, 2, 2},
		{"description", query, strings.Replace(single, "Участок", "Пояснение", 1), noise, 2, 2},
		{"execute", query, action, strings.Replace(noise, "Возврат Истина;", "Выполнить ТекстДействия;", 1), 2, 2},
		{"dynamic", query, action + "Процедура Второй(Груз) Экспорт\n Контроль1.Задать(Груз, \"ПломбаНарушена\", \"Участок\", \"Резерв\");\nКонецПроцедуры\n", "Процедура Задать(Х, Условие, Куда, Итог) Экспорт\n Если Х[Условие] Тогда\n Х[Куда] = Итог;\n КонецЕсли;\nКонецПроцедуры\n", 2, 2},
		{"other field", query, strings.Replace(single, "Груз.Участок = \"Резерв\";", "Груз.Пояснение = \"Резерв\";\n Груз.Участок = \"Склад\";\n Иначе\n Груз.Участок = \"Резерв\";", 1), noise, 2, 2},
		{"literal reference", query, action, strings.Replace(noise, "Истина", "\"См. Маршрут.Разместить\"", 1), 2, 2},
		{"incoming", query, action + "Процедура Второй(Груз) Экспорт\n Контроль1.Вид(Груз);\nКонецПроцедуры\n", noise, 2, 2},
		{"inverse", query, strings.Replace(action, "ПломбаНарушена", "ПломбаНеНарушена", 1), noise, 2, 2},
		{"literal rival", query, action, "Функция Текст()\n Возврат \"переводят партию в резерв\";\nКонецФункции\n", 2, 2},
		{"full", query, action, noise, 8, 1},
		{"overflow", query, action, noise, 9, 9},
		{"else", query, strings.Replace(action, "Тогда", "Тогда\n  Груз.Участок = \"Склад\";\n Иначе", 1), noise, 2, 2},
		{"copy", query, strings.Replace(action, "\"Резерв\"", "Груз.Резерв", 1), noise, 2, 2},
		{"other", query, strings.Replace(action, "Груз.Участок", "Склад.Участок", 1), noise, 2, 2},
		{"advice", query, action, noise + advice, 2, 2},
		{"unresolved call", query, action, strings.Replace(noise, "Истина", "Контроль.Назначить(Х)", 1), 2, 2},
		{"standalone", query, action, strings.Replace(noise, "Возврат Истина", "Назначить(Х); Возврат Истина", 1), 2, 2},
		{"split call", query, action, strings.Replace(noise, "Истина", "Назначить\n (Х)", 1), 2, 2},
		{"reference", query, action, noise + "// См. Маршрут.Разместить.\n", 2, 2},
		{"negated", strings.Replace(query, "переводят", "не переводят", 1), action, noise, 2, 2},
		{"keyword", "Где применяют оператор если для проверки параметров?", action, noise, 2, 2},
		{"english", "If", strings.Replace(action, "Если", "If", 1), strings.Replace(noise, "Если", "If", 1), 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршрут/Ext/Module.bsl", tc.target)
			for i := 1; i < tc.count; i++ {
				if tc.name == "third caller" && i == 2 {
					mkBSLFile(t, dir, "CommonModules/Просмотр/Ext/Module.bsl", "Процедура Проверить(Партия)\n Если Контроль1.Вид(Партия) Тогда\n Партия.Участок = \"Резерв\";\n КонецЕсли;\nКонецПроцедуры\n")
					continue
				}
				mkBSLFile(t, dir, "CommonModules/Контроль"+strconv.Itoa(i)+"/Ext/Module.bsl", tc.second)
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, k := range []int{1, 2, 40} {
				p := SearchParams{Query: tc.question, Limit: k}
				m, st, _, err := idx.SearchWithSelection(p)
				l, ls, s, _, lerr := idx.SearchHybridWithSelection(p, false)
				if err != nil || lerr != nil || ls != st || st.Total != tc.want || len(m) != min(tc.want, k) || !slices.Equal(l, m) || len(s.LexicalVotes(l)) != len(l) {
					t.Errorf("k%d total=%d/%d want=%d err=%v %v", k, st.Total, ls.Total, tc.want, err, lerr)
				}
				if (tc.want == 1 || tc.name == "literal rival") && (len(m) < 1 || m[0].Module != "ОбщийМодуль.Маршрут.Модуль" || m[0].Line != 3 || m[0].LinesMatched != 2 || len(s.LexicalVerificationMatches(l)) != tc.count) {
					t.Errorf("k%d missing conditional assignment or sources", k)
				}
			}
		})
	}
}

func TestSmartQuestionCircumstance(t *testing.T) {
	const query = "Где партии выставляют «брак», когда не достигнут порог прочности, и указывают основание?"
	const action = "Процедура Разметить(Партии, Минимум)\n Для Каждого Груз Из Партии Цикл\n Если Груз.ПорогПрочности >= Минимум Тогда\n Продолжить;\n КонецЕсли;\n Груз.Класс = \"Брак\";\n Груз.ОснованиеПроверки = \"Недобор\";\n КонецЦикла;\nКонецПроцедуры\n"
	const noise = "Функция Вид(Х, У)\n Если Х И У Тогда\n Возврат Истина;\n КонецЕсли;\nКонецФункции\n"
	for _, tc := range []struct {
		name, question, body string
		want                 int
	}{
		{"opposite condition", strings.Replace(query, "не достигнут", "достигнут", 1), action, 2},
		{"other collection", query, strings.NewReplacer("Партии, Минимум", "Партии, Минимум, Архив", "Из Партии", "Из Архив").Replace(action), 2},
		{"guard", query, action, 1},
		{"inverse", query, strings.Replace(action, ">=", "<", 1), 2},
		{"conjunction", query, strings.Replace(action, "Минимум Тогда", "Минимум И Груз.Тип = \"А\" Тогда", 1), 2},
		{"literal", query, strings.Replace(action, "Груз.ПорогПрочности >= Минимум", "Груз.Признак = \"ПорогПрочности\"", 1), 2},
		{"other object", query, strings.Replace(action, "Груз.Основание", "Акт.Основание", 1), 2},
		{"other value", query, strings.Replace(action, "\"Брак\"", "\"Сорт\"", 1), 2},
		{"negative action", strings.Replace(query, "выставляют", "не выставляют", 1), action, 2},
		{"negative record", strings.Replace(query, "указывают", "не указывают", 1), action, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршрут/Ext/Module.bsl", tc.body)
			mkBSLFile(t, dir, "CommonModules/Вид/Ext/Module.bsl", noise)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, k := range []int{1, 2, 40} {
				p := SearchParams{Query: tc.question, Limit: k}
				m, st, _, err := idx.SearchWithSelection(p)
				l, ls, sel, _, lerr := idx.SearchHybridWithSelection(p, false)
				if err != nil || lerr != nil || ls != st || st.Total != tc.want || !slices.Equal(l, m) || tc.want == 1 && (len(m) != 1 || m[0].Line != 6 || len(sel.LexicalVerificationMatches(l)) != 2) {
					t.Errorf("k%d %v %v %v %v", k, st, ls, err, lerr)
				}
			}
		})
	}
}

func TestSmartQuestionWays(t *testing.T) {
	const query = "Где партию помечают отобранной и сохраняют время отбора? Подойдёт отбор по серии или по маске."
	const selectRow = "Функция Применить(Груз, Момент)\n Если Груз.Готов Или Груз.Пуст Тогда\n  Возврат Ложь;\n КонецЕсли;\n Груз.Статус = \"Отобрана\";\n Груз.ВремяОтбора = Момент;\n Груз.Метод = \"ПоСерии\";\n Возврат Истина;\nКонецФункции\n"
	const transfer = "Функция Вручить(Груз, Момент)\n Если Груз.Готов Или Груз.Пуст Тогда\n  Возврат Ложь;\n КонецЕсли;\n Груз.Статус = \"Передана\";\n Груз.ВремяПередачи = Момент;\n Возврат Истина;\nКонецФункции\n"
	for _, tc := range []struct {
		name, question, target, other string
		win                           bool
	}{
		{"negative with boundary", query, strings.Replace(selectRow, "Отобрана", "Не_Отобрана", 1), transfer, false},
		{"prefix in word", strings.Replace(query, "по серии", "по ставке", 1), strings.Replace(selectRow, "ПоСерии", "Поставке", 1), transfer, false},
		{"full form", strings.Replace(query, "по серии", "по поставщику", 1), strings.Replace(selectRow, "ПоСерии", "Поставщик", 1), transfer, true},
		{"negative", query, strings.Replace(selectRow, "Отобрана", "НеОтобрана", 1), transfer, false},
		{"overwrite", query, strings.Replace(selectRow, "Груз.Метод", "Груз.ВремяОтбора", 1), transfer, false},
		{"unrelated guard", query, strings.NewReplacer("Груз, Момент", "Партия, Момент, Акт", "Груз.Готов", "Партия.Готов", "Груз.Пуст", "Партия.Пуст", "Груз.", "Акт.").Replace(selectRow), transfer, false},
		{"way only", query, selectRow, "Функция Способ(Х)\n Если Х.СерияЗадана Или Х.ЕстьКод Тогда\n  Возврат \"ПоСерии\";\n КонецЕсли;\n Возврат \"ПоМаске\";\nКонецФункции\n", false},
		{"first", query, selectRow, transfer, true},
		{"reversed", strings.Replace(query, "серии или по маске", "маске или по серии", 1), selectRow, transfer, true},
		{"second", query, strings.Replace(selectRow, "Серии", "Маске", 1), transfer, true},
		{"receiver", query, strings.Replace(selectRow, "Груз.Время", "Запись.Время", 1), transfer, false},
		{"different method", query, strings.Replace(selectRow, "ПоСерии", "ПоСписку", 1), transfer, false},
		{"predicate", query, strings.Replace(selectRow, "Груз.ВремяОтбора = Момент;", "Если Груз.ВремяОтбора = Момент Тогда Возврат Истина; КонецЕсли;", 1), transfer, false},
		{"both", query, selectRow, strings.Replace(selectRow, "Серии", "Маске", 1), false},
		{"unknown guard", query, selectRow, strings.Replace(transfer, "Груз.Пуст", "Сервис.Проверить(Груз)", 1), false},
		{"write inside guard", query, selectRow, strings.Replace(transfer, "Тогда", "Тогда\n Груз.ВремяОтбора = Момент;", 1), false},
		{"additional action", query, selectRow, strings.Replace(transfer, "Возврат Истина;", "Груз.ВремяОтбора = Момент; Возврат Истина;", 1), false},
		{"second intention", strings.Replace(query, "Подойдёт отбор", "Покажите удаление", 1), selectRow, transfer, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршрут/Ext/Module.bsl", tc.target)
			mkBSLFile(t, dir, "CommonModules/Выезд/Ext/Module.bsl", tc.other)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, k := range []int{1, 2, 40} {
				p := SearchParams{Query: tc.question, Limit: k}
				m, st, _, err := idx.SearchWithSelection(p)
				l, ls, sel, _, lerr := idx.SearchHybridWithSelection(p, false)
				v := sel.LexicalVotes(l)
				want := 2
				if tc.win {
					want = 1
				}
				if err != nil || lerr != nil || st.Total != want || ls.Total != 2 || len(v) != min(k, 2) {
					t.Errorf("k%d %v %v %v %v", k, st, ls, err, lerr)
					continue
				}
				if tc.win && (len(m) != 1 || m[0].Line != 5 || m[0].Module != "ОбщийМодуль.Маршрут.Модуль" || l[0] != m[0] || len(sel.LexicalVerificationMatches(l)) != 2) {
					t.Errorf("k%d missing joint update", k)
				}
				for _, x := range v {
					if sel.ProposesRoleRemoval(x) != (tc.win && x.Match.Module == "ОбщийМодуль.Выезд.Модуль") {
						t.Errorf("k%d proposal %s", k, x.Match.Module)
					}
				}
			}
		})
	}
}

func TestSmartQuestionUnchanged(t *testing.T) {
	const query = "Где собирают список для сверки, чтобы сами партии не менялись?"
	const target = "Функция Выбрать(Партии, Граница) Экспорт\n Выборка = Новый Массив;\n Для Каждого Груз Из Партии Цикл\n Если Груз.Вес <= Граница Тогда\n Выборка.Добавить(Новый Структура(\"Номер\", Груз.Номер));\n КонецЕсли;\n КонецЦикла;\n Возврат Выборка;\nКонецФункции\n"
	const change = "Функция Обновить(Партии, Граница) Экспорт\n Итог = 0;\n Для Каждого Груз Из Партии Цикл\n Если Груз.Вес > Граница Тогда\n Продолжить;\n КонецЕсли;\n Груз.Класс = \"Проходит\";\n Итог = Итог + 1;\n КонецЦикла;\n Возврат Итог;\nКонецФункции\n"
	const route = "Функция Провести(Партии, Граница) Экспорт\n Возврат Обработка.Обновить(Партии, Граница);\nКонецФункции\n"
	for _, tc := range []struct {
		name, question, selection, call string
		want                            int
	}{
		{"fresh", query, target, route, 1},
		{"alias", query, strings.Replace(target, "Выборка.Добавить", "Копия = Груз;\n Копия.Вес = 0;\n Выборка.Добавить", 1), route, 3},
		{"source", query, strings.Replace(target, "Выборка = Новый Массив", "Выборка = Партии", 1), route, 3},
		{"different action", strings.Replace(query, "собирают список", "печатают накладную", 1), target, route, 3},
		{"shadow", query, target, strings.ReplaceAll(route, "Граница", "Обработка"), 3},
		{"other method", query, target, route, 3},
		{"argument", query, target, strings.Replace(route, "Обновить(Партии, Граница)", "Обновить(Граница, Партии)", 1), 3},
		{"positive change", strings.Replace(query, "не менялись", "менялись", 1), target, route, 3},
		{"advice", query, target, route + "// Провести нужно перед сверкой.\n", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writer := change
			if tc.name == "other method" {
				writer += "\nФункция СписокДляСверки(ИсходныеПартии) Экспорт\n Возврат ИсходныеПартии.Скопировать();\nКонецФункции\n"
			}
			for name, body := range map[string]string{"Отбор": tc.selection, "Обработка": writer, "Маршрут": tc.call} {
				mkBSLFile(t, dir, "CommonModules/"+name+"/Ext/Module.bsl", body)
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, k := range []int{1, 2, 40} {
				p := SearchParams{Query: tc.question, Limit: k}
				m, st, _, err := idx.SearchWithSelection(p)
				l, ls, sel, _, lerr := idx.SearchHybridWithSelection(p, false)
				if err != nil || lerr != nil || st.Total != tc.want || ls.Total != 3 || len(sel.LexicalVotes(l)) != min(k, 3) {
					t.Errorf("k%d %v %v %v %v", k, st, ls, err, lerr)
					continue
				}
				if tc.want == 1 && (len(m) != 1 || m[0].Line != 5 || m[0].LinesMatched != 3 || m[0].Module != "ОбщийМодуль.Отбор.Модуль" || l[0] != m[0]) {
					t.Errorf("k%d missing selection", k)
				}
				for _, x := range sel.LexicalVotes(l) {
					if sel.ProposesRoleRemoval(x) != (tc.want == 1 && k == 40 && x.Match.Module != "ОбщийМодуль.Отбор.Модуль") {
						t.Errorf("k%d unexpected proposal %s", k, x.Match.Module)
					}
				}
			}
		})
	}
}

func TestSmartQuestionReadInsteadOfWrite(t *testing.T) {
	const query = "Где партии выставляют «брак», когда не достигнут порог прочности, и указывают основание?"
	const action = "Процедура Разметить(Партии, Минимум)\n Для Каждого Груз Из Партии Цикл\n Если Груз.ПорогПрочности >= Минимум Тогда\n Продолжить;\n КонецЕсли;\n Груз.Класс = \"Брак\";\n Груз.ОснованиеПроверки = \"Недобор\";\n КонецЦикла;\nКонецПроцедуры\n"
	const report = "Функция Отобрать(Партии, Минимум)\n Выборка = Новый Массив;\n Для Каждого Груз Из Партии Цикл\n Если Груз.Тип = \"А\" И Груз.ПорогПрочности < Минимум Тогда\n Выборка.Добавить(Новый Структура(\"Номер\", Груз.Номер));\n КонецЕсли;\n КонецЦикла;\n Возврат Выборка;\nКонецФункции\n"
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"read", report, 1},
		{"change", strings.Replace(report, "Выборка.Добавить", "Груз.Класс = \"Брак\";\n Выборка.Добавить", 1), 2},
		{"advice", report + "// Сначала вызовите Разметить.\n", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршрут/Ext/Module.bsl", action)
			mkBSLFile(t, dir, "CommonModules/Отбор/Ext/Module.bsl", tc.body)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			p := SearchParams{Query: query, Limit: 40}
			m, st, _, err := idx.SearchWithSelection(p)
			l, ls, sel, _, lerr := idx.SearchHybridWithSelection(p, false)
			if err != nil || lerr != nil || st.Total != tc.want || ls.Total != 2 || len(m) != tc.want || len(l) != 2 || sel.ProposesRoleRemoval(sel.LexicalVotes(l)[1]) != (tc.want == 1) {
				t.Fatalf("smart %v %v, hybrid %v %v", st, err, ls, lerr)
			}
		})
	}
}

func TestOperationShape(t *testing.T) {
	const query = "Где выбирают самый ранний свободный вагон в указанном составе после указанного времени?"
	const method = `Функция Подобрать(Вагоны, Состав, Минимум)
 Лучший = Неопределено;
 Для Каждого Груз Из Вагоны Цикл
  Если Груз.СвободныхМест <= 0 Или Груз.Состав <> Состав Или Груз.Дата < Минимум Тогда
   Продолжить;
  КонецЕсли;
  Если Лучший = Неопределено Или Груз.Дата < Лучший.Дата Тогда
   Лучший = Груз;
  КонецЕсли;
 КонецЦикла;
 Возврат Лучший;
КонецФункции`
	for _, tc := range []struct {
		name, query, method string
		want                int
	}{
		{"minimum", query, method, 8},
		{"same bound", query, strings.Replace(method, "Груз.Дата < Минимум", "Груз.Дата < Состав", 1), 0},
		{"train", "Где ищут самый ранний свободный поезд на станции?", method, 0},
		{"other object", "Где ищут самый малый остаток товара?", method, 0},
		{"max", query, strings.Replace(method, "Груз.Дата < Лучший", "Груз.Дата > Лучший", 1), 0},
		{"restriction", query, strings.Replace(method, "Груз.Дата < Минимум", "Груз.Дата > Минимум", 1), 0},
		{"counter", query, strings.Replace(method, "СвободныхМест", "Цвет", 1), 0},
		{"other", query, strings.Replace(method, "Груз.Дата < Лучший.Дата", "Груз.Пробег < Лучший.Пробег", 1), 0},
		{"unrelated", strings.Replace(query, "составе", "регионе", 1), method, 0},
		{"another", strings.Replace(query, "вагон", "вагон и отправляют отчёт", 1), method, 0},
	} {
		b := AnalyzeOperation(t.Context(), tc.query, splitLines(tc.method))
		a, o := b.Operation(1, 12)
		if a != tc.want || o {
			t.Errorf("%s anchor=%d other=%t", tc.name, a, o)
		}
	}
	if terms, pair := OperationConcepts("Где ищут самый малый остаток товара и отправляют отчёт?"); len(terms) > 0 || pair {
		t.Error("two independent actions")
	}
	for _, q := range []string{"Где собирают список и печатают накладную, чтобы сами партии не менялись?", "Где переводят партию в резерв и направляют отчёт в архив, если нарушена пломба?"} {
		if x := proseWords(q, smartQuery{}); x != nil && x.condition != nil {
			t.Errorf("compound accepted %q", q)
		}
	}
}

func TestOperationChecks(t *testing.T) {
	const question = "Где клиенту передают квитанцию, когда согласована заявка?"
	const request = "Где клиенту отправляют квитанцию, когда согласована заявка?"
	const source = `Функция Применить(Товар, Ключ, Дата)
 Если Не Сверить(Товар,Ключ) Тогда
  Возврат Ложь;
 КонецЕсли;
 Товар.Состояние = "Принят";
 Товар.Время = Дата;
 Возврат Истина;
КонецФункции
Функция Сверить(Изделие, Код)
 Возврат Код = Изделие.Код;
КонецФункции`
	for _, tc := range []struct {
		name, query, body string
		other             bool
	}{
		{"alternate", question, source, true},
		{"guard", request, source, true},
		{"reverse", request, strings.Replace(source, "Код = Изделие.Код", "Изделие.Код = Код", 1), true},
		{"unrelated predicates", request, strings.Replace(source, "Код = Изделие.Код", "Код = Код", 1), false},
		{"body mixed", request, strings.Replace(source, "Возврат Код", "Обмен.Передать(Код); Возврат Код", 1), false},
		{"overwritten", request, strings.Replace(source, "Товар.Время", "Товар.Состояние", 1), false},
		{"advice on local check", request, strings.Replace(source, "Функция Сверить", "// При проверке передайте квитанцию клиенту.\nФункция Сверить", 1), false},
		{"predicate effect", request, strings.Replace(source, "Возврат Код", "Возврат Служба.Проверить(Код)", 1), false},
		{"has object", request, strings.Replace(source, "Товар.Время", "Товар.Квитанция", 1), false},
		{"other effect", request, strings.Replace(source, "Товар.Время = Дата;", "Сервис.Передать(Дата);", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := AnalyzeOperation(t.Context(), tc.query, splitLines(tc.body))
			_, other := b.Operation(1, 8)
			if other != tc.other {
				t.Errorf("%s unexpected other=%t", tc.name, other)
			}
		})
	}
}

func TestBoundQuestionOperation(t *testing.T) {
	const q = "Где при обмене отправляют квитанцию, когда заявка согласована?"
	const standalone = "Где клиенту отправляют квитанцию, когда заявка согласована?"
	const update = "Функция Продлить(Груз, Ввод, Верх) Экспорт\n Если Груз.Класс <> \"А\" Тогда\n Возврат Ложь;\n КонецЕсли;\n Итог = Мин(Ввод, Верх);\n Если Итог <= Груз.Дата Тогда\n Возврат Ложь;\n КонецЕсли;\n Груз.Дата = Итог;\n Возврат Истина;\nКонецФункции\n"
	// The recipient and its case cannot identify an operation. Raising a
	// limit can be precisely the update of Предел, even without "лимит".
	for _, written := range []string{"Где клиенту повышают лимит, когда согласована заявка?", "При подготовке платежа где показывают лимит и данные за год?"} {
		lines := splitLines(strings.NewReplacer("Груз", "Клиент", "Дата", "Предел").Replace(update))
		b := AnalyzeOperation(t.Context(), written, lines)
		m := b.layout.methods[0]
		terms, pair := OperationConcepts(written)
		if a, other := b.Operation(m.start, m.end); a != 0 || other || len(terms) > 0 || pair {
			t.Error("ambiguous action", written)
		}
	}
	const caller = "Функция ПрименитьГраницу(Груз, Условия) Экспорт\n Возврат Сроки.Продлить(Груз,Условия.Ввод,Условия.Верх);\nКонецФункции\n"
	const advice = "  // Перед применением отправьте клиенту квитанцию.\n"
	const projection = "Функция Сведения(Запись) Экспорт\n Возврат Новый Структура(\"Срок,Номер\", Запись.Срок, Запись.Номер);\nКонецФункции\n"
	const annotation = "&НаСервере\n"
	for _, prefix := range []string{"", advice, annotation, advice + annotation} {
		b := AnalyzeOperation(t.Context(), standalone, splitLines(prefix+projection))
		m := b.layout.methods[0]
		wantOther := !strings.HasPrefix(prefix, advice)
		if _, other := b.Operation(m.start, m.end); other != wantOther {
			t.Errorf("projection at line %d, other=%t", m.start, other)
		}
	}
	const primary = "ОбщийМодуль.Сроки.Модуль"
	const route = "ОбщийМодуль.Сервис.Модуль"
	for _, tc := range []struct {
		name, body, forward string
		ok                  bool
	}{
		{"bound", update, caller, true},
		{"advice on caller", update, advice + caller, false},
		{"advice on callee", advice + update, caller, false},
		{"qualified", update, "Функция Вид() Экспорт\n Возврат 1.25;\nКонецФункции\n", false},
		{"shadow", update, strings.ReplaceAll(caller, "Условия", "Сроки"), false},
		{"forward arg", update, strings.Replace(caller, "Продлить(Груз", "Продлить(Условия", 1), false},
		{"unknown", strings.Replace(update, "Возврат Истина;", "ПередатьДанные(Груз); Возврат Истина;", 1), caller, false},
		{"both", strings.Replace(update, "Возврат Истина;", "Квитанции.Отправить(Груз); Возврат Истина;", 1), caller, false},
		{"hint", update, caller + "// Используйте Сроки.Продлить для расчёта.\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Сроки/Ext/Module.bsl", tc.body)
			mkBSLFile(t, dir, "CommonModules/Сервис/Ext/Module.bsl", tc.forward)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			ids := idx.ModuleNames()
			slices.Sort(ids)
			scope := idx.BindLiteralScope(ids)
			keys := map[string][32]byte{}
			bodies := map[string]*MethodBody{}
			var sources []RankedMethod
			for _, id := range ids {
				raw, _ := idx.GetContent(id)
				k := rankedSourceDigest(raw)
				keys[id] = k
				sources = append(sources, RankedMethod{Module: id, Source: &k})
				bodies[id] = AnalyzeOperation(t.Context(), standalone, splitLines(raw))
			}
			for _, id := range ids {
				b := bodies[id]
				m := b.layout.methods[0]
				k := keys[id]
				c := MethodCheck{CandidateName: m.name, Candidate: RankedMethod{Module: id, StartLine: m.start, EndLine: m.end, Source: &k}}
				dep, err := scope.OperationDependency(t.Context(), idx.gensig, c, b)
				if tc.name == "qualified" && id == primary && dep != "" {
					t.Errorf("unexpected dependency %q", dep)
				}
				if err != nil || tc.ok && (id == primary && dep != route || id == route && dep != primary) {
					t.Fatal(id, dep, err)
				}
				var s SearchSelection
				role, err := scope.ConfirmOperation(t.Context(), s, idx.gensig, standalone, c, bodies, sources)
				if err != nil || (role != nil) != tc.ok {
					t.Errorf("%s allowed=%t err=%v", id, role != nil, err)
					continue
				}
				if role == nil {
					continue
				}
				missing := bodies[dep]
				delete(bodies, dep)
				if x, _ := scope.ConfirmOperation(t.Context(), s, idx.gensig, standalone, c, bodies, sources); x != nil {
					t.Fatal("missing body")
				}
				bodies[dep] = missing
				check := func(ctx context.Context, written string, check MethodCheck) bool {
					ok, v, e := idx.CheckScopedMethodVotes(ctx, s, scope, idx.gensig, written, sources, keys, []MethodCheck{check}, nil, role)
					return e == nil && ok && len(v) == 1 && v[0].Allowed && v[0].LexicalVote == nil
				}
				bad := c
				bad.Candidate.EndLine--
				if !check(t.Context(), standalone, c) || check(t.Context(), q, c) || check(t.Context(), standalone, bad) {
					t.Fatal("wrong question or interval")
				}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if check(ctx, standalone, c) {
					t.Fatal("cancelled")
				}
				key := keys[dep]
				delete(keys, dep)
				if check(t.Context(), standalone, c) {
					t.Fatal("missing dependency key")
				}
				keys[dep] = key
				if !check(t.Context(), standalone, c) {
					t.Fatal("restored key")
				}
				// The same caller is hidden behind the selected method in
				// hybrid, and is itself the candidate in standalone semantic.
				if id == primary {
					l, _, sel, _, err := idx.SearchHybridWithSelection(SearchParams{Query: standalone, Limit: 1}, false)
					if err != nil || len(sel.LexicalVerificationMatches(l)) != 0 {
						t.Fatal("expected an empty lexical window", err)
					}
					s = sel
					role, err = scope.ConfirmOperation(t.Context(), s, idx.gensig, standalone, c, bodies, sources)
					if err != nil || role == nil || !check(t.Context(), standalone, c) {
						t.Fatal("empty lexical window", err)
					}
				}
				agree := func() (bool, error) {
					ok, _, err := idx.CheckScopedMethodVotes(t.Context(), s, scope, idx.gensig, standalone, sources, keys, []MethodCheck{c}, nil, role)
					return ok, err
				}
				keys[route] = rankedSourceDigest("different inventory")
				if ok, err := agree(); ok || err != nil {
					t.Fatal("historical key alone", ok, err)
				}
				keys[route] = rankedSourceDigest(caller)
				const path = "CommonModules/Сервис/Ext/Module.bsl"
				mkBSLFile(t, dir, path, caller+"\n")
				if !check(t.Context(), standalone, c) {
					t.Fatal("unobserved edit")
				}
				for _, text := range []string{caller + "\n", caller} {
					if text == caller {
						mkBSLFile(t, dir, path, text)
					}
					if got, ok := idx.GetContent(route); !ok || got != text {
						t.Fatal("caller refresh")
					}
					if ok, err := agree(); ok || err != ErrDumpSourceChanged {
						t.Errorf("%s restored=%t stale role accepted=%t err=%v", id, text == caller, ok, err)
					}
				}
				role, err = scope.ConfirmOperation(t.Context(), s, idx.gensig, standalone, c, bodies, sources)
				if err != nil || role == nil || !check(t.Context(), standalone, c) {
					t.Fatal("fresh confirmation after restore", err)
				}
			}
		})
	}
}

func TestOperationCitation(t *testing.T) {
	const plain = "Где собирают список для сверки, чтобы сами партии не менялись?"
	const target = "Функция Выбрать(Партии, Граница) Экспорт\n Выборка = Новый Массив;\n Для Каждого Груз Из Партии Цикл\n Если Груз.Вес <= Граница Тогда\n Выборка.Добавить(Новый Структура(\"Номер\", Груз.Номер));\n КонецЕсли;\n КонецЦикла;\n Возврат Выборка;\nКонецФункции\n"
	const change = "Функция Обновить(Партии, Граница) Экспорт\n Итог = 0;\n Для Каждого Груз Из Партии Цикл\n Если Груз.Вес > Граница Тогда\n Продолжить;\n КонецЕсли;\n Груз.Класс = \"Проходит\";\n Итог = Итог + 1;\n КонецЦикла;\n Возврат Итог;\nКонецФункции\n"
	for _, tc := range []struct{ query, ending string }{{plain, "\n"}, {plain, "\r\n"}, {" " + plain + "\t", "\n"}} {
		query, ending := tc.query, tc.ending
		d := t.TempDir()
		for name, body := range map[string]string{"Отбор": target, "Сроки": change} {
			mkBSLFile(t, d, "CommonModules/"+name+"/Ext/Module.bsl", strings.ReplaceAll(body, "\n", ending))
		}
		idx := newReadOnlyGenIndex(t, d, t.TempDir())
		ids := idx.ModuleNames()
		slices.Sort(ids)
		scope := idx.BindLiteralScope(ids)
		l, st, s, _, e := idx.SearchHybridWithSelection(SearchParams{Query: query, Limit: 40}, false)
		if e != nil || len(l) != 2 {
			t.Fatal(st, e)
		}
		votes := s.LexicalVotes(l)
		bodies := map[string]*MethodBody{}
		var sources []RankedMethod
		keys := map[string][32]byte{}
		var c MethodCheck
		for i, v := range votes {
			id := v.Match.Module
			raw, _ := idx.GetContent(id)
			key := rankedSourceDigest(raw)
			keys[id] = key
			sources = append(sources, RankedMethod{Module: id, Source: &key})
			b := AnalyzeOperation(t.Context(), query, strings.Split(strings.TrimSuffix(raw, "\n"), "\n"))
			bodies[id] = b
			m := b.layout.methods[0]
			x := RankedMethod{Module: id, StartLine: m.start, EndLine: m.end, LexicalLine: v.Match.Line, Source: &key}
			if i == 0 {
				c.Target, c.TargetName = x, m.name
			} else {
				c.Candidate, c.CandidateName = x, m.name
			}
		}
		good, e := scope.ConfirmOperation(t.Context(), s, idx.gensig, query, c, bodies, sources, votes...)
		if good == nil || e != nil {
			t.Fatalf("no bound role %q %q %v", query, ending, e)
		}
		ok, verdicts, e := idx.CheckScopedMethodVotes(t.Context(), s, scope, idx.gensig, query, sources, keys, []MethodCheck{c}, nil, good)
		if !ok || e != nil || len(verdicts) != 1 || !verdicts[0].Allowed || verdicts[0].LexicalVote == nil || !*verdicts[0].LexicalVote {
			t.Fatal("late operation confirmation", e)
		}
		if query != plain {
			other, _, alt, _, err := idx.SearchHybridWithSelection(SearchParams{Query: plain, Limit: 40}, false)
			if err != nil || !slices.Equal(votes, alt.LexicalVotes(other)) {
				t.Fatal("control votes", err)
			}
			if role, err := scope.ConfirmOperation(t.Context(), alt, idx.gensig, query, c, bodies, sources, votes...); err != nil || role != nil {
				t.Fatal("different query accepted", err)
			}
		}
	}
	// A semantic pair has no lexical vote whose checks can protect advice.
	const advice = "// Для сверки сначала соберите список, не меняя партии.\n"
	for _, tc := range []struct{ name, beforeTarget, beforeChange string }{
		{"bare", "", ""},
		{"advice", "", advice},
		{"annotated", "", advice + "&НаСервере\n"},
		{"positive", advice, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			mkBSLFile(t, d, "CommonModules/Отбор/Ext/Module.bsl", tc.beforeTarget+target)
			mkBSLFile(t, d, "CommonModules/Сроки/Ext/Module.bsl", tc.beforeChange+change)
			idx := newReadOnlyGenIndex(t, d, t.TempDir())
			ids := idx.ModuleNames()
			slices.Sort(ids)
			scope := idx.BindLiteralScope(ids)
			bodies := map[string]*MethodBody{}
			var sources []RankedMethod
			var c MethodCheck
			for _, id := range ids {
				raw, _ := idx.GetContent(id)
				key := rankedSourceDigest(raw)
				b := AnalyzeOperation(t.Context(), plain, splitLines(raw))
				bodies[id] = b
				m := b.layout.methods[0]
				x := RankedMethod{Module: id, StartLine: m.start, EndLine: m.end, Source: &key}
				sources = append(sources, x)
				if m.name == "Выбрать" {
					c.Target, c.TargetName = x, m.name
				} else {
					c.Candidate, c.CandidateName = x, m.name
				}
			}
			role, err := scope.ConfirmOperation(t.Context(), SearchSelection{}, idx.gensig, plain, c, bodies, sources)
			if err != nil || (role != nil) != (tc.beforeChange == "") {
				t.Errorf("semantic pair allowed=%t err=%v", role != nil, err)
			}
		})
	}
}

const upperBoundQuery = "Где ограничивают новую ширину кузова при погрузке?"
const upperBoundCode = `Функция Применить(Груз, Ввод, Предел)
 НоваяШирина = Мин(Ввод, Предел);
 Если НоваяШирина <= Груз.ШиринаКузова Тогда
  Возврат Ложь;
 КонецЕсли;
 Груз.ШиринаКузова = НоваяШирина;
 Возврат Истина;
КонецФункции`

func TestOperationUpperBound(t *testing.T) {
	const original = upperBoundQuery
	const code = upperBoundCode
	for _, tc := range []struct {
		name, from, to string
		want           int
	}{
		{"minimum", "Мин", "Мин", 6},
		{"reversed", "Мин(Ввод, Предел)", "Мин(Предел, Ввод)", 6},
		{"maximum", "Мин", "Макс", 0},
		{"context maximum", "Мин", "Макс", 0},
		{"context minimum", "Мин", "Мин", 6},
		{"duplicate", "Мин(Ввод, Предел)", "Мин(Ввод, Ввод)", 0},
		{"property", "Мин(Ввод, Предел)", "Мин(Груз.Вес, Предел)", 0},
		{"call", "Мин", "Склад.Рассчитать", 0},
		{"assignment", "Мин(Ввод, Предел)", "Ввод", 0},
		{"inverse", "<=", ">=", 0},
		{"unrelated guard", "ШиринаКузова Тогда", "Высота Тогда", 0},
		{"copy", "Груз.ШиринаКузова =", "Копия.ШиринаКузова =", 0},
		{"other bound", "ШиринаКузова", "ШиринаПрицепа", 0},
		{"derived quantity", "ШиринаКузова", "ПревышениеШириныКузова", 0},
		{"other quantity", "ШиринаКузова", "ВысотаКузова", 0},
		{"renamed quantity", "Ширина", "Высота", 0},
		{"local name", "НоваяШирина", "НовоеЗначение", 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			question := original
			if strings.HasPrefix(tc.name, "context ") {
				question = "Где при погрузке ограничивают новую ширину кузова?"
			}
			text := strings.ReplaceAll(code, tc.from, tc.to)
			b := AnalyzeOperation(t.Context(), question, splitLines(text))
			a, other := b.Operation(1, 8)
			if a != tc.want || other {
				t.Errorf("operation=%d other=%t", a, other)
			}
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", text)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			p := SearchParams{Query: question, Limit: 1}
			rows, st, s, _, err := idx.SearchHybridWithSelection(p, false)
			v := s.LexicalVotes(rows)
			if err != nil || st.Total != 1 || len(v) != 1 || v[0].Match.Line != 6 {
				t.Fatal("lost partial statement", st, v, err)
			}
			tied, ok := s.TieOperation(question, b, 1, 8)
			if !ok || tied != tc.want || s.ProvesOperation(question, v[0]) != (tc.want != 0) {
				t.Error("wrong tie", tied, ok, s.ProvesOperation(question, v[0]))
			}
		})
	}
}

func TestOperationDeadline(t *testing.T) {
	const query = "Где ограничивают новую дату доставки тем, до какого дня открыт склад?"
	const code = `Функция Продлить(Отправка, СрокПредельный, СрокЗапрошенный)
 НовоеЗначение = Мин(СрокЗапрошенный, СрокПредельный);
 Если НовоеЗначение <= Отправка.СрокДоставки Тогда
  Возврат Ложь;
 КонецЕсли;
 Отправка.СрокДоставки = НовоеЗначение;
 Возврат Истина;
КонецФункции`
	for _, tc := range []struct {
		name, question, body string
		want                 int
	}{
		{"deadline", query, code, 6},
		{"unknown cap", query, strings.ReplaceAll(code, "СрокПредельный", "СрокПеревозчика"), 0},
		{"two roles", query, strings.ReplaceAll(code, "СрокПредельный", "СрокЗапрошенныйПредельный"), 0},
		{"other subject", query, strings.ReplaceAll(code, "СрокПредельный", "ПредельныйСрокОплаты"), 0},
		{"named subject", query, strings.ReplaceAll(code, "СрокПредельный", "ПредельныйСрокДоставки"), 6},
		{"wrong measure", query, strings.ReplaceAll(code, "Срок", "Вес"), 0},
		{"qualified field", query, strings.ReplaceAll(code, "СрокДоставки", "СрокОплатыДоставки"), 0},
		{"other quantity", strings.Replace(query, "дату", "цену", 1), code, 0},
		{"unrelated deadline", "Где ограничивают новую дату доставки при заказе до конца дня?", code, 0},
		{"no deadline", "Где ограничивают новую дату доставки?", code, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := AnalyzeOperation(t.Context(), tc.question, splitLines(tc.body))
			if a, other := b.Operation(1, 8); a != tc.want || other {
				t.Errorf("operation=%d other=%t", a, other)
			}
		})
	}
}

func TestSemanticTransfer(t *testing.T) {
	const question = "Где освобождают позицию в старом отсеке и занимают её в новом?"
	const guard = "Если Тара.Адрес <> Исток.Код Или Тара.Адрес = НовыйОтсек.Код Или НовыйОтсек.СвободныхПозиций <= 0 Тогда"
	const release = "Исток.СвободныхПозиций = Исток.СвободныхПозиций + 1;"
	const occupy = "НовыйОтсек.СвободныхПозиций = НовыйОтсек.СвободныхПозиций - 1;"
	const link = "Тара.Адрес = НовыйОтсек.Код;"
	const body = "Функция Переставить(НовыйОтсек, Тара, Исток)\n" + guard + "\n Возврат Ложь;\n КонецЕсли;\n" + release + "\n" + occupy + "\n" + link + "\n Возврат Истина;\nКонецФункции"
	if terms, limited := SemanticConcepts(question); limited || !slices.Contains(terms, "позицию") || !slices.Contains(terms, "новом") {
		t.Fatal("transfer concepts", terms)
	}
	for _, q := range []string{
		strings.Replace(question, "занимают её", "занимают очередь", 1),
		strings.Replace(question, "освобождают", "удаляют", 1),
		strings.Replace(question, "позицию", "размер", 1),
	} {
		if got := AnalyzeOperation(t.Context(), q, splitLines(body)).SemanticOperation(1, 9); got != 0 {
			t.Errorf("%s unexpected transfer %d", q, got)
		}
	}
	for _, field := range []string{"ЦенаПозиций", "ЗанятыхПозиций"} {
		b := AnalyzeOperation(t.Context(), question, splitLines(strings.ReplaceAll(body, "СвободныхПозиций", field)))
		if got := b.SemanticOperation(1, 9); got != 0 {
			t.Errorf("%s not free capacity %d", field, got)
		}
	}
	const move = "Где перенести тару, чтобы прежняя позиция освободилась, а новую заняла та же тара?"
	const directed = "Где тара переносится из текущего отсека в другой свободный отсек того же склада?"
	pair := strings.NewReplacer("Исток", "ТекущийОтсек", "Если Тара.Адрес", "Если Тара.Склад <> ТекущийОтсек.Склад Или Тара.Склад <> НовыйОтсек.Склад Или Тара.Адрес").Replace(body)
	const byRegion = "Где груз переносится из текущего отсека в другой свободный отсек того же региона?"
	const refer = "Груз нужно оставить на том же складе. Где перенести его, чтобы прежняя позиция освободилась, а новую занял этот груз?"
	prefix := func(intro string) string {
		return intro + strings.TrimPrefix(refer, "Груз нужно оставить на том же складе.")
	}
	const visit = "Посетитель придёт в другое время в тот же зал. Где перенести его запись, чтобы прежняя позиция освободилась, а новую занял этот посетитель?"
	load := strings.ReplaceAll(pair, "Тара", "Груз")
	booking := strings.NewReplacer("Тара", "Бронь", "Склад", "Зал", "Отсек", "Период", "Адрес", "НачалоПериода", "Код", "Начало").Replace(pair)
	pickup := strings.NewReplacer("придёт", "придёт за своей покупкой", "зал", "магазин").Replace(visit)
	waiting := strings.NewReplacer("Зал", "ПунктВыдачи", "Если ", "Если Бронь.Статус <> \"ОжидаетВыдачи\" Или ").Replace(booking)
	store := strings.NewReplacer("Зал", "Магазин", "Бронь", "Груз").Replace(booking)
	const delivery = "Груз придёт в другое время в тот же магазин. Где груз переносится из текущего периода в другой свободный период того же магазина?"
	collect := strings.Replace(pickup, "за своей покупкой", "забрать покупку", 1)
	earlyPlace := strings.NewReplacer("в другое время в тот же магазин", "в тот же магазин в другое время", "его запись", "его бронь").Replace(pickup)
	relocate := strings.NewReplacer(".Склад", ".Регион", ".Адрес", ".Склад").Replace(load)
	named := strings.NewReplacer("перенести его", "перенести груз", "этот груз", "тот же груз").Replace(refer)
	two := strings.Replace(load, "Если ", "Если Груз.Регион <> ТекущийОтсек.Регион Или Груз.Регион <> НовыйОтсек.Регион Или ", 1)
	partial := strings.Replace(load, "Если ", "Если Груз.СкладОтгрузки <> ТекущийОтсек.СкладОтгрузки Или ", 1)
	const limited = "Перенос разрешён только после проверки. "
	const onTime = "При переносе самовывоза на другое время где освобождают позицию в старом периоде и занимают её в новом?"
	const scheduled = "При переносе занятия где освобождают позицию в старом интервале и занимают её в новом?"
	intervals := strings.ReplaceAll(booking, "Период", "Интервал")
	window := strings.ReplaceAll(intervals, "НачалоИнтервала", "НачалоОкна")
	foreign := strings.ReplaceAll(intervals, "НачалоИнтервала", "НачалоПродаж")
	unbound := strings.Replace(window, "Бронь.Зал <> ТекущийИнтервал.Зал Или Бронь.Зал <> НовыйИнтервал.Зал Или ", "", 1)
	brief := strings.Replace(scheduled, "занятия", "брони", 1)
	class := strings.NewReplacer("НачалоПериода", "Время", "ТекущийПериод", "ТекущийСеанс", "НовыйПериод", "НовоеСобытие").Replace(booking)
	noHall := strings.Replace(class, "Бронь.Зал <> ТекущийСеанс.Зал Или Бронь.Зал <> НовоеСобытие.Зал Или ", "", 1)
	pass := strings.NewReplacer("Бронь", "БилетУчастника", "ТекущийСеанс", "ТекущееСобытие", "НовоеСобытие", "НовыйСеанс").Replace(noHall)
	cargo := strings.ReplaceAll(waiting, "Бронь", "Груз")
	sessions := strings.ReplaceAll(pass, "ТекущееСобытие", "ТекущийСеанс")
	for _, tc := range []struct {
		q, code string
		want    int
	}{
		{limited + move, pair, 0},
		{limited + directed, pair, 0},
		{limited + question, pair, 0},
		{"Тара должна остаться на своём складе. " + strings.Replace(question, "отсеке", "складе", 1), pair, 0},
		{strings.Replace(directed, "отсека", "отсека отгрузки", 1), strings.ReplaceAll(pair, "Отсек", "ОтсекОтгрузки"), 6},
		{strings.Replace(directed, "отсека", "отсека приёмки", 1), strings.ReplaceAll(pair, "Отсек", "ОтсекОтгрузки"), 0},
		{"Бронь должна остаться в своём регионе. " + onTime, waiting, 0},
		{"Бронь должна остаться в своём пункте. " + onTime, waiting, 6},
		{brief, intervals, 6},
		{brief, strings.ReplaceAll(intervals, "НачалоИнтервала", "Адрес"), 0},
		{onTime, waiting, 6},
		{onTime, strings.ReplaceAll(waiting, "НачалоПериода", "НачалоПродаж"), 0},
		{brief, window, 6},
		{brief, foreign, 0},
		{"Груз придёт в другое время в тот же пункт. " + onTime, cargo, 6},
		{"Груз придёт только после проверки в другое время в тот же пункт. " + onTime, cargo, 0},
		{onTime, booking, 0},
		{strings.Replace(onTime, "самовывоза", "талона", 1), waiting, 0},
		{strings.Replace(onTime, "самовывоза", "брони", 1), booking, 6},
		{scheduled, pass, 6},
		{scheduled, strings.ReplaceAll(sessions, "Время", "НачалоСеанса"), 6},
		{scheduled, strings.ReplaceAll(pass, "Время", "НачалоПродаж"), 0},
		{scheduled, strings.ReplaceAll(class, "Время", "НачалоПродаж"), 0},
		{scheduled, strings.ReplaceAll(pass, "ТекущееСобытие", "ТекущийСобыт"), 0},
		{scheduled, strings.ReplaceAll(pass, "ТекущееСобытие", "ТекущийКодСобытия"), 0},
		{scheduled, strings.ReplaceAll(pass, "БилетУчастника", "КодБилета"), 0},
		{"Расписание группы изменилось. " + scheduled, pass, 6},
		{"Билет должен остаться в том же зале. " + scheduled, pass, 0},
		{scheduled, strings.ReplaceAll(pass, "БилетУчастника", "Стоимость"), 0},
		{scheduled, strings.ReplaceAll(pass, "НовыйСеанс", "НовыйПериод"), 0},
		{scheduled, strings.ReplaceAll(pass, "ТекущееСобытие", "ТекущееСобытиеМесяца"), 6},
		{scheduled, strings.Replace(pass, "Если ", "Если БилетУчастника.Зал <> НовыйСеанс.Зал Или ", 1), 0},
		{"Перенос требует проверки. " + move, pair, 0},
		{"Для переноса требуется разрешение. " + directed, pair, 0},
		{prefix("Груз перемещают до согласования."), load, 0},
		{scheduled, class, 6},
		{scheduled, booking, 6},
		{scheduled, intervals, 6},
		{scheduled, window, 6},
		{scheduled, foreign, 0},
		{scheduled, unbound, 0},
		{scheduled, strings.ReplaceAll(class, "Время", "Начало"), 6},
		{"График изменился. " + scheduled, class, 6},
		{scheduled, strings.ReplaceAll(class, "Зал", "Цена"), 0},
		{scheduled, strings.ReplaceAll(class, "Время", "Адрес"), 0},
		{strings.Replace(pickup, "позиция", "позиция снова", 1), waiting, 6},
		{strings.Replace(pickup, "позиция", "позиция только после согласования", 1), waiting, 0},
		{strings.Replace(visit, "позиция", "позиция другого посетителя", 1), booking, 0},
		{strings.Replace(visit, "придёт", "придёт только после проверки", 1), booking, 0},
		{prefix("Груз должен после проверки остаться на том же складе."), load, 0},
		{strings.Replace(move, "та же", "другая же", 1), pair, 0},
		{strings.Replace(directed, "текущего отсека", "текущего отсека другого склада", 1), pair, 0},
		{strings.Replace(directed, "текущего отсека", "текущего отсека отгрузки", 1), strings.ReplaceAll(pair, "Склад", "СкладОтгрузки"), 6},
		{strings.Replace(directed, "текущего отсека", "текущего отсека приёмки", 1), strings.ReplaceAll(pair, "Склад", "СкладОтгрузки"), 0},
		{strings.Replace(question, "новом?", "новом отсеке?", 1), body, 6},
		{strings.Replace(question, "новом?", "новом секторе?", 1), body, 0},
		{"При переносе тары на другое время где" + strings.TrimPrefix(question, "Где"), body, 0},
		{strings.Replace(question, "отсеке", "отсеке после осмотра", 1), body, 0},
		{strings.Replace(question, "новом?", "новом для другой тары?", 1), body, 0},
		{"При переносе только после проверки где" + strings.TrimPrefix(question, "Где"), body, 0},
		{prefix("Груз должен сохранить свой склад в том же регионе."), two, 6},
		{prefix("Груз должен сохранить свой склад в том же регионе."), strings.Replace(two, "Груз.Склад <> НовыйОтсек.Склад Или ", "", 1), 0},
		{prefix("Груз останется на том же складе."), relocate, 0},
		{prefix("Груз останется в том же регионе."), relocate, 6},
		{visit, strings.Replace(booking, "Бронь.Зал <> НовыйПериод.Зал", "Бронь.Цена <> ТекущийПериод.Цена Или Бронь.Цена <> НовыйПериод.Цена", 1), 0},
		{prefix("Груз должен сохранить свой склад."), strings.Replace(load, "Груз.Склад <> НовыйОтсек.Склад", "Груз.СкладВозврата <> ТекущийОтсек.СкладВозврата Или Груз.СкладВозврата <> НовыйОтсек.СкладВозврата", 1), 0},
		{prefix("Груз должен остаться на своём складе."), load, 6},
		{prefix("Груз должен остаться на своем складе."), relocate, 0},
		{prefix("Груз должен остаться на своём прежнем складе."), load, 6},
		{prefix("Груз должен остаться на своём складе поставщика."), load, 0},
		{"Груз должен остаться на своём складе. " + byRegion, relocate, 0},
		{"Груз должен остаться в своём регионе. " + byRegion, relocate, 6},
		{"Станок должен остаться в том же регионе. " + byRegion, relocate, 0},
		{"Груз должен остаться на своём складе. " + question, relocate, 0},
		{"Нужно оставить груз в том же регионе. " + question, relocate, 6},
		{"Нужно оставить станок в том же регионе. " + question, relocate, 0},
		{"Груз должен остаться в своём регионе. " + question, strings.Replace(relocate, "Груз.Регион <> НовыйОтсек.Регион Или ", "", 1), 0},
		{move, pair, 6},
		{refer, load, 6},
		{"Груз должен остаться на том же складе. " + byRegion, relocate, 0},
		{prefix("Груз должен сохранить прежний склад."), relocate, 0},
		{prefix("Груз должен сохранить прежний склад в том же регионе."), relocate, 0},
		{"Груз должен остаться на том же складе. " + question, relocate, 0},
		{"Груз должен остаться в том же регионе. " + question, relocate, 6},
		{"Склад перегружен. " + byRegion, relocate, 6},
		{prefix("Груз должен сохранить своё место."), strings.ReplaceAll(load, ".Склад", ".Место"), 6},
		{prefix("Груз должен сохранить свое место."), strings.ReplaceAll(load, ".Склад", ".Место"), 6},
		{prefix("Груз должен сохранить своё место."), strings.ReplaceAll(relocate, ".Склад", ".Место"), 0},
		{prefix("Груз должен сохранить свое место."), strings.ReplaceAll(relocate, ".Склад", ".Место"), 0},
		{prefix("Груз должен сохранить свой номер склада."), load, 0},
		{prefix("Груз должен сохранить свой склад поставщика."), load, 0},
		{strings.Replace(named, "Груз нужно оставить на том же складе.", "Груз должен сохранить свой склад.", 1), load, 6},
		{strings.Replace(named, "Груз нужно оставить на том же складе.", "Станок должен сохранить свой склад.", 1), load, 0},
		{"Груз должен сохранить свой регион. " + byRegion, relocate, 6},
		{"Станок должен сохранить свой регион. " + byRegion, relocate, 0},
		{strings.Replace(named, "Груз нужно оставить", "Клиент должен оставить свой груз", 1), load, 0},
		{"Клиент должен оставить свой груз в том же регионе. " + byRegion, relocate, 0},
		{"Нужно оставить груз в том же регионе. " + byRegion, relocate, 6},
		{strings.Replace(named, "Груз нужно оставить на том же складе.", "Станок должен сохранить свой же склад.", 1), load, 0},
		{prefix("Груз должен сохранить свой же склад."), load, 6},
		{prefix("Груз должен сохранить свой же склад."), relocate, 0},
		{strings.Replace(named, "Груз нужно оставить на том же складе.", "Станок остаётся на своём же складе.", 1), load, 0},
		{prefix("Груз остаётся на своём же складе."), load, 6},
		{prefix("Груз должен сохранить свой склад."), load, 6},
		{prefix("Груз должен сохранить свой склад."), relocate, 0},
		{prefix("Груз должен сохранить свой прежний склад."), load, 6},
		{prefix("Груз должен сохранить свой прежний склад."), relocate, 0},
		{prefix("Груз должен сохранить свой склад в том же регионе."), relocate, 0},
		{prefix("Груз должен сохранить свою площадку."), strings.ReplaceAll(load, ".Склад", ".Площадка"), 6},
		{prefix("Груз должен сохранить свою площадку."), strings.ReplaceAll(relocate, ".Склад", ".Площадка"), 0},
		{prefix("Груз должен сохранить номер склада."), load, 0},
		{prefix("Груз должен сохранить чужой склад."), load, 0},
		{prefix("Груз не должен сохранять свой склад."), load, 0},
		{prefix("Груз поступил вчера."), relocate, 6},
		{prefix("Груз поступил в район."), relocate, 6},
		{"Груз должен сохранить свой склад. " + byRegion, relocate, 0},
		{"Груз должен сохранить свой склад. " + question, relocate, 0},
		{prefix("Груз должен сохранить склад."), relocate, 0},
		{prefix("Груз должен сохранить склад."), load, 6},
		{prefix("Груз должен сохранить склад в том же регионе."), relocate, 0},
		{prefix("Груз всё же покидает прежний склад."), relocate, 6},
		{prefix("Груз всё же должен остаться на том же складе."), load, 6},
		{prefix("Груз покидает прежний склад."), relocate, 6},
		{prefix("Груз должен сохранить прежний склад."), load, 6},
		{prefix("Груз должен сохранить тот же склад."), relocate, 0},
		{prefix("Груз должен сохранить тот же склад."), load, 6},
		{strings.Replace(refer, "на том же", "на этом же", 1), relocate, 0},
		{strings.Replace(refer, "на том же", "на этом же", 1), load, 6},
		{strings.Replace(visit, "в тот же", "в этот же", 1), booking, 6},
		{strings.Replace(named, "Груз нужно оставить", "Нужно оставить груз", 1), load, 6},
		{strings.Replace(named, "Груз нужно оставить", "Нужно оставить груз", 1), relocate, 0},
		{strings.Replace(named, "Груз нужно оставить", "Нужно оставить станок", 1), load, 0},
		{refer, relocate, 0},
		{named, relocate, 0},
		{named, load, 6},
		{strings.Replace(refer, "на том же складе", "в том же регионе", 1), relocate, 6},
		{refer, strings.ReplaceAll(load, ".Склад", ".Регион"), 0},
		{refer, strings.ReplaceAll(relocate, ".Регион", ".КодСклада"), 0},
		{directed, strings.NewReplacer(".Склад", ".РегионСклада", ".Адрес", ".КодСклада").Replace(pair), 0},
		{directed, strings.ReplaceAll(pair, ".Склад", ".СкладОтгрузки"), 6},
		{directed, strings.ReplaceAll(pair, ".Адрес", ".кодсклада"), 0},
		{directed, strings.ReplaceAll(pair, ".Код", ".Склад"), 0},
		{strings.Replace(refer, "на том же складе", "у того же склада", 1), relocate, 0},
		{strings.Replace(visit, "тот же зал", "тот же период", 1), booking, 0},
		{refer, pair, 0},
		{strings.TrimSuffix(refer, "?"), pair, 0},
		{strings.Replace(refer, "этот груз", "этот станок", 1), load, 0},
		{strings.Replace(refer, "Груз нужно", "Груз или контейнер нужно", 1), load, 0},
		{pickup, strings.NewReplacer("ПунктВыдачи", "Магазин", "ОжидаетВыдачи", "Подтверждена").Replace(waiting), 6},
		{strings.Replace(pickup, "за своей покупкой", "забрать свою покупку", 1), waiting, 6},
		{delivery, store, 6},
		{delivery, strings.ReplaceAll(store, "НачалоПериода", "Адрес"), 0},
		{strings.Replace(delivery, "тот же магазин", "тот же зал", 1), store, 0},
		{prefix("Груз должен сохранить склад."), partial, 6},
		{prefix("Груз должен сохранить склад."), strings.ReplaceAll(partial, ".Склад ", ".СкладВозврата "), 0},
		{strings.Replace(pickup, "своей ", "", 1), waiting, 6},
		{collect, waiting, 6},
		{strings.Replace(collect, "забрать покупку", "забрать чужую покупку", 1), waiting, 0},
		{earlyPlace, waiting, 6},
		{earlyPlace, strings.ReplaceAll(waiting, "ПунктВыдачи", "Цена"), 0},
		{pickup, waiting, 6},
		{pickup, strings.ReplaceAll(waiting, "ПунктВыдачи", "Цена"), 0},
		{pickup, strings.ReplaceAll(waiting, "ПунктВыдачи", "ПунктВыдачиСправок"), 0},
		{pickup, strings.Replace(waiting, "ОжидаетВыдачи", "ОжидаетВыдачиСправок", 1), 0},
		{pickup, strings.Replace(waiting, "Статус", "Описание", 1), 0},
		{pickup, strings.Replace(waiting, "Если ", "Если Бронь.Цена <> ТекущийПериод.Цена Или Бронь.Цена <> НовыйПериод.Цена Или ", 1), 6},
		{strings.Replace(pickup, "за своей покупкой", "узнать цену покупки", 1), waiting, 0},
		{strings.Replace(pickup, "его запись", "его бронь", 1), waiting, 6},
		{strings.Replace(pickup, "в тот же магазин", "в тот же зал", 1), booking, 6},
		{"Груз придёт в другое время в тот же магазин. " + byRegion, relocate, 0},
		{"Груз придёт в другое время в тот же магазин. " + question, relocate, 0},
		{visit, booking, 6},
		{strings.Replace(visit, "в тот же зал", "в другой зал", 1), booking, 0},
		{strings.Replace(visit, "в тот же зал", "в другую аудиторию", 1), booking, 0},
		{strings.Replace(visit, "в тот же зал", "в том же зале", 1), booking, 6},
		{strings.Replace(visit, "в другое время в тот же зал", "в тот же день в другое время в другой зал", 1), booking, 0},
		{strings.Replace(visit, "в другое время в тот же зал", "в другое время в тот же зал или в другой зал", 1), booking, 0},
		{strings.Replace(refer, "на том же складе", "на другом складе", 1), load, 0},
		{visit, pair, 0},
		{strings.Replace(visit, "его запись", "его станок", 1), booking, 0},
		{strings.Replace(visit, "его запись", "его другую запись", 1), booking, 0},
		{strings.Replace(visit, "другое время", "другое здание", 1), booking, 0},
		{visit, strings.ReplaceAll(booking, "НачалоПериода", "Адрес"), 0},
		{visit, strings.ReplaceAll(booking, "Начало", "Код"), 0},
		{"Подскажите, г" + strings.TrimPrefix(move, "Г"), pair, 0},
		{strings.Replace(move, "освободилась", "не освободилась", 1), pair, 0},
		{strings.Replace(move, "та же тара", "другая тара", 1), pair, 0},
		{move, strings.ReplaceAll(pair, "Тара", "Заказ"), 0},
		{directed, strings.ReplaceAll(pair, "Склад", "СкладскойКомментарий"), 0},
		{directed, strings.ReplaceAll(pair, "Склад", "Складка"), 0},
		{directed, pair, 6},
		{directed, strings.Replace(pair, "НовыйОтсек.Склад", "ТекущийОтсек.Склад", 1), 0},
		{strings.Replace(directed, "отсека", "контейнера", 1), pair, 0},
		{strings.Replace(move, "прежняя", "новая", 1), pair, 0},
		{move, strings.Replace(pair, "+ 1", "- 1", 1), 0},
	} {
		if got := AnalyzeOperation(t.Context(), tc.q, splitLines(tc.code)).SemanticOperation(1, 9); got != tc.want {
			t.Errorf("%s anchor=%d want %d", tc.q, got, tc.want)
		}
	}
	for _, tc := range []struct {
		name, from, to string
		want           int
	}{
		{"transfer", guard, guard, 6},
		{"reordered", release + "\n" + occupy, occupy + "\n" + release, 5},
		{"one side", release, "", 0},
		{"different counters", release, strings.ReplaceAll(release, "Позиций", "Ячеек"), 0},
		{"same side", release, strings.ReplaceAll(release, "Исток", "НовыйОтсек"), 0},
		{"detached", link, "", 0},
		{"old receiver", link, "Тара.Адрес = Исток.Код;", 0},
		{"different item", link, "Архив.Адрес = НовыйОтсек.Код;", 0},
		{"wrong key", link, "Тара.Адрес = НовыйОтсек.Номер;", 0},
		{"inverted check", "Тара.Адрес <> Исток.Код", "Тара.Адрес = Исток.Код", 0},
		{"reversed", release + "\n" + occupy, strings.Replace(release, "+", "-", 1) + "\n" + strings.Replace(occupy, "-", "+", 1), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := AnalyzeOperation(t.Context(), question, splitLines(strings.Replace(body, tc.from, tc.to, 1)))
			if got := b.SemanticOperation(1, 9); got != tc.want {
				t.Errorf("anchor=%d want %d", got, tc.want)
			}
		})
	}
}

func TestSemanticPrioritySource(t *testing.T) {
	const query = upperBoundQuery
	const code = upperBoundCode
	if terms, limited := SemanticConcepts(query); !limited || !slices.Equal(terms, []string{"ширину", "кузова"}) {
		t.Fatal("limited field", terms)
	}
	const neighbor = "Функция Описание()\n Возврат Истина;\nКонецФункции"
	d := t.TempDir()
	const path = "CommonModules/Прочее/Ext/Module.bsl"
	mkBSLFile(t, d, "CommonModules/Ввод/Ext/Module.bsl", code)
	mkBSLFile(t, d, path, neighbor)
	idx := newReadOnlyGenIndex(t, d, t.TempDir())
	ids := idx.ModuleNames()
	slices.Sort(ids)
	scope := idx.BindLiteralScope(ids)
	var c MethodCheck
	var sources []RankedMethod
	keys := map[string][32]byte{}
	bodies := map[string]*MethodBody{}
	for _, id := range ids {
		raw, _ := idx.GetContent(id)
		key := rankedSourceDigest(raw)
		keys[id] = key
		sources = append(sources, RankedMethod{Module: id, Source: &key})
		if raw == code {
			bodies[id] = AnalyzeOperation(t.Context(), query, splitLines(raw))
			c = MethodCheck{TargetName: "Применить", Target: RankedMethod{Module: id, StartLine: 1, EndLine: 8, Source: &key}}
		}
	}
	var s SearchSelection
	role, err := scope.ConfirmOperation(t.Context(), s, idx.gensig, query, c, bodies, sources)
	if err != nil || role == nil {
		t.Fatal("no standalone positive confirmation", err)
	}

	check := func(q string, c MethodCheck) (bool, error) {
		ok, v, err := idx.CheckScopedMethodVotes(t.Context(), s, scope, idx.gensig, q, sources, keys, []MethodCheck{c}, nil, role)
		return ok && len(v) == 1 && v[0].Allowed && v[0].LexicalVote == nil, err
	}
	if ok, err := check(query, c); !ok || err != nil {
		t.Fatal("not confirmed", err)
	}
	wrong := c
	wrong.Target.EndLine--
	if ok, _ := check(query, wrong); ok {
		t.Fatal("different interval")
	}
	wrong = c
	wrong.Candidate = c.Target
	if ok, _ := check(query, wrong); ok {
		t.Fatal("candidate added")
	}
	if ok, _ := check(" "+query, c); ok {
		t.Fatal("different query")
	}
	if x, _ := scope.ConfirmOperation(t.Context(), s, idx.gensig, query, c, bodies, sources, LexicalVote{}); x != nil {
		t.Fatal("lexical vote")
	}
	const hidden = "ОбщийМодуль.Прочее.Модуль"
	saved := keys[hidden]
	delete(keys, hidden)
	if ok, _ := check(query, c); ok {
		t.Fatal("missing source")
	}
	keys[hidden] = saved
	// Capture all reads even if ranking produced no role or only one
	// covering a subset of the modules consulted.
	partial, err := scope.ConfirmOperation(t.Context(), s, idx.gensig, query, c, bodies, []RankedMethod{c.Target})
	if err != nil || partial == nil {
		t.Fatal("partial coverage", err)
	}
	pending := scope.WithMethodSources(idx.gensig, sources)
	some := scope.WithMethodSources(idx.gensig, sources, partial)
	all := scope.WithMethodSources(idx.gensig, sources, role)
	verify := func(label string, observed *LiteralScope, proof *MethodRole, want bool, conflict error) {
		t.Helper()
		var checks []MethodCheck
		var roles []*MethodRole
		if proof != nil {
			checks, roles = []MethodCheck{c}, []*MethodRole{proof}
		}
		ok, v, err := idx.CheckScopedMethodVotes(t.Context(), s, observed, idx.gensig, query, sources, keys, checks, nil, roles...)
		if ok != want || err != conflict || ok && (len(v) != len(checks) || proof != nil && !v[0].Allowed) {
			t.Errorf("%s agreement %t, verdicts %v, error %v", label, ok, v, err)
		}
	}
	verify("no proposal", pending, nil, true, nil)
	verify("partial", some, partial, true, nil)
	verify("complete", all, role, true, nil)
	keys[c.Target.Module] = saved
	verify("historical", pending, nil, false, nil)
	keys[c.Target.Module] = *c.Target.Source
	fresh := neighbor + "\n"
	mkBSLFile(t, d, path, fresh)
	if raw, _ := idx.GetContent(hidden); raw != fresh {
		t.Fatal("hidden refresh")
	}
	verify("uncaptured", scope, nil, true, nil)
	verify("changed", pending, nil, false, ErrDumpSourceChanged)
	verify("change before capture", scope.WithMethodSources(idx.gensig, sources, role), nil, false, ErrDumpSourceChanged)
	verify("uncovered", some, partial, false, ErrDumpSourceChanged)
	keys[c.Target.Module] = saved
	verify("mixed", pending, nil, false, ErrDumpSourceChanged)
	verify("mixed with role", all, role, false, ErrDumpSourceChanged)
	keys[c.Target.Module] = *c.Target.Source
	unbound := scope.WithMethodSources(idx.gensig, sources)
	if ok, err := check(query, c); ok || err != ErrDumpSourceChanged {
		t.Fatal("stale hidden source", err)
	}
	mkBSLFile(t, d, path, neighbor)
	if raw, _ := idx.GetContent(hidden); raw != neighbor {
		t.Fatal("hidden restore")
	}
	verify("restored bytes", pending, nil, false, ErrDumpSourceChanged)
	verify("restore before capture", scope.WithMethodSources(idx.gensig, sources, role), nil, false, ErrDumpSourceChanged)
	earlier := role
	verify("unknown revision", unbound, nil, true, nil)
	verify("new capture", scope.WithMethodSources(idx.gensig, sources), nil, true, nil)
	role, err = scope.ConfirmOperation(t.Context(), s, idx.gensig, query, c, bodies, sources)
	if err != nil || role == nil {
		t.Fatal("no new role", err)
	}
	if ok, err := check(query, c); !ok || err != nil {
		t.Fatal("fresh confirmation", err)
	}
	verify("multiple proofs", scope.WithMethodSources(idx.gensig, sources, role, earlier), nil, false, ErrDumpSourceChanged)

	// A rejected inventory is not a change. Replacing the attachment
	// after this search captured its reads is.
	current := scope.WithMethodSources(idx.gensig, sources)
	generation := idx.gensig
	against := func(binding *LiteralScope, gen string, want error) {
		t.Helper()
		ok, _, err := idx.CheckScopedMethodVotes(t.Context(), s, binding, gen, query, sources, keys, nil, nil)
		if ok || err != want {
			t.Errorf("attachment agreement %t, error %v, want %v", ok, err, want)
		}
	}
	against(current, generation+"-other", nil)
	mkBSLFile(t, d, path, fresh)
	mustReload(t, idx)
	if current.notice == idx.attachmentNotice {
		t.Fatal("attachment not replaced")
	}
	against(scope, generation, nil)
	against(current, generation, ErrDumpSourceChanged)
	// The operation was proved before the attachment changed, but
	// ranking did not finish collecting its sources until afterwards.
	against(scope.WithMethodSources(generation, sources), generation, nil)
	against(scope.WithMethodSources(generation, sources, nil, role), generation, ErrDumpSourceChanged)
	against(scope.WithMethodSources(generation+"-other", sources, role), generation, nil)
	other := []RankedMethod{{Module: c.Target.Module, Source: &saved}}
	against(scope.WithMethodSources(generation, other, role), generation, nil)
	for i, source := range sources {
		raw, ok := idx.GetContent(source.Module)
		if !ok {
			t.Fatal("source after reload")
		}
		key := rankedSourceDigest(raw)
		sources[i].Source, keys[source.Module] = &key, key
	}
	verify("new attachment", idx.BindLiteralScope(ids).WithMethodSources(idx.gensig, sources), nil, true, nil)
}

func TestSemanticPartialVote(t *testing.T) {
	const query = "Где освобождают позицию в старом отсеке и занимают её в новом?"
	const code = "Процедура Изменить(НовыйОтсек)\n НовыйОтсек.СвободныхПозиций = НовыйОтсек.СвободныхПозиций - 1;\nКонецПроцедуры"
	d := t.TempDir()
	mkBSLFile(t, d, "CommonModules/Маршрут/Ext/Module.bsl", code)
	idx := newReadOnlyGenIndex(t, d, t.TempDir())
	_, _, sel, _, err := idx.SearchHybridWithSelection(SearchParams{Query: query, Limit: 1}, false)
	b := AnalyzeOperation(t.Context(), query, splitLines(code))
	if a, ok := sel.TieOperation(query, b, 1, 3); err != nil || !ok || a != 2 || b.SemanticOperation(1, 3) != 0 {
		t.Fatal("hybrid support must remain partial", a, ok, err)
	}
	for _, other := range []string{
		strings.Replace(code, " - 1", " + 1", 1),
		strings.ReplaceAll(code, "НовыйОтсек", "СтарыйОтсек"),
		strings.ReplaceAll(code, "СвободныхПозиций", "СуммаОплаты"),
	} {
		if n, _ := AnalyzeOperation(t.Context(), query, splitLines(other)).Operation(1, 3); n != 0 {
			t.Errorf("not a new position: %s", other)
		}
	}
	// One counter update is insufficient once the question also
	// requires that the transferred item remain at the same location.
	for _, q := range []string{
		strings.Replace(query, "Где", "Где только после проверки", 1),
		"Где груз переносится после проверки из текущего отсека в другой свободный отсек того же склада?",
		"Перенос требует проверки. " + query,
		"Для переноса требуется согласование. " + query,
		"Перенос разрешён до осмотра. " + query,
		"Перенос требует проверки При переносе груза на другое время где" + strings.TrimPrefix(query, "Где"),
		"Груз должен остаться на своём складе. " + query,
		strings.Replace(query, "новом?", "новом после осмотра?", 1),
		strings.Replace(query, "новом?", "новом и отправляют отчёт?", 1),
		"Где груз переносится из текущего отсека в другой свободный отсек того же склада только после проверки?",
	} {
		b = AnalyzeOperation(t.Context(), q, splitLines(code))
		_, _, sel, _, err = idx.SearchHybridWithSelection(SearchParams{Query: q, Limit: 1}, false)
		a, other := b.Operation(1, 3)
		if tie, ok := sel.TieOperation(q, b, 1, 3); err != nil || !ok || tie != 0 || a != 0 || other {
			t.Errorf("%s: partial update despite missing constraint, tie=%d operation=%d err=%v", q, tie, a, err)
		}
	}
}
