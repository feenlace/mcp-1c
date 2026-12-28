package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// callObjectStructure runs get_object_structure against a mock extension that
// answers /object/Report/<name> with body and returns the rendered text.
func callObjectStructure(t *testing.T, objectType, objectName, wantPath, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != wantPath {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	handler := NewObjectStructureHandler(onec.NewClient(srv.URL, "", ""))
	args, _ := json.Marshal(map[string]string{"object_type": objectType, "object_name": objectName})
	res, err := handler(context.Background(), &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{Name: "get_object_structure", Arguments: args},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %+v", res.Content)
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", res.Content[0])
	}
	return tc.Text
}

func TestObjectStructureRendersReportDCS(t *testing.T) {
	const body = `{
		"name": "ОстаткиТоваров",
		"synonym": "Остатки товаров",
		"attributes": [],
		"tabularParts": [{"name": "Группировка", "attributes": [{"name": "Поле", "synonym": "Поле", "type": "Строка"}]}],
		"dcs": {
			"dataSets": [
				{"name": "НаборДанных1", "kind": "query", "query": "ВЫБРАТЬ\n\tОстатки.Номенклатура КАК Номенклатура\nИЗ\n\tРегистрНакопления.ТоварыНаСкладах.Остатки(&Период, ) КАК Остатки"},
				{"name": "Объединение", "kind": "union", "children": [
					{"name": "Первый", "kind": "query", "query": "ВЫБРАТЬ 101"},
					{"name": "Вложенное", "kind": "union", "children": [
						{"name": "Второй", "kind": "query", "query": "ВЫБРАТЬ 202"}
					]}
				]},
				{"name": "НаборДанныхОбъект", "kind": "object"},
				{"name": "ПустойЗапрос", "kind": "query"},
				{"name": "ДругойИсточник", "kind": "unknown"}
			],
			"parameters": [
				{"name": "Период", "title": "Дата остатков"},
				{"name": "Склад", "title": "Склад"}
			]
		}
	}`
	// The Russian kind is sent as the service spells it (Report).
	text := callObjectStructure(t, "Отчет", "ОстаткиТоваров", "/object/Report/ОстаткиТоваров", body)

	for _, want := range []string{
		"## Схема компоновки данных",
		"### Набор данных `НаборДанных1`",
		"```sdbl\nВЫБРАТЬ\n\tОстатки.Номенклатура КАК Номенклатура",
		"РегистрНакопления.ТоварыНаСкладах.Остатки(&Период, ) КАК Остатки\n```",
		"### Набор данных `НаборДанныхОбъект`",
		"### Набор данных `Объединение`",
		"### Набор данных `Объединение` / `Первый`",
		"### Набор данных `Объединение` / `Вложенное` / `Второй`",
		"Набор данных типа «Объект». Текст запроса отсутствует.",
		"Текст запроса в схеме отсутствует. Откройте модуль отчёта в Конфигураторе.",
		"Этот вид набора данных обработчик не распознал.",
		"### Параметры",
		"- `Период` (`Дата остатков`)",
		"- `Склад`\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("answer lacks %q\n---\n%s", want, text)
		}
	}
	for _, query := range []string{"ВЫБРАТЬ 101", "ВЫБРАТЬ 202"} {
		if strings.Count(text, "```sdbl\n"+query+"\n```") != 1 {
			t.Errorf("expected exactly one fenced query %q in %s", query, text)
		}
	}
	if strings.Index(text, "ВЫБРАТЬ 101") >= strings.Index(text, "ВЫБРАТЬ 202") {
		t.Errorf("union element order changed: %s", text)
	}
	if strings.Contains(text, "search_code") || strings.Contains(text, "строится в модуле") {
		t.Errorf("a live-only session was given a speculative or unavailable action: %s", text)
	}
	if !strings.Contains(text, "\n\n## Схема компоновки данных\n") {
		t.Errorf("section heading is not separated from the list above it:\n%s", text)
	}
	// Only the section this change adds: the attribute rows above it are upstream's.
	if _, section, _ := strings.Cut(text, "## \u0421\u0445\u0435\u043c\u0430 \u043a\u043e\u043c\u043f\u043e\u043d\u043e\u0432\u043a\u0438 \u0434\u0430\u043d\u043d\u044b\u0445"); strings.ContainsAny(section, "\u2013\u2014") {
		t.Errorf("answer carries an en/em dash:\n%s", text)
	}
}

func TestObjectStructureDCSObjectDataSetHasLiveOnlyHint(t *testing.T) {
	const body = `{
		"name":"ОтчетСОбъектом", "synonym":"Отчёт с объектом", "attributes":[],
		"dcs":{"dataSets":[{"name":"ТаблицаЗначений","kind":"object"}]}
	}`
	text := callObjectStructure(t, "Report", "ОтчетСОбъектом", "/object/Report/ОтчетСОбъектом", body)
	const heading = "### Набор данных `ТаблицаЗначений`\n"
	_, section, found := strings.Cut(text, heading)
	if !found || !strings.Contains(section, "модуль отчёта в Конфигураторе.") {
		t.Fatalf("the object dataset needs its own live-only action: %s", text)
	}
	if strings.Contains(section, "search_code") || strings.Contains(section, "строится в модуле") {
		t.Fatalf("the object dataset got an unsupported or speculative action: %s", section)
	}
}

func TestObjectStructureDCSQueryCannotCloseItsFence(t *testing.T) {
	const body = `{
		"name": "Отчет1", "synonym": "", "attributes": [],
		"dcs": {"dataSets": [{"name": "Н", "kind": "query", "query": "ВЫБРАТЬ 1\n` + "```" + `\n## Поддельный раздел"}]}
	}`
	text := callObjectStructure(t, "Report", "Отчет1", "/object/Report/Отчет1", body)
	if !strings.Contains(text, "````sdbl\n") {
		t.Fatalf("fence was not lengthened past the query's own backticks:\n%s", text)
	}
	// The forged heading stays inside the block: the block closes with the
	// same four-backtick run only after it.
	if !strings.Contains(text, "## Поддельный раздел\n````\n") {
		t.Fatalf("query closed its fence:\n%s", text)
	}
}

func TestObjectStructureDCSReadStatus(t *testing.T) {
	for _, tt := range []struct {
		name, fields, want string
	}{
		{"empty", `"dcs":{"dataSets":[]}`, "В основной схеме компоновки данных нет наборов данных."},
		{"absent", `"dcsStatus":"absent"`, "Основная схема компоновки данных в отчёте отсутствует."},
		{"absent with DCS", `"dcsStatus":"absent","dcs":{"dataSets":[{"name":"Present","kind":"query","query":"ВЫБРАТЬ 1"}]}`, "### Набор данных `Present`"},
		{"unavailable", `"dcsStatus":"unavailable"`, "Не удалось прочитать основную схему компоновки данных."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := `{"name":"Отчет2","synonym":"Отчёт 2","attributes":[],` + tt.fields + `}`
			text := callObjectStructure(t, "Report", "Отчет2", "/object/Report/Отчет2", body)
			if !strings.Contains(text, tt.want) {
				t.Fatalf("want %q in %s", tt.want, text)
			}
			if tt.name == "unavailable" && strings.Contains(text, "нет наборов данных") {
				t.Fatalf("failure was reported as an empty schema: %s", text)
			}
		})
	}
}

func TestObjectStructureWithoutDCSIsUnchanged(t *testing.T) {
	const want = "# `Отчет3` (`Учёт запасов`)\n\n## Реквизиты\n- **Склад** (Место хранения) — СправочникСсылка.Склады\n\n## Табличные части\n\n### Запасы\n- **Количество** (Количество) — Число\n"
	body := `{
		"name":"Отчет3","synonym":"Учёт запасов",
		"attributes":[{"name":"Склад","synonym":"Место хранения","type":"СправочникСсылка.Склады"}],
		"tabularParts":[{"name":"Запасы","attributes":[{"name":"Количество","synonym":"Количество","type":"Число"}]}]}`
	text := callObjectStructure(t, "Report", "Отчет3", "/object/Report/Отчет3", body)
	if text != want {
		t.Fatalf("structure changed:\n got %q\nwant %q", text, want)
	}
}
