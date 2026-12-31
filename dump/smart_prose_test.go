package dump

import (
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
