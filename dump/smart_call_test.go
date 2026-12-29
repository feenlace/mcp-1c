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

func TestMethodLinks(t *testing.T) {
	const b11 = `Функция СверитьПоДоговору(Запись, Образец) Экспорт
    Договор = Запись.Договор;
    Если Не ЗначениеЗаполнено(Договор) Тогда
        Возврат Ложь;
    КонецЕсли;
    Совпадает = Договор = Образец.Договор;
    Возврат Совпадает И Сроки.Действует(Договор, Запись.Дата);
КонецФункции`
	const title = `Функция СформироватьНаименование(Товар) Экспорт
    Марка = СокрЛП(Товар.Марка);
    Если ПустаяСтрока(Марка) Тогда
        Возврат "";
    КонецЕсли;
    Имя = Марка + " " + СокрЛП(Товар.Модель);
    Если СтрДлина(Имя) > 100 Или ЗначениеЗаполнено(НайтиПоНаименованию(Имя)) Тогда
        Возврат "";
    КонецЕсли;
    Возврат Имя;
КонецФункции`
	const move = `Функция ПеренестиРезерв(Заявка, КонтрольныйЛимит) Экспорт
    // Между складами передаем согласованное количество.
    Объем = Заявка.Резерв;
    Если Не Условия.Допустимо(Объем) Тогда
        Возврат Ложь;
    КонецЕсли;
    Заявка.Откуда.Резерв = Заявка.Откуда.Резерв - Объем;
    Заявка.Куда.Резерв = Заявка.Куда.Резерв + Объем;
    Возврат Истина;
КонецФункции`
	for _, tc := range []struct{ query, target, body, module, name, callee string }{
		{"сверить по договорам", "СверитьПоДоговору", b11, "Сроки", "Действует", `Функция Действует(Договор, ДатаПроверки) Экспорт
    Возврат ДатаПроверки <= Договор.ДействуетДо;
КонецФункции`},
		{"СформироватьНаименование", "СформироватьНаименование", title, "", "НайтиПоНаименованию", `Функция НайтиПоНаименованию(Имя) Экспорт
    Возврат Справочники.Items.НайтиПоНаименованию(Имя, Истина);
КонецФункции`},
		{"сформировать наименование товара", "СформироватьНаименование", title, "", "НайтиПоНаименованию", `Функция НайтиПоНаименованию(Имя) Экспорт
    Возврат Справочники.Items.НайтиПоНаименованию(Имя, Истина);
КонецФункции`},
		{"перенести резерв между складами", "ПеренестиРезерв", move, "Условия", "Допустимо", `Функция Допустимо(Количество) Экспорт
    // Нижняя граница для операций между складами.
    Возврат Количество > 0;
КонецФункции`},
	} {
		body := splitLines(tc.body)
		module, name := DirectMethodTarget(tc.query, tc.target, body)
		if module != tc.module || name != tc.name || !ConfirmsMethodCall(tc.query, tc.target, body, module, name, splitLines(tc.callee)) {
			t.Errorf("%s resolved %q.%q", tc.query, module, name)
		}
	}
	const q = "перенести резерв между складами"
	const name = "ПеренестиРезерв"
	const assign = "Объем = Заявка.Резерв;"
	callee := splitLines("Функция Допустимо(Количество) Экспорт\nВозврат Количество > 0;\nКонецФункции")
	for _, other := range []string{
		strings.Replace(move, "Допустимо(Объем)", "Допустимо(КонтрольныйЛимит)", 1),
		strings.Replace(move, assign, "Перем Условия;\n"+assign, 1),
		strings.Replace(move, assign, "Если КонтрольныйЛимит > 0 Тогда\n"+assign+"\nКонецЕсли;", 1),
		strings.Replace(move, assign, "Объем = Заявка.Стоимость + 1;", 1),
	} {
		body := splitLines(other)
		if owner, target := DirectMethodTarget(q, name, body); owner != "" || target != "" || ConfirmsMethodCall(q, name, body, "Условия", "Допустимо", callee) {
			t.Errorf("unconfirmed argument or owner: %s.%s, %s", owner, target, body[2])
		}
	}
}

func TestMethodEvidenceRanges(t *testing.T) {
	for _, tc := range []struct {
		text string
		weak []bool
	}{
		{`Функция ОтобратьПоГруппе(Таблица, Группа) Экспорт
    Возврат Таблица.НайтиСтроки(Новый Структура("Группа", Группа));
КонецФункции`, []bool{false}},
		{`Функция ОтобратьПоСкладу(Таблица, Склад) Экспорт
    // Отобрать по складу строки отгрузки.
    Возврат Таблица.НайтиСтроки(Новый Структура("Склад", Склад));
КонецФункции`, []bool{true}},
		{`Функция ОтобратьПоСроку(Таблица, Срок) Экспорт
    Возврат Таблица.НайтиСтроки(Новый Структура("Срок", Срок));
КонецФункции

Функция ИмяГруппы(Группа) Экспорт
    Возврат Строка(Группа);
КонецФункции`, []bool{true, true}},
	} {
		got := AssessMethods(t.Context(), "отобрать по группам", splitLines(tc.text))
		if len(got) != len(tc.weak) {
			t.Fatal(got)
		}
		for i, v := range got {
			if v.Weak != tc.weak[i] || v.Weak == (v.Strength > 0) {
				t.Errorf("%s strength=%d weak=%v", v.Name, v.Strength, v.Weak)
			}
		}
	}
}
