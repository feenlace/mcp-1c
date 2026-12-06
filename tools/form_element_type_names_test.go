package tools

import (
	"fmt"
	"strings"
	"testing"
)

// TestNewFormStructureHandler_ElementKindsAreNamedInRussian: a submenu, a column
// group and the fields the table of type names used to miss are listed under the
// Russian names of their kinds, as the other elements of a form are.
func TestNewFormStructureHandler_ElementKindsAreNamedInRussian(t *testing.T) {
	kinds := [][2]string{
		{"Popup", "Подменю"},
		{"ColumnGroup", "ГруппаКолонок"},
		{"FormattedDocumentField", "ПолеФорматированногоДокумента"},
		{"PlannerField", "ПолеПланировщика"},
		{"DendrogramField", "ПолеДендрограммы"},
		{"ChartField", "ПолеДиаграммы"},
		{"GanttChartField", "ПолеДиаграммыГанта"},
		{"PeriodField", "ПолеПериода"},
		{"ProgressBarField", "ПолеИндикатора"},
		{"TrackBarField", "ПолеПолосыРегулирования"},
		{"CalendarField", "ПолеКалендаря"},
		{"HTMLDocumentField", "ПолеHTMLДокумента"},
		{"InputField", "ПолеВвода"},
	}
	var items strings.Builder
	for i, kind := range kinds {
		fmt.Fprintf(&items, "\n    <%s name=\"Элемент%d\" id=\"%d\"/>", kind[0], i+1, i+1)
	}
	srv := formHTTPServer(t, "ФормаЭлемента", "Заголовок")
	dumpDir := t.TempDir()
	writeDumpForm(t, dumpDir, "Catalogs", "Валюты", "ФормаЭлемента", `<?xml version="1.0" encoding="UTF-8"?>
<Form xmlns="http://v8.1c.ru/8.3/xcf/logform" version="2.21">
  <ChildItems>`+items.String()+`
  </ChildItems>
</Form>`)

	result, err := callFormHandler(t, srv.URL, dumpDir, "Catalog", "Валюты", "ФормаЭлемента")
	if err != nil {
		t.Fatal(err)
	}
	text := resultText(t, result)
	for i, kind := range kinds {
		if want := fmt.Sprintf("| Элемент%d | %s |", i+1, kind[1]); !strings.Contains(text, want) {
			t.Errorf("the %s element is not listed as %q:\n%s", kind[0], want, text)
		}
	}
}
