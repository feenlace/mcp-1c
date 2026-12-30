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
