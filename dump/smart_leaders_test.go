package dump

import (
	"crypto/sha256"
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
			first, tail := direct, 1
			if tc.promote {
				first, tail = extra, 0
			}
			full, st, sel, e := idx.SearchWithSelection(SearchParams{Query: q, Limit: 40})
			if e != nil || len(full) != 2 || st.Total != 2 || full[0].Module != first || sel.SupplementalMatches() != tail || sel.ProtectedMatches() != 0 {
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
		got, _, sel, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: limit})
		if err != nil || len(got) != limit || got[0].Module != decl.Module || got[0].Line != 2 || len(sel.LexicalVerificationMatches(got)) != 2 {
			t.Fatalf("window %+v %v", got, err)
		}
		return sel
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
