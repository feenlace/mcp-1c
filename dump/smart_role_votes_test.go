package dump

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Use complete modules and the actual lexical group. A missing role falls
// back to the original checks, without changing their order or their votes.
func checkRole(t *testing.T, idx *Index, q string, target, candidate string, i, j int, want bool, change ...func()) {
	t.Helper()
	l, st, s, _, err := idx.SearchHybridWithSelection(SearchParams{Query: q, Limit: 40}, false)
	if err != nil {
		t.Fatal(err)
	}
	votes := s.LexicalVotes(l)
	if len(votes) != st.Total || len(votes) == 0 {
		t.Fatal("incomplete test group", st)
	}
	ids := idx.ModuleNames()
	scope := idx.BindLiteralScope(ids)
	keys := map[string][32]byte{}
	evidence := map[string][]MethodEvidence{}
	bodies := map[string]*MethodBody{}
	sources := []RankedMethod{}
	for _, id := range ids {
		raw, ok := idx.GetContent(id)
		if !ok {
			t.Fatal(id)
		}
		key := sha256.Sum256([]byte(raw))
		keys[id] = key
		if id != target && id != candidate {
			continue
		}
		sources = append(sources, RankedMethod{Module: id, Source: &key})
		evidence[id], bodies[id] = AnalyzeMethods(t.Context(), q, splitLines(raw))
	}
	method := func(id string, at int) RankedMethod {
		if len(evidence[id]) <= at {
			t.Fatal("missing interval", id, evidence[id])
		}
		e := evidence[id][at]
		key := keys[id]
		m := RankedMethod{Module: id, StartLine: e.StartLine, EndLine: e.EndLine, Source: &key}
		for _, v := range votes {
			if v.Match.Module == id && v.Match.Line >= m.StartLine && v.Match.Line <= m.EndLine {
				m.LexicalLine = v.Match.Line
			}
		}
		return m
	}
	c := MethodCheck{Target: method(target, i), Candidate: method(candidate, j), TargetName: evidence[target][i].Name, CandidateName: evidence[candidate][j].Name}
	confirm := func(x MethodCheck, v []LexicalVote) *MethodRole {
		r, err := scope.ConfirmMethodRole(t.Context(), s, idx.gensig, q, x, bodies, v...)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	role := confirm(c, votes)
	if (role != nil) != want {
		t.Fatalf("role=%v want=%v lines=%d/%d", role != nil, want, c.Target.LexicalLine, c.Candidate.LexicalLine)
	}
	if !want {
		return
	}
	bad := c
	bad.Target.EndLine++
	if confirm(c, votes[:len(votes)-1]) != nil || confirm(bad, votes) != nil {
		t.Fatal("accepted incomplete group or wrong interval")
	}
	wrong := c
	zero := [32]byte{}
	wrong.Target.Source = &zero
	if confirm(wrong, votes) != nil {
		t.Fatal("accepted foreign digest")
	}
	changed := append([]LexicalVote(nil), votes...)
	changed[0].Match.Context += "!"
	if confirm(c, changed) != nil {
		t.Fatal("accepted changed citation")
	}
	// Only the first check is bound to the supplied proof.
	checks := []MethodCheck{c, bad, c}
	bound, v, err := idx.CheckScopedMethodVotes(t.Context(), s, scope, idx.gensig, q, sources, keys, checks, evidence, role, role, nil)
	if err != nil || !bound || len(v) != 3 || !v[0].Allowed || v[0].LexicalVote == nil || *v[0].LexicalVote != (c.Candidate.LexicalLine != 0) || v[1].Allowed || v[2].Allowed {
		t.Fatal(err, bound, v)
	}
	if len(change) != 0 {
		if len(votes) != 1 || votes[0].Method.StartLine != 0 || votes[0].Method.EndLine != 0 || votes[0].Method.Source != nil {
			t.Fatal("expected a single unmodified declaration vote")
		}
		change[0]()
		if ok, _, err := idx.CheckScopedMethodVotes(t.Context(), s, scope, idx.gensig, q, sources, keys, checks[:1], evidence, role); ok || err != ErrDumpSourceChanged {
			t.Fatal("stale source accepted", ok, err)
		}
		return
	}
	delete(keys, candidate)
	if ok, _, _ := idx.CheckScopedMethodVotes(t.Context(), s, scope, idx.gensig, q, sources, keys, checks[:1], evidence, role); ok {
		t.Fatal("missing source accepted")
	}
}

// A sole declaration can lose its proposed role before agreement. Both
// the current read and the cached revision still belong to this selection.
func checkSingleDeclarationSource(t *testing.T, path, id, query, source, changed string) {
	t.Helper()
	dir := t.TempDir()
	mkBSLFile(t, dir, path, source)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	scope := idx.BindLiteralScope(idx.ModuleNames())
	selectOne := func() SearchSelection {
		rows, st, s, _, err := idx.SearchHybridWithSelection(SearchParams{Query: query, Limit: 40}, false)
		votes := s.LexicalVotes(rows)
		if err != nil || st.Total != 1 || len(votes) != 1 || votes[0].Method.StartLine != 0 || votes[0].Method.Source != nil || !strings.Contains(changed, votes[0].Match.Context) {
			t.Fatal("expected an unchanged citation without a method interval", err)
		}
		return s
	}
	read := func() []RankedMethod {
		raw, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		key := sha256.Sum256(raw)
		return []RankedMethod{{Module: id, Source: &key}}
	}
	s := selectOne()
	verify := func(current []RankedMethod, want error) {
		t.Helper()
		if _, err := idx.CheckMethodVotes(t.Context(), s, idx.gensig, query, current, nil); err != want {
			t.Errorf("no role: %v, want %v", err, want)
		}
	}
	original := read()
	verify(original, nil)
	for _, keys := range []map[string][32]byte{nil, {id: sha256.Sum256([]byte(changed))}} {
		if ok, _, err := idx.CheckScopedMethodVotes(t.Context(), s, scope, idx.gensig, query, original, keys, nil, nil); ok || err != nil {
			t.Fatal("historical key alone", ok, err)
		}
	}
	mkBSLFile(t, dir, path, changed)
	verify(read(), ErrDumpSourceChanged)
	if raw, ok := idx.GetContent(id); !ok || raw != changed {
		t.Fatal("changed source not read")
	}
	verify(original, ErrDumpSourceChanged)
	mkBSLFile(t, dir, path, source)
	s = selectOne()
	verify(read(), nil)
}

func TestIndependentKeyLookup(t *testing.T) {
	const name = "Документ.Рейсы.МодульОбъекта"
	const source = `Функция СобратьНомер(Маршрут) Экспорт
    Серия = СокрЛП(Маршрут.Код);
    Номер = Серия + "-" + Формат(Маршрут.Очередь, "ЧГ=0");
    Возврат Номер;
КонецФункции

Функция НайтиПоНомеру(Номер) Экспорт
    Возврат Документы.Рейсы.НайтиПоНомеру(Номер);
КонецФункции`
	for _, tc := range []struct{ id, from, to string }{
		{"independent", "", ""},
		{"otherManager", "НайтиПоНомеру", "ЗаписатьНомер"},
		{"otherOwner", "Рейсы.", "Заказы."},
		{"otherInput", "Маршрут.Очередь", "Запрос.Очередь"},
		{"otherKey", "НайтиПоНомеру(Номер);", "НайтиПоНомеру(Код);"},
		{"hint", "Возврат Номер;", "// Затем НайтиПоНомеру.\n    Возврат Номер;"},
		{"realCall", "Возврат Номер;", "Если ЗначениеЗаполнено(НайтиПоНомеру(Номер)) Тогда\n Возврат \"\";\nКонецЕсли;\nВозврат Номер;"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "Documents/Рейсы/Ext/ObjectModule.bsl", strings.ReplaceAll(source, tc.from, tc.to))
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, q := range []string{"СобратьНомер", "собрать номер маршрута"} {
				checkRole(t, idx, q, name, name, 0, 1, tc.id == "independent")
			}
		})
	}
	t.Run("noRole", func(t *testing.T) {
		checkSingleDeclarationSource(t, "Documents/Рейсы/Ext/ObjectModule.bsl", name, "СобратьНомер", source, source+"\n// Новая версия")
	})
	t.Run("changedSource", func(t *testing.T) {
		dir := t.TempDir()
		const file = "Documents/Рейсы/Ext/ObjectModule.bsl"
		mkBSLFile(t, dir, file, source)
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		checkRole(t, idx, "СобратьНомер", name, name, 0, 1, true, func() {
			mkBSLFile(t, dir, file, source+"\n// Новый текст")
			if raw, ok := idx.GetContent(name); !ok || !strings.Contains(raw, "Новый текст") {
				t.Fatal("new source not observed")
			}
		})
	})
	t.Run("incompleteName", func(t *testing.T) {
		dir := t.TempDir()
		body := strings.Replace(source, "СобратьНомер", "ПоНомеру", 1) + "\n// Серия"
		mkBSLFile(t, dir, "Documents/Рейсы/Ext/ObjectModule.bsl", body)
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		checkRole(t, idx, "ПоНомеру", name, name, 0, 1, false)
	})
}

func TestRoleComparedParameter(t *testing.T) {
	const q = "сопоставить записи по адресам"
	const src = "Функция СопоставитьПоАдресу(Запись, Образец) Экспорт\nАдрес = Запись.Адрес;\nПроверено = Адрес = Образец.Адрес;\nВозврат Проверено;\nКонецФункции"
	const alt = "Функция СопоставитьПоИндексу(Запись, Образец) Экспорт\n// Сопоставить по индексу обе записи.\nВозврат Запись.Индекс = Образец.Индекс;\nКонецФункции"
	for _, tc := range []struct{ id, a, b string }{
		{"supported", src, alt},
		{"unattested", src, strings.Replace(alt, "обе записи", "поля", 1)},
		{"other", strings.Replace(src, "Образец.Адрес", "Образец.Дом", 1), alt},
	} {
		t.Run(tc.id, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршруты/Ext/Module.bsl", tc.a)
			mkBSLFile(t, dir, "CommonModules/Доставка/Ext/Module.bsl", tc.b)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			checkRole(t, idx, q, "ОбщийМодуль.Маршруты.Модуль", "ОбщийМодуль.Доставка.Модуль", 0, 0, tc.id == "supported")
		})
	}
}

func TestRoleInputWrites(t *testing.T) {
	const q = "собрать наименование датчика"
	const body = `Процедура Назначить(Текст)
    Цвет = Текст;
КонецПроцедуры
Процедура ПередЗаписью(Отказ)
    Если ПустаяСтрока(Код) Тогда
        Код = СобратьКод(ЭтотОбъект);
    КонецЕсли;
КонецПроцедуры
Функция СобратьКод(Датчик)
    Префикс = Лев(Датчик.Наименование, 7);
    Возврат Префикс + "-" + Формат(Датчик.Код, "ЧГ=0");
КонецФункции
Функция НайтиПоКоду(Код)
    Поиск = Новый Запрос;
    Поиск.Текст = "ВЫБРАТЬ Ссылка ИЗ Справочник.Метки ГДЕ Код = &Код";
    Поиск.УстановитьПараметр("Код", Код);
    Строки = Поиск.Выполнить().Выгрузить();
    Если Строки.Количество() = 0 Тогда
        Возврат Справочники.Метки.ПустаяСсылка();
    КонецЕсли;
    Возврат Строки[0].Ссылка;
КонецФункции`
	words := methodConcepts(smartExtraWords(q))
	for _, v := range []string{"", "Префикс", "Цвет", "Поиск", "Строки"} {
		t.Run("assignment"+v, func(t *testing.T) {
			raw := body
			if v != "" {
				raw = strings.ReplaceAll(raw, v, "НаИменование")
			}
			es, b := AnalyzeMethods(t.Context(), q, splitLines(raw))
			digest := sha256.Sum256([]byte(raw))
			m := RankedMethod{Module: "Справочник.Метки.МодульОбъекта", StartLine: es[2].StartLine, EndLine: es[2].EndLine, Source: &digest}
			c := b.roleCandidate(q, es[2].Name, m)
			if c == nil || words.keyRoles(q, c, es[2].Name, "") != (v == "") {
				t.Fatal("wrong role", v)
			}
		})
	}
}
