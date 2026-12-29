package dump

import (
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
