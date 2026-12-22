package dump

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestIssue115RealFormAttributes(t *testing.T) {
	f, err := ParseFormXML("testdata/common_form_password.xml")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Attributes) != 2 || f.Attributes[1].Name != "ДляВнешнегоПользователя" || !reflect.DeepEqual(f.Attributes[1].Types, []string{"xs:boolean"}) {
		t.Fatalf("attributes: %#v", f.Attributes)
	}
}

func TestIssue115TruncatedAttributeReportsPartial(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Form.xml")
	if err := os.WriteFile(path, []byte(`<Form><Attributes><Attribute name="X"><Type><Type>xs:string`), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := ParseFormXML(path)
	if err != nil {
		t.Fatal(err)
	}
	if !f.ParseIncomplete {
		t.Fatal("truncated attribute was reported as complete")
	}
}

func TestIssue115RealTypeSet(t *testing.T) {
	f, err := ParseFormXML("testdata/common_form_auto_query.xml")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range f.Attributes {
		if a.Name == "Контрагент" {
			if !reflect.DeepEqual(a.Types, []string{"cfg:DefinedType.КонтрагентБЭД"}) {
				t.Fatalf("types: %v", a.Types)
			}
			return
		}
	}
	t.Fatal("Контрагент missing")
}
