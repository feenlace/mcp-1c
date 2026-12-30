package dump

import (
	"context"
	"math"
	"strings"
	"testing"
)

const questionLookup = `Функция НайтиМаршрутПоШифру(Значение) Экспорт
    // Для поиска необходим готовый шифр.
    Чтение = Новый Запрос;
    Чтение.Текст = "ВЫБРАТЬ М.Ссылка ИЗ Справочник.Маршруты КАК М ГДЕ М.Шифр = &Отбор";
    Чтение.УстановитьПараметр("Отбор", Значение);
    Набор = Чтение.Выполнить().Выбрать();
    Если Набор.Следующий() Тогда
        Возврат Набор.Ссылка;
    КонецЕсли;
    Возврат Справочники.Маршруты.ПустаяСсылка();
КонецФункции`

func TestQuestionLookup(t *testing.T) {
	const lookup = questionLookup
	const makeKey = `Функция СоставитьШифрМаршрута(Рейс) Экспорт
    // Формирование шифра маршрута.
    Шифр = Рейс.Город + "-" + Рейс.Квартал;
    Возврат Шифр;
КонецФункции`
	const request = "Покажи поиск ссылки маршрута по шифру."
	const other = "Покажи поиск маршрута по номеру."
	for _, tc := range []struct{ before, after string }{
		{"", ""},
		{"М.Шифр", "М.Серия"},
		{"М.Ссылка", "М.Код"},
		{"&Отбор", "&Порог"},
		{"Значение);", "Ключ);"},
		{"Набор.Ссылка", "Набор.Шифр"},
		{"Чтение.Текст", "Другая.Текст"},
		{"Справочник.Маршруты", "Справочник.Улицы"},
		{"Чтение.Текст", "Значение = Данные.Квартал + Данные.Период;\nЧтение.Текст"},
		{"Набор.Ссылка", "Набор.Ссылка + Строка(Значение)"},
	} {
		lines := strings.Split(strings.Replace(lookup, tc.before, tc.after, 1), "\n")
		ev := AssessMethods(context.Background(), request, lines)
		if len(ev) != 1 || ev[0].Confirmed != (tc.before == "") || ev[0].Confirmed && ev[0].Anchor != 4 {
			t.Errorf("%q => %v", tc.after, ev)
		}
	}
	t.Run("no direct match", func(t *testing.T) {
		dir := t.TempDir()
		mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", lookup)
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		for _, k := range []int{1, 2, 40} {
			p := SearchParams{Query: request, Limit: k}
			rows, st, _, err := idx.SearchWithSelection(p)
			if err != nil || st.Total != 1 || st.ScopedModules != 0 || len(rows) != 1 || rows[0].Line != 4 || math.IsNaN(rows[0].Score) {
				t.Fatal(k, err, st, rows)
			}
			p.Category = "CommonModule"
			rows, st, _, err = idx.SearchWithSelection(p)
			if err != nil || st.Total != 0 || st.ScopedModules != 1 || len(rows) != 0 {
				t.Fatal("filtered", k, err, st, rows)
			}
		}
	})
	dir := t.TempDir()
	add := func(id, text string) { mkBSLFile(t, dir, "CommonModules/"+id+"/Ext/Module.bsl", text) }
	add("Карточка", lookup)
	add("Список", strings.ReplaceAll(strings.ReplaceAll(lookup, "Шифр", "Номер"), "шифр", "номер"))
	add("Разметка", makeKey)
	add("Операции", "// Выдача по очереди.")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, tc := range []struct{ q, id string }{{request, "Карточка"}, {other, "Список"}, {"Где ищут маршрут по готовому шифру?", "Карточка"}} {
		for _, k := range []int{1, 2, 40} {
			p := SearchParams{Query: tc.q, Limit: k}
			rows, st, _, err := idx.SearchWithSelection(p)
			if err != nil || len(rows) == 0 || rows[0].Module != "ОбщийМодуль."+tc.id+".Модуль" || math.IsNaN(rows[0].Score) || math.IsInf(rows[0].Score, 0) || rows[0].Line != 4 || !strings.Contains(rows[0].Context, "М.Ссылка") || rows[0].LinesMatched == 0 || st.ScopedModules != 0 {
				t.Errorf("%s k=%d want %s L4, got %v %v %v", tc.q, k, tc.id, st, rows, err)
				continue
			}
			l, ls, s, _, err := idx.SearchHybridWithSelection(p, false)
			if err != nil || ls.Total != st.Total || len(l) == 0 || l[0] != rows[0] {
				t.Error("hybrid", tc.q, ls, err)
				continue
			}
			v := s.LexicalVotes(l)[0]
			if v.Method.StartLine != 1 || v.Method.EndLine != 11 || v.Method.Source == nil || v.ProposedRemoval || v.Linked {
				t.Error("wrong role", v)
			}
		}
	}
	for _, q := range []string{"Где используется шифр?", "Покажи формирование шифра маршрута."} {
		rows, _, _, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: 40})
		found := false
		for _, m := range rows {
			found = found || strings.Contains(m.Module, "Разметка") && m.Line > 0
		}
		if err != nil || !found {
			t.Error("construction lost", q, err)
		}
	}
}

func TestQuestionTail(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", "Функция Вид()\nШифр = 1;\nВозврат Шифр;\nКонецФункции")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, tc := range []struct {
		q, module string
		line      int
	}{
		{"Где используется шифр?", "", 2},
		{"Покажи реквизит Шифр.", "", 2},
		{"Где используется шифр?", "Module", 0},
		{"Где не используется шифр?", "", 2}, // The ordinary direct match is preserved.
		{"Где без детали шифр?", "", 0},
		{"Где используется шифр()?", "", 0},
		{"Где используется шифр??", "", 0},
		{"Где Возврат шифр?", "", 3},
	} {
		rows, st, _, err := idx.SearchWithSelection(SearchParams{Query: tc.q, Module: tc.module, Limit: 1})
		if err != nil || st.Total != 1 || len(rows) != 1 || rows[0].Line != tc.line || tc.line == 0 && rows[0].Context != "" || tc.line == 2 && rows[0].LinesMatched != 2 {
			t.Errorf("%q %v %v %v", tc.q, err, st, rows)
		}
	}
}

func TestQuestionKeyComment(t *testing.T) {
	const query = "Где ищут маршрут по готовому шифру?"
	for _, tc := range []struct {
		note string
		want bool
	}{
		{"Нужен внутренний шифр, не готовый шифр.", false},
		{"Не нужен готовый шифр.", false},
		{"Исключён готовый шифр.", false},
		{"Для отбора нужен внутренний или готовый шифр.", false},
		{"Нужен готовый шифр?", false},
		{"Нужен готовый шифр.\n// Готовый шифр не подходит.", false},
		{"Для отбора требуется готовый шифр.", true},
	} {
		body := strings.Replace(questionLookup, "Для поиска необходим готовый шифр.", tc.note, 1)
		e := AssessMethods(context.Background(), query, strings.Split(body, "\n"))
		if len(e) != 1 || e[0].Confirmed != tc.want {
			t.Errorf("%q %v", tc.note, e)
		}
	}
}

func TestQuestionKeyWhitespace(t *testing.T) {
	for _, space := range []string{" ", "\t"} {
		body := strings.Replace(questionLookup, "// Для поиска необходим готовый шифр.", "", 1)
		body = strings.Replace(body, " ИЗ ", "\n"+space+"\n|ИЗ ", 1)
		body = strings.Replace(body, "    Набор =", "    // Для поиска необходим готовый шифр.\n    Набор =", 1)
		e := AssessMethods(context.Background(), "Где ищут маршрут по готовому шифру?", strings.Split(body, "\n"))
		if len(e) != 1 || !e[0].Confirmed || e[0].Anchor != 6 {
			t.Errorf("%q %v", space, e)
		}
	}
}

func TestQuestionPlural(t *testing.T) {
	dir := t.TempDir()
	const body = "Функция ПодобратьМаркуПоИнтервалу(От, До) Экспорт\nВозврат Строка(От) + Строка(До);\nКонецФункции"
	mkBSLFile(t, dir, "CommonModules/Марки/Ext/Module.bsl", body)
	mkBSLFile(t, dir, "CommonModules/Копия/Ext/Module.bsl", strings.Replace(body, "Строка(До)", "Строка(От)", 1))
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, k := range []int{1, 2, 40} {
		p := SearchParams{Query: "Покажи поиск марок по интервалу.", Limit: k}
		rows, st, _, err := idx.SearchWithSelection(p)
		if err != nil || len(rows) != 1 || st.Total != 1 || st.ScopedModules != 0 || rows[0].Line != 1 || !strings.Contains(rows[0].Module, "Марки") {
			t.Errorf("k=%d %v %v %v", k, st, rows, err)
		}
		l, stats, s, _, err := idx.SearchHybridWithSelection(p, false)
		if err != nil || len(l) != 1 || len(rows) != 1 || l[0] != rows[0] || stats.Total != 1 || len(s.LexicalVerificationMatches(l)) != 2 {
			t.Errorf("hybrid k=%d %v %v", k, stats, err)
		}
	}
}

const widthTest = `Функция ПроверитьГабаритыВагона(Вагон, Лимит) Экспорт
    // Проверка ширины вагона по лимиту.
    Замер = Вагон.Ширина;
    ЗаписьЖурналаРегистрации("Вагон.Длина");
    Возврат Замер <= Лимит;
КонецФункции`

const lengthTest = `Функция ПроверитьВагон(Вагон, Лимит) Экспорт
    // Сравнение длины вагона с лимитом.
    Размер = Вагон.Длина;
    ЗаписьЖурналаРегистрации("Вагон.Ширина");
    Годен = Размер > Лимит;
    Возврат Годен;
КонецФункции`

func TestQuestionOperandsAndLog(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Первый/Ext/Module.bsl", lengthTest)
	mkBSLFile(t, dir, "CommonModules/Другой/Ext/Module.bsl", widthTest)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, tc := range []struct{ q, id string }{
		{"Где сравнивают ширину вагона с лимитом?", "Другой"},
		{"Покажи проверку длины вагона по лимиту.", "Первый"},
		{"Каким методом проверяют ширину вагона по лимиту?", "Другой"},
		{"Какие проверки вагона сравнивают его параметры с лимитом?", ""},
		{"Какие методы вагона проверяют его ширину по лимиту?", "Другой"},
	} {
		for _, k := range []int{1, 2, 40} {
			p := SearchParams{Query: tc.q, Limit: k}
			rows, st, _, err := idx.SearchWithSelection(p)
			want := 1
			if tc.id == "" {
				want = 2
			}
			if err != nil || st.Total != want || len(rows) != min(want, k) || !strings.Contains(rows[0].Module, tc.id) {
				t.Errorf("%s k=%d total=%d %v", tc.q, k, st.Total, err)
				continue
			}
			for _, r := range rows {
				if r.Line != 5 || r.LinesMatched == 0 || !strings.Contains(r.Context, "Лимит;") {
					t.Errorf("wrong citation %s %d", r.Module, r.Line)
				}
			}
			l, _, s, _, err := idx.SearchHybridWithSelection(p, false)
			v := s.LexicalVotes(l)
			if err != nil || len(l) == 0 || l[0].Module != rows[0].Module || l[0].Line != 5 || v[0].Method.StartLine != 1 || v[0].Method.Source == nil || v[0].ProposedRemoval {
				t.Errorf("unconfirmed %s k=%d", tc.q, k)
			}
		}
	}
}

func TestQuestionOperandSafety(t *testing.T) {
	const q = "Где сравнивают ширину вагона с лимитом?"
	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"Замер <= Лимит", "Вагон.Ширина = Лимит", true},
		{"Замер <= Лимит", "Замер + Лимит", false},
		{"Замер <= Лимит", "Замер <= Другой", false},
		{"Лимит", "Лимитный", false},
		{"Вагон.Ширина", "Вагон.ШиринаТары", false},
		{"Замер <= Лимит", "Замер <= Лимит И Доступен", false},
		{"Вагон.Ширина", "Другой.Ширина", false},
		{"Возврат Замер", "Замер = Вагон.Длина;\nВозврат Замер", false},
		{"Возврат Замер", "Если Допуск Тогда\nВозврат Замер", false},
		{"КонецФункции", "", false},
	} {
		lines := splitLines(strings.ReplaceAll(widthTest, tc.from, tc.to))
		m := AssessMethods(context.Background(), q, lines)
		if (len(m) == 1 && m[0].Confirmed) != tc.want || len(m) > 0 && m[0].Weak {
			t.Errorf("%s: %v", tc.to, m)
		}
	}
	for _, note := range []string{"", "// Вызывать Первый.ПроверитьВагон().", "// См. ПроверитьВагон", "// См. проверку вагона в другом модуле."} {
		a := splitLines(strings.Replace(widthTest, "// Проверка", note+"\n    // Проверка", 1))
		b := splitLines(lengthTest)
		veto := MethodRemovalVeto(context.Background(), q, "ПроверитьГабаритыВагона", a, "ПроверитьВагон", b)
		_, left := AnalyzeMethods(t.Context(), q, a)
		_, right := AnalyzeMethods(t.Context(), q, b)
		check := MethodCheck{Target: RankedMethod{Module: "A"}, Candidate: RankedMethod{Module: "B"}, TargetName: "ПроверитьГабаритыВагона", CandidateName: "ПроверитьВагон"}
		if v := MethodRemovalVetoes(t.Context(), q, []MethodCheck{check}, map[string]*MethodBody{"A": left, "B": right}); v[0] != veto {
			t.Errorf("batch hint %q veto=%v", note, v)
		}
		if veto != (note != "") {
			t.Errorf("hint %q veto=%t", note, veto)
		}
	}
	for _, q := range []string{"Где не сравнивают ширину вагона с лимитом?", "Где записывают длину вагона в журнал?", "Где проверяют ширину или длину вагона по лимиту?"} {
		m := AssessMethods(context.Background(), q, splitLines(widthTest))
		if len(m) > 0 && (m[0].Confirmed || m[0].Weak) {
			t.Errorf("%s: %v", q, m)
		}
	}
}

func TestQuestionOperandDuplicateNames(t *testing.T) {
	const q = "Где сравнивают ширину вагона с лимитом?"
	method := func(name string) string {
		return strings.Replace(widthTest, "ПроверитьГабаритыВагона", name, 1)
	}
	for _, names := range [][2]string{{"Один", "ОДИН"}, {"ГраницаΣ", "Границаς"}, {"Расчёт", "Расче\u0308т"}} {
		source := method(names[0]) + "\n" + method(names[1])
		for _, suffix := range []string{"", "\n" + method("Другой")} {
			text := source + suffix
			lines := splitLines(text)
			es, body := AnalyzeMethods(t.Context(), q, lines)
			if suffix == "" {
				if body == nil || body.fieldProof != nil || len(es) != 0 {
					t.Errorf("ambiguous %v: %v", names, es)
				}
			} else if len(es) != 1 || !es[0].Confirmed || es[0].Name != "Другой" || es[0].StartLine != 13 || es[0].EndLine != 18 || es[0].Anchor != 17 {
				t.Errorf("after %v: %v", names, es)
			}
		}
	}
}

const composeRoute = `Функция СформироватьШифрМаршрута(ПоляМаршрута) Экспорт
    // Формирование шифра маршрута из двух полей.
    Город = ПоляМаршрута.Город;
    Деление = ПоляМаршрута.Квартал;
    Шифр = Город + "-" + Строка(Деление);
    Возврат Шифр;
КонецФункции`
const saveStream = `Процедура СохранитьОтчётВПоток(Отчёт, Поток) Экспорт
    // Сохранение отчёта в поток.
    Отчёт.Записать(Поток);
КонецПроцедуры`
const saveRecord = `Процедура СохранитьОтчётВКарточку(Отчёт, Карточка) Экспорт
    // Сохранение отчёта в карточку.
    Карточка.Вложение = Новый ХранилищеЗначения(Отчёт);
    Карточка.Записать();
КонецПроцедуры`

func TestQuestionValue(t *testing.T) {
	dir := t.TempDir()
	for id, body := range map[string]string{"Город": composeRoute, "Таблица": questionLookup, "Вывод": saveStream, "Вложение": saveRecord} {
		mkBSLFile(t, dir, "CommonModules/"+id+"/Ext/Module.bsl", body)
	}
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, tc := range []struct {
		q, ids string
		line   int
	}{
		{"Где формируется шифр маршрута?", "Город", 5},
		{"Покажи формирование шифра маршрута из города и квартала.", "Город", 5},
		{"Где из данных маршрута формируют и возвращают шифр?", "Город", 5},
		{"Где ищут маршрут по готовому шифру?", "Таблица", 4},
		{"Где в коде сохраняют отчёт в поток?", "Вывод", 3},
		{"Покажи сохранение отчёта в карточку.", "Вложение", 4},
		{"Где реализовано сохранение отчёта?", "Вывод Вложение", 0},
		{"Какие методы сохраняют отчёт в поток или карточку?", "Вывод Вложение", 0},
	} {
		for _, k := range []int{1, 2, 40} {
			p := SearchParams{Query: tc.q, Limit: k}
			rows, st, _, err := idx.SearchWithSelection(p)
			if err != nil || len(rows) == 0 {
				t.Errorf("%s k=%d: %v %v", tc.q, k, st, err)
				continue
			}
			ids := strings.Fields(tc.ids)
			found := 0
			for _, id := range ids {
				for _, hit := range rows[:min(k, len(ids), len(rows))] {
					if hit.Module != "ОбщийМодуль."+id+".Модуль" {
						continue
					}
					if hit.Line < 1 || hit.LinesMatched == 0 || tc.line != 0 && hit.Line != tc.line || tc.line == 0 && !strings.Contains(hit.Context, ".Записать(") {
						t.Errorf("%s k=%d: %s L%d", tc.q, k, id, hit.Line)
					}
					found++
					break
				}
			}
			if found != min(k, len(ids)) {
				t.Errorf("%s k=%d: got %d eligible, first %s", tc.q, k, found, rows[0].Module)
			}
			l, _, s, _, err := idx.SearchHybridWithSelection(p, false)
			v := s.LexicalVotes(l)
			if err != nil || len(v) == 0 || v[0].Method.StartLine != 1 || v[0].Method.Source == nil || v[0].Match.Module != rows[0].Module || v[0].ProposedRemoval {
				t.Errorf("%s k=%d: first L", tc.q, k)
			}
		}
	}
}

func TestQuestionValueProof(t *testing.T) {
	const compose = "Покажи формирование шифра маршрута из города и квартала."
	const write = "Где сохраняют отчёт в карточку?"
	const qualified = "Покажи сохранение отчёта в резервную запись."
	reserve := strings.NewReplacer("СохранитьОтчётВКарточку", "СохранитьОтчётВРезерв", "Карточка", "ЗаписьРезерва").Replace(saveRecord)
	code := strings.NewReplacer("(Отчёт, Карточка)", "(КодОтчёта, Карточка)", "Вложение = Новый ХранилищеЗначения(Отчёт)", "Код = КодОтчёта").Replace(saveRecord)
	card := strings.NewReplacer("СохранитьОтчётВКарточку", "СохранитьОтчётВПоток", "Карточка", "КарточкаПотока").Replace(saveRecord)
	named := strings.NewReplacer("СохранитьОтчётВПоток", "СохранитьОтчётВКонтейнер", "Поток", "ИмяКонтейнера").Replace(saveStream)
	for _, tc := range []struct {
		q, body, from, to string
		line              int
	}{
		{compose, composeRoute, "", "", 5},
		{compose, strings.ReplaceAll(composeRoute, " Шифр", " ШифрМаршрута"), "", "", 5},
		{compose, strings.ReplaceAll(composeRoute, " Шифр", " Шифр_Маршрута"), "", "", 5},
		{"Покажи сохранение отчёта в карточку", code, "", "", 0},
		{"Где сохраняют отчёт в поток?", card, "", "", 0},
		{write, card, "", "", 4},
		{"Где сохраняют отчёт в контейнер?", named, "", "", 3},
		{"Где сохраняют отчёт в резерв?", reserve, "", "", 4},
		{"Где сохраняют отчёт в резерв?", strings.ReplaceAll(reserve, "ЗаписьРезерва", "КарточкаРезерва"), "", "", 0},
		{"Где сохраняют отчёт в резерв?", strings.ReplaceAll(reserve, "ЗаписьРезерва", "ПерезаписьРезерва"), "", "", 0},
		{compose, composeRoute, ".Квартал", ".Неделя", 0},
		{compose, composeRoute, "ПоляМаршрута.Квартал", "Другой.Квартал", 0},
		{compose, composeRoute, "Возврат Шифр;", "Возврат НайтиМаршрутПоШифру(Шифр);", 0},
		{compose, composeRoute, "Шифр =", "Город = Другой.Город;\nШифр =", 0},
		{compose, composeRoute, "Строка(Деление)", "Найти(Деление)", 0},
		{qualified, reserve, "", "", 4},
		{qualified, strings.ReplaceAll(reserve, "ЗаписьРезерва", "ЗаписьБанка"), "", "", 0},
		{"Какие методы сохраняют отчёт в поток или запись?", saveStream, "", "", 3},
		{write, saveRecord, "", "", 4},
		{write, saveRecord, "Новый ХранилищеЗначения(Отчёт)", "Отчёт", 4},
		{write, saveRecord, "Карточка.Записать", "Иная.Записать", 0},
		{write, saveRecord, "Карточка.Записать", "Карточка = Иная;\nКарточка.Записать", 0},
		{write, saveRecord, "(Отчёт);", "(Иной);", 0},
		{write, saveRecord, "КонецПроцедуры", "", 0},
		{"Где сохраняют отчёт в поток?", saveStream, "", "", 3},
		{"Где сохраняют отчёт в поток?", saveStream, "(Поток);", "(Ссылка);", 0},
		{"Где не сохраняют отчёт в поток?", saveStream, "", "", 0},
		{"Где используют шифр маршрута?", composeRoute, "", "", 0},
		{"Где ищут маршрут по шифру?", questionLookup, "Набор.Ссылка", "Набор.Ссылка + Значение", 0},
	} {
		body := strings.Replace(tc.body, tc.from, tc.to, 1)
		ev := AssessMethods(t.Context(), tc.q, splitLines(body))
		if tc.line == 0 && len(ev) > 0 && (ev[0].Confirmed || ev[0].Weak) || tc.line > 0 && (len(ev) != 1 || !ev[0].Confirmed || ev[0].Anchor != tc.line) {
			t.Errorf("%s %q: %v", tc.q, tc.to, ev)
		}
	}
}

func TestQuestionValueNames(t *testing.T) {
	var names []string
	for _, name := range []string{"Расчёт", "Расче\u0308т", "Другой"} {
		names = append(names, strings.Replace(saveStream, "СохранитьОтчётВПоток", name, 1))
	}
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Запись/Ext/Module.bsl", strings.Join(names, "\n"))
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	rows, _, s, _, err := idx.SearchHybridWithSelection(SearchParams{Query: "Где сохраняют отчёт в поток?", Limit: 1}, false)
	votes := s.LexicalVotes(rows)
	if err != nil || len(votes) != 1 || votes[0].Method.StartLine != 9 || votes[0].Match.Line != 11 {
		t.Fatalf("rows %v, err %v", rows, err)
	}
}
