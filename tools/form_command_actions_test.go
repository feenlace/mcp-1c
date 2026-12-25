package tools

import (
	"strings"
	"testing"
)

// TestNewFormStructureHandler_EveryCommandActionIsShown: a command of an extension
// form may have several actions, and the answer names each of them.
func TestNewFormStructureHandler_EveryCommandActionIsShown(t *testing.T) {
	srv := formHTTPServer(t, "ФормаДокумента", "")
	dumpDir := t.TempDir()
	writeDumpForm(t, dumpDir, "Documents", "Заказ", "ФормаДокумента", `<?xml version="1.0" encoding="UTF-8"?>
<Form xmlns="http://v8.1c.ru/8.3/xcf/logform" version="2.21">
  <Commands>
    <Command name="Печать" id="1">
      <Action callType="Before">др_ПечатьПеред</Action>
      <Action callType="After">др_ПечатьПосле</Action>
    </Command>
    <Command name="Закрыть" id="2">
      <Action>ЗакрытьФорму</Action>
    </Command>
  </Commands>
</Form>`)

	result, err := callFormHandler(t, srv.URL, dumpDir, "Document", "Заказ", "")
	if err != nil {
		t.Fatal(err)
	}
	const want = "## Команды формы\n\n" +
		"- **Печать** → др_ПечатьПеред (callType: `Before`)\n" +
		"- **Печать** → др_ПечатьПосле (callType: `After`)\n" +
		"- **Закрыть** → ЗакрытьФорму\n\n"
	if text := resultText(t, result); !strings.Contains(text, want) {
		t.Errorf("answer lacks\n%s\ngot:\n%s", want, text)
	}
}
