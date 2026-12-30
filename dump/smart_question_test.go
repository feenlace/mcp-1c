package dump

import (
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"slices"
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

func TestQuestionOnlySupported(t *testing.T) {
	for _, tc := range []struct {
		q, first, second string
		line, want       int
	}{
		{"Где формируется шифр маршрута?", composeRoute, questionLookup, 5, 1},
		{"Покажи формирование шифра маршрута из города и квартала.", composeRoute, questionLookup, 5, 1},
		{"Покажи поиск ссылки маршрута по шифру.", questionLookup, composeRoute, 4, 1},
		{"Где сравнивают ширину вагона с лимитом?", widthTest, questionLookup, 5, 1},
		{"Где сохраняют отчёт в поток?", saveStream, saveRecord, 3, 1},
		{"Где сохраняют отчёт в карточку?", saveRecord, saveStream, 4, 1},
		{"Где объявлен метод СохранитьОтчётВПоток?", saveStream, questionLookup, 1, 1},
		{"Где сохраняют отчёт в карточку?", saveRecord, saveStream + "\n// Для отчёта используйте Вывод.СохранитьОтчётВПоток.", 4, 2},
		{"Где сохраняют отчёт в поток?", saveStream, questionLookup + "\n// Для отчёта нужен поиск.", 3, 2},
		{"Где сохраняют отчёт в поток?", saveStream, strings.Replace(saveRecord, "КонецПроцедуры", "ПередатьДальше(Отчёт); КонецПроцедуры", 1), 3, 2},
		{"Где сохраняют отчёт в поток?", saveStream, strings.Replace(saveRecord, ".Вложение =", ".имяпотока =", 1), 3, 2},
		{"Где сохраняют отчёт в поток?", saveStream, strings.Replace(questionLookup, "Для поиска необходим готовый шифр.", "См. Журнал.кодотчёта.", 1), 3, 2},
		{"Покажи поиск ссылки маршрута по шифру.", questionLookup, strings.Replace(composeRoute, "из двух полей.", "из найденной ссылки.", 1), 4, 2},
		{"Где объявлен метод СохранитьОтчётВПоток?", saveStream, "Функция Вид()\nВозврат \"ГДЕ Строка = 2\";\nКонецФункции", 1, 2},
		{"Где сохраняют отчёт в поток?", saveStream, strings.Replace(questionLookup, "КонецФункции", "", 1), 3, 2},
	} {
		dir := t.TempDir()
		for id, body := range map[string]string{"Вывод": tc.first, "Сводка": tc.second} {
			mkBSLFile(t, dir, "CommonModules/"+id+"/Ext/Module.bsl", body)
		}
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		var count int
		for _, k := range []int{40, 2, 1} {
			p := SearchParams{Query: tc.q, Limit: k}
			rows, st, _, err := idx.SearchWithSelection(p)
			if k == 40 && len(rows) > 0 {
				count = rows[0].LinesMatched
			}
			if err != nil || len(rows) != min(k, tc.want) || int(st.Total) != tc.want || rows[0].Module != "ОбщийМодуль.Вывод.Модуль" || rows[0].Line != tc.line || count < 1 || rows[0].LinesMatched != count {
				t.Errorf("%s k=%d want %d got %d,%d %v", tc.q, k, tc.want, len(rows), st.Total, err)
			}
			l, hs, s, _, err := idx.SearchHybridWithSelection(p, false)
			v := s.LexicalVotes(l)
			if err != nil || hs.Total != 2 || len(v) != 2 || v[0].ProposedRemoval || v[0].Match.Line != tc.line || v[1].ProposedRemoval != (tc.want == 1) || v[1].Linked {
				t.Errorf("%s k=%d hybrid want %d got %d,%d %v", tc.q, k, tc.want, len(v), hs.Total, err)
			}
		}
	}
}

func TestQuestionOtherRole(t *testing.T) {
	const build = "Где формируется шифр маршрута?"
	const lookup = "Покажи поиск ссылки маршрута по шифру."
	for _, tc := range []struct {
		q, target, other string
		veto             bool
	}{
		{build, composeRoute, questionLookup, false},
		{lookup, questionLookup, composeRoute, false},
		{build, composeRoute + "\nТаблица.НайтиМаршрутПоШифру(Шифр);", questionLookup, true},
		{build, composeRoute + "\n// Потом вызвать НайтиМаршрутПоШифру.", questionLookup, true},
		{lookup, questionLookup + "\n// См. СформироватьШифр.", composeRoute, true},
		{lookup, questionLookup, composeRoute + "\n// Вызвать НайтиМаршрутПоШифру.", true},
		{build, composeRoute, strings.Replace(questionLookup, "Возврат Набор.Ссылка;", "Возврат Строка(Набор.Ссылка);", 1), true},
		{lookup, questionLookup, strings.Replace(composeRoute, "Возврат Шифр;", "Возврат НайтиМаршрутПоШифру(Шифр);", 1), true},
	} {
		a, b := splitLines(tc.target), splitLines(tc.other)
		ax, ab := AnalyzeMethods(t.Context(), tc.q, a)
		bx, bb := AnalyzeMethods(t.Context(), tc.q, b)
		if len(ax) != 1 || len(bx) != 1 || !ax[0].Confirmed {
			t.Errorf("%s roles %v %v", tc.q, ax, bx)
			continue
		}
		checking := MethodCheck{Target: RankedMethod{Module: "A"}, Candidate: RankedMethod{Module: "B"}, TargetName: ax[0].Name, CandidateName: bx[0].Name}
		veto := MethodRemovalVetoes(t.Context(), tc.q, []MethodCheck{checking}, map[string]*MethodBody{"A": ab, "B": bb})[0]
		if veto != MethodRemovalVeto(t.Context(), tc.q, ax[0].Name, a, bx[0].Name, b) || (!bx[0].Weak || veto) != tc.veto {
			t.Errorf("%s weak=%t veto=%t want guard=%t", tc.q, bx[0].Weak, veto, tc.veto)
		}
	}
}

func TestScopedQuestion(t *testing.T) {
	const q = "Покажи формирование шифра маршрута из города и квартала."
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Маршрут/Ext/Module.bsl", composeRoute)
	mkBSLFile(t, dir, "CommonModules/Поиск/Ext/Module.bsl", questionLookup)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	l, _, s, _, err := idx.SearchHybridWithSelection(SearchParams{Query: q, Limit: 1}, false)
	if err != nil || len(s.LexicalVotes(l)) != 2 {
		t.Fatal(err)
	}
	ids := idx.ModuleNames()
	slices.Sort(ids)
	scope := idx.BindLiteralScope(ids)
	keys := map[string][32]byte{}
	ev := map[string][]MethodEvidence{}
	var src []RankedMethod
	for _, v := range s.LexicalVotes(l) {
		id := v.Match.Module
		text, ok := idx.GetContent(id)
		if !ok {
			t.Fatal(id)
		}
		keys[id] = sha256.Sum256([]byte(text))
		ev[id] = AssessMethods(t.Context(), q, splitLines(text))
		src = append(src, v.Method)
	}
	checks := []MethodCheck{{Target: src[0], Candidate: src[1], TargetName: "СформироватьШифрМаршрута", CandidateName: "НайтиМаршрутПоШифру"}}
	generic, err := idx.CheckMethodVotes(t.Context(), s, idx.gensig, q, src, checks)
	if err != nil || generic[0].Allowed || MethodConcepts(q) != nil {
		t.Fatal("generic", generic, err)
	}
	for _, id := range ids {
		original := ev[id][0]
		if !original.QuestionProof() || original.GenericEvidence() != (MethodEvidence{}) {
			t.Fatal("joined query without ordinary evidence", id)
		}
		// Public flags alone cannot attest an operation.
		ev[id][0] = MethodEvidence{Name: original.Name, StartLine: original.StartLine, EndLine: original.EndLine, Confirmed: original.Confirmed, Weak: original.Weak}
		if ok, _, err := idx.CheckScopedMethodVotes(t.Context(), s, scope, idx.gensig, q, src, keys, checks, ev); err != nil || ok {
			t.Fatal("missing proof", id, err)
		}
		ev[id][0] = original
	}
	for _, right := range []bool{true, false} {
		if !right {
			delete(keys, src[1].Module)
		}
		ok, v, err := idx.CheckScopedMethodVotes(t.Context(), s, scope, idx.gensig, q, src, keys, checks, ev)
		if err != nil || ok != right || ok && (len(v) != 1 || !v[0].Allowed || v[0].LexicalVote == nil || !*v[0].LexicalVote) {
			t.Errorf("scoped ok=%v want=%v v=%v err=%v", ok, right, v, err)
		}
	}
}

func TestQuestionSafeguards(t *testing.T) {
	const write = "Где сохраняют отчёт в поток?"
	for _, other := range []string{
		strings.Replace(saveRecord, "КонецПроцедуры", "ПередатьДальше(Отчёт); КонецПроцедуры", 1),
		strings.Replace(saveRecord, ".Вложение =", ".имяпотока =", 1),
		strings.Replace(questionLookup, "Для поиска необходим готовый шифр.", "См. Журнал.кодотчёта.", 1),
		strings.Replace(saveRecord, ".Вложение =", ".Поток =", 1),
		strings.Replace(saveRecord, ".Вложение =", ".ИмяПотока =", 1),
		strings.Replace(saveRecord, "Карточка.Записать();", "Карточка.Записать(); // Для потока", 1),
		strings.Replace(questionLookup, "Для поиска необходим готовый шифр.", "Для отчёта нужен поиск.", 1),
		strings.Replace(questionLookup, "Для поиска необходим готовый шифр.", "См. Журнал.КодОтчёта.", 1),
		strings.Replace(questionLookup, "Для поиска необходим готовый шифр.", "См. Журнал.КодПотока.", 1),
	} {
		ev := AssessMethods(t.Context(), write, splitLines(other))
		if len(ev) > 0 && ev[0].Weak {
			t.Errorf("unresolved role %s", strings.Split(other, "\n")[1:3])
		}
	}
	for _, other := range []string{
		strings.Replace(composeRoute, "из двух полей.", "из найденной ссылки.", 1),
		strings.Replace(composeRoute, "из двух полей.", "из двух полей затем используйте поиск.", 1),
		strings.Replace(composeRoute, "из двух полей.", "из двух полей см. Таблица.НайтиМаршрут.", 1),
		strings.Replace(composeRoute, "из двух полей.", "из двух полей через поиск.", 1),
	} {
		ev := AssessMethods(t.Context(), "Покажи поиск ссылки маршрута по шифру.", splitLines(other))
		if len(ev) > 0 && ev[0].Weak {
			t.Errorf("retained instruction %s", strings.Split(other, "\n")[1])
		}
	}
}

func TestQuestionConcepts(t *testing.T) {
	for q, want := range map[string]string{
		"Где сохраняют отчёт в поток?":                              "отчёт поток",
		"Где реализовано сохранение отчёта?":                        "сохранение отчёта",
		"Где сохраняют отчёт в резервную запись?":                   "отчёт запись",
		"Какие методы сохраняют отчёт в поток или карточку?":        "отчёт поток карточку",
		"Покажи формирование шифра маршрута из города и квартала.":  "маршрута шифра",
		"Где объявлен метод ПостроитьШифр?":                         "ПостроитьШифр",
		"Покажи поиск ссылки маршрута по шифру.":                    "маршрута шифру",
		"Где сравнивают ширину вагона с лимитом?":                   "вагона ширину лимитом",
		"Какие проверки вагона сравнивают его параметры с лимитом?": "вагона лимитом",
		"Где не сохраняют отчёт в поток?":                           "",
		"Где сохраняют отчёт в поток и карточку?":                   "",
		"ГДЕ":         "",
		"Найти(Ключ)": "",
	} {
		if got := strings.Join(QuestionConcepts(q), " "); got != want {
			t.Errorf("%s: %s", q, got)
		}
	}
}

func TestQuestionProof(t *testing.T) {
	const query = "Где ищут маршрут по шифру"
	role := AssessMethods(t.Context(), query, splitLines(questionLookup))[0]
	prior := MethodEvidence{StartLine: 1, EndLine: 11, Anchor: 1, Name: "НайтиМаршрутПоШифру", Concepts: 2}
	if !role.QuestionProof() || !role.Confirmed || role.Anchor != 4 || role.GenericEvidence() != prior {
		t.Fatal(role, role.GenericEvidence())
	}
	for _, tc := range []struct {
		q, other string
		weak     bool
	}{
		{query, "Функция ИщутМаршрутПоШифру(Маршрут, Шифр)\nВозврат Маршрут + Шифр;\nКонецФункции", false},
		{"Где сравнивают ширину вагона с лимитом?", "Функция КодВагона(Вагон)\nВозврат Строка(Вагон);\nКонецФункции", true},
	} {
		es, _ := AnalyzeMethods(t.Context(), tc.q, splitLines(tc.other))
		if len(es) != 1 || es[0].QuestionProof() || es[0].GenericEvidence() != es[0] || es[0].Weak != tc.weak || es[0].Confirmed == tc.weak {
			t.Errorf("%s %v", tc.q, es)
		}
	}
}

func TestQuestionCompoundPrefix(t *testing.T) {
	if !disjointQuestion(smartExtraWords("запись"), splitLines(questionLookup)) {
		t.Error("an unrelated query variable shares only the stem")
	}
	for _, tc := range []struct{ query, field, target string }{
		{"Где сохраняют отчёт в карточку?", "КарточкаПользователя", saveRecord},
		{"Где реализовано сохранение оттиска?", "ОттискДляПечати", strings.ReplaceAll(saveRecord, "Отчёт", "Оттиск")},
	} {
		for _, name := range []string{tc.field, strings.ToLower(tc.field)} {
			source := strings.Replace(questionLookup, "Для поиска необходим готовый шифр.", "См. Журнал."+name+".", 1)
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Документ/Ext/Module.bsl", tc.target)
			mkBSLFile(t, dir, "CommonModules/Остатки/Ext/Module.bsl", source)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			v := AssessMethods(t.Context(), tc.query, splitLines(source))
			if len(v) != 1 || v[0].Weak && v[0].QuestionProof() {
				t.Errorf("%s weak role", name)
			}
			for _, k := range []int{1, 2, 40} {
				r, st, _, err := idx.SearchWithSelection(SearchParams{Query: tc.query, Limit: k})
				if err != nil || len(r) != min(k, 2) || st.Total != 2 || r[0].Line != 4 || !strings.Contains(r[0].Module, "Документ") {
					t.Errorf("%s k=%d got %d,%d err=%v", name, k, st.Total, len(r), err)
				}
			}
		}
	}
}

func TestWriteAdvice(t *testing.T) {
	const q = "Где сохраняют отчёт в карточку?"
	const note = "// Чтобы сохранить отчёт в поток, используйте Вывод.СохранитьОтчётВПоток."
	const other = saveStream + "\n\n" + note
	const route = "CommonModules/Вывод/Ext/Module.bsl"
	const id = "ОбщийМодуль.Вывод.Модуль"
	for _, tc := range []struct {
		name, body, target string
		external, drop     bool
	}{
		{"own", other, saveRecord, false, true},
		{"address", strings.Replace(other, "Вывод.", "Отбор.", 1), saveRecord, false, false},
		{"method", strings.Replace(other, "Вывод.СохранитьОтчётВПоток.", "Вывод.СохранитьОтчёт.", 1), saveRecord, false, false},
		{"not", strings.Replace(other, ", используйте", ", не используйте", 1), saveRecord, false, false},
		{"condition", strings.Replace(other, "Чтобы", "Если можно, чтобы", 1), saveRecord, false, false},
		{"instruction", strings.Replace(other, "в поток,", "в карточку,", 1), saveRecord, false, false},
		{"alternative", strings.Replace(other, "в поток,", "в поток или карточку,", 1), saveRecord, false, false},
		{"value", strings.Replace(other, "сохранить отчёт", "сохранить журнал", 1), saveRecord, false, false},
		{"another", other + "\n" + note, saveRecord, false, false},
		{"caller", other + "\nВывод.СохранитьОтчётВПоток(Отчёт, Приёмник);", saveRecord, false, false},
		{"target-ref", other, saveRecord + "\n// См. Вывод.СохранитьОтчётВПоток.", false, false},
		{"outside", other, saveRecord, true, false},
		{"both-direct", other, strings.ReplaceAll(saveStream, "Поток", "Карточку"), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Приём/Ext/Module.bsl", tc.target)
			mkBSLFile(t, dir, route, tc.body)
			if tc.external {
				mkBSLFile(t, dir, "CommonModules/Задача/Ext/Module.bsl", "// См. Вывод.СохранитьОтчётВПоток.")
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, k := range []int{1, 2, 40} {
				rows, st, _, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: k})
				if err != nil || len(rows) == 0 {
					t.Fatal(err)
				}
				present := slices.ContainsFunc(rows, func(m Match) bool { return m.Module == id })
				if tc.drop && (st.Total != 1 || rows[0].Line != 4 || present) || !tc.drop && (st.Total < 2 || k == 40 && !present) {
					t.Errorf("k%d total %d other %t", k, st.Total, present)
				}
			}
			if !tc.drop {
				return
			}
			for _, p := range []SearchParams{{Query: q, Category: "CommonModule"}, {Query: "Какие методы сохраняют отчёт в карточку или поток?"}, {Query: "Где реализовано сохранение отчёта?"}} {
				p.Limit = 40
				_, st, _, err := idx.SearchWithSelection(p)
				if err != nil || st.Total != 2 {
					t.Errorf("%v total=%d err=%v", p, st.Total, err)
				}
			}
			l, _, s, _, err := idx.SearchHybridWithSelection(SearchParams{Query: q, Limit: 1}, false)
			votes := s.LexicalVotes(l)
			if err != nil || len(votes) != 2 || votes[1].Match.Module != id || votes[1].Linked || votes[1].Match.Line > 4 || !votes[1].ProposedRemoval {
				t.Errorf("hybrid votes %v err=%v", votes, err)
			}
			mkBSLFile(t, dir, route, strings.Replace(other, "Вывод.", "Отбор.", 1))
			if _, ok := idx.GetContent(id); !ok {
				t.Fatal("missing source")
			}
			if _, err := idx.CheckMethodVotes(t.Context(), s, idx.gensig, q, nil, nil); !errors.Is(err, ErrDumpSourceChanged) {
				t.Errorf("hidden line change: %v", err)
			}
			mustReload(t, idx)
			_, st, _, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: 40})
			if err != nil || st.Total != 2 {
				t.Errorf("changed note total=%d err=%v", st.Total, err)
			}
			mkBSLFile(t, dir, route, other)
			mustReload(t, idx)
			_, st, _, err = idx.SearchWithSelection(SearchParams{Query: q, Limit: 40})
			if err != nil || st.Total != 1 {
				t.Errorf("restored total=%d err=%v", st.Total, err)
			}
		})
	}
}
func TestWriteAdvicePair(t *testing.T) {
	const q = "Где сохраняют отчёт в карточку?"
	const note = "// Чтобы сохранить отчёт в поток, используйте Вывод.СохранитьОтчётВПоток."
	const id = "ОбщийМодуль.Вывод.Модуль"
	target := splitLines(saveRecord)
	other := splitLines(saveStream + "\n" + note)
	a, ab := AnalyzeMethods(t.Context(), q, target)
	b, bb := AnalyzeMethods(t.Context(), q, other)
	if len(a) != 1 || len(b) != 1 {
		t.Fatal(a, b)
	}
	if !a[0].QuestionProof() || !a[0].Confirmed || !b[0].QuestionProof() || !b[0].Weak || b[0].Anchor != 3 || b[0].EndLine != 4 {
		t.Errorf("roles %v %v", a, b)
	}
	if !MethodRemovalVeto(t.Context(), q, a[0].Name, target, b[0].Name, other) {
		t.Error("allowed advice without resolved ID")
	}
	for _, otherID := range []string{id, "ОбщийМодуль.Сводка.Модуль", "ext.Резерв." + id} {
		check := MethodCheck{Target: RankedMethod{Module: "ОбщийМодуль.Приём.Модуль"}, Candidate: RankedMethod{Module: otherID}, TargetName: a[0].Name, CandidateName: b[0].Name}
		veto := MethodRemovalVetoes(t.Context(), q, []MethodCheck{check}, map[string]*MethodBody{check.Target.Module: ab, otherID: bb})[0]
		if veto == (otherID == id) {
			t.Errorf("module %s veto %v", otherID, veto)
		}
	}
	// EqualFold can match a name that simple lowercasing misses.
	// The full module address is required independently of that check.
	other = splitLines(`Процедура СохранитьОтчётВПотокσ(Отчёт, Потокσ) Экспорт
    Отчёт.Записать(Потокσ);
КонецПроцедуры
// Чтобы сохранить отчёт в потокσ, используйте Отбор.СохранитьОтчётВПотокς.`)
	b, bb = AnalyzeMethods(t.Context(), q, other)
	if len(b) != 1 || !b[0].QuestionProof() || !b[0].Weak {
		t.Fatalf("missing write evidence: %v", b)
	}
	if !MethodRemovalVeto(t.Context(), q, a[0].Name, target, b[0].Name, other) {
		t.Error("allowed folded advice without ID")
	}
	check := MethodCheck{Target: RankedMethod{Module: "ОбщийМодуль.Приём.Модуль"}, Candidate: RankedMethod{Module: id}, TargetName: a[0].Name, CandidateName: b[0].Name}
	if !MethodRemovalVetoes(t.Context(), q, []MethodCheck{check}, map[string]*MethodBody{check.Target.Module: ab, id: bb})[0] {
		t.Error("allowed folded advice for another module")
	}

}

func TestWriteAdvicePosition(t *testing.T) {
	const note = "// Чтобы сохранить отчёт в поток, используйте Вывод.СохранитьОтчётВПоток."
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Приём/Ext/Module.bsl", saveRecord)
	mkBSLFile(t, dir, "CommonModules/Вывод/Ext/Module.bsl", strings.Replace(saveStream, "    // Сохранение отчёта в поток.\n", "", 1)+"\n\n"+note)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, k := range []int{1, 2, 40} {
		p := SearchParams{Query: "Покажи сохранение отчёта в карточку.", Limit: k}
		rows, st, _, err := idx.SearchWithSelection(p)
		if err != nil || st.Total != 2 || len(rows) != min(k, 2) || rows[0].Line != 4 || k > 1 && (rows[1].Line != 5 || !strings.Contains(rows[1].Context, "используйте")) {
			t.Errorf("k%d total %d rows %v err=%v", k, st.Total, rows, err)
		}
		rows, _, s, _, err := idx.SearchHybridWithSelection(p, false)
		votes := s.LexicalVotes(rows)
		if err != nil || len(votes) != 2 || votes[1].Match.Line != 5 || votes[1].ProposedRemoval || votes[1].Linked || votes[1].Method.StartLine != 0 || votes[1].Method.EndLine != 0 {
			t.Errorf("k%d votes %v err=%v", k, votes, err)
		}
	}
}
