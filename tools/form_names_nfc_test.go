package tools

import (
	"encoding/json"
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
// names are compared composed now; the answer keeps the key as given.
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
				form, _, _, err := formFromDump(dumpDir, kind, tc.object, tc.form)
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

// TestNewFormStructureHandler_ServiceKindNameDecomposed pins the kind name
// against the choice of source: КритерийОтбора typed with a decomposed short I
// is the filter criterion kind, read from the dump without a request to the 1C
// service, as its composed spelling is. It used to miss the kind, send a GET
// and leave the form in the dump unread.
func TestNewFormStructureHandler_ServiceKindNameDecomposed(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	for _, kind := range []string{
		"Критери\u0439Отбора",
		"Критерии\u0306Отбора",
	} {
		dumpDir := t.TempDir()
		writeDumpForm(t, dumpDir, "FilterCriteria", "Interactions", "ListForm",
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

// TestNewFormStructureHandler_ServiceFormNameInEitherNormalForm pins the merge
// of the 1C reply with the form read from the dump when the two spell one name
// in different normal forms. It is one form: the service's title and command
// stay beside the dump's element. Compared as bytes, the names differed, the
// dump form replaced the reply wholesale and the title and command were lost.
func TestNewFormStructureHandler_ServiceFormNameInEitherNormalForm(t *testing.T) {
	for _, tc := range []struct{ name, service, onDisk string }{
		{"service NFD, dump NFC", settingsNFD, settingsNFC},
		{"service NFC, dump NFD", settingsNFC, settingsNFD},
		{"both NFD", settingsNFD, settingsNFD},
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
