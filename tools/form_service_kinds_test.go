package tools

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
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
// that sends the reader to check the address and credentials.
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
		})
	}
}

// TestNewFormStructureHandler_ServiceKindFormsAreRefusedLocally pins every way a
// journal, settings storage or filter criterion form can fail to come from the
// dump: the server runs without --dump, the dump has no such object, the form
// file is there and cannot be read. The 1C service resolves no object of these
// kinds, so none of the cases may reach it: its 404 comes back with advice to
// name the kind CommonForm, which answers a question nobody asked. Each case is
// refused here instead, with its own cause.
func TestNewFormStructureHandler_ServiceKindFormsAreRefusedLocally(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "Object not found"})
	}))
	t.Cleanup(srv.Close)

	const onlyFromDump = "читаются только из выгрузки конфигурации"
	for _, tc := range []struct{ kind, dir string }{
		{"DocumentJournal", "DocumentJournals"},
		{"SettingsStorage", "SettingsStorages"},
		{"FilterCriterion", "FilterCriteria"},
	} {
		oversized := t.TempDir()
		writeDumpForm(t, oversized, tc.dir, "Interactions", "ListForm",
			`<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"><!--`+strings.Repeat("x", 16<<20)+`--></Form>`)
		notADirectory := filepath.Join(t.TempDir(), "dump")
		if err := os.WriteFile(notADirectory, nil, 0o644); err != nil {
			t.Fatal(err)
		}

		for _, c := range []struct {
			name, dumpDir, object, formName string
			want                            []string
		}{
			{"no --dump", "", "Interactions", "", []string{onlyFromDump, "без флага `--dump`"}},
			{"no --dump, form named", "", "Interactions", "ListForm", []string{onlyFromDump, "без флага `--dump`"}},
			{"no such object", t.TempDir(), "Missing", "", []string{onlyFromDump, "`" + dumpReasonNotFound.code() + "`", dumpLegReasonText[dumpReasonNotFound]}},
			{"file too large", oversized, "Interactions", "", []string{onlyFromDump, "`" + dumpReasonTooLarge.code() + "`", dumpLegReasonText[dumpReasonTooLarge]}},
			{"dump is not a directory", notADirectory, "Interactions", "", []string{onlyFromDump, "`" + dumpReasonUnreadable.code() + "`", dumpLegReasonText[dumpReasonUnreadable]}},
		} {
			t.Run(tc.kind+"/"+c.name, func(t *testing.T) {
				requests.Store(0)
				result, err := callFormHandler(t, srv.URL, c.dumpDir, tc.kind, c.object, c.formName)
				if err != nil {
					t.Fatalf("unexpected protocol error: %v", err)
				}
				if !result.IsError {
					t.Fatalf("a form that was not read must be an error result, got:\n%s", resultText(t, result))
				}
				if n := requests.Load(); n != 0 {
					t.Errorf("the 1C service was asked %d times about a kind it does not resolve", n)
				}
				text := resultText(t, result)
				for _, want := range c.want {
					if !strings.Contains(text, want) {
						t.Errorf("the refusal does not carry %q:\n%s", want, text)
					}
				}
				for _, wrong := range []string{"CommonForm", "ОбщаяФорма", "Так отвечает расширение", "тоже не удалось"} {
					if strings.Contains(text, wrong) {
						t.Errorf("the refusal carries %q, which belongs to another failure:\n%s", wrong, text)
					}
				}
				if !strings.HasPrefix(text, "## "+headingForm) {
					t.Errorf("the refusal does not open with the tool heading:\n%s", text)
				}
			})
		}
	}
}

// TestNewFormStructureHandler_ServiceKindUnknownFormNameListsTheForms pins the
// remaining local outcome for these kinds: a form_name the object does not have
// is answered with the object's real forms, as for every other kind, and again
// without a request to the service.
func TestNewFormStructureHandler_ServiceKindUnknownFormNameListsTheForms(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	dumpDir := t.TempDir()
	writeDumpForm(t, dumpDir, "DocumentJournals", "Interactions", "ListForm",
		`<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"/>`)
	result, err := callFormHandler(t, srv.URL, dumpDir, "DocumentJournal", "Interactions", "NoSuchForm")
	if err != nil {
		t.Fatalf("unexpected protocol error: %v", err)
	}
	text := resultText(t, result)
	if !result.IsError || !strings.Contains(text, "ListForm") {
		t.Errorf("an unknown form_name must fail and list the real forms:\n%s", text)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("the 1C service was asked %d times", n)
	}
}

// TestNewFormStructureHandler_ServiceKindNotesDoNotCreditTheService pins the
// notes under a form of these kinds that the dump read badly: a file cut short,
// a file with no form in it, a named form with no composition. Each note used to
// say what the 1C service returned or failed to return, and for these kinds the
// service is never asked.
func TestNewFormStructureHandler_ServiceKindNotesDoNotCreditTheService(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the 1C service was asked: %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	const notAsked = "HTTP-сервис 1С о формах этого вида не запрашивается"
	for _, c := range []struct {
		name, xml, formName, note string
	}{
		{
			"cut short after an element",
			`<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"><ChildItems><Table name="List" id="1"></Table><Broken`,
			"", "прочитан не полностью",
		},
		{
			"cut short before any element",
			`<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"><Broken`,
			"", "прочитан не полностью",
		},
		{"no form in the file", `<NotAForm/>`, "", "описания формы в нём нет"},
		{"named form without composition", `<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"/>`, "ListForm", "не дал состава формы"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dumpDir := t.TempDir()
			writeDumpForm(t, dumpDir, "DocumentJournals", "Interactions", "ListForm", c.xml)
			result, err := callFormHandler(t, srv.URL, dumpDir, "DocumentJournal", "Interactions", c.formName)
			if err != nil {
				t.Fatalf("unexpected protocol error: %v", err)
			}
			text := resultText(t, result)
			if !strings.Contains(text, c.note) {
				t.Fatalf("control failed: the answer does not carry the note %q:\n%s", c.note, text)
			}
			if !strings.Contains(text, notAsked) {
				t.Errorf("the note does not say the service is not asked:\n%s", text)
			}
			for _, wrong := range []string{"вернул HTTP-сервис 1С", "HTTP-сервис 1С их тоже не дал", "HTTP-сервис 1С его тоже не вернул", "HTTP-сервис 1С не вернул"} {
				if strings.Contains(text, wrong) {
					t.Errorf("the note credits the service with %q:\n%s", wrong, text)
				}
			}
		})
	}
}

// TestNewFormStructureHandler_ServiceKindsUnderTheirRussianNames pins the
// Russian names of the three kinds, the names the dump keys their modules by:
// they are the same kinds, as ОбщаяФорма is CommonForm, so the form is read from
// the dump and a missing one is refused locally, without a request.
func TestNewFormStructureHandler_ServiceKindsUnderTheirRussianNames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the 1C service was asked: %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	for _, tc := range []struct{ kind, dir string }{
		{"ЖурналДокументов", "DocumentJournals"},
		{"ЖурналыДокументов", "DocumentJournals"},
		{"DocumentJournals", "DocumentJournals"},
		{"ХранилищеНастроек", "SettingsStorages"},
		{"КритерийОтбора", "FilterCriteria"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dumpDir := t.TempDir()
			writeDumpForm(t, dumpDir, tc.dir, "Interactions", "ListForm",
				`<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"><ChildItems><Table name="List" id="1"/></ChildItems></Form>`)
			result, err := callFormHandler(t, srv.URL, dumpDir, tc.kind, "Interactions", "")
			if err != nil {
				t.Fatal(err)
			}
			if text := resultText(t, result); result.IsError || !strings.Contains(text, "# Форма: ListForm") {
				t.Errorf("the form was not read from the dump:\n%s", text)
			}
			result, err = callFormHandler(t, srv.URL, "", tc.kind, "Interactions", "")
			if err != nil {
				t.Fatal(err)
			}
			if text := resultText(t, result); !result.IsError || !strings.Contains(text, "без флага `--dump`") {
				t.Errorf("without --dump the call was not refused locally:\n%s", text)
			}
		})
	}
}

// TestDumpReasonUnknownTypeNamesEveryAcceptedKindName pins the unknown_type
// sentence against the check it explains: every name of a dump-only kind and of
// the common form, English and Russian, taken from the table the check reads
// (dump.FormKindNames), is accepted by FindFormFiles and named in the sentence.
func TestDumpReasonUnknownTypeNamesEveryAcceptedKindName(t *testing.T) {
	text := dumpLegReasonText[dumpReasonUnknownType]
	kinds := dump.FormKindNames()
	if len(kinds) != 8 {
		t.Fatalf("control failed: FormKindNames = %v, want an English and a Russian name for each of four kinds", kinds)
	}
	for _, kind := range kinds {
		if _, err := dump.FindFormFiles(t.TempDir(), kind, "X"); errors.Is(err, dump.ErrFormUnknownObjectType) {
			t.Fatalf("control failed: %s is not accepted by the check", kind)
		}
		if !strings.Contains(text, kind) {
			t.Errorf("the unknown_type reason does not name %s:\n%s", kind, text)
		}
	}
}
