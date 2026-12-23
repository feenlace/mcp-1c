package tools

import (
	"strings"
	"testing"
)

// TestNewFormStructureHandler_ExtendedTooltipEventsReachTheAnswer: a field and
// its tooltip handle the same event with the same procedure, and the answer
// tells the two apart, for an English and a Russian kind name.
func TestNewFormStructureHandler_ExtendedTooltipEventsReachTheAnswer(t *testing.T) {
	srv := formHTTPServer(t, "ФормаДокумента", "")
	dumpDir := t.TempDir()
	writeDumpForm(t, dumpDir, "Documents", "Заявка", "ФормаДокумента", `<?xml version="1.0" encoding="UTF-8"?>
<Form xmlns="http://v8.1c.ru/8.3/xcf/logform" version="2.21">
  <ChildItems>
    <LabelField name="Договор" id="1">
      <ExtendedTooltip name="ДоговорРасширеннаяПодсказка" id="2">
        <Events><Event name="URLProcessing">ОткрытьСсылку</Event></Events>
      </ExtendedTooltip>
      <Events><Event name="URLProcessing">ОткрытьСсылку</Event></Events>
    </LabelField>
  </ChildItems>
</Form>`)

	for _, kind := range []string{"Document", "Документ"} {
		result, err := callFormHandler(t, srv.URL, dumpDir, kind, "Заявка", "")
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		text := resultText(t, result)
		for _, want := range []string{
			"- **Договор** (`ExtendedTooltip.URLProcessing`) → ОткрытьСсылку()\n",
			"- **Договор** (`URLProcessing`) → ОткрытьСсылку()\n",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: answer lacks %q:\n%s", kind, want, text)
			}
		}
		if strings.Contains(text, "ДоговорРасширеннаяПодсказка") {
			t.Errorf("%s: the tooltip is listed as an element:\n%s", kind, text)
		}
	}
}
