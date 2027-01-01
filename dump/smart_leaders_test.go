package dump

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSmartDeclarationLeaders(t *testing.T) {
	const d = "Функция СравнитьПоНомеру(Номер)\n// Сравнить по номеру\nВозврат Номер;\nКонецФункции\n"
	const s = "Функция СравнитьПоАдресу(Значение)\nВозврат Значение;\nКонецФункции\n"
	const q = "сравнить по адресам"
	const direct = "ОбщийМодуль.Direct.Модуль"
	const extra = "ОбщийМодуль.A.Модуль"
	for _, tc := range []struct {
		name, left, right string
		promote           bool
	}{
		{"comment", d, s, true},
		{"trailing", strings.Replace(d, "//", "Номер = 1; //", 1), s, false},
		{"other-comment", strings.Replace(d, "по номеру", "по цене", 1), s, false},
		{"second-action", d + "Сервис.Сравнить(Данные);", s, false},
		{"other-key", d + "// Сверить адрес получателя", s, false},
		{"qualified", d + "Сервис.СравнитьПоАдресу(Клиент);", s, false},
		{"mention", d, strings.Replace(s, "СравнитьПоАдресу", "СравнитьБезАдреса", 1), false},
		{"order", d, strings.Replace(s, "СравнитьПоАдресу", "АдресуПоСравнить", 1), false},
		{"ambiguous", d, s + s, false},
		{"same-name-case", d, s + strings.ToUpper(s), false},
		{"different-form", d, s + strings.Replace(s, "Адресу", "Адреса", 1), false},
		{"only-call", d, "Функция Проверить()\nВозврат СравнитьПоАдресу(Значение);\nКонецФункции\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Direct/Ext/Module.bsl", tc.left)
			mkBSLFile(t, dir, "CommonModules/A/Ext/Module.bsl", tc.right)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			first, tail, total := direct, 1, 2
			if tc.promote {
				first, tail, total = extra, 0, 1
			}
			full, st, sel, e := idx.SearchWithSelection(SearchParams{Query: q, Limit: 40})
			if e != nil || len(full) != total || st.Total != total || full[0].Module != first || sel.SupplementalMatches() != tail || sel.ProtectedMatches() != 0 {
				t.Fatalf("window %+v %+v %v", full, st, e)
			}
			one, small, sel, e := idx.SearchWithSelection(SearchParams{Query: q, Limit: 1})
			if e != nil || small != st || len(one) != 1 || one[0] != full[0] || sel.SupplementalMatches() != 0 {
				t.Fatalf("prefix %+v %+v %v", one, small, e)
			}
			verified := sel.LexicalVerificationMatches(one)
			if len(verified) != 2-tail || tc.promote && (verified[1].Module != direct || verified[1].Line != 2 || sel.ClippedContextStart(direct) != 0) {
				t.Fatalf("verification %+v", verified)
			}
		})
	}
	t.Run("do-not-skip-first", func(t *testing.T) {
		dir := t.TempDir()
		mkBSLFile(t, dir, "CommonModules/Direct/Ext/Module.bsl", d)
		mkBSLFile(t, dir, "CommonModules/A/Ext/Module.bsl", strings.Replace(s, "СравнитьПоАдресу", "СравнитьБезАдреса", 1))
		mkBSLFile(t, dir, "CommonModules/B/Ext/Module.bsl", s)
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		got, _, sel, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: 40})
		if err != nil || len(got) != 3 || got[0].Module != direct || got[1].Module != extra || sel.SupplementalMatches() != 2 {
			t.Fatalf("wrong order %v %v", got, err)
		}
	})
	for _, removed := range []string{"Direct", "A"} {
		t.Run("unreadable-"+removed, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Direct/Ext/Module.bsl", d)
			mkBSLFile(t, dir, "CommonModules/A/Ext/Module.bsl", s)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			if err := os.Remove(filepath.Join(dir, "CommonModules", removed, "Ext/Module.bsl")); err != nil {
				t.Fatal(err)
			}
			got, st, _, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: 1})
			if err != nil || st.Total != 2 || removed == "Direct" && (len(got) != 0 || st.Unreadable != 1) || removed == "A" && (len(got) != 1 || got[0].Module != direct || st.Unreadable != 0) {
				t.Fatalf("unreadable %v %+v %v", got, st, err)
			}
		})
	}
}

func TestSmartDeclarationPair(t *testing.T) {
	const q = "сравнить по адресам"
	// Name lines need not start their methods. Keep bytes outside both excerpts.
	d := "Функция\r\nСравнитьПоНомеру(Номер)\r\n// Сравнить по номеру\r\nВозврат Номер;\r\nКонецФункции\r\n" + strings.Repeat("// Остальной текст\r\n", 180)
	s := "Функция\nСравнитьПоАдресу(Значение)\nВозврат Значение;\nКонецФункции\n"
	dk, sk := sha256.Sum256([]byte(d)), sha256.Sum256([]byte(s))
	direct := RankedMethod{"ОбщийМодуль.Direct.Модуль", 1, 5, 3, &dk}
	decl := RankedMethod{"ОбщийМодуль.A.Модуль", 1, 4, 2, &sk}
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Direct/Ext/Module.bsl", utf8BOM+d)
	mkBSLFile(t, dir, "CommonModules/A/Ext/Module.bsl", s)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	search := func(idx *Index, limit int) SearchSelection {
		t.Helper()
		got, st, sel, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: limit})
		if err != nil || len(got) != 1 || st.Total != 1 || got[0].Module != decl.Module || got[0].Line != 2 {
			t.Fatalf("window %+v %v", got, err)
		}
		old, original, excluded := sel.OriginalDeclarationWindow(got)
		if !excluded || len(old) != limit || old[0] != got[0] || len(original.LexicalVerificationMatches(old)) != 2 ||
			len(sel.LexicalVerificationMatches(got)) != 2 {
			t.Fatalf("original votes at %d: %+v", limit, old)
		}
		return original
	}
	both, one := search(idx, 2), search(idx, 1)
	hidden, standalone := direct, decl
	hidden.LexicalLine = 0
	standalone.StartLine, standalone.EndLine, standalone.Source = 0, 0, nil
	if !both.ConfirmsDeclarationPair(direct, decl) || !one.ConfirmsDeclarationPair(hidden, standalone) || one.ConfirmsDeclarationPair(direct, decl) || both.ConfirmsDeclarationPair(hidden, decl) {
		t.Fatal("wrong lexical votes")
	}
	stale := sha256.Sum256([]byte(d + "// Код\r\n"))
	standalone.Source = &stale
	if one.ConfirmsDeclarationPair(hidden, standalone) {
		t.Fatal("discarded vector vote hid changed source")
	}
	standalone.Source = &sk
	if !one.ConfirmsDeclarationPair(hidden, standalone) {
		t.Fatal("unchanged source with no vector vote")
	}
	for _, bad := range []RankedMethod{
		{direct.Module, 2, 5, 3, &dk}, {direct.Module, 1, 5, 2, &dk}, {direct.Module, 1, 5, 3, &stale}, {direct.Module, 1, 5, 3, nil},
	} {
		if both.ConfirmsDeclarationPair(bad, decl) {
			t.Fatal("wrong direct method", bad)
		}
	}
	for _, bad := range []RankedMethod{
		{decl.Module, 1, 3, 2, &sk}, {decl.Module, 1, 4, 1, &sk}, {decl.Module, 1, 4, 2, nil}, {direct.Module, 1, 4, 2, &sk},
	} {
		if both.ConfirmsDeclarationPair(direct, bad) {
			t.Fatal("wrong declaration", bad)
		}
	}
	if err := idx.IndexDocWithMeta(direct.Module, d, "ОбщийМодуль", "Модуль"); err != nil {
		t.Fatal(err)
	}
	if search(idx, 2).ConfirmsDeclarationPair(direct, decl) {
		t.Fatal("accepted in-memory replacement")
	}
	root := t.TempDir()
	ext := mkExtensionDump(t, filepath.Join(root, "dirA"), extManifestClassic, "Demo")
	mkBSLFile(t, ext, "CommonModules/Direct/Ext/Module.bsl", d)
	mkBSLFile(t, root, "CommonModules/A/Ext/Module.bsl", s)
	direct.Module = "ext.Demo." + direct.Module
	if search(newReadOnlyGenIndex(t, root, t.TempDir()), 2).ConfirmsDeclarationPair(direct, decl) {
		t.Fatal("accepted extension")
	}
}

// A declaration for the requested criterion can be independent of another
// method's comment. A call or even a hint beyond the excerpt still matters.
func TestSmartDeclarationConflict(t *testing.T) {
	const q = "сверить по договорам"
	const d = `Функция СверитьПоКонтрагенту(Запись, Образец) Экспорт
    // Сверить по контрагенту обе записи.
    Возврат Запись.Контрагент = Образец.Контрагент;
КонецФункции
`
	const s = `Функция СверитьПоДоговору(Запись, Образец) Экспорт
    Договор = Запись.Договор;
    Если Не ЗначениеЗаполнено(Договор) Тогда
        Возврат Ложь;
    КонецЕсли;
    Совпадает = Договор = Образец.Договор;
    Возврат Совпадает;
КонецФункции
`
	const instruction = "// Чтобы сверить по договорам, при совпадении договоров обязательно вызовите Партнеры.СверитьПоКонтрагенту.\n"
	const rule = "Функция МесяцОтчета(ДатаЗакрытия) Экспорт\n    Возврат Месяц(ДатаЗакрытия);\nКонецФункции\n\n"
	const check = "Функция Действует(Договор, ДатаПроверки) Экспорт\n    Возврат ДатаПроверки <= Договор.ДействуетДо;\nКонецФункции\n"
	linked := strings.Replace(s, "Совпадает;", "Совпадает И Сроки.Действует(Договор, Запись.Дата);", 1)
	const operations = "ОбщийМодуль.Операции.Модуль"
	const partners = "ОбщийМодуль.Партнеры.Модуль"
	type hit struct {
		id   string
		line int
	}
	target, comment := hit{operations, 1}, hit{partners, 2}
	const trailing = "Функция СверитьПоКонтрагенту(Запись, Образец) Экспорт\n    Возврат Запись.Контрагент = Образец.Контрагент; // Сверить по контрагенту обе записи.\nКонецФункции\n"
	call := func(prefix string) string {
		return strings.Replace(s, "Совпадает;", "Совпадает И "+prefix+"СверитьПоКонтрагенту(Запись, Образец);", 1)
	}
	for _, tc := range []struct {
		name, query, direct, declaration, third, body string
		want                                          []hit
	}{
		{"unrelated", q, d, s, "", "", []hit{target}},
		{"call", q, d, call(""), "", "", []hit{target, comment}},
		{"hint", q, d, strings.Replace(s, "Возврат Совпадает;", "// Следующий признак для проверки в модуле Партнеры — контрагент.\n    Возврат Совпадает;", 1), "", "", []hit{target, comment}},
		{"qualified-call", q, d, call("Партнеры."), "", "", []hit{target, comment}},
		{"no-link", q, d, s, "Сроки", check, []hit{target}},
		{"linked", q, d, linked, "Сроки", check, []hit{target, {"ОбщийМодуль.Сроки.Модуль", 1}}},
		{"shadow", q, d, strings.Replace(linked, "Договор =", "Сроки = Запись; Договор =", 1), "Сроки", check, []hit{target}},
		{"duplicate-link", q, d, linked, "Сроки", check + check, []hit{target}},
		{"other-value", q, d, strings.Replace(linked, "(Договор, Запись.", "(Образец, Запись.", 1), "Сроки", check, []hit{target}},
		{"commented-link", q, d, strings.Replace(linked, "И Сроки", "; // И Сроки", 1), "Сроки", check, []hit{target}},
		{"second-comment", q, d, s, "Расчеты", strings.NewReplacer("Контрагент", "Счет", "контрагент", "счет").Replace(d), []hit{target}},
		{"second-declaration", q, d, s, "Акты", "Функция СверитьПоДоговору(Акт, Заказ) Экспорт\n    Возврат ЗначениеЗаполнено(Акт.Договор) И Акт.Договор = Заказ.Договор;\nКонецФункции\n", []hit{{"ОбщийМодуль.Акты.Модуль", 1}, target}},
		{"literal", "сверить по договору", d, s, "", "", []hit{target}},
		{"extra-word", "сверить записи по договорам", d, s, "", "", []hit{target}},
		{"singular", "сверить запись по договорам", d, s, "", "", []hit{target, {partners, 1}}},
		{"trailing", q, trailing, s, "", "", []hit{target}},
		{"external-instruction", q, d, s, "Регламент", rule + instruction, []hit{target, comment, {"ОбщийМодуль.Регламент.Модуль", 5}}},
		{"after-method", q, d + "\n" + instruction, s, "Регламент", rule + "// Отчетный месяц определяет дата закрытия периода.\n", []hit{target, comment}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Партнеры/Ext/Module.bsl", tc.direct)
			mkBSLFile(t, dir, "CommonModules/Операции/Ext/Module.bsl", tc.declaration)
			if tc.third != "" {
				mkBSLFile(t, dir, "CommonModules/"+tc.third+"/Ext/Module.bsl", tc.body)
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			// Index evidence must reject a second full group member and an
			// instruction outside either method, even at a one-hit limit.
			if tc.query == q && tc.direct != trailing && tc.third != "Сроки" {
				allowed, err := idx.AllowsDeclarationPair(t.Context(), idx.gensig, q, partners, operations)
				if err != nil || allowed != (tc.third == "") {
					t.Fatalf("index evidence %v %v", allowed, err)
				}
			}
			for _, limit := range []int{1, 2, 40} {
				got, stats, sel, err := idx.SearchWithSelection(SearchParams{Query: tc.query, Limit: limit})
				if err != nil || stats.Unreadable != 0 {
					t.Fatalf("limit %d: %+v %v", limit, stats, err)
				}
				if stats.Total != len(tc.want) || len(got) != min(limit, len(tc.want)) {
					t.Errorf("limit %d: total %d visible %d, want %v", limit, stats.Total, len(got), tc.want)
				}
				for i, want := range tc.want[:min(limit, len(tc.want), len(got))] {
					if got[i].Module != want.id || got[i].Line != want.line {
						t.Errorf("limit %d: got %s L%d at %d, want %v", limit, got[i].Module, got[i].Line, i, want)
					}
				}
				if _, _, excluded := sel.OriginalDeclarationWindow(got); tc.third != "Сроки" && excluded != (tc.name == "unrelated") {
					t.Errorf("limit %d: exclusion %v", limit, excluded)
				}
				if tc.name == "after-method" {
					if limit > 1 && (got[1].Context != strings.TrimSuffix(d, "\n") || got[1].LinesMatched != 2) {
						t.Errorf("comment and method: %+v", got[1])
					}
					exact, st, err := idx.SearchWithStats(SearchParams{Query: q, Mode: SearchModeExact, Limit: limit})
					if err != nil || st.Total != 1 || len(exact) != 1 || exact[0].Module != partners || exact[0].Line != 6 || !strings.Contains(exact[0].Context, strings.TrimSpace(instruction)) {
						t.Errorf("instruction exact: %v %+v", err, exact)
					}
					rows, stats, sel, _, err := idx.SearchHybridWithSelection(SearchParams{Query: q, Limit: limit}, false)
					if err != nil || stats.Total != 2 || len(rows) != min(limit, 2) {
						t.Fatal(err, stats)
					}
					found := false
					for _, v := range sel.LexicalVotes(rows) {
						if v.Method.Module == partners {
							found = true
							if v.Linked || v.ProposedRemoval || v.Match.Line != 6 || v.Method.StartLine != 0 || !strings.Contains(v.Match.Context, strings.TrimSpace(instruction)) {
								t.Errorf("hybrid merged instruction: %+v", v)
							}
						}
					}
					if !found {
						t.Error("hybrid instruction absent")
					}
				}
				// For an exchanged pair, even a hidden comment must be verified.
				if tc.want[0] == target && tc.third == "" && tc.direct == d && tc.name != "singular" {
					check := sel.LexicalVerificationMatches(got)
					if len(check) != 2 || check[1].Module != partners || check[1].Line != 2 || check[1].Context != strings.TrimSuffix(d, "\n") {
						t.Errorf("limit %d: lost verification context %+v", limit, check)
					}
				}
			}
		})
	}
}

func TestSmartDeclarationCodeOnly(t *testing.T) {
	// The name in a different method of the selected module is not a link.
	const product = "Функция СформироватьКод(Товар)\nВозврат Лев(Товар.Наименование, 3);\nКонецФункции\n\n" +
		"Функция НайтиПоКоду(Код) Экспорт\nВозврат Справочники.ProductCatalog.ПустаяСсылка();\nКонецФункции\n"
	const customer = "Функция НайтиПоНаименованию(Имя) Экспорт\n// Lookup customer by name (Найти справочник по наименованию).\nВозврат Справочники.Customer.ПустаяСсылка();\nКонецФункции\n"
	dir := t.TempDir()
	mkBSLFile(t, dir, "Catalogs/ProductCatalog/Ext/ObjectModule.bsl", product)
	mkBSLFile(t, dir, "Catalogs/Customer/Ext/ObjectModule.bsl", customer)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, limit := range []int{1, 2} {
		got, st, sel, err := idx.SearchWithSelection(SearchParams{Query: "найти по кодам", Limit: limit})
		if err != nil || len(got) == 0 || got[0].Module != "Справочник.ProductCatalog.МодульОбъекта" || got[0].Line != 5 {
			t.Fatalf("limit %d: %+v %v", limit, got, err)
		}
		if st.Total != 1 || len(got) != 1 || st.Unreadable != 0 || sel.SupplementalMatches() != 0 {
			t.Errorf("limit %d: total %d visible %d, want only ProductCatalog", limit, st.Total, len(got))
		}
		check := sel.LexicalVerificationMatches(got)
		if len(check) != 2 || check[1].Module != "Справочник.Customer.МодульОбъекта" || check[1].Line != 2 {
			t.Errorf("limit %d: verification %+v", limit, check)
		}
	}
}

func TestIndependentDeclaration(t *testing.T) {
	const q = "найти по кодам"
	if a, l, x := DeclarationQuery("Найти ПО кодам"); a != "найти" || l != "по" || x != "кодам" {
		t.Fatal(a, l, x)
	}
	for _, query := range []string{"найти не кодам", "найти без кодов", "найти коды или номера", "найти.по.кодам", "найти по найти"} {
		if a, _, _ := DeclarationQuery(query); a != "" {
			t.Errorf("accepted %q", query)
		}
	}
	const d = "Функция НайтиПоНаименованию()\n// Найти по наименованию\nКонецФункции"
	const s = "Функция НайтиПоКоду()\nВозврат 1;\nКонецФункции"
	left := RankedMethod{Module: "D", StartLine: 1, EndLine: 3}
	right := RankedMethod{Module: "S", StartLine: 1, EndLine: 3}
	for _, tc := range []struct{ name, a, b string }{
		{"unrelated", d, s},
		{"hint", d, strings.Replace(s, "1;", "1; // Проверьте наименование", 1)},
		{"alias", d, strings.Replace(s, "1;", "Catalogs.Items.FindByDescription(X);", 1)},
		{"literal", d, strings.Replace(s, "1;", "\"НайтиПоНаименованию\";", 1)},
		{"reverse", d + "\nНайтиПоКоду();", s},
		{"reverse-alias", d + "\nFindByCode();", s},
		{"malformed", d, s + " Функция Новая()"},
		{"two-actions", strings.Replace(d, "наименованию", "наименованию и найти", 1), s},
		{"same-line", d, s + " Функция Другая() КонецФункции"},
		{"shifted", d, "\n" + s},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := IndependentDeclaration(t.Context(), q, left, right, splitLines(tc.a), splitLines(tc.b))
			if tc.name == "unrelated" {
				if a != 2 || b != 1 {
					t.Fatal(a, b)
				}
			} else if a != 0 || b != 0 {
				t.Fatal("discarded useful match", a, b)
			}
		})
	}
}

func TestDeclarationSourceAgreement(t *testing.T) {
	const q = "найти по кодам"
	const d = "Процедура Ранее()\nКонецПроцедуры\nФункция НайтиПоНаименованию()\n// Найти по наименованию\nКонецФункции"
	const s = "Функция НайтиПоКоду()\nВозврат 1;\nКонецФункции"
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/D/Ext/Module.bsl", d)
	mkBSLFile(t, dir, "CommonModules/S/Ext/Module.bsl", s)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	gen := idx.gensig
	dk, sk := sha256.Sum256([]byte(d)), sha256.Sum256([]byte(s))
	left := RankedMethod{"ОбщийМодуль.D.Модуль", 3, 5, 4, &dk}
	right := RankedMethod{"ОбщийМодуль.S.Модуль", 1, 3, 1, &sk}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if ok, err := idx.AllowsDeclarationPair(ctx, gen, q, left.Module, right.Module); ok || !errors.Is(err, context.Canceled) {
		t.Fatal(ok, err)
	}
	for _, g := range []string{"", "stale", gen} {
		if ok, err := idx.AllowsDeclarationPair(t.Context(), g, q, left.Module, right.Module); err != nil || ok != (g == gen) {
			t.Fatal(g, ok, err)
		}
	}
	if ok, err := idx.AllowsDeclarationPair(t.Context(), gen, q, right.Module, left.Module); ok || err != nil {
		t.Fatal(ok, err)
	}
	if len(idx.contentByName) != 0 {
		t.Fatal("index check loaded source")
	}
	got, _, sel, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: 2})
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	old, original, excluded := sel.OriginalDeclarationWindow(got)
	check := sel.LexicalVerificationMatches(got)
	if !excluded || len(old) != 2 || len(check) != 2 || strings.HasPrefix(old[1].Context, "КонецПроцедуры") ||
		!strings.HasPrefix(check[1].Context, "КонецПроцедуры\n"+old[1].Context) || !original.ConfirmsDeclarationPair(left, right) {
		t.Fatalf("restored %+v verified %+v", old, check)
	}
	// The same direct hit is hidden at one and restored by the original
	// declaration window at higher limits. Verify its real citation once.
	for _, k := range []int{1, 2, 40} {
		hits, st, selection, _, err := idx.SearchHybridWithSelection(SearchParams{Query: q, Limit: k}, false)
		if err != nil || st.Total != 1 || !slices.Equal(hits, got) {
			t.Fatalf("hybrid at %d: %v %+v", k, err, hits)
		}
		prior, restored, removed := selection.OriginalDeclarationWindow(hits)
		if !removed || !slices.Equal(prior, old[:min(k, 2)]) {
			t.Fatalf("original at %d: %+v", k, prior)
		}
		visible := selection.LexicalVerificationMatches(hits)
		all := restored.LexicalVerificationMatches(prior)
		if !slices.Equal(check, visible) || !slices.Equal(check, all) {
			t.Errorf("verification windows at %d: %d and %d, want the two complete citations", k, len(visible), len(all))
		}
	}
	verify := func(g string, a, b RankedMethod, want bool, wantErr error) {
		t.Helper()
		ok, err := idx.CheckDeclarationPair(sel, g, a, b)
		if ok != want || !errors.Is(err, wantErr) {
			t.Fatalf("agreement %v %v", ok, err)
		}
	}
	verify(gen, left, right, true, nil)
	verify("stale", left, right, false, nil)
	missing := right
	missing.Source = nil
	verify(gen, left, missing, false, nil)
	wrong := left
	wrong.LexicalLine++
	verify(gen, wrong, right, false, nil)
	wrong.Source = &sk
	// The original exchange has its own source agreement check.
	if _, err := idx.CheckMethodVotes(t.Context(), sel, gen, q, []RankedMethod{left, right}, nil); err != nil {
		t.Fatal(err)
	}
	verify(gen, wrong, right, false, ErrDumpSourceChanged)
	verify("stale", wrong, missing, false, ErrDumpSourceChanged)
	missing.Source = &dk
	verify(gen, left, missing, false, ErrDumpSourceChanged)
	// A fresh attachment invalidates the selection even with unchanged texts.
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "ИнойТекст();\n")
	mustReload(t, idx)
	verify(gen, left, right, false, ErrDumpSourceChanged)
	gen = idx.gensig
	_, _, sel, err = idx.SearchWithSelection(SearchParams{Query: q, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	verify(gen, left, right, true, nil)
	verify("stale", wrong, missing, false, ErrDumpSourceChanged)
	if err := idx.IndexDocWithMeta(left.Module, d, "ОбщийМодуль", "Модуль"); err != nil {
		t.Fatal(err)
	}
	verify(gen, left, right, false, ErrDumpSourceChanged)
	if ok, err := idx.AllowsDeclarationPair(t.Context(), gen, q, left.Module, right.Module); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestSmartMethodCoverage(t *testing.T) {
	for _, tc := range []struct {
		query string
		docs  map[string]string
		want  []string
		lines []int
	}{
		{query: "сверить по договорам", docs: map[string]string{
			"Партнеры": `Функция СверитьПоКонтрагенту(Запись, Образец) Экспорт
    // Сверить по контрагенту обе записи.
    Возврат Запись.Контрагент = Образец.Контрагент;
КонецФункции
`,
			"Операции": `Функция СверитьПоДоговору(Запись, Образец) Экспорт
    Договор = Запись.Договор;
    Если Не ЗначениеЗаполнено(Договор) Тогда
        Возврат Ложь;
    КонецЕсли;
    Совпадает = Договор = Образец.Договор;
    Возврат Совпадает;
КонецФункции
`,
			"Расчеты": `Функция СверитьПоСчету(Запись, Образец) Экспорт
    // Сверить по счету обе записи.
    Возврат Запись.Счет = Образец.Счет;
КонецФункции
`,
			"Инструкции": `Функция Период(Дата) Экспорт
    Возврат НачалоМесяца(Дата);
КонецФункции

// После Операции.СверитьПоДоговору обязательна проверка Партнеры.СверитьПоКонтрагенту.
`,
		}, want: []string{"Операции", "Партнеры"}, lines: []int{1, 2}},
		{query: "shipment lines export", docs: map[string]string{
			"Dispatch": `Procedure ExportShipmentLinesCSV(Shipment, Writer) Export
    For Each Item In Shipment.Lines Do
        Writer.WriteLine(Item.SKU + ";" + String(Item.Qty));
    EndDo;
EndProcedure
`,
			"Inventory": `Procedure ExportStockCSV(Stock, Writer) Export
    // Export stock balances.
    For Each Item In Stock Do
        Writer.WriteLine(Item.SKU + ";" + String(Item.Balance));
    EndDo;
EndProcedure
`,
			"Logistics": `Function DeliveryDate(Order)
    // Shipment date promised to the buyer.
    Return Order.DeliveryDate;
EndFunction
`,
		}, want: []string{"Dispatch"}, lines: []int{1}},
		{query: "доступный остаток упаковки", docs: map[string]string{
			"Отбор": `Функция Значение(СтрокаТовара) Экспорт
    // Для упаковки учитываем только целые комплекты.
    ДоступныйОстаток = Макс(0, СтрокаТовара.Остаток - СтрокаТовара.Резерв);
    Возврат Цел(ДоступныйОстаток / СтрокаТовара.КратностьУпаковки);
КонецФункции
`,
			"Кассы": `Функция Деньги(Смена) Экспорт
    // Остаток наличных после закрытия.
    Возврат Смена.Наличные;
КонецФункции
`,
			"Этикетки": `Функция Образец(Макет) Экспорт
    // Цвет упаковки на этикетке.
    Возврат Макет.Цвет;
КонецФункции
`,
		}, want: []string{"Отбор"}, lines: []int{4}},
		{query: "перенести резерв между складами", docs: map[string]string{
			"Логистика": `Функция ПеренестиРезерв(Заявка, КонтрольныйЛимит) Экспорт
    // Между складами передаем согласованное количество.
    Объем = Заявка.Резерв;
    Если Не Условия.Допустимо(Объем) Тогда
        Возврат Ложь;
    КонецЕсли;
    Заявка.Откуда.Резерв = Заявка.Откуда.Резерв - Объем;
    Заявка.Куда.Резерв = Заявка.Куда.Резерв + Объем;
    Возврат Истина;
КонецФункции
`,
			"Условия": `Функция Допустимо(Количество) Экспорт
    // Нижняя граница для операций между складами.
    Возврат Количество > 0;
КонецФункции
`,
		}, want: []string{"Логистика", "Условия"}, lines: []int{1, 2}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range tc.docs {
				mkBSLFile(t, dir, "CommonModules/"+name+"/Ext/Module.bsl", body)
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, limit := range []int{1, 2, 40} {
				got, st, sel, err := idx.SearchWithSelection(SearchParams{Query: tc.query, Limit: limit})
				if err != nil || st.Unreadable != 0 || st.Total != len(tc.want) || len(got) != min(limit, len(tc.want)) {
					t.Errorf("limit=%d total=%d visible=%d unreadable=%d err=%v", limit, st.Total, len(got), st.Unreadable, err)
				}
				for i, m := range got[:min(len(got), len(tc.want))] {
					if m.Module != "ОбщийМодуль."+tc.want[i]+".Модуль" || m.Line != tc.lines[i] || m.Context == "" || m.LinesMatched == 0 {
						t.Errorf("limit=%d got %s L%d at %d", limit, m.Module, m.Line, i)
					}
				}
				if len(sel.LexicalVerificationMatches(got)) < len(got) {
					t.Error("lost verification window")
				}
			}
		})
	}
}

// Consent to remove a lexical comment is per interval, never per query.
func TestMethodVotes(t *testing.T) {
	dir := t.TempDir()
	const q = "сверить по договорам"
	const s = "Функция СверитьПоДоговору(Запись, Образец) Экспорт\nВозврат Запись.Договор = Образец.Договор;\nКонецФункции\n"
	const d = "Функция СверитьПоСчету(Запись, Образец) Экспорт\n// Сверить по счету\nВозврат Запись.Счет = Образец.Счет;\nКонецФункции\n"
	const other = "Функция ИмяГруппы(Группа)\nВозврат Строка(Группа);\nКонецФункции\n"
	p := strings.NewReplacer("Счет", "Код", "счет", "код").Replace(d)
	docs := map[string]string{"S": s, "D": d, "P": p, "Other": other, "Note": "// После S.СверитьПоДоговору нужна P.СверитьПоКоду.\n"}
	id := func(k string) string { return "ОбщийМодуль." + k + ".Модуль" }
	for k, text := range docs {
		mkBSLFile(t, dir, "CommonModules/"+k+"/Ext/Module.bsl", text)
	}
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	matches, st, sel, allowed, err := idx.SearchHybridWithSelection(SearchParams{Query: q, Limit: 2}, true)
	if err != nil || len(allowed) != 5 || len(matches) != 2 || st.Total != 3 || matches[0].Module != id("S") {
		t.Fatalf("window %+v %v %v", st, matches, err)
	}
	votes := sel.LexicalVotes(matches)
	if len(votes) != 3 || len(sel.LexicalVerificationMatches(matches)) != 3 || !votes[1].ProposedRemoval || !votes[2].ProposedRemoval || votes[0].Strength == 0 {
		t.Fatal(votes)
	}
	rm := func(k string) RankedMethod {
		sum := sha256.Sum256([]byte(docs[k]))
		return RankedMethod{id(k), 1, 3, 0, &sum}
	}
	checks := []MethodCheck{{rm("S"), rm("D"), "СверитьПоДоговору", "СверитьПоСчету"}, {rm("S"), rm("P"), "СверитьПоДоговору", "СверитьПоКоду"}, {rm("S"), rm("Other"), "СверитьПоДоговору", "ИмяГруппы"}}
	got, err := idx.CheckMethodVotes(t.Context(), sel, idx.gensig, q, []RankedMethod{rm("S"), rm("D")}, checks)
	if err != nil || len(got) != 3 || !got[0].Allowed || got[1].Allowed || got[2].LexicalVote == nil || *got[2].LexicalVote || got[0].LexicalVote == nil || !*got[0].LexicalVote {
		t.Fatalf("verdict %+v %v", got, err)
	}
	wrong := rm("D")
	wrong.Source = rm("P").Source
	if _, err := idx.CheckMethodVotes(t.Context(), sel, idx.gensig, q, []RankedMethod{wrong}, nil); !errors.Is(err, ErrDumpSourceChanged) {
		t.Fatalf("SHA conflict %v", err)
	}
	for _, limit := range []int{1, 40} {
		params := SearchParams{Query: q, Limit: limit}
		got, _, selected, _, err := idx.SearchHybridWithSelection(params, false)
		if err != nil || len(got) != min(limit, 3) {
			t.Fatal(err, got)
		}
		for _, k := range []string{"S", "P", "D"} {
			changed := rm(k)
			sum := sha256.Sum256([]byte(docs[k] + "// changed"))
			changed.Source = &sum
			if _, err := idx.CheckMethodVotes(t.Context(), selected, idx.gensig, q, []RankedMethod{changed}, nil); !errors.Is(err, ErrDumpSourceChanged) {
				t.Fatalf("limit=%d source=%s conflict %v", limit, k, err)
			}
		}
		if _, err := idx.CheckMethodVotes(t.Context(), selected, idx.gensig, q, []RankedMethod{rm("S"), rm("D"), rm("P")}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := idx.IndexDocWithMeta(id("D"), d, "ОбщийМодуль", "Модуль"); err != nil {
		t.Fatal(err)
	}
	if _, err := idx.CheckMethodVotes(t.Context(), sel, idx.gensig, q, nil, nil); !errors.Is(err, ErrDumpSourceChanged) {
		t.Fatalf("revision conflict %v", err)
	}
}

func TestSmartWeakModule(t *testing.T) {
	const target = "Функция СверитьВалюту(Платеж, Заявка) Экспорт\nВозврат Платеж.Валюта = Заявка.Валюта;\nКонецФункции\n"
	const other = "Функция ПолеАдрес(Факт, План) Экспорт\n// Сверить при загрузке.\nВозврат Факт.Адрес = План.Адрес;\nКонецФункции\n"
	const helper = "Функция ДатаИмпорта(Пакет) Экспорт\nВозврат Пакет.ДатаЗагрузки;\nКонецФункции\n"
	for _, tc := range []struct {
		name, body, note string
		keep             bool
	}{
		{"neutral", other + helper, "", false},
		{"reversed", helper + other, "", false},
		{"external", other + helper, "// Для проверки необходима D.ПолеАдрес.\n", true},
		{"internal", other + strings.Replace(helper, "Пакет.ДатаЗагрузки", "ПолеАдрес(Пакет,Пакет)", 1), "", true},
		{"second-hit", other + strings.Replace(helper, "ДатаЗагрузки", "Валюта", 1), "", true},
		{"instruction", other + strings.Replace(helper, "Возврат", "// Сверить после чтения.\nВозврат", 1), "", true},
		{"outside", other + helper + "// Проверьте D.ПолеАдрес.\n", "", true},
		{"ambiguous", other + other, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/S/Ext/Module.bsl", target)
			mkBSLFile(t, dir, "CommonModules/D/Ext/Module.bsl", tc.body)
			if tc.note != "" {
				mkBSLFile(t, dir, "CommonModules/N/Ext/Module.bsl", tc.note)
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			want := 1
			if tc.keep {
				want++
			}
			for _, k := range []int{1, 2, 40} {
				rows, stats, _, err := idx.SearchWithSelection(SearchParams{Query: "сверить валюту", Limit: k})
				if err != nil || stats.Total != want || len(rows) != min(want, k) || rows[0].Module != "ОбщийМодуль.S.Модуль" || len(rows) > 1 && rows[1].Module != "ОбщийМодуль.D.Модуль" {
					t.Errorf("k=%d: %v %+v %+v", k, err, stats, rows)
				}
			}
		})
	}
}

func TestMethodVoteSources(t *testing.T) {
	const s = "Функция СверитьПоДоговору(Запись, Образец) Экспорт\nДоговор = Запись.Договор;\nВозврат Договор = Образец.Договор И Сроки.Действует(Договор);\nКонецФункции\n"
	const d = "Функция СверитьПоСчету(Запись, Образец) Экспорт\n// Сверить по счету\nВозврат Запись.Счет = Образец.Счет;\nКонецФункции\n"
	const dest = "Функция Действует(Договор) Экспорт\nВозврат Договор > 0;\nКонецФункции\n"
	const q = "сверить по договорам"
	id := func(k string) string { return "ОбщийМодуль." + k + ".Модуль" }
	rm := func(k, text string) RankedMethod {
		sum := sha256.Sum256([]byte(text))
		return RankedMethod{id(k), 1, strings.Count(text, "\n"), 1, &sum}
	}
	for _, name := range []string{"rejected", "linked", "partial"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			query, source, other, owner, method := q, s, d, "Сроки", "Действует"
			text := dest
			switch name {
			case "rejected":
				text = strings.Replace(text, "Договор > 0", "Истина", 1)
			case "partial":
				query = "сверить записи по договорам"
				other = strings.Replace(d, "Сверить по счету", "Сверить записи по счету", 1)
				source = strings.Replace(s, " И Сроки.Действует(Договор)", "", 1)
				text, owner, method = source, "A", "СверитьПоДоговору"
			}
			for key, body := range map[string]string{"S": source, "D": other, owner: text} {
				mkBSLFile(t, dir, "CommonModules/"+key+"/Ext/Module.bsl", body)
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			rows, _, sel, _, err := idx.SearchHybridWithSelection(SearchParams{Query: query, Limit: 40}, false)
			if err != nil {
				t.Fatal(err)
			}
			seen := false
			for _, v := range sel.LexicalVotes(rows) {
				seen = seen || v.Match.Module == id(owner)
			}
			if seen != (name != "rejected") || idx.contentByName[id(owner)].revision == 0 {
				t.Fatalf("candidate read or admission: %s seen=%v %+v", name, seen, rows)
			}
			if !seen {
				if _, err := idx.CheckMethodVotes(t.Context(), sel, idx.gensig, query, []RankedMethod{rm(owner, text+"// changed")}, nil); !errors.Is(err, ErrDumpSourceChanged) {
					t.Errorf("missed hidden source: %v", err)
				}
				if _, err := idx.CheckMethodVotes(t.Context(), sel, idx.gensig, query, []RankedMethod{rm(owner, text)}, nil); err != nil {
					t.Fatal(err)
				}
				if err := idx.IndexDocWithMeta(id(owner), text, "ОбщийМодуль", "Модуль"); err != nil {
					t.Fatal(err)
				}
				if _, err := idx.CheckMethodVotes(t.Context(), sel, idx.gensig, query, nil, nil); !errors.Is(err, ErrDumpSourceChanged) {
					t.Errorf("missed hidden revision: %v", err)
				}
				return
			}
			checks := []MethodCheck{{rm("S", source), rm(owner, text), "СверитьПоДоговору", method}}
			got, err := idx.CheckMethodVotes(t.Context(), SearchSelection{}, idx.gensig, query, nil, checks)
			if err != nil || len(got) != 1 {
				t.Fatal(got, err)
			}
			if v := got[0].LexicalVote; v != nil && !*v {
				t.Error("declared an actual lexical candidate absent without a selection")
			}
		})
	}
}

func TestMethodRemovalVeto(t *testing.T) {
	t.Run("alias", func(t *testing.T) {
		const owner = "Функция СравнитьКоды(Левый,Правый)\nВозврат Левый.Код = Правый.Код;\nКонецФункции\n"
		const candidate = "Процедура ПередЗаписью(Отказ) Экспорт\nОтказ = Ложь;\nКонецПроцедуры\n"
		for _, hint := range []string{"", "// Check BeforeWrite.\n"} {
			if MethodRemovalVeto(t.Context(), "сравнить коды", "СравнитьКоды", splitLines(owner+hint), "ПередЗаписью", splitLines(candidate)) != (hint != "") {
				t.Errorf("alias veto on %q", hint)
			}
		}
	})
	const s = "Функция СверитьПоДоговору(Запись, Образец) Экспорт\nВозврат Запись.Договор = Образец.Договор;\nКонецФункции\n"
	const d = "Функция СверитьПоСчету(Запись, Образец) Экспорт\nВозврат Запись.Счет = Образец.Счет;\nКонецФункции\n"
	for _, tc := range []struct {
		name, target, body string
		veto               bool
	}{
		{"negative", s, d, false},
		{"partial", s + "// Учесть счет.\n", d, true},
		{"outside", s, d + "// Вызвать СверитьПоСчету.\n", true},
		{"reverse", s, d + "// Вызвать СверитьПоДоговору.\n", true},
		{"duplicate", s, d + d, true},
		{"target-duplicate", s + s, d, true},
		{"missing", s, s, true},
		{"incomplete", s, d + "Функция Чтение()\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := MethodRemovalVeto(t.Context(), "сверить по договорам", "СверитьПоДоговору", splitLines(tc.target), "СверитьПоСчету", splitLines(tc.body)); got != tc.veto {
				t.Fatalf("veto=%v", got)
			}
		})
	}
}

func TestMethodVetoSharedSubject(t *testing.T) {
	const q = "сверить по договорам"
	const s = "Функция СверитьПоДоговору(Запись, Образец) Экспорт\nВозврат Запись.Договор = Образец.Договор;\nКонецФункции\n"
	const d = "Функция ИмяДоговора(Договор) Экспорт\nВозврат Строка(Договор);\nКонецФункции\n"
	for _, tc := range []struct {
		name, query, target, body string
		veto                      bool
	}{
		{"only-subject", q, s, d, false},
		{"unrelated-question", "сверить по счетам", s, d, true},
		{"incomplete", "сверить по договор", s, d, true},
		{"named-hint", q, s + "// Использовать Модуль.ИмяДоговора.\n", d, true},
		{"self", q, s, d + "// Вызвать ИмяДоговора.\n", true},
		{"instruction", q, s, strings.Replace(d, "Возврат", "// Сверить данные.\nВозврат", 1), true},
		{"unknown", q, s, strings.Replace(d, "Строка", "НеизвестныйМетод", 1), true},
		{"mapping", q, s, strings.Replace(d, "Строка(Договор)", "Таблица.НайтиСтроки(Новый Структура(\"Договор\", Договор))", 1), true},
		{"duplicate", q, s, d + d, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := MethodRemovalVeto(t.Context(), tc.query, "СверитьПоДоговору", splitLines(tc.target), "ИмяДоговора", splitLines(tc.body)); got != tc.veto {
				t.Fatalf("veto=%v", got)
			}
		})
	}
}
