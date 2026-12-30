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
