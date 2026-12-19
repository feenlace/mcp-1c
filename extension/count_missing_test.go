package extension

import (
	"strings"
	"testing"
)

func TestCountMissingObjectDiagnostic(t *testing.T) {
	raw, err := Source.ReadFile(embeddedModul)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Join(bslRoutines(string(raw))["КоличествоPOST"], " ")
	if !strings.Contains(body, `Если ОбъектМД = Неопределено Тогда Возврат ОтветОшибка(400, "selected count object not found"); КонецЕсли;`) {
		t.Fatal("missing count object must produce its own 400 diagnostic")
	}
}
