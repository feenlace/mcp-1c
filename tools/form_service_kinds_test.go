package tools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestFormFromDump_ReadsServiceKindForms pins the kinds that carry object forms
// without being in dump.metadataTypes: a document journal list form or a
// settings storage form used to be refused as an unknown object type.
func TestFormFromDump_ReadsServiceKindForms(t *testing.T) {
	const formXML = `<?xml version="1.0" encoding="UTF-8"?>
<Form xmlns="http://v8.1c.ru/8.3/xcf/logform">
	<ChildItems>
		<Table name="List" id="1"><DataPath>List</DataPath></Table>
	</ChildItems>
</Form>`
	for _, tc := range []struct{ kind, dir string }{
		{"DocumentJournal", "DocumentJournals"},
		{"SettingsStorage", "SettingsStorages"},
		{"FilterCriterion", "FilterCriteria"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dumpDir := t.TempDir()
			writeDumpForm(t, dumpDir, tc.dir, "Interactions", "ListForm", formXML)

			form, _, _, err := formFromDump(dumpDir, tc.kind, "Interactions", "ListForm")
			if err != nil {
				t.Fatal(err)
			}
			if form.Name != "ListForm" || len(form.Elements) != 1 || form.Elements[0].Name != "List" {
				t.Errorf("form = %+v, want ListForm with the List table", form)
			}
		})
	}
}

// TestNewFormStructureHandler_ServiceKindFormsSkipTheService drives the handler:
// the 1C HTTP service has no form endpoint for these kinds and answers 404, so
// a form the dump read must come without a request to it and without the note
// that sends the reader to check the address and credentials. When the dump
// has no such form, the service is asked and the call fails as before.
func TestNewFormStructureHandler_ServiceKindFormsSkipTheService(t *testing.T) {
	const formXML = `<?xml version="1.0" encoding="UTF-8"?>
<Form xmlns="http://v8.1c.ru/8.3/xcf/logform">
	<ChildItems>
		<Table name="List" id="1"><DataPath>List</DataPath></Table>
	</ChildItems>
</Form>`
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "Object not found"})
	}))
	t.Cleanup(srv.Close)

	for _, tc := range []struct{ kind, dir string }{
		{"DocumentJournal", "DocumentJournals"},
		{"SettingsStorage", "SettingsStorages"},
		{"FilterCriterion", "FilterCriteria"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dumpDir := t.TempDir()
			writeDumpForm(t, dumpDir, tc.dir, "Interactions", "ListForm", formXML)

			requests.Store(0)
			result, err := callFormHandler(t, srv.URL, dumpDir, tc.kind, "Interactions", "")
			if err != nil {
				t.Fatalf("the form read from the dump failed: %v", err)
			}
			text := resultText(t, result)
			if !strings.Contains(text, "# Форма: ListForm") || !strings.Contains(text, "List") {
				t.Errorf("the answer does not carry the form from the dump:\n%s", text)
			}
			if n := requests.Load(); n != 0 {
				t.Errorf("the 1C service was asked %d times for a form only the dump has", n)
			}
			if strings.Contains(text, "Запрос к HTTP-сервису 1С завершился ошибкой") {
				t.Errorf("a form read in full carries the service failure note:\n%s", text)
			}

			requests.Store(0)
			if result, err := callFormHandler(t, srv.URL, dumpDir, tc.kind, "Missing", ""); err == nil && !result.IsError {
				t.Error("an object the dump does not have must still fail")
			}
			if n := requests.Load(); n != 1 {
				t.Errorf("with no form in the dump the service was asked %d times, want 1", n)
			}
		})
	}
}
