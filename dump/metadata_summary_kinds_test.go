package dump

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// summaryKindElements pairs every dump directory dumpDirNames knows with the
// name of the element its objects are declared by, in their own XML and in the
// <ChildObjects> of Configuration.xml. The 41 kinds of
// testdata/config_child_object_dirs.txt are measured there. Of the six that
// file does not hold, four are kinds of the real dump testdata/nested_real_8327,
// which TestMetadataSummaryOpensEveryObjectOfARealDump reads; Bot and Sequence
// are in no fixture and are spelled by the same rule.
func summaryKindElements(t *testing.T) map[string]string {
	t.Helper()
	elements := readConfigChildObjectDirs(t)
	for dir, element := range map[string]string{
		"CalculationRegisters": "CalculationRegister",
		"ExternalDataSources":  "ExternalDataSource",
		"IntegrationServices":  "IntegrationService",
		"WebSocketClients":     "WebSocketClient",
		"Bots":                 "Bot",
		"Sequences":            "Sequence",
	} {
		elements[dir] = element
	}
	for dir := range dumpDirNames {
		if elements[dir] == "" {
			t.Fatalf("the dump directory %s has no element name here; add its kind to this table", dir)
		}
	}
	if len(elements) != len(dumpDirNames) {
		t.Fatalf("%d kinds are paired with an element and dumpDirNames knows %d", len(elements), len(dumpDirNames))
	}
	return elements
}

// TestMetadataSummaryOpensEveryKindInEverySpelling declares one object of every
// kind and selects each of them the way a caller can: by the key object_counts
// gives its kind, and by the other spellings of the kind, English or Russian,
// singular or plural, in any case, decomposed or padded with spaces.
func TestMetadataSummaryOpensEveryKindInEverySpelling(t *testing.T) {
	const name = "Объект"
	elements := summaryKindElements(t)
	root := t.TempDir()
	write := func(rel, data string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// The subsystem has content, which only the subsystem reader returns, with
	// the kind named in Russian: read as any other object, it would be an
	// unsupported property.
	content, wantContent := "Catalog."+name, "Справочник."+name
	var declared strings.Builder
	for dir, element := range elements {
		declared.WriteString("<" + element + ">" + name + "</" + element + ">")
		props := "<Name>" + name + "</Name>"
		if element == "Subsystem" {
			props += "<Content><Item>" + content + "</Item></Content>"
		}
		write(filepath.Join(dir, name+".xml"), "<MetaDataObject><"+element+"><Properties>"+props+"</Properties><ChildObjects/></"+element+"></MetaDataObject>")
	}
	write("Configuration.xml", "<MetaDataObject><Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects>"+declared.String()+"</ChildObjects></Configuration></MetaDataObject>")

	ctx := context.Background()
	conf, err := ReadMetadataSummary(ctx, root, MetadataSelection{Kind: "configuration"})
	if err != nil {
		t.Fatal(err)
	}
	if len(conf.ObjectCounts) != len(elements) {
		t.Fatalf("object_counts holds %d kinds, the fixture declares %d", len(conf.ObjectCounts), len(elements))
	}

	decompose := strings.NewReplacer(
		string(rune(cyrSmallShortI)), string([]rune{cyrSmallI, combiningBreve}),
		string(rune(cyrCapShortI)), string([]rune{cyrCapI, combiningBreve}),
	)
	for dir, element := range elements {
		if conf.ObjectCounts[element] != 1 {
			t.Errorf("object_counts has no key %s for the kind of %s", element, dir)
			continue
		}
		ru := dumpDirNames[dir]
		plural := categoryRuPlurals[ru]
		spellings := []string{decompose.Replace(ru), decompose.Replace(plural)}
		for _, s := range []string{element, dir, ru, plural} {
			spellings = append(spellings, s, strings.ToLower(s), strings.ToUpper(s), " "+s+" ")
		}
		for _, spelling := range spellings {
			got, err := ReadMetadataSummary(ctx, root, MetadataSelection{Kind: "object", ObjectType: spelling, Name: name})
			if err != nil {
				t.Errorf("%s: object_type %q is refused: %v", element, spelling, err)
				continue
			}
			if want := dir + "/" + name + ".xml"; got.Name != name || len(got.Sources) != 1 || got.Sources[0].Path != want {
				t.Errorf("%s: object_type %q read %+v, want the object of %s", element, spelling, got.Sources, want)
			}
			if element == "Subsystem" && (len(got.Content) != 1 || got.Content[0] != wantContent) {
				t.Errorf("object_type %q read the subsystem as another object: content %q, want [%s]", spelling, got.Content, wantContent)
			}
		}
	}

	// A value that names no kind is refused as before, the configuration itself
	// included: it is not an object of its own dump.
	for _, spelling := range []string{"", "Configuration", configModulePrefix, "Catalogz", "Catalog.Catalog"} {
		_, err := ReadMetadataSummary(ctx, root, MetadataSelection{Kind: "object", ObjectType: spelling, Name: name})
		if err == nil || !strings.Contains(err.Error(), "В object_type укажите поддерживаемый вид") {
			t.Errorf("object_type %q: got %v, want the refusal of an unsupported kind", spelling, err)
		}
	}
}

// TestMetadataSummaryOpensEveryObjectOfARealDump reads the real 8.3.27 dump of
// nestedRealDumpDir the way a caller does: the configuration summary first,
// then every object it counts, selected by the key of object_counts.
func TestMetadataSummaryOpensEveryObjectOfARealDump(t *testing.T) {
	// Every object the <ChildObjects> of its Configuration.xml declares.
	declared := map[string]string{
		"Language":                "Русский",
		"WebSocketClient":         "Клиент1",
		"Document":                "Док1",
		"ChartOfCalculationTypes": "ВидыРасчета",
		"CalculationRegister":     "Начисления",
		"ExternalDataSource":      "Источник1",
		"IntegrationService":      "Сервис1",
	}
	ctx := context.Background()
	conf, err := ReadMetadataSummary(ctx, nestedRealDumpDir, MetadataSelection{Kind: "configuration"})
	if err != nil {
		t.Fatal(err)
	}
	if len(conf.ObjectCounts) != len(declared) {
		t.Fatalf("object_counts = %v, the dump declares %d kinds", conf.ObjectCounts, len(declared))
	}
	for kind, count := range conf.ObjectCounts {
		name, ok := declared[kind]
		if !ok || count != 1 {
			t.Errorf("object_counts[%s] = %d, the dump declares one object of each of %v", kind, count, declared)
			continue
		}
		got, err := ReadMetadataSummary(ctx, nestedRealDumpDir, MetadataSelection{Kind: "object", ObjectType: kind, Name: name})
		if err != nil || got.Name != name {
			t.Errorf("%s %s: got name %q, error %v", kind, name, got.Name, err)
		}
	}
}
