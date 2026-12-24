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
)

// One name with a short I, composed (NFC) and decomposed (NFD). Spelled by code
// point, as dump/nfc.go spells them: the two render alike, and a glyph typed
// here could be stored in either form.
const (
	settingsNFC = "Настро\u0439ки"
	settingsNFD = "Настрои\u0306ки"
)

// TestFormFromDump_CommonFormNameInEitherNormalForm pins form_name against a
// common form, which is keyed by object_name as the caller spelled it. With
// both written decomposed, form_name used to be composed before the lookup and
// missed the key, and the error listed the very same name as available. The
// names are compared as 1C compares them now; the answer keeps the key as given.
func TestFormFromDump_CommonFormNameInEitherNormalForm(t *testing.T) {
	for _, kind := range []string{"CommonForm", "ОбщаяФорма"} {
		for _, tc := range []struct{ name, object, form string }{
			{"both NFD", settingsNFD, settingsNFD},
			{"object NFD, form NFC", settingsNFD, settingsNFC},
			{"object NFC, form NFD", settingsNFC, settingsNFD},
			{"both NFC", settingsNFC, settingsNFC},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				dumpDir := t.TempDir()
				dir := filepath.Join(dumpDir, "CommonForms", tc.object, "Ext")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "Form.xml"), []byte(formXMLWithTitle("", "Поле")), 0o644); err != nil {
					t.Fatal(err)
				}
				form, _, _, err := formFromDump(t.Context(), dumpDir, kind, tc.object, tc.form)
				if err != nil {
					t.Fatalf("form_name refused: %v", err)
				}
				if form.Name != tc.object || len(form.Elements) != 1 {
					t.Errorf("form = %+v, want the form under object_name as given, with one element", form)
				}
			})
		}
	}
}

// TestNewFormStructureHandler_ServiceKindNameInAnySpelling pins the kind name
// against the choice of source: КритерийОтбора typed with a decomposed short I,
// and a journal kind in lower case, English or Russian, are the same kinds,
// read from the dump without a request to the 1C service, as their usual
// spelling is. They used to miss the kind, send a GET and leave the form in the
// dump unread.
func TestNewFormStructureHandler_ServiceKindNameInAnySpelling(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	for _, tc := range []struct{ kind, dir string }{
		{"Критери\u0439Отбора", "FilterCriteria"},
		{"Критерии\u0306Отбора", "FilterCriteria"},
		{"documentjournal", "DocumentJournals"},
		{"журналдокументов", "DocumentJournals"},
	} {
		kind := tc.kind
		dumpDir := t.TempDir()
		writeDumpForm(t, dumpDir, tc.dir, "Interactions", "ListForm",
			`<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"><ChildItems><Table name="List" id="1"/></ChildItems></Form>`)
		requests.Store(0)
		result, err := callFormHandler(t, srv.URL, dumpDir, kind, "Interactions", "")
		if err != nil {
			t.Fatal(err)
		}
		if text := resultText(t, result); result.IsError || !strings.Contains(text, "# Форма: ListForm") {
			t.Errorf("kind %+q: the form was not read from the dump:\n%s", kind, text)
		}
		if n := requests.Load(); n != 0 {
			t.Errorf("kind %+q: the 1C service was asked %d times", kind, n)
		}
	}
}

// TestNewFormStructureHandler_ObjectNameReachesTheServiceComposed pins the name
// sent to the 1C service: 1C names its metadata composed, so a decomposed
// object_name is sent composed and the object is found.
func TestNewFormStructureHandler_ObjectNameReachesTheServiceComposed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if want := "/form/Catalog/" + settingsNFC; r.URL.Path != want {
			t.Errorf("path = %+q, want %+q", r.URL.Path, want)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "ФормаЭлемента", "title": "Элемент"})
	}))
	t.Cleanup(srv.Close)

	for _, object := range []string{settingsNFC, settingsNFD} {
		result, err := callFormHandler(t, srv.URL, "", "Catalog", object, "")
		if err != nil {
			t.Fatal(err)
		}
		if text := resultText(t, result); result.IsError || !strings.Contains(text, "ФормаЭлемента") {
			t.Errorf("object_name %+q: the service answer is missing:\n%s", object, text)
		}
	}
}

// TestNewFormStructureHandler_ServiceFormNameInAnySpelling pins the merge of
// the 1C reply with the form read from the dump when the two spell one name in
// different normal forms or cases. It is one form: the service's title and command
// stay beside the dump's element. Compared as bytes, the names differed, the
// dump form replaced the reply wholesale and the title and command were lost.
func TestNewFormStructureHandler_ServiceFormNameInAnySpelling(t *testing.T) {
	for _, tc := range []struct{ name, service, onDisk string }{
		{"service NFD, dump NFC", settingsNFD, settingsNFC},
		{"service NFC, dump NFD", settingsNFC, settingsNFD},
		{"both NFD", settingsNFD, settingsNFD},
		{"service in another case", strings.ToLower(settingsNFC), settingsNFC},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name":     tc.service,
					"title":    "Заголовок от сервиса",
					"commands": []map[string]any{{"name": "КомандаОтСервиса", "action": "Выполнить"}},
				})
			}))
			t.Cleanup(srv.Close)
			dumpDir := t.TempDir()
			writeDumpForm(t, dumpDir, "Catalogs", "Валюты", tc.onDisk, formXMLWithTitle("", "Поле"))

			result, err := callFormHandler(t, srv.URL, dumpDir, "Catalog", "Валюты", "")
			if err != nil {
				t.Fatal(err)
			}
			text := resultText(t, result)
			for _, want := range []string{"Заголовок от сервиса", "КомандаОтСервиса", "Поле"} {
				if !strings.Contains(text, want) {
					t.Errorf("the answer lost %q:\n%s", want, text)
				}
			}
		})
	}
}

// TestFormFromDump_FormNameInAnyCase pins form_name and object_name against
// names that differ from the dump in case only: 1C compares names without
// regard to case, so the form is found, the answer names it as the dump lists
// it (an object form) or as object_name gives it (a common form), and the
// names an error lists never include one equal to the name refused. The
// answer used to depend on whether the filesystem ignores case.
func TestFormFromDump_FormNameInAnyCase(t *testing.T) {
	t.Run("common form", func(t *testing.T) {
		dumpDir := t.TempDir()
		dir := filepath.Join(dumpDir, "CommonForms", "Настройки", "Ext")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "Form.xml"), []byte(formXMLWithTitle("", "Поле")), 0o644); err != nil {
			t.Fatal(err)
		}
		form, _, _, err := formFromDump(t.Context(), dumpDir, "CommonForm", "настройки", "Настройки")
		if err != nil {
			t.Fatalf("form_name refused: %v", err)
		}
		if form.Name != "настройки" || len(form.Elements) != 1 {
			t.Errorf("form = %+v, want the form under object_name as given, with one element", form)
		}
	})
	t.Run("object form", func(t *testing.T) {
		dumpDir := t.TempDir()
		writeDumpForm(t, dumpDir, "Catalogs", "Валюты", "ФормаЭлемента", formXMLWithTitle("", "Поле"))
		form, _, _, err := formFromDump(t.Context(), dumpDir, "Catalog", "валюты", "формаэлемента")
		if err != nil {
			t.Fatalf("form_name refused: %v", err)
		}
		if form.Name != "ФормаЭлемента" || len(form.Elements) != 1 {
			t.Errorf("form = %+v, want ФормаЭлемента as listed, with one element", form)
		}
		_, _, _, err = formFromDump(t.Context(), dumpDir, "Catalog", "Валюты", "ФормаСписка")
		if !errors.Is(err, errFormNotInDump) || !strings.Contains(err.Error(), "ФормаЭлемента") {
			t.Errorf("an unknown form_name: err = %v, want not found listing ФормаЭлемента", err)
		}
	})
}

// TestFormFromDump_AutoChoiceByComposedName pins the form picked when form_name
// is empty: the first by the composed name, as a dump of the same configuration
// taken elsewhere picks it. A decomposed short I sorts before every Cyrillic
// letter as bytes, so a dump unpacked on macOS picked Йод over Иволга.
func TestFormFromDump_AutoChoiceByComposedName(t *testing.T) {
	dumpDir := t.TempDir()
	writeDumpForm(t, dumpDir, "Catalogs", "Валюты", "Иволга", formXMLWithTitle("", "Поле"))
	writeDumpForm(t, dumpDir, "Catalogs", "Валюты", "И\u0306од", formXMLWithTitle("", "Поле"))
	form, read, _, err := formFromDump(t.Context(), dumpDir, "Catalog", "Валюты", "")
	if err != nil {
		t.Fatal(err)
	}
	if form.Name != "Иволга" || read.autoChosenForm != "Иволга" {
		t.Errorf("picked %q, want Иволга", form.Name)
	}
}

// TestNewFormStructureHandler_AppliedKindInAnyCase pins an applied kind against
// its case: catalog is Catalog, as 1C compares names. The form is read from the
// dump and the 1C service is asked for /form/Catalog/..., the spelling its
// case-sensitive table of kinds knows, so both spellings get the same answer.
// catalog used to miss the dump (unknown_type) and get a 404 from the service.
func TestNewFormStructureHandler_AppliedKindInAnyCase(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path != "/form/Catalog/Валюты" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "ФормаЭлемента", "title": "Заголовок от сервиса"})
	}))
	t.Cleanup(srv.Close)
	dumpDir := t.TempDir()
	writeDumpForm(t, dumpDir, "Catalogs", "Валюты", "ФормаЭлемента", formXMLWithTitle("", "Поле"))

	answers := map[string]string{}
	kinds := []string{"Catalog", "catalog", "CATALOG", "Catalogs", "Справочник", "Справочники"}
	for _, kind := range kinds {
		result, err := callFormHandler(t, srv.URL, dumpDir, kind, "Валюты", "")
		if err != nil {
			t.Fatal(err)
		}
		answers[kind] = resultText(t, result)
	}
	if !strings.Contains(answers["Catalog"], "Заголовок от сервиса") || !strings.Contains(answers["Catalog"], "Поле") {
		t.Fatalf("control failed: Catalog did not get the service's title and the dump's element:\n%s", answers["Catalog"])
	}
	for _, kind := range kinds[1:] {
		if answers[kind] != answers["Catalog"] {
			t.Errorf("kind %q answered differently from Catalog:\n%s", kind, answers[kind])
		}
	}
	for _, path := range paths {
		if path != "/form/Catalog/Валюты" {
			t.Errorf("the service was asked for %q", path)
		}
	}
}
