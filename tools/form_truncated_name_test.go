package tools

import (
	"strings"
	"testing"
)

// TestNewFormStructureHandler_CutHandlerIsNotShown: when Form.xml ends in the middle
// of a handler name, the answer keeps the handlers read before it and says that the
// file was read in part, but does not show the beginning of the name.
func TestNewFormStructureHandler_CutHandlerIsNotShown(t *testing.T) {
	srv := formHTTPServer(t, "ФормаДокумента", "")
	dumpDir := t.TempDir()
	writeDumpForm(t, dumpDir, "Documents", "Заявка", "ФормаДокумента", `<?xml version="1.0" encoding="UTF-8"?>
<Form xmlns="http://v8.1c.ru/8.3/xcf/logform" version="2.21">
  <Events>
    <Event name="OnOpen">ПриОткрытии</Event>
    <Event name="URLProcessing">ОткрытьСтраницу`)

	result, err := callFormHandler(t, srv.URL, dumpDir, "Document", "Заявка", "")
	if err != nil {
		t.Fatal(err)
	}
	text := resultText(t, result)
	for _, want := range []string{"ПриОткрытии()", "Form.xml", "не полностью"} {
		if !strings.Contains(text, want) {
			t.Errorf("answer lacks %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"ОткрытьСтраницу", "URLProcessing"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("answer shows %q:\n%s", unwanted, text)
		}
	}
}
