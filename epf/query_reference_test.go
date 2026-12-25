package epf

import (
	"os"
	"strings"
	"testing"
)

func TestNativeQueryReferencesMatchHTTPContract(t *testing.T) {
	http, err := os.ReadFile("../extension/src/HTTPServices/MCPService/Ext/Module.bsl")
	if err != nil {
		t.Fatal(err)
	}
	form, err := os.ReadFile("source/MCPConnector/Forms/Main/Ext/Form/Module.bsl")
	if err != nil {
		t.Fatal(err)
	}
	httpText := strings.ReplaceAll(string(http), "\r\n", "\n")
	formText := strings.ReplaceAll(string(form), "\r\n", "\n")
	if !strings.Contains(formText, "&НаСервере\nФункция ЗапросPOST(ТекстВхода)") ||
		!strings.Contains(formText, `Результат = ЗапросPOST(Запись.Закрыть());`) {
		t.Fatal("query dispatch or server function missing")
	}
	boundary := func(text, endMarker string) string {
		t.Helper()
		start := strings.Index(text, "    ВыдатьСсылки = Ложь;")
		end := strings.Index(text, endMarker)
		if start < 0 || end <= start {
			t.Fatal("query reference block missing")
		}
		return strings.TrimSpace(text[start:end])
	}
	expected := boundary(httpText, "// GET /configuration")
	// The HTTP-only preparation is outside this block. Only its call and the
	// resulting constructor argument differ from the EPF query execution.
	const preparation = "    ТекстДляВыполнения = ПодготовитьТекстЗапросаСЛимитом(ТекстЗапроса, Лимит, Параметры, ВыдатьСсылки);\n"
	const constructor = "Новый Запрос(ТекстДляВыполнения)"
	if strings.Count(expected, preparation) != 1 || strings.Count(expected, constructor) != 1 {
		t.Fatal("expected exactly one HTTP preparation and prepared query constructor")
	}
	expected = strings.Replace(expected, preparation, "", 1)
	expected = strings.Replace(expected, constructor, "Новый Запрос(ТекстЗапроса)", 1)
	expected = strings.NewReplacer(
		"Параметры.", "ПараметрыЗапроса.",
		"ОтветОшибка(400, ОписаниеОшибки());", `ОтветОшибка(400, "native operation refused; check query syntax and native rights");`,
		"Форма = ФормаСсылкиЗапроса(Значение);", "ФормаСсылки = ФормаСсылкиЗапроса(Значение);",
		"СсылкаПараметраЗапроса(Форма)", "СсылкаПараметраЗапроса(ФормаСсылки)",
		"Форма.Ключ", "ФормаСсылки.Ключ",
		"Форма.Имя", "ФормаСсылки.Имя",
		"Форма.UUID", "ФормаСсылки.UUID",
		// Native managed form rejects assignment to the bare UUID name.
		"UUID = UUIDКоличество(Значение.uuid);", "ИдентификаторСсылки = UUIDКоличество(Значение.uuid);",
		`Новый Структура("Ключ,Имя,UUID", Ключ, Значение[Ключ], UUID);`,
		`Новый Структура("Ключ,Имя,UUID", Ключ, Значение[Ключ], ИдентификаторСсылки);`,
		"\nФункция ", "\n&НаСервере\nФункция ",
		"\nПроцедура ", "\n&НаСервере\nПроцедура ",
	).Replace(expected)
	actual := boundary(formText, "&НаСервере\nФункция КонфигурацияGET")
	if actual != expected {
		t.Error("EPF query reference implementation drifted from the accepted HTTP semantics")
	}
}

// TestNativeQueryParametersConvertLikeHTTP: the form keeps its own copy of the function
// that turns ISO strings into dates, and one query must select the same rows either way.
func TestNativeQueryParametersConvertLikeHTTP(t *testing.T) {
	helper := func(path string) string {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, body, found := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "Функция ПреобразоватьЗначениеПараметра(")
		body, _, closed := strings.Cut(body, "КонецФункции")
		if !found || !closed {
			t.Fatalf("%s: ПреобразоватьЗначениеПараметра is missing", path)
		}
		return body
	}
	http := helper("../extension/src/HTTPServices/MCPService/Ext/Module.bsl")
	form := helper("source/MCPConnector/Forms/Main/Ext/Form/Module.bsl")
	if form != http {
		t.Errorf("EPF converts query parameters differently from HTTP:\n%s\nHTTP:\n%s", form, http)
	}
}
