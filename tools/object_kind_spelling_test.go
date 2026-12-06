package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// kindSpellingName is an object name with a letter a dump unpacked on macOS
// spells decomposed, and kindSpellingDecomposed is that spelling of it. Spelled
// by code point, as form_names_nfc_test.go spells its names: the two render
// alike, and a glyph typed here could be stored in either form.
const (
	kindSpellingName       = "Ра\u0439он"
	kindSpellingDecomposed = "Раи\u0306он"
)

// kindSpelling is a kind and a name as a caller may write them, with the kind
// as the table of kinds of the 1C service spells it.
type kindSpelling struct{ kind, name, canonical string }

// kindSpellings pairs a kind in another case with kindSpellingName composed and
// decomposed. The first spelling of each kind is the canonical one.
func kindSpellings(t *testing.T) []kindSpelling {
	t.Helper()
	if kindSpellingDecomposed == kindSpellingName || dump.NFC(kindSpellingDecomposed) != kindSpellingName {
		t.Fatalf("%+q is not the decomposed spelling of %+q", kindSpellingDecomposed, kindSpellingName)
	}
	var spellings []kindSpelling
	for _, kind := range [][2]string{
		{"Catalog", "Catalog"}, {"catalog", "Catalog"}, {"CATALOG", "Catalog"},
		{"Catalogs", "Catalog"}, {"Справочник", "Catalog"}, {"Справочники", "Catalog"},
		{"InformationRegisters", "InformationRegister"}, {"РегистрСведений", "InformationRegister"}, {"РегистрыСведений", "InformationRegister"},
		{"DefinedType", "DefinedType"}, {"definedtype", "DefinedType"}, {"DEFINEDTYPE", "DefinedType"},
	} {
		for _, name := range []string{kindSpellingName, kindSpellingDecomposed} {
			spellings = append(spellings, kindSpelling{kind[0], name, kind[1]})
		}
	}
	return spellings
}

// TestObjectStructureHandler_KindAndNameAsWritten: get_object_structure asks the
// service for the object under the canonical spelling of its kind and name,
// however the caller wrote them, and a subsystem written in another case is
// still read from the dump, under its composed name.
func TestObjectStructureHandler_KindAndNameAsWritten(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		// The path is in the answer, so an answer tells which object was asked for.
		_ = json.NewEncoder(w).Encode(map[string]any{"name": kindSpellingName, "synonym": r.URL.Path})
	}))
	defer srv.Close()
	var offline []string
	handler := NewObjectStructureHandlerWithSource(onec.NewClient(srv.URL, "", ""),
		func(_ context.Context, objectType, objectName string) (onec.ObjectStructure, bool, error) {
			if objectType != "Subsystem" {
				return onec.ObjectStructure{}, false, nil
			}
			offline = append(offline, objectName)
			return onec.ObjectStructure{Name: objectName}, true, nil
		})
	call := func(kind, name string) string {
		t.Helper()
		args, _ := json.Marshal(map[string]string{"object_type": kind, "object_name": name})
		result, err := handler(context.Background(), &mcp.CallToolRequest{
			Params: &mcp.CallToolParamsRaw{Name: "get_object_structure", Arguments: args},
		})
		if err != nil || result.IsError {
			t.Fatalf("%s %+q: %v %v", kind, name, result, err)
		}
		return resultText(t, result)
	}

	answers := map[string]string{}
	for _, s := range kindSpellings(t) {
		asked := len(paths)
		answer := call(s.kind, s.name)
		if want := "/object/" + s.canonical + "/" + kindSpellingName; len(paths) != asked+1 || paths[asked] != want {
			t.Errorf("%s %+q: the service was asked for %+q, want %s", s.kind, s.name, paths[asked:], want)
		}
		if answers[s.canonical] == "" {
			answers[s.canonical] = answer
		}
		if answer != answers[s.canonical] {
			t.Errorf("%s %+q answered differently from %s %s:\n%s", s.kind, s.name, s.canonical, kindSpellingName, answer)
		}
	}

	asked := len(paths)
	kinds := []string{"Subsystem", "subsystem", "SUBSYSTEM", "Subsystems", "Подсистема", "Подсистемы"}
	for _, kind := range kinds {
		for _, name := range []string{kindSpellingName, kindSpellingDecomposed} {
			call(kind, name)
		}
	}
	if want := slices.Repeat([]string{kindSpellingName}, 2*len(kinds)); !slices.Equal(offline, want) || len(paths) != asked {
		t.Errorf("a subsystem was read from the dump under the names %+q, want %+q, and the service was asked for %+q", offline, want, paths[asked:])
	}
}

// TestStorageStructureHandler_KindAndNameAsWritten: get_storage_structure asks
// the service for the object under the canonical spelling of its kind and name,
// however the caller wrote them.
func TestStorageStructureHandler_KindAndNameAsWritten(t *testing.T) {
	fullNames := map[string]string{
		"/storage/Catalog/" + kindSpellingName:             "Справочник." + kindSpellingName,
		"/storage/DefinedType/" + kindSpellingName:         "ОпределяемыйТип." + kindSpellingName,
		"/storage/InformationRegister/" + kindSpellingName: "РегистрСведений." + kindSpellingName,
	}
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		fullName, ok := fullNames[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"name": kindSpellingName, "full_name": fullName, "tables": []any{}})
	}))
	defer srv.Close()
	client := onec.NewClient(srv.URL, "", "")

	for _, s := range kindSpellings(t) {
		asked := len(paths)
		args, _ := json.Marshal(map[string]string{"object_type": s.kind, "object_name": s.name})
		result, err := callStorage(t, client, string(args))
		if err != nil {
			t.Fatalf("%s %+q: %v", s.kind, s.name, err)
		}
		want := "/storage/" + s.canonical + "/" + kindSpellingName
		if len(paths) != asked+1 || paths[asked] != want {
			t.Errorf("%s %+q: the service was asked for %+q, want %s", s.kind, s.name, paths[asked:], want)
		}
		if answer := resultText(t, result); result.IsError || !strings.Contains(answer, fullNames[want]) {
			t.Errorf("%s %+q: the answer is not the storage of %s:\n%s", s.kind, s.name, fullNames[want], answer)
		}
	}
}
