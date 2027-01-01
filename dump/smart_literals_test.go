package dump

import (
	"strings"
	"testing"
)

func TestSmartLiteralConflict(t *testing.T) {
	const left = "Функция ИмяУзла(Код) Экспорт\nТекст = \"западный пункт\";\nВозврат Текст + Строка(Код);\nКонецФункции\n"
	const right = "Функция ОписаниеСтанции(Код) Экспорт\nВозврат \"северный пункт \" + Строка(Код);\nКонецФункции\n"
	const another = "Функция ИмяУзла(Код) Экспорт\nВозврат Строка(Код);\nКонецФункции\n"
	for _, tc := range []struct {
		name, body, note string
		keep             bool
	}{
		{"distinct", left, "", false},
		{"sameDeclaration", left, another, false},
		{"otherCall", left, another + "А = Таблица.ИмяУзла(1);\n", true},
		{"otherHint", left, another + "// вызвать ИмяУзла\n", true},
		{"hint", left + "// Вместо этого используйте северный вариант\n", "", true},
		{"qualifierPart", strings.Replace(left, "западный пункт", "СеверныйПорт пункт", 1), "", true},
		{"otherMatch", left + "// Наш пункт\n", "", true},
		{"sameCall", left + "А = ИмяУзла(1);\n", "", true},
		{"otherMethod", left + strings.ReplaceAll(right, "ОписаниеСтанции", "ИмяСтанции"), "", true},
		{"incomplete", left + "Функция Следующая()\n", "", true},
		{"comparison", strings.Replace(left, "Текст + Строка(Код);", "Текст + Строка(Код) = Значение;", 1), "", true},
		{"overwritten", strings.Replace(left, "Возврат", "Текст = Код;\nВозврат", 1), "", true},
		{"secondCall", left + "А = ОписаниеСтанции(1);\n", "", true},
		{"otherAlias", left, another + "// Поле.ИмяУзлами\n", true},
		{"differentRole", strings.Replace(left, "Текст = \"западный пункт\";", "Записать(\"западный пункт\");", 1), "", true},
		{"partial", strings.Replace(left, "западный пункт", "пункт", 1), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршрут/Ext/Module.bsl", tc.body)
			mkBSLFile(t, dir, "Расширения/Путь/CommonModules/Рейс/Ext/Module.bsl", right)
			if tc.note != "" {
				mkBSLFile(t, dir, "Расширения/Путь/CommonModules/Маршрут/Ext/Module.bsl", tc.note)
			}
			expectedChecks := 2
			if tc.note != "" {
				expectedChecks++
			}
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			const base = "ОбщийМодуль.Маршрут.Модуль"
			const ext = "ext.Путь.ОбщийМодуль.Рейс.Модуль"
			for _, q := range []string{"северный пункт", "западный пункт", "пункт", "южный пункт"} {
				if q != "северный пункт" && tc.name != "distinct" {
					continue
				}
				want := 2
				target := ""
				if q == "северный пункт" && !tc.keep {
					want, target = 1, ext
				}
				if q == "западный пункт" {
					want, target = 1, base
				}
				for _, k := range []int{1, 2, 40} {
					rows, st, sel, err := idx.SearchWithSelection(SearchParams{Query: q, Limit: k})
					if err != nil || st.Total != want || len(rows) != min(want, k) || st.Unreadable != 0 || st.Unscanned != 0 || st.ScopedModules != 0 ||
						target != "" && (rows[0].Module != target || rows[0].Line != 2 || rows[0].LinesMatched != 1 || !strings.Contains(rows[0].Context, q)) {
						t.Errorf("%s k=%d want %d %q got %v %+v %+v", q, k, want, target, err, st, rows)
					}
					if target != "" && len(sel.LexicalVerificationMatches(rows)) != expectedChecks {
						t.Errorf("%s k=%d missing verification", q, k)
					}
				}
			}
		})
	}
}

func TestSmartLiteralDeclarationBudget(t *testing.T) {
	const target = "Функция Вид()\nВозврат \"верхний уровень\";\nКонецФункции\n"
	const other = "Функция Признак()\nВозврат \"нижний уровень\";\nКонецФункции\n"
	const declaration = "Функция Признак()\nВозврат Истина;\nКонецФункции\n"
	for _, n := range []int{2, 3} {
		dir := t.TempDir()
		mkBSLFile(t, dir, "CommonModules/Верх/Ext/Module.bsl", target)
		mkBSLFile(t, dir, "CommonModules/Низ/Ext/Module.bsl", other)
		for _, id := range []string{"Первый", "Второй", "Третий"}[:n] {
			mkBSLFile(t, dir, "CommonModules/"+id+"/Ext/Module.bsl", declaration)
		}
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		for _, k := range []int{1, 40} {
			rows, st, sel, err := idx.SearchWithSelection(SearchParams{Query: "верхний уровень", Limit: k})
			want := 1
			if n > 2 {
				want = 2
			}
			if err != nil || st.Total != want || len(rows) != min(want, k) || n == 2 && len(sel.LexicalVerificationMatches(rows)) != 4 {
				t.Errorf("references=%d k=%d err=%v stats=%+v", n, k, err, st)
			}
		}
	}
}

func TestSmartLiteralRetainsOtherEvidence(t *testing.T) {
	for _, tc := range []struct{ name, query, other string }{
		{"decomposed", "лёгкий пакет", "Возврат \"новый пакет\"; // Поле.ЛЕ\u0308ГКИИ\u0306"},
		{"wholeName", "штрихкод найден", "Возврат \"товар найден\"; // ШтрихКод"},
		{"attestedForm", "заказ принят", "Возврат \"товар принят\"; // Для заказа"},
		{"qualifiedName", "штрихкод найден", "Возврат \"товар найден\"; // См. Поле.ШтрихКод"},
		{"qualifiedForm", "заказ принят", "Возврат \"товар принят\"; // Поле.ИмяЗаказа"},
		{"statement", "заказ принят", "Возврат \"товар принят\" + ИмяЗаказа;"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Маршрут/Ext/Module.bsl", "Функция Вид()\nВозврат \""+tc.query+"\";\nКонецФункции\n")
			mkBSLFile(t, dir, "CommonModules/Путь/Ext/Module.bsl", "Функция Признак()\n"+tc.other+"\nКонецФункции\n")
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			for _, k := range []int{1, 40} {
				rows, st, err := idx.SearchWithStats(SearchParams{Query: tc.query, Limit: k})
				if err != nil || st.Total != 2 || len(rows) != min(2, k) || rows[0].Module != "ОбщийМодуль.Маршрут.Модуль" {
					t.Errorf("k=%d err=%v stats=%+v", k, err, st)
				}
			}
		})
	}
}
