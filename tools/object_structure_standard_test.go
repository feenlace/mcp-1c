package tools

import (
	"strings"
	"testing"
)

func TestObjectStructureRendersStandardAttributes(t *testing.T) {
	const body = `{
        "name":"Items","synonym":"Товары",
        "attributes":[{"name":"Артикул","synonym":"Артикул","type":"Строка"}],
        "standardAttributes":[{"name":"Ссылка","type":"Справочник.Items"},{"name":"Код","type":"Строка"}],
        "tabularParts":[
            {"name":"Lines","attributes":[{"name":"Цена","synonym":"Цена","type":"Число"}],
             "standardAttributes":[{"name":"НомерСтроки","type":"Число"},{"name":"Ссылка","type":"Справочник.Items"}]},
            {"name":"Other","attributes":[{"name":"Количество","synonym":"Количество","type":"Число"}]}
        ]}`
	text := callObjectStructure(t, "Catalog", "Items", "/object/Catalog/Items", body)
	for _, want := range []string{
		"## Стандартные реквизиты\n- **Ссылка** () — Справочник.Items\n- **Код** () — Строка\n",
		"## Реквизиты\n- **Артикул** (Артикул) — Строка\n",
		"### Lines\n- **Цена** (Цена) — Число\n#### Стандартные реквизиты\n- **НомерСтроки** () — Число\n- **Ссылка** () — Справочник.Items\n",
		"### Other\n- **Количество** (Количество) — Число\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing section %q in %q", want, text)
		}
	}
	if strings.Count(text, "Стандартные реквизиты") != 2 {
		t.Errorf("unexpected standard sections: %q", text)
	}
}

func TestObjectStructureAbsentStandardAttributesUnchanged(t *testing.T) {
	const want = "# `Areas` (`Области`)\n\n## Реквизиты\n- **Name** (Имя) — Строка\n\n## Табличные части\n\n### Lines\n- **Value** (Значение) — Число\n"
	for _, optional := range []string{"", `,"standardAttributes":null`, `,"standardAttributes":[]`} {
		body := `{"name":"Areas","synonym":"Области","attributes":[{"name":"Name","synonym":"Имя","type":"Строка"}],
            "tabularParts":[{"name":"Lines","attributes":[{"name":"Value","synonym":"Значение","type":"Число"}]` + optional + `}]` + optional + `}`
		text := callObjectStructure(t, "Catalog", "Areas", "/object/Catalog/Areas", body)
		if text != want {
			t.Errorf("structure changed: got %q want %q", text, want)
		}
	}
}
