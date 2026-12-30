package dump

import (
	"crypto/sha256"
	"slices"
	"strings"
	"testing"
)

func TestSupplementalMethodForms(t *testing.T) {
	for _, tc := range []struct {
		name, word, component, body string
		want                        bool
	}{
		{"alternating", "марок", "Марку", "Строка(От) + \"/\" + Строка(До)", true},
		{"otherNoun", "досок", "Доски", "Строка(От) + \"/\" + Строка(До)", true},
		{"unused", "марок", "Марку", "Строка(От)", false},
		{"repeated", "марок", "Марку", "Строка(От) + Строка(От)", false},
		{"truncated", "маро", "Марку", "Строка(От) + Строка(До)", false},
		{"unrelated", "листок", "Лист", "Строка(От) + Строка(До)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			name := "Подобрать" + tc.component + "ПоИнтервалу"
			body := "Функция " + name + "(От, До) Экспорт\n Возврат " + tc.body + ";\nКонецФункции\n"
			mkBSLFile(t, dir, "CommonModules/Маршрут/Ext/Module.bsl", body)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			q := "границы интервала для " + tc.word
			for _, k := range []int{1, 2, 40} {
				m, st, err := idx.SearchWithStats(SearchParams{Query: q, Limit: k})
				if err != nil || st.Total != len(m) || (len(m) == 1) != tc.want || len(m) > 0 && (m[0].Line != 1 || !strings.Contains(m[0].Context, name)) {
					t.Fatal(st, err)
				}
			}
		})
	}
}

func TestMethodSupport(t *testing.T) {
	const name = "ВывестиСтрокуПоКлючу"
	target := "Функция " + name + "(Ключ) Экспорт\n Возврат Строка(Ключ);\nКонецФункции"
	for _, tc := range []struct {
		q, body string
		weak    bool
	}{
		{name, target, false},
		{"ВывестиСтрокуПоИнтервалу", target, true},
		{"сопоставить высоту", "Функция Контроль(А,Б)\n// Сопоставить по заявке\n Возврат А.Высота = Б.Высота;\nКонецФункции", false},
	} {
		found := AssessMethods(t.Context(), tc.q, strings.Split(tc.body, "\n"))
		if len(found) != 1 || found[0].Weak != tc.weak || !tc.weak && found[0].Strength == 0 {
			t.Errorf("%s: %+v", tc.q, found)
		}
	}
}

func TestScopedMethodVotes(t *testing.T) {
	const (
		query = "ВывестиСтрокуПоКлючу"
		other = "ВывестиСтрокуПоИнтервалу"
		a     = "ОбщийМодуль.Реестр.Модуль"
		b     = "ext.Склад.ОбщийМодуль.Отбор.Модуль"
	)
	target := "Функция " + query + "(Ключ) Экспорт\n Возврат Строка(Ключ);\nКонецФункции"
	alternative := "Функция " + other + "(От,До) Экспорт\n Возврат Строка(От) + \"/\" + Строка(До);\nКонецФункции"
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Реестр/Ext/Module.bsl", target)
	mkBSLFile(t, dir, "Расширения/Склад/CommonModules/Отбор/Ext/Module.bsl", alternative)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	ids := idx.ModuleNames()
	slices.Sort(ids)
	scope := idx.BindLiteralScope(ids)
	keys := map[string][32]byte{}
	proofs := map[string][]MethodEvidence{}
	var sources []RankedMethod
	for _, id := range ids {
		text, ok := idx.GetContent(id)
		if !ok {
			t.Fatal(id)
		}
		key := sha256.Sum256([]byte(text))
		keys[id] = key
		proofs[id] = AssessMethods(t.Context(), query, strings.Split(text, "\n"))
		sources = append(sources, RankedMethod{Module: id, Source: &key, StartLine: 1, EndLine: 3})
	}
	if sources[0].Module != b || sources[1].Module != a {
		t.Fatal("ids")
	}
	checks := []MethodCheck{{Target: sources[1], Candidate: sources[0], TargetName: query, CandidateName: other}}
	verify := func(binding *LiteralScope, src []RankedMethod, requested []MethodCheck, want bool) {
		t.Helper()
		ok, v, err := idx.CheckScopedMethodVotes(t.Context(), SearchSelection{}, binding, idx.gensig, query, src, keys, requested, proofs)
		if err != nil || ok != want || ok && (len(v) != len(requested) || len(v) > 0 && !v[0].Allowed) {
			t.Fatalf("ok=%v v=%v err=%v proofs=%+v", ok, v, err, proofs)
		}
	}
	verify(scope, sources, nil, true)
	verify(scope, sources, checks, true)
	verify(nil, sources, checks, false)
	verify(scope, sources[:1], nil, false)
	checks[0].Candidate.EndLine++
	verify(scope, sources, checks, false)
	delete(keys, b)
	verify(scope, sources, nil, false)
}

func TestComparisonOperation(t *testing.T) {
	for _, tc := range []struct {
		name, expr string
		good       bool
	}{
		{"both", "Результат = А.Высота = Б.Высота;\nВозврат Результат;", true},
		{"left", "Первая = А.Высота;\nВозврат Первая = Б.Высота;", true},
		{"component", "Возврат А.ВысотаПалеты = Б.ВысотаПалеты;", true},
		{"temporaryComponent", "Первая = А.ВысотаПалеты;\nВозврат Первая = Б.ВысотаПалеты;", true},
		{"differentComponent", "Возврат А.ШиринаПалеты = Б.ШиринаПалеты;", false},
		{"other", "Возврат А.Ширина = Б.Ширина;", false},
		{"overwrite", "Первая = А.Высота;\nПервая = А.Ширина;\nВозврат Первая = Б.Высота;", false},
		{"branch", "Если А.Высота = Б.Высота Тогда\nВозврат Ложь;\nКонецЕсли;\nВозврат Истина;", false},
		{"sameOwner", "Возврат А.Высота = А.Высота;", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "Функция Вид(А,Б) Экспорт\n// Сопоставить при вводе\n// Записаны А.Высота, Б.Высота\n" + tc.expr + "\nКонецФункции"
			ms := AssessMethods(t.Context(), "сопоставить высоту", strings.Split(body, "\n"))
			if len(ms) != 1 || ms[0].Confirmed != tc.good || tc.good && ms[0].Anchor != 2 {
				t.Fatal(ms)
			}
		})
	}
}

func TestComparisonWindow(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		total       int
	}{
		{"sameName", "", 2},
		{"hint", "\n// Обязательно сравнить высоту.\n", 3},
		{"external", "", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for i := 0; i < 8; i++ {
				field := "Ширина"
				if i > 5 {
					field = "Высота"
				}
				name := "Проверка" + string(rune('А'+i))
				if i > 2 {
					name = "Контроль"
				}
				body := "Функция " + name + "(Факт, План) Экспорт\n// Сопоставить при вводе.\n"
				if i > 2 {
					body += "// Записаны Факт.Высота, План.Высота.\n"
				}
				body += "Значение = Факт." + field + ";\nВозврат Значение = План." + field + ";\nКонецФункции\n"
				if i == 0 {
					body += tc.extra
				}
				mkBSLFile(t, dir, "CommonModules/Вариант"+string(rune('А'+i))+"/Ext/Module.bsl", body)
			}
			if tc.name == "external" {
				mkBSLFile(t, dir, "CommonModules/Вызов/Ext/Module.bsl", "Проверить = ВариантД.Контроль(Поле, Данные);")
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, k := range []int{1, 2, 40} {
				p := SearchParams{Query: "сопоставить высоту", Limit: k}
				rows, st, sel, err := idx.SearchWithSelection(p)
				if err != nil || st.Total != tc.total || len(rows) != min(k, tc.total) || len(sel.LexicalVerificationMatches(rows)) != 8 {
					t.Fatalf("k=%d %v total=%d actual=%d checks=%d", k, err, st.Total, len(rows), len(sel.LexicalVerificationMatches(rows)))
				}
				for _, m := range rows[:min(k, 2)] {
					if m.Line != 2 || !strings.Contains(m.Context, "Сопоставить") || !strings.Contains(m.Module, "ВариантЖ") && !strings.Contains(m.Module, "ВариантЗ") {
						t.Fatal(m)
					}
				}
				l, stats, s, _, err := idx.SearchHybridWithSelection(p, false)
				if err != nil || stats.Total != 8 || len(l) != min(k, 8) || len(s.LexicalVotes(l)) != 8 {
					t.Fatal(err, stats)
				}
				drops := 0
				for _, v := range s.LexicalVotes(l) {
					if v.ProposedRemoval {
						if v.Protected || v.Linked || v.Method.Source == nil || v.Method.StartLine == 0 {
							t.Fatal(v)
						}
						drops++
					}
				}
				if drops != 8-tc.total {
					t.Fatal(drops)
				}
			}
		})
	}
}

func TestComparisonSeparateAccessor(t *testing.T) {
	const helper = "\nФункция МассаБрутто(Данные)\nВозврат Данные.МассаТары;\nКонецФункции"
	const leader = "Функция Контроль(А,Б)\n// Сопоставить при вводе\nВозврат А.Высота = Б.Высота;\nКонецФункции"
	const other = "Функция ПроверитьМасса(А,Б)\n// Сопоставить при вводе\nВозврат А.Масса = Б.Масса;\nКонецФункции"
	for _, tc := range []struct {
		id, extra string
		veto      bool
	}{
		{"same", helper, false},
		{"hint", helper + "\n// Сравнить массу", true},
		{"call", strings.Replace(helper, "Данные.МассаТары", "ПроверитьМасса(Данные, Образец)", 1), true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			if got := MethodRemovalVeto(t.Context(), "сопоставить высоту", "Контроль", strings.Split(leader+tc.extra, "\n"), "ПроверитьМасса", strings.Split(other+helper, "\n")); got != tc.veto {
				t.Fatal(got)
			}
		})
	}
}

func TestCalculationSupport(t *testing.T) {
	const query = "свободный запас палеты после приемки груза"
	for _, tc := range []struct {
		id, extra, val string
		good           bool
	}{
		{"partial", "", "СвободныйЗапас", true},
		{"overwritten", "СвободныйЗапас = 0;\n", "СвободныйЗапас", false},
		{"other", "", "Вместимость", false},
		{"branch", "Если Истина Тогда\n", "СвободныйЗапас", false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			body := "Функция Объем(Вид) Экспорт\nСвободныйЗапас = Макс(0, Вид.Количество - Вид.Резерв);\n" + tc.extra + "Возврат Цел(" + tc.val + " / Вид.КратностьПалеты);\nКонецФункции"
			ev := AssessMethods(t.Context(), query, strings.Split(body, "\n"))
			if len(ev) != 1 || ev[0].Confirmed != tc.good || tc.good && (ev[0].Anchor != 3 || ev[0].Concepts != 3) {
				t.Error(ev)
			}
		})
	}
}

func TestMethodAdmission(t *testing.T) {
	for _, tc := range []struct {
		q, body string
		ok      bool
	}{
		{"лист номер", "Функция НайтиЛистПоНомеру(Номер)\nВозврат Строка(Номер);\nКонецФункции", true},
		{"лист номер", "Функция НайтиЛистПоНомеру(Номер)\nВозврат 0;\nКонецФункции", false},
		{"северный причал", "Функция НайтиПорт()\nВозврат \"северный причал \";\nКонецФункции", true},
		{"северный причал", "Функция НайтиПорт()\n// северный причал\nВозврат 0;\nКонецФункции", false},
	} {
		ev := AssessMethods(t.Context(), tc.q, strings.Split(tc.body, "\n"))
		if len(ev) != 1 || ev[0].Confirmed != tc.ok {
			t.Error(tc.q, ev)
		}
	}
}

func TestExplicitMethodLiteral(t *testing.T) {
	for _, tc := range []struct {
		q, line string
		good    bool
	}{
		{"`глубина`", "Возврат \"мерная `глубина` ямы\";", true},
		{"\"глубина\"", "Возврат \"глубина ямы\";", true},
		{"\"глубина\"", "Возврат \"глубинаОкеана\";", false},
		{"`глубина`", "// `глубина`", false},
		{"`глубина`", "Возврат Глубина;", false},
	} {
		ev := AssessMethods(t.Context(), tc.q, []string{"Функция Вид()", tc.line, "КонецФункции"})
		if (len(ev) > 0 && ev[0].Confirmed) != tc.good {
			t.Error(tc.q, tc.line, ev)
		}
	}
}
func TestQuestionMarkLine(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Простой/Ext/Module.bsl", "Функция Сапфир() Экспорт\nВозврат 0;\nКонецФункции")
	mkBSLFile(t, dir, "CommonModules/Цвет/Ext/Module.bsl", "Функция Сапфир(Цвет) Экспорт\nВозврат Цвет;\nКонецФункции")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, q := range []string{"Сапфир?", "Сапфир()", "Сапфир"} {
		rows, st, _, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: 40})
		if err != nil || st.Total != 2 || len(rows) != 2 {
			t.Fatal(err, st)
		}
		for _, m := range rows {
			want := 1
			if q == "Сапфир()" && strings.Contains(m.Module, "Цвет") {
				want = 0
			}
			if m.Line != want || want > 0 && !strings.Contains(m.Context, "Сапфир") || want == 0 && m.Context != "" {
				t.Error(q, m.Module, m.Line)
			}
		}
	}
}

func TestSupplementalSources(t *testing.T) {
	dir := t.TempDir()
	const first = "Функция ПодобратьМаркуПоИнтервалу(От, До) Экспорт\nВозврат Строка(От) + Строка(До);\nКонецФункции"
	mkBSLFile(t, dir, "CommonModules/Биржа/Ext/Module.bsl", first)
	mkBSLFile(t, dir, "CommonModules/Журнал/Ext/Module.bsl", strings.Replace(first, "Строка(До)", "Строка(От)", 1))
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	l, stats, s, _, err := idx.SearchHybridWithSelection(SearchParams{Query: "границы интервала для марок", Limit: 1}, false)
	if err != nil || stats.Total != 1 || len(l) != 1 || !strings.Contains(l[0].Module, "Биржа") {
		t.Fatal(stats, err)
	}
	checked := s.LexicalVerificationMatches(l)
	if len(checked) != 2 || !strings.Contains(checked[1].Module, "Журнал") || checked[1].Line != 0 || checked[1].Context != "" {
		t.Fatal(checked)
	}
}
func TestBatchMethodVetoes(t *testing.T) {
	const q = "сопоставить высоту"
	const same = "Функция Вид(А,Б) Экспорт\n// Сопоставить при вводе\nВозврат А.Высота = Б.Высота;\nКонецФункции"
	other := strings.ReplaceAll(same, "Высота", "Ширина")
	texts := map[string]string{"target": same, "different": other, "self": other + "\n// Вызвать Вид", "hint": other + "\n// Сравнить высоту"}
	bodies := map[string]*MethodBody{}
	for id, text := range texts {
		_, bodies[id] = AnalyzeMethods(t.Context(), q, splitLines(text))
	}
	var checks []MethodCheck
	for _, id := range []string{"different", "self", "hint", "missing"} {
		checks = append(checks, MethodCheck{Target: RankedMethod{Module: "target"}, Candidate: RankedMethod{Module: id}, TargetName: "Вид", CandidateName: "Вид"})
	}
	got := MethodRemovalVetoes(t.Context(), q, checks, bodies)
	if !slices.Equal(got, []bool{false, true, true, true}) {
		t.Fatal(got)
	}
	for i, c := range checks {
		want := MethodRemovalVeto(t.Context(), q, "Вид", splitLines(same), "Вид", splitLines(texts[c.Candidate.Module]))
		if got[i] != want {
			t.Fatal(i, got, want)
		}
	}
	if !MethodRemovalVetoes(t.Context(), "сопоставить ширину", checks, bodies)[0] {
		t.Fatal("different query")
	}
}

func TestLivePluralOwner(t *testing.T) {
	dir := t.TempDir()
	const id = "ext.Реестр.ОбщийМодуль.Отбор.Модуль"
	const source = "Функция ПодобратьМаркуПоИнтервалу(От, До) Экспорт\nВозврат Строка(От) + Строка(До);\nКонецФункции"
	mkBSLFile(t, dir, "Расширения/Реестр/CommonModules/Отбор/Ext/Module.bsl", source)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, line := range []int{1, 2} {
		if line == 2 {
			if err := idx.IndexDocWithMeta(id, "\n"+source, "ОбщийМодуль", "Модуль"); err != nil {
				t.Fatal(err)
			}
		}
		rows, stats, s, _, err := idx.SearchHybridWithSelection(SearchParams{Query: "границы интервала для марок", Limit: 2}, false)
		if err != nil || stats.Total != 1 || stats.ScopedModules != 0 || len(rows) != 1 || len(s.LexicalVotes(rows)) != 1 || rows[0].Line != line || rows[0].LinesMatched != 1 {
			t.Errorf("line %d stats=%+v err=%v rows=%+v", line, stats, err, rows)
		}
	}
}

func TestComparisonProtectsHint(t *testing.T) {
	const q = "сопоставить высоту"
	const first = "Функция Контроль(Факт, План) Экспорт\n// Сопоставить при вводе\nВозврат Факт.Высота = План.Высота;\nКонецФункции"
	for _, hint := range []string{"Перед проверкой учесть высоту", "Если Факт.Высота <> План.Высота, это ошибка", "Проверьте Факт.Высота, План.Высота."} {
		second := "Функция Проверка(Факт, План) Экспорт\n// Сопоставить при вводе\n// " + hint + "\nВозврат Факт.Ширина = План.Ширина;\nКонецФункции"
		if !MethodRemovalVeto(t.Context(), q, "Контроль", splitLines(first), "Проверка", splitLines(second)) {
			t.Error("missing direct veto", hint)
		}
		proof := AssessMethods(t.Context(), q, splitLines(second))
		if len(proof) != 1 || proof[0].Weak || proof[0].Confirmed {
			t.Error(hint, proof)
		}
		dir := t.TempDir()
		mkBSLFile(t, dir, "CommonModules/Факт/Ext/Module.bsl", first)
		mkBSLFile(t, dir, "CommonModules/План/Ext/Module.bsl", second)
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		rows, st, err := idx.SearchWithStats(SearchParams{Query: q, Limit: 2})
		if err != nil || st.Total != 2 || len(rows) != 2 {
			t.Error(hint, err, st)
		}
	}
}

func TestSmartAdvice(t *testing.T) {
	const q = "сверить по адресам"
	const name = "Площадки.СверитьПоИндексу"
	const lead = "Функция СверитьПоАдресу(Факт, План) Экспорт\n    Возврат Факт.Адрес = План.Адрес;\nКонецФункции\n"
	const secondary = "Функция СверитьПоИндексу(Факт, План) Экспорт\n\n// Сверить по индексу обе записи.\nВозврат Факт.Индекс = План.Индекс;\nКонецФункции\n\n"
	for _, tc := range []struct {
		id, note string
		line     int
	}{
		{"direct", "используйте " + name, 3},
		{"negative", "не используйте " + name, 7},
		{"stopword", "используйте " + name, 7},
		{"mention", "упомянут " + name, 7},
		{"other", "используйте Районы.СверитьПоИндексу", 7},
		{"ambiguous", "используйте " + name, 7},
	} {
		t.Run(tc.id, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", lead)
			body := secondary
			if tc.id == "stopword" {
				body = strings.Replace(body, "Сверить по индексу обе записи.", "Значение по умолчанию.", 1)
			}
			mkBSLFile(t, dir, "CommonModules/Площадки/Ext/Module.bsl", body+"// Чтобы сверить по адресам, "+tc.note+".\n")
			if tc.id == "ambiguous" {
				mkBSLFile(t, dir, "CommonModules/Районы/Ext/Module.bsl", secondary)
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			assertLine := func(want int) {
				t.Helper()
				rows, _, err := idx.SearchWithStats(SearchParams{Query: q, Limit: 40})
				if err != nil {
					t.Fatal(err)
				}
				for _, m := range rows {
					if m.Module == "ОбщийМодуль.Площадки.Модуль" {
						if m.Line != want {
							t.Error(m.Line, want)
						}
						return
					}
				}
				t.Error("lost module")
			}
			assertLine(tc.line)
			if tc.id == "direct" {
				for _, prefix := range []string{"не ", ""} {
					mkBSLFile(t, dir, "CommonModules/Площадки/Ext/Module.bsl", secondary+"// Чтобы сверить по адресам, "+prefix+tc.note+".\n")
					if rows, _, err := idx.SearchWithStats(SearchParams{Query: q, Limit: 40}); err != ErrDumpSourceChanged || len(rows) != 0 {
						t.Fatal("stale instruction", rows, err)
					}
					if prefix == "" {
						assertLine(3)
					} else {
						assertLine(7)
					}
				}
			}
		})
	}
}

func TestDifferentRole(t *testing.T) {
	for _, tc := range []struct {
		name, parameters, body string
		weak                   bool
	}{
		{"Номеру", "Код, Префикс", "Префикс + Строка(Код)", false},
		{"Номеру", "Серия, Префикс", "Префикс + Строка(Серия)", false},
		{"Периоду", "Начало, Конец", "Строка(Начало) + Строка(Конец)", true},
	} {
		body := "Функция ВывестиСтрокуПо" + tc.name + "(" + tc.parameters + ") Экспорт\nВозврат " + tc.body + ";\nКонецФункции"
		e := AssessMethods(t.Context(), "ВывестиСтрокуПоКоду", splitLines(body))
		if len(e) != 1 || e[0].Weak != tc.weak {
			t.Error(tc.parameters, e)
		}
	}
}

func TestDeclarationQuestion(t *testing.T) {
	dir := t.TempDir()
	add := func(module, text string) {
		mkBSLFile(t, dir, "CommonModules/"+module+"/Ext/Module.bsl", text)
	}
	for _, module := range []string{"Сетка", "Полотно"} {
		add(module, "// Точки\n\nПроцедура РазметитьГраницу() Экспорт\nКонецПроцедуры\n")
	}
	add("Читатель", "Функция Вид()\nВозврат \"ГДЕ Строка = 2\";\nКонецФункции\n")
	add("Справка", "// Где объявлен метод РазметитьГраницу?\n// Используйте Сетка.РазметитьГраницу.\n")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, q := range []string{"Где объявлен метод РазметитьГраницу?", "Покажи объявление метода РазметитьГраницу.", "Найди определение РазметитьГраницу", "РазметитьГраницу"} {
		for _, k := range []int{1, 2, 40} {
			p := SearchParams{Query: q, Limit: k}
			rows, stats, _, err := idx.SearchWithSelection(p)
			if err != nil || len(rows) < min(k, 2) {
				t.Fatal(q, k, stats, err)
			}
			for _, m := range rows[:min(k, 2)] {
				if m.Line != 3 || m.LinesMatched != 1 || !strings.Contains(m.Context, "Процедура РазметитьГраницу()") {
					t.Errorf("%s k=%d %s line=%d count=%d", q, k, m.Module, m.Line, m.LinesMatched)
				}
			}
			l, st, sel, _, err := idx.SearchHybridWithSelection(p, false)
			if err != nil || st.Total != stats.Total || !slices.Equal(l, rows) || !sel.LexicalVotes(l)[0].Protected {
				t.Errorf("hybrid %s k=%d stats=%v %v", q, k, st, err)
			}
		}
	}
}
func TestDeclarationQuestionLiteral(t *testing.T) {
	for _, sign := range []string{"", "?", "."} {
		dir := t.TempDir()
		q := "Где объявлен метод НанестиРисунок" + sign
		mkBSLFile(t, dir, "CommonModules/Печать/Ext/Module.bsl", "Процедура Печать()\nСообщить(\""+q+"\");\nКонецПроцедуры\n")
		mkBSLFile(t, dir, "CommonModules/Набивка/Ext/Module.bsl", "Процедура НанестиРисунок()\nКонецПроцедуры\n")
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		for _, k := range []int{1, 2, 40} {
			rows, st, _, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: k})
			if err != nil || st.Total != 2 || len(rows) != min(k, 2) || rows[0].Line != 2 || !strings.Contains(rows[0].Context, q) || k > 1 && (rows[1].Line != 1 || !strings.Contains(rows[1].Context, "Процедура НанестиРисунок")) {
				t.Errorf("literal %q k=%d order %v: %v", sign, k, rows, err)
			}
		}
	}
}

func TestDeclarationQuestionSpelling(t *testing.T) {
	dir := t.TempDir()
	const raw = "ЗадатьКраи\u0306"
	for module, name := range map[string]string{"Граница": raw, "Орнамент": "ЗадатьКрай"} {
		mkBSLFile(t, dir, "CommonModules/"+module+"/Ext/Module.bsl", "// Размер полотна\nФункция "+name+"(Ширина)\nВозврат Ширина;\nКонецФункции")
	}
	mkBSLFile(t, dir, "CommonModules/Записи/Ext/Module.bsl", "Функция Вид()\nВозврат \"ГДЕ Строка = 2\";\nКонецФункции\n")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, k := range []int{1, 2, 40} {
		rows, st, _, err := idx.SearchWithSelection(SearchParams{Query: "Где объявлен метод " + raw + "?", Limit: k})
		if err != nil || st.Total != 3 || len(rows) != min(k, 3) {
			t.Fatal(k, st, err)
		}
		for _, m := range rows[:min(k, 2)] {
			name := raw
			if strings.Contains(m.Module, "Орнамент") {
				name = NFC(raw)
			}
			if m.Line != 2 || m.LinesMatched != 1 || !strings.Contains(m.Context, "Функция "+name+"(Ширина)") {
				t.Errorf("k=%d %s L%d matches=%d", k, m.Module, m.Line, m.LinesMatched)
			}
		}
	}
}

func TestDeclarationQuestionBoundaries(t *testing.T) {
	for _, q := range []string{
		"ГДЕ", "Кварц?", "Кварц()", "Кварц(Тип)", "Где объявлен метод?",
		"Где объявлен метод Поле.Имя?", "Где объявлен метод Явка()?", "Где объявлен метод Явка(Тип)?",
		"Где объявлен метод \"Явка\"?", "Где объявлен метод Явка??", "Где объявлен метод Явка.?",
		"Где не объявлен метод Явка?", "Где объявлен метод Явка или Отказ?",
		"Где объявлен метод Явка = Отказ?", "Покажи вызов метода Явка.",
	} {
		if got := declarationRequest(strings.Fields(q)); got != "" {
			t.Errorf("%s: %s", q, got)
		}
	}
}

func TestDeclarationQuestionFallback(t *testing.T) {
	const q = "Покажи определение метода Формы"
	for _, exact := range []bool{false, true} {
		dir := t.TempDir()
		mkBSLFile(t, dir, "CommonModules/Документ/Ext/Module.bsl", "// Вид\nПроцедура ПокажиОпределениеМетодаФормы()\nКонецПроцедуры")
		mkBSLFile(t, dir, "CommonModules/Справка/Ext/Module.bsl", "// Определение метода Формы")
		want := "ПокажиОпределениеМетодаФормы"
		if exact {
			want = "Формы"
			mkBSLFile(t, dir, "CommonModules/Рисунок/Ext/Module.bsl", "// Шаблон\nПроцедура Формы()\nКонецПроцедуры")
		}
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		for _, k := range []int{1, 2, 40} {
			p := SearchParams{Query: q, Limit: k}
			rows, st, s, _, err := idx.SearchHybridWithSelection(p, false)
			if err != nil || len(rows) == 0 || rows[0].Line != 2 || !strings.Contains(rows[0].Context, "Процедура "+want+"()") || !s.LexicalVotes(rows)[0].Protected {
				t.Errorf("exact=%v k=%d %v %v %v", exact, k, st, rows, err)
			}
		}
	}
}

func TestMethodDeclarationEvidence(t *testing.T) {
	const name = "РасчётПути"
	for _, tc := range []struct {
		label, method, before, arg, tail, after string
		want                                    bool
	}{
		{"single", name, "", "", "", "", true},
		{"bytes", "Расче\u0308тПути", "\ufeff// İ и уче\u0308т\r\n", "", "", "", true},
		{"parameter", name, "", name, "", "", false},
		{"tail", name, "", "", " // Расче\u0308тПути", "", false},
		{"before", name, "// РАСЧЁТПУТИ\r\n", "", "", "", false},
		{"substring", name, "", "", "", "\nПроцедура Иная()\nПерерасчётПутиОбратно();\nКонецПроцедуры", false},
		{"call", name, "", "", "", "\nПроцедура Иная()\nМодуль.РасчётПути();\nКонецПроцедуры", false},
		{"quoted", name, "", "", "", "\nПроцедура Иная()\nСообщить(\"РасчётПути\");\nКонецПроцедуры", false},
		{"comment", name, "", "", "", "\nПроцедура Иная()\n// РасчётПути\nКонецПроцедуры", false},
		{"split", name, "", "", "", "\n// Расчёт\n// Пути", true},
		{"stem", "ОценкаДлины", "// ОценкаДлину\n", "", "", "", false},
		{"alias", "ПередЗаписью", "", "", "", "", false},
		{"nonPrefix", "PlayHappily", "", "", "", "", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			text := tc.before + "Функция " + tc.method + "(" + tc.arg + ") Экспорт" + tc.tail + "\r\nВозврат 1;\r\nКонецФункции" + tc.after
			es, b := AnalyzeMethods(t.Context(), tc.method, splitLines(text))
			if b == nil || len(es) == 0 || !es[0].Confirmed {
				t.Fatalf("missing method %v", es)
			}
			c := &methodCandidate{lines: b.lines}
			c.read.entry.methods = b.layout
			if old := declarationOnly(c, tc.method); old != tc.want || es[0].DeclarationOnly != old {
				t.Fatalf("expected %t original %t got %v", tc.want, old, es[0])
			}
		})
	}
}

func TestMethodWeakDeclarations(t *testing.T) {
	const code = "(Вагон)\nВозврат Строка(Вагон);\nКонецФункции\n"
	lines := splitLines(widthTest + "\nФункция Вид1_Вагона" + code + "Функция Вид2_Вагона" + code + "// См. Вид1_Вагона")
	es, b := AnalyzeMethods(t.Context(), "Где сравнивают ширину вагона с лимитом?", lines)
	if b == nil || len(es) != 3 || !es[0].Confirmed || es[0].DeclarationOnly {
		t.Fatal(es)
	}
	c := &methodCandidate{lines: b.lines}
	c.read.entry.methods = b.layout
	for i, e := range es[1:] {
		if !e.Weak || e.DeclarationOnly != (i == 1) || e.DeclarationOnly != declarationOnly(c, e.Name) {
			t.Fatal(e)
		}
	}
}
