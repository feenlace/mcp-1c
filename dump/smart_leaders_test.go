package dump

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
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
		{"second-comment", q, d, s, "Расчеты", strings.NewReplacer("Контрагент", "Счет", "контрагент", "счет").Replace(d), []hit{target, {"ОбщийМодуль.Расчеты.Модуль", 2}, comment}},
		{"second-declaration", q, d, s, "Акты", "Функция СверитьПоДоговору(Акт, Заказ) Экспорт\n    Возврат ЗначениеЗаполнено(Акт.Договор) И Акт.Договор = Заказ.Договор;\nКонецФункции\n", []hit{{"ОбщийМодуль.Акты.Модуль", 1}, comment, target}},
		{"literal", "сверить по договору", d, s, "", "", []hit{comment, target}},
		{"extra-word", "сверить записи по договорам", d, s, "", "", []hit{comment}},
		{"trailing", q, trailing, s, "", "", []hit{comment, target}},
		{"external-instruction", q, d, s, "Регламент", rule + instruction, []hit{{"ОбщийМодуль.Регламент.Модуль", 5}, comment, target}},
		{"after-method", q, d + "\n" + instruction, s, "Регламент", rule + "// Отчетный месяц определяет дата закрытия периода.\n", []hit{{partners, 6}, target}},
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
			if tc.query == q && tc.direct != trailing {
				allowed, err := idx.AllowsDeclarationPair(t.Context(), idx.gensig, q, partners, operations)
				if err != nil || allowed != (tc.third == "") {
					t.Fatalf("index evidence %v %v", allowed, err)
				}
			}
			for _, limit := range []int{1, 40} {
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
				if _, _, excluded := sel.OriginalDeclarationWindow(got); excluded != (tc.name == "unrelated") {
					t.Errorf("limit %d: exclusion %v", limit, excluded)
				}
				// For an exchanged pair, even a hidden comment must be verified.
				if tc.want[0] == target && tc.third == "" {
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
