package dump

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestCanonicalKindCoversTheServiceTable reads the table of kinds the 1C service
// finds an object by (НайтиМетаданныеПоТипуИИмени in Module.bsl) and asks for
// every kind of it as the table spells it and in another case: each comes back
// as the table spells it. A name the table does not hold comes back as given,
// a kind with one letter more or one less among them.
func TestCanonicalKindCoversTheServiceTable(t *testing.T) {
	data, err := os.ReadFile(moduleBSLPath(t))
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	start := strings.Index(src, "Функция НайтиМетаданныеПоТипуИИмени(")
	if start < 0 {
		t.Fatal("НайтиМетаданныеПоТипуИИмени is not found in Module.bsl")
	}
	length := strings.Index(src[start:], "Соответствие[ТипОбъекта]")
	if length < 0 {
		t.Fatal("the lookup in the table of kinds is not found in НайтиМетаданныеПоТипуИИмени")
	}
	keys := regexp.MustCompile(`Соответствие\.Вставить\("([A-Za-z]+)"`).FindAllStringSubmatch(src[start:start+length], -1)
	// The table held 17 kinds when this was written: 15 applied ones, DefinedType
	// and Subsystem.
	if len(keys) < 17 {
		t.Fatalf("%d kinds are read from the table of the service", len(keys))
	}
	for _, key := range keys {
		kind := key[1]
		for _, spelling := range []string{kind, strings.ToLower(kind), strings.ToUpper(kind)} {
			if got := CanonicalKind(spelling); got != kind {
				t.Errorf("CanonicalKind(%q) = %q, the service's table spells the kind %q", spelling, got, kind)
			}
		}
		for _, near := range []string{"X" + kind, kind[:len(kind)-1]} {
			if got := CanonicalKind(near); got != near {
				t.Errorf("CanonicalKind(%q) = %q: the service's table holds no such kind", near, got)
			}
		}
	}
	for kind, aliases := range map[string][]string{
		"Catalog":             {"Catalogs", "Справочник", "Справочники"},
		"InformationRegister": {"InformationRegisters", "РегистрСведений", "РегистрыСведений"},
		"DefinedType":         {"DefinedTypes", "ОпределяемыйТип", "ОпределяемыеТипы"},
		"Subsystem":           {"Subsystems", "Подсистема", "Подсистемы"},
	} {
		for _, alias := range aliases {
			for _, spelling := range []string{alias, strings.ToLower(alias), strings.ToUpper(alias)} {
				if got := CanonicalKind(spelling); got != kind {
					t.Errorf("CanonicalKind(%q) = %q, want %q", spelling, got, kind)
				}
			}
		}
	}
	if got := CanonicalKind("commonmodule"); got != "commonmodule" {
		t.Errorf("CanonicalKind(%q) = %q: the service's table holds no such kind", "commonmodule", got)
	}
}
