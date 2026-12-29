package dump

import (
	"strings"
	"testing"
)

func TestDirectMethodCall(t *testing.T) {
	const name = "ПолучитьКлюч"
	const other = "ИскатьПоКлючу"
	const query = "получить ключ папки"
	const call = "ИскатьПоКлючу(Ключ)"
	makeMethod := func(signature, body string) []string {
		return splitLines("Функция " + signature + " Экспорт\n" + body + "\nКонецФункции")
	}
	callee := makeMethod(other+"(Ключ)", "Возврат Ключ;")
	for _, test := range []struct {
		name, body string
		want       string
	}{
		{"nested", "Если Пусто(искатьпоключу(КЛЮЧ)) Тогда\nВозврат 1;\nКонецЕсли;", "КЛЮЧ"},
		{"after-literal", "Текст = \"Сервис.\"; Возврат " + call + ";", "Ключ"},
		{"qualified", "Возврат Сервис." + call + ";", ""},
		{"previous-dot", "Сервис. // пояснение\n\n" + call + ";", ""},
		{"constructor", "Результат = Новый " + call + ";", ""},
		{"previous-new", "X = NEW\n" + call + ";", ""},
		{"comment", "// " + call, ""},
		{"string", "Строка = \"" + call + "\";", ""},
		{"multiline", "Текст = \"Пример\n|" + call + "\";", ""},
		{"split-call", "Возврат ИскатьПоКлючу(\nКлюч);", ""},
		{"different-key", "Возврат ИскатьПоКлючу(КлючПапки);", ""},
		{"expression", "Возврат ИскатьПоКлючу(Объект.Ключ);", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := makeMethod(name+"(Папка)", test.body)
			for _, q := range []string{name, query} {
				if got := DirectMethodCallArgument(q, name, target, other, callee); got != test.want {
					t.Fatalf("%q: got %q", q, got)
				}
			}
		})
	}
	target := makeMethod(name+"(Папка)", call)
	for _, q := range []string{"получить ключ папк", "получить папки ключ", "получить ключ", "получить ключ записи"} {
		if DirectMethodCallArgument(q, name, target, other, callee) != "" {
			t.Errorf("unconfirmed query %q", q)
		}
	}
	for _, wrong := range [][]string{callee[:2], append(callee, callee...), makeMethod(other+"(Папка)", call), makeMethod(other+"(Ключ, Вид)", call)} {
		if DirectMethodCallArgument(name, name, target, other, wrong) != "" {
			t.Error("unconfirmed callee")
		}
	}
	if DirectMethodCallArgument(name, name, target[:2], other, callee) != "" || DirectMethodCallArgument(name, name, append(target, target...), other, callee) != "" {
		t.Error("unconfirmed caller")
	}
	first := makeMethod(other+"(Получить)", "Возврат Получить;")
	if DirectMethodCallArgument(name, name, makeMethod(name+"(Папка)", strings.Replace(call, "(Ключ)", "(Получить)", 1)), other, first) != "" {
		t.Error("first component is not a key")
	}
}

func TestDirectMethodCallKey(t *testing.T) {
	const name = "СформироватьКодТовара"
	const other = "НайтиПоКоду"
	target := []string{"Функция " + name + "(Объект)", "Возврат " + other + "(Товара);", "КонецФункции"}
	neighbor := []string{"Функция " + other + "(Товара)", "Возврат Товара;", "КонецФункции"}
	for _, query := range []string{name, "сформировать код товара объекта"} {
		if got := DirectMethodCallArgument(query, name, target, other, neighbor); got != "Товара" {
			t.Errorf("%q: got %q, want actual argument Товара", query, got)
		}
	}
}

func TestDirectMethodCallTrailingDeclaration(t *testing.T) {
	const name = "СоставитьНомер"
	const other = "НайтиПоНомеру"
	target := []string{"Функция " + name + "(Запись)", "Возврат " + other + "(Номер);", "КонецФункции"}
	neighbor := []string{"Функция " + other + "(Номер)", "Возврат Номер;", "КонецФункции"}
	if DirectMethodCallArgument(name, name, target, other, neighbor) != "Номер" {
		t.Fatal("missing initial call")
	}
	for _, body := range [][]string{target, neighbor} {
		body[2] += " Функция Оборванная("
		var closed int
		WalkConfirmedMethods(t.Context(), strings.Join(body, "\n"), func(_ string, function bool, first, last int) {
			if function && first == 1 && last == 3 {
				closed++
			}
		})
		if closed != 1 || DirectMethodCallArgument(name, name, target, other, neighbor) != "" {
			t.Fatal("a closed range can share its last line with an incomplete declaration")
		}
		body[2] = "КонецФункции"
	}
}
