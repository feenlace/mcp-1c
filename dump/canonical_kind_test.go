package dump

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestCanonicalKindCoversTheServiceTable checks four spellings of every kind
// in the 1C service's metadata table, and verifies that near misses stay unknown.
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
	keys := regexp.MustCompile(`Соответствие\.Вставить\("([A-Za-z]+)",[ \t]*Метаданные\.(\p{L}+)\);`).FindAllStringSubmatch(src[start:start+length], -1)
	// The table held 17 kinds when this was written: 15 applied ones, DefinedType
	// and Subsystem.
	if len(keys) < 17 {
		t.Fatalf("%d kinds are read from the table of the service", len(keys))
	}
	for _, key := range keys {
		kind := key[1]
		plural := objectTypeToDumpDir[kind]
		switch kind {
		case "DefinedType":
			plural = "DefinedTypes"
		case "Subsystem":
			plural = "Subsystems"
		}
		ru := dumpDirNames[plural]
		if ru == "" {
			t.Fatalf("no dump category for service kind %q", kind)
		}
		for _, alias := range []string{kind, plural, ru, key[2]} {
			for _, spelling := range []string{alias, strings.ToLower(alias), strings.ToUpper(alias)} {
				if got := CanonicalKind(spelling); got != kind {
					t.Errorf("CanonicalKind(%q) = %q, want %q", spelling, got, kind)
				}
			}
		}
		for _, near := range []string{"X" + kind, kind[:len(kind)-1]} {
			if got := CanonicalKind(near); got != near {
				t.Errorf("CanonicalKind(%q) = %q: the service's table holds no such kind", near, got)
			}
		}
	}
	if got := CanonicalKind("commonmodule"); got != "commonmodule" {
		t.Errorf("CanonicalKind(%q) = %q: the service's table holds no such kind", "commonmodule", got)
	}
}
