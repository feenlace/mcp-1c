package dump

import (
	"slices"
	"strings"
	"testing"
)

func TestQuestionExtension(t *testing.T) {
	const partial = "Где продлевается срок доставки с учётом предельного срока?"
	const comparative = "Клиент попросил подержать груз подольше. Где учитывают просьбу, чтобы он не лежал дольше, чем разрешено?"
	const code = `Функция Обновить(Бланк, ЗапрошенныйСрок, ПредельныйСрок)
 Если Бланк.Статус <> "ВРаботе" Тогда
  Возврат Ложь;
 КонецЕсли;
 Итог = Мин(ЗапрошенныйСрок, ПредельныйСрок);
 Если Итог <= Бланк.СрокДоставки Тогда
  Возврат Ложь;
 КонецЕсли;
 Бланк.СрокДоставки = Итог;
 Возврат Истина;
КонецФункции`
	hold := strings.NewReplacer("СрокДоставки", "СрокУдержания", "ВРаботе", "ОжидаетПолучения").Replace(code)
	// Only one of the ten direct hits has a unique compound component.
	// Its ordinary hit and the verified operation can be in different methods.
	const unrelated = "Процедура Лишнее(Бланк, Предельного)\n ВидДоставки = Бланк;\n Бланк.СрокДоставки = Предельного;\nКонецПроцедуры\n// Срок доставки с учётом предельного срока\n"
	const separate = code + "\n// Срок доставки с учётом предельного срока\nПроцедура Метка()\n ВидПродлевается = 1;\nКонецПроцедуры"
	const common = "Функция Вид(Срок)\n МойСрок = Срок;\n Возврат МойСрок;\nКонецФункции"
	for _, tc := range []struct{ name, q, target, other string }{
		{"wide", partial, code + "\n// Срок", "Функция Вид(Срок)\n Возврат Срок;\nКонецФункции"},
		{"rare method", "Нам нужен новый бланк. " + partial, unrelated + code, common},
		{"unrelated component", "Нам нужен новый бланк. " + partial, separate, common},
		{"comparison rare", comparative, "Процедура Лишнее(Разрешено, Лежал)\n ВидДольше = Лежал;\n Разрешено.Просьбу = Лежал;\nКонецПроцедуры", "Функция Вид(Х)\n Возврат Не Х;\nКонецФункции"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", tc.target)
			for _, letter := range "ABCDEFGHI" {
				mkBSLFile(t, dir, "CommonModules/Вид"+string(letter)+"/Ext/Module.bsl", tc.other)
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, k := range []int{2, 40} {
				p := SearchParams{Query: tc.q, Limit: k}
				l, st, sel, _, err := idx.SearchHybridWithSelection(p, false)
				m, stats, _, e := idx.SearchWithSelection(p)
				if err != nil || e != nil || st.Total != 10 || stats.Total != 10 || len(l) != min(k, 10) || !slices.Equal(m, l) {
					t.Fatalf("total=%d length=%d err=%v %v", st.Total, len(l), err, e)
				}
				for _, v := range sel.LexicalVotes(l) {
					if sel.ProvesOperation(tc.q, v) && (v.Match.Module != "ОбщийМодуль.Маршруты.Модуль" || v.Match.Line != 9 && v.Match.Line != 14) {
						t.Errorf("unexpected proof %s line %d", v.Match.Module, v.Match.Line)
					}
				}
				if tc.q == partial {
					continue
				}
				b := AnalyzeOperation(t.Context(), tc.q, splitLines(tc.target))
				if tc.target == separate {
					// The separate component does not justify moving the
					// implementation ahead of other direct hits.
					a, ok := sel.TieOperation(tc.q, b, 1, 11)
					found := slices.ContainsFunc(sel.LexicalVotes(l), func(v LexicalVote) bool {
						return v.Match.Line == 9 && sel.ProvesOperation(tc.q, v)
					})
					if sel.methods.rareQuery != nil || k == 40 && !found || !ok || a != 9 {
						t.Errorf("unrelated component changed agreement k=%d proof=%t V=%d resolved=%t", k, found, a, ok)
					}
					continue
				}
				if sel.methods.rareQuery == nil || l[0].Line != 3 {
					t.Fatal("missing rare hit on original assignment")
				}
				if a, ok := sel.TieOperation(tc.q, b, 1, 4); !ok || a != 0 {
					t.Errorf("other method V=%d resolved=%t", a, ok)
				}
				if tc.target == unrelated+code {
					if a, ok := sel.TieOperation(tc.q, b, 6, 16); !ok || a != 14 {
						t.Errorf("valid method V=%d resolved=%t", a, ok)
					}
				}
			}
		})
	}
	t.Run("direct and supplemental", func(t *testing.T) {
		dir := t.TempDir()
		mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", hold+"\nФункция Вид(Данные)\n Возврат Не Данные.Готовы;\nКонецФункции")
		mkBSLFile(t, dir, "CommonModules/Замена/Ext/Module.bsl", hold)
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		l, st, sel, _, err := idx.SearchHybridWithSelection(SearchParams{Query: comparative, Limit: 2}, false)
		if err != nil || st.Total != 2 || len(l) != 2 || l[0].Module != "ОбщийМодуль.Маршруты.Модуль" || l[0].Line != 9 || l[0].LinesMatched != 2 {
			t.Errorf("direct=%v %v", l, err)
		}
		for _, v := range sel.LexicalVotes(l) {
			if !sel.ProvesOperation(comparative, v) {
				t.Errorf("lost %s", v.Match.Module)
			}
		}
	})
	for _, tc := range []struct {
		name, q, body string
		want          int
	}{
		{"partial", partial, code, 9},
		{"partial without mark", strings.TrimSuffix(partial, "?"), code, 9},
		{"opposite", partial, strings.Replace(code, "Мин(", "Макс(", 1), 0},
		{"other", partial, strings.ReplaceAll(code, "СрокДоставки", "СрокОплаты"), 0},
		{"comparison", comparative, hold, 9},
		{"comparison without mark", strings.TrimSuffix(comparative, "?"), hold, 9},
		{"min alias", comparative, strings.Replace(hold, "Мин(", "Min(", 1), 9},
		{"max alias", comparative, strings.Replace(hold, "Мин(", "Max(", 1), 0},
		{"other cap", strings.Replace(partial, "предельного срока", "предельного веса", 1), code, 0},
		{"other instruction", strings.Replace(comparative, "учитывают просьбу", "реализуют отмену заявки", 1), hold, 0},
		{"cancel", strings.Replace(comparative, "учитывают просьбу", "отменяют заявку", 1), hold, 0},
		{"comment", comparative, strings.Replace(hold, "Статус", "Комментарий", 1), 0},
		{"unspecified wait", comparative, strings.Replace(hold, "ОжидаетПолучения", "ОжидаетОплаты", 1), 9},
		{"reordered", "Где продлевается срок удержания бланка, ожидающего получения с учётом предельного срока?", strings.Replace(hold, "ОжидаетПолучения", "ОжидаетОплаты", 1), 0},
		{"specific wait", "Где продлевается срок удержания ожидающего получения бланка с учётом предельного срока?", hold, 9},
		{"wrong wait", "Где продлевается срок удержания ожидающего получения бланка с учётом предельного срока?", strings.Replace(hold, "ОжидаетПолучения", "ОжидаетОплаты", 1), 0},
		{"explicit guard", strings.Replace(partial, "доставки", "доставки ожидающего получения бланка", 1), code, 0},
		{"payment", comparative, strings.ReplaceAll(hold, "СрокУдержания", "СрокОплаты"), 0},
		{"no wait", comparative, strings.Replace(hold, "ОжидаетПолучения", "Завершено", 1), 0},
		{"wrong direction", comparative, strings.Replace(hold, "<=", ">=", 1), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := AnalyzeOperation(t.Context(), tc.q, splitLines(tc.body))
			if got := b.SemanticOperation(1, 11); got != tc.want {
				t.Errorf("semantic proof %d want %d", got, tc.want)
			}
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", tc.body)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			p := SearchParams{Query: tc.q, Limit: 1}
			rows, st, _, err := idx.SearchWithSelection(p)
			if err != nil || tc.want != 0 && (st.Total != 1 || rows[0].Line != tc.want) {
				t.Errorf("smart %+v %v", rows, err)
			}
			l, _, sel, _, err := idx.SearchHybridWithSelection(p, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(l) > 0 && sel.ProvesOperation(tc.q, sel.LexicalVotes(l)[0]) != (tc.want != 0) {
				t.Error("wrong proof", l)
			}
		})
	}
}

func TestQuestionOnlyCondition(t *testing.T) {
	const noise = "Функция Вид(Данные)\n Если Данные.Готовы Тогда\n  Возврат Истина;\n КонецЕсли;\nКонецФункции\n"
	for _, tc := range []struct {
		name, code string
		want       int
	}{
		{"syntax", noise, 0},
		{"mention", strings.Replace(noise, "Готовы", "ГотовыКПродаже", 1), 1},
		{"advice", "// Если нет товара, отмените продажу.\n" + noise, 1},
		{"call", strings.Replace(noise, "Истина", "СообщитьКлиенту(Данные)", 1), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", tc.code)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, q := range []string{"Если товар закончился, где отменяют продажу?", "Где отменяют продажу, даже если товар закончился?"} {
				p := SearchParams{Query: q, Limit: 1}
				rows, st, _, err := idx.SearchWithSelection(p)
				l, ls, _, _, e := idx.SearchHybridWithSelection(p, false)
				if err != nil || e != nil || st.Total != tc.want || ls.Total != tc.want || len(rows) != tc.want || len(l) != tc.want {
					t.Errorf("%s smart %d L %d", q, st.Total, ls.Total)
				}
			}
		})
	}
}

func TestQuestionModuleDeclaration(t *testing.T) {
	dir := t.TempDir()
	const body = "Процедура ПечатьАкта()\nКонецПроцедуры\nПроцедура ВыбратьМаршрут() Экспорт\nКонецПроцедуры\n"
	mkBSLFile(t, dir, "CommonModules/ДоступныеРейсы/Ext/Module.bsl", body)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	const relative = "Где определена ДоступныеРейсы.ВыбратьМаршрут, которая печатает билет для пассажира?"
	for _, q := range []string{
		"Где объявлен метод ДоступныеРейсы.ВыбратьМаршрут? Где отменяют продажу?",
		"Где объявлен метод ДругиеРейсы.ВыбратьМаршрут?",
		"ДоступныеРейсы.ВыбратьМаршрут",
		relative + " Где проверяют билет?",
		strings.TrimSuffix(relative, "?") + ". Где проверяют билет",
		strings.Replace(relative, "ДоступныеРейсы", "ИныеРейсы", 1),
		strings.Replace(relative, "ВыбратьМаршрут", "ВыбратьВагон", 1),
	} {
		ms, st, _, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: 1})
		if err != nil || len(ms) != 0 || st.Total != 0 {
			t.Errorf("%s unexpected %v", q, ms)
		}
	}
	for _, q := range []string{relative, strings.TrimSuffix(relative, "?"), "Где определён метод «ВыбратьМаршрут» общего модуля «ДоступныеРейсы»", "Где определён метод «ВыбратьМаршрут» общего модуля «ДоступныеРейсы»?", "Где объявлен метод ДоступныеРейсы.ВыбратьМаршрут?"} {
		p := SearchParams{Query: q, Limit: 1}
		rows, st, _, err := idx.SearchWithSelection(p)
		l, ls, sel, _, e := idx.SearchHybridWithSelection(p, false)
		if err != nil || e != nil || st.Total != 1 || ls.Total != 1 || len(rows) != 1 || len(l) != 1 || rows[0].Line != 3 || rows[0] != l[0] || rows[0].LinesMatched != 1 || !strings.Contains(rows[0].Context, "ВыбратьМаршрут") {
			t.Fatalf("%s %#v %#v", q, rows, l)
		}
		if sel.ProvesOperation(q, sel.LexicalVotes(l)[0]) {
			t.Error("declaration does not prove execution")
		}
	}
}

func TestQuestionConditionalWrite(t *testing.T) {
	const query = "Где заслонку переводят в положение «Закрыта», если температура не выше порога нагрева?"
	const body = `Функция Закрыть(Заслонка, Температура, ПорогНагрева)
 Если Температура > ПорогНагрева Или Заслонка.Положение = "Закрыта" Тогда
  Возврат Ложь;
 КонецЕсли;
 Заслонка.Положение = "Закрыта";
 Возврат Истина;
КонецФункции`
	for _, tc := range []struct {
		q, code string
		want    int
	}{
		{query, body, 5},
		{query, strings.Replace(body, " > ", " >= ", 1), 0},
		{query, strings.Replace(body, " > ", " <= ", 1), 0},
		{query, strings.ReplaceAll(body, "Положение", "Комментарий"), 0},
		{strings.Replace(query, "не выше", "выше", 1), body, 0},
		{strings.Replace(query, "переводят", "проверяют", 1), body, 0},
	} {
		if got := AnalyzeOperation(t.Context(), tc.q, splitLines(tc.code)).SemanticOperation(1, 7); got != tc.want {
			t.Errorf("%s anchor=%d want %d", tc.q, got, tc.want)
		}
	}
}

const overlapQuestion = "Где при наложении устанавливают начало следующей смены по концу предыдущей, сохраняя конец следующей?"
const overlapCode = `Функция Граница(ПредыдущаяСмена, СледующаяСмена)
 Если ПредыдущаяСмена.Конец <= СледующаяСмена.Начало
 Или ПредыдущаяСмена.Конец >= СледующаяСмена.Конец Тогда
  Возврат Ложь;
 КонецЕсли;
 СледующаяСмена.Начало = ПредыдущаяСмена.Конец;
 Возврат Истина;
КонецФункции`

func TestQuestionOverlap(t *testing.T) {
	const earlier = "Какие методы устраняют наложение смен, устанавливая конец предыдущей смены по началу следующей?"
	const later, body = overlapQuestion, overlapCode
	const a = "Две смены пересеклись. Нужно оставить время окончания второй смены."
	const b = "Где сдвигают только появление второй смены?"
	for _, tc := range []struct {
		q, code string
		want    int
	}{
		{earlier, body, 0}, {later, body, 6},
		{"Где отменяют заказ. " + strings.TrimSuffix(later, "?"), body, 0},
		{strings.TrimSuffix(later, "?"), body, 6},
		{strings.Replace(later, "Где при", "Где в модуле КалендарьОкон при", 1), body, 0},
		{strings.Replace(later, "Где при", "Где в Календарь.Окна при", 1), body, 0},
		{strings.Replace(later, "смены", "страницы", 1), body, 0},
		{later, strings.ReplaceAll(body, "Смена", "Страница"), 0},
		{strings.Replace(a, "оставить", "изменить", 1) + " Начало оставить. " + b, body, 0},
		{a + " " + b, strings.ReplaceAll(body, "Смена", "Страница"), 0},
		{a + " " + b, body, 6}, {b + " " + a, body, 6},
		{later, strings.Replace(body, "<=", ">=", 1), 0},
		{later, strings.Replace(body, "Возврат Истина;", "СледующаяСмена.Конец = ПредыдущаяСмена.Конец;", 1), 0},
		{later, strings.Replace(body, "Возврат Истина;", "Обновить(СледующаяСмена);", 1), 0},
		{strings.Replace(later, "следующей", "предыдущей", 1), body, 0},
		{strings.Replace(b, "второй", "первой", 1) + " " + a, body, 0},
	} {
		if got := AnalyzeOperation(t.Context(), tc.q, splitLines(tc.code)).SemanticOperation(1, 8); got != tc.want {
			t.Errorf("%s anchor=%d want %d", tc.q, got, tc.want)
		}
	}
}

func TestQuestionFrame(t *testing.T) {
	for _, mark := range []string{"", "?"} {
		for _, tc := range []struct{ query, prep string }{
			{"На стойке приёмки мастер сверил номер. Какая процедура отмечает получение детали", "на"},
			{"Мастер сверил номер на стойке приёмки. Какая процедура отмечает получение детали", "на"},
			{"Где при наложении устанавливают начало следующей смены по концу предыдущей, сохраняя конец следующей", "при"},
			{"Где продлевается срок доставки с учётом предельного срока", "с"},
		} {
			ok, words := QuestionFrame(tc.query + mark)
			if !ok || !slices.Contains(words, tc.prep) {
				t.Errorf("missing preposition in %q: %v", tc.query+mark, words)
			}
		}
		for _, q := range []string{
			"Где при", "Модуль.ЗаписатьНаСклад", "Где вводят оператор на при выборе строки",
			"НаСкладе мастер сверил номер. Какая процедура отмечает получение детали",
			"Какая процедура меняет поле НаСкладе", "Какая процедура ищет «на» в тексте",
			"Какая процедура ставит штамп на заявку или отменяет заказ",
			"Где продлевается срок доставки. Где отменяют заявку",
			"Где отменяют заказ. Где при наложении устанавливают начало следующей смены по концу предыдущей, сохраняя конец следующей",
			"Где при закрытии вызывают Маршрут.Отменить(Заказ)",
		} {
			if ok, words := QuestionFrame(q + mark); ok || len(words) != 0 {
				t.Errorf("unexpected frame %q: %v", q+mark, words)
			}
		}
	}
}

func TestQuestionServiceVote(t *testing.T) {
	const query = "Какая процедура отмечает получение детали на стойке?"
	const name = "СводкаНаУтро"
	const head = "Функция " + name + "(Количество, Предел) Экспорт\n"
	const body = " Возврат Количество <= Предел;\nКонецФункции"
	const path = "CommonModules/Документы/Ext/Module.bsl"
	const id = "ОбщийМодуль.Документы.Модуль"
	for _, tc := range []struct{ label, before, code, ref string }{
		{"service", "", body, ""},
		{"plain", "&НаСервере\n", body, ""},
		{"annotation", "&НаСервере // Отметьте получение детали на стойке\n", body, ""},
		{"separated", "&Вместо(\"ОтметитьПолучениеДетали\")\n\n", body, ""},
		{"continued", "&Вместо(\n \"ОтметитьПолучениеДетали\")\n", body, ""},
		{"between", "&НаСервере\n// Отметьте получение детали на стойке\n", body, ""},
		{"multiple", "Процедура Пуск()\n Получить();\nКонецПроцедуры\n\n&НаСервере\n&Клиент\n\n", body, ""},
		{"override", "&Вместо(\"ОтметитьПолучениеДетали\")\n", body, ""},
		{"quoted", "&Атрибут(\"https://пример\")\n", body, ""},
		{"overlap", "", overlapCode, ""},
		{"field", "", strings.Replace(body, "Количество", "Количество.На", 1), ""},
		{"comment", "// Отметьте получение детали на стойке\n&НаСервере\n", body, ""},
		{"advice", "", strings.Replace(body, ";", "; // Передайте деталь", 1), ""},
		{"call", "", strings.Replace(body, "Количество", "Пункт.Получить(Количество)", 1), ""},
		{"handler", "", " ДобавитьОбработчик Источник.Поступление, ЭтотОбъект.ИзменитьПризнак;\n" + body, ""},
		{"handler alias", "", " AddHandler Source.Receipt, ThisObject.UpdateField;\n" + body, ""},
		{"dynamic", "", " Выполнить Текст;\n" + body, ""},
		{"local", "", body + "\nПроцедура Пуск()\n СводкаНаУтро(1,2);\nКонецПроцедуры", ""},
		{"external", "", body, "Документы.СводкаНаУтро(1,2);"},
		{"unknown", "", body, "Х = 1.25;"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			d := t.TempDir()
			query, name, text := query, name, tc.before+head+tc.code
			if tc.label == "overlap" {
				query, name = overlapQuestion, "СдвигПриПересечении"
				text = strings.Replace(tc.code, "Граница", name, 1)
			}
			mkBSLFile(t, d, path, text)
			if tc.ref != "" {
				mkBSLFile(t, d, "CommonModules/Приём/Ext/Module.bsl", "Процедура Пуск()\n "+tc.ref+"\nКонецПроцедуры")
			}
			idx := newReadOnlyGenIndex(t, d, t.TempDir())
			ids := idx.ModuleNames()
			slices.Sort(ids)
			scope := idx.BindLiteralScope(ids)
			var s SearchSelection
			raw, _ := idx.GetContent(id)
			if raw != text {
				t.Fatal("candidate")
			}
			key := rankedSourceDigest(raw)
			src := []RankedMethod{{Module: id, Source: &key}}
			b := AnalyzeOperation(t.Context(), query, splitLines(raw))
			m := b.layout.uniqueNamedMethod(name)
			if tc.label == "overlap" && b.SemanticOperation(m.start, m.end) != 6 {
				t.Fatal("missing operation")
			}
			if b.leadingComment(m) != (tc.label == "annotation" || tc.label == "comment" || tc.label == "between") {
				t.Error("advice")
			}
			c := MethodCheck{CandidateName: name, Candidate: RankedMethod{Module: id, StartLine: m.start, EndLine: m.end, Source: &key}}
			confirm := func() *MethodRole {
				role, err := scope.ConfirmOperation(t.Context(), s, idx.gensig, query, c, map[string]*MethodBody{id: b}, src)
				if err != nil {
					t.Fatal(err)
				}
				return role
			}
			role := confirm()
			if (role != nil) != (tc.label == "service" || tc.label == "plain" || tc.label == "multiple") {
				t.Fatal("unexpected authorization", role != nil)
			}
			if role == nil {
				return
			}
			check := func(want error) {
				t.Helper()
				ok, v, err := idx.CheckScopedMethodVotes(t.Context(), s, scope.WithMethodSources(idx.gensig, src, role), idx.gensig, query, src, map[string][32]byte{id: key}, []MethodCheck{c}, nil, role)
				if err != want || ok != (want == nil) || ok && (len(v) != 1 || !v[0].Allowed || v[0].LexicalVote != nil) {
					t.Fatal("late consent", ok, v, err)
				}
			}
			check(nil)
			for _, next := range []string{text + "\n", text} {
				mkBSLFile(t, d, path, next)
				if raw, _ := idx.GetContent(id); raw != next {
					t.Fatal("refresh")
				}
				check(ErrDumpSourceChanged)
			}
			role = confirm()
			check(nil)
		})
	}
}

func TestQuestionSelectionFocus(t *testing.T) {
	const q = "Каким способом по шифру клиента и устройству, на котором её приняли, выбрать нужную поставку среди операций из журнала?"
	const body = `Функция ПодобратьПартию(ПозицииЖурнала, Серия, Пункт) Экспорт
    Для Каждого ЗаписьЖурнала Из ПозицииЖурнала Цикл
        Если ЗаписьЖурнала.Пункт = Пункт
            И ЗаписьЖурнала.Серия = Серия
            И ЗаписьЖурнала.ВидОперации = "Поставка" Тогда
            Возврат ЗаписьЖурнала;
        КонецЕсли;
    КонецЦикла;
    Возврат Неопределено;
КонецФункции

Процедура ЗакрытьПросроченныеСсылки(СсылкиНаПоставку, Момент) Экспорт
    Для Каждого СсылкаНаПоставку Из СсылкиНаПоставку Цикл
        Если СсылкаНаПоставку.СрокДействия > Момент Тогда
            Продолжить;
        КонецЕсли;
        СсылкаНаПоставку.Состояние = "Закрыта";
    КонецЦикла;
КонецПроцедуры`
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", body)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, tc := range []struct {
		question string
		focus    bool
	}{
		{q, true},
		{strings.TrimSuffix(q, "?"), true},
		{strings.Replace(q, "нужную поставку", "отмену поставки", 1), false},
		{strings.Replace(q, "нужную поставку", "номер поставки", 1), false},
		{strings.Replace(q, "поставку среди", "оплату по поставке среди", 1), false},
		{"Каким способом по шифру клиента отменить платёж и выбрать нужную поставку среди операций из журнала?", false},
	} {
		p := SearchParams{Query: tc.question, Limit: 1}
		m, st, _, err := idx.SearchWithSelection(p)
		l, ls, sel, _, lerr := idx.SearchHybridWithSelection(p, false)
		if err != nil || lerr != nil || st.Total != 1 || ls != st || len(m) != 1 || !slices.Equal(l, m) || (m[0].Line == 5) != tc.focus {
			t.Errorf("%s: focus=%t rows=%v errors=%v %v", tc.question, tc.focus, m, err, lerr)
			continue
		}
		if votes := sel.LexicalVotes(l); len(votes) != 1 || sel.ProvesOperation(tc.question, votes[0]) {
			t.Error("a lexical focus does not establish both criteria")
		}
	}
}

func TestQuestionLoopPreposition(t *testing.T) {
	const q = "Где резерв переносится из текущего отсека в другой свободный отсек того же склада?"
	const loop = "Функция Вид(Данные) Экспорт\n Для Каждого Запись Из Данные Цикл\n  Возврат Запись.Код;\n КонецЦикла;\nКонецФункции"
	const copyFields = "\nФункция Карточка(Деталь) Экспорт\n Возврат Новый Структура(\"Код,Сумма\", Деталь.Код, Деталь.Сумма);\nКонецФункции"
	for _, tc := range []struct {
		name, question, code, caller string
		want                         int
	}{
		{"loop and projection", q, loop + copyFields, "", 0},
		{"prefix", "Код клиента проверен. " + q, strings.Replace(loop, "Запись.Код", "Запись.КодКлиента", 1), "", 1},
		{"possible stem", q, strings.ReplaceAll(loop, "Данные", "Резервы"), "", 1},
		{"qualified", q, strings.Replace(loop, "Запись.Код", "Запись.Из", 1), "", 1},
		{"advice", q, loop + "\n// Обратитесь к диспетчеру", "", 1},
		{"incoming", q, loop + copyFields, "Функция Прочитать(П)\n Возврат Группа.Карточка(П);\nКонецФункции", 1},
		{"outgoing", q, strings.Replace(loop, "Запись.Код", "Справка.Номер(Запись)", 1), "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Группа/Ext/Module.bsl", tc.code)
			if tc.caller != "" {
				mkBSLFile(t, dir, "CommonModules/Сосед/Ext/Module.bsl", tc.caller)
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			p := SearchParams{Query: tc.question, Limit: 1}
			m, st, _, err := idx.SearchWithSelection(p)
			l, ls, sel, _, lerr := idx.SearchHybridWithSelection(p, false)
			if err != nil || lerr != nil || st.Total != tc.want || ls != st || len(m) != tc.want || !slices.Equal(l, m) || len(sel.LexicalVotes(l)) != tc.want {
				t.Fatalf("total=%d/%d want=%d errors=%v %v", st.Total, ls.Total, tc.want, err, lerr)
			}
			if tc.want == 0 {
				if err := idx.IndexDocWithMeta("ОбщийМодуль.Группа.Модуль", tc.code, "ОбщийМодуль", "Модуль"); err != nil {
					t.Fatal(err)
				}
				if _, err := idx.CheckMethodVotes(t.Context(), sel, idx.gensig, tc.question, nil, nil); err != ErrDumpSourceChanged {
					t.Errorf("hidden loop revision: %v", err)
				}
			}
		})
	}
}
