package dump

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSummarySelectionXML(t *testing.T, root, rel, xml string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}
}

func assertSummarySelectionSource(t *testing.T, summary MetadataSummary, name, rel, xml string) {
	t.Helper()
	want := MetadataSource{Kind: "dump_xml", Path: rel, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(xml)))}
	if summary.Name != name || len(summary.Sources) != 1 || summary.Sources[0] != want {
		t.Fatalf("got name %q and sources %+v, want name %q and source %+v", summary.Name, summary.Sources, name, want)
	}
}

func summarySelectionObjectXML(kind, name string) string {
	return fmt.Sprintf(`<MetaDataObject><%s><Properties><Name>%s</Name><Comment>description</Comment></Properties></%s></MetaDataObject>`, kind, name, kind)
}

func TestMetadataSummaryIdentifiesExternalDescriptors(t *testing.T) {
	for _, tc := range []struct{ kind, folder, other string }{
		{"DataProcessor", "DataProcessors", "ExternalReport"},
		{"Report", "Reports", "ExternalDataProcessor"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			root := summaryFixture(t)
			const name = "Watering"
			path := tc.folder + "/" + name + ".xml"
			selection := MetadataSelection{Kind: "object", ObjectType: tc.kind, Name: name}
			external := "External" + tc.kind
			for _, example := range []struct {
				label, xml string
				identified bool
			}{
				{"matching", summarySelectionObjectXML(external, name), true},
				{"other kind", summarySelectionObjectXML(tc.other, name), false},
				{"other name", summarySelectionObjectXML(external, "Other"), false},
				{"trailing text", summarySelectionObjectXML(external, name) + " extra", false},
			} {
				t.Run(example.label, func(t *testing.T) {
					writeSummarySelectionXML(t, root, path, example.xml)
					_, err := ReadMetadataSummary(t.Context(), root, selection)
					if err == nil || strings.Contains(err.Error(), external) != example.identified {
						t.Fatalf("expected refusal with external kind named = %v, got %v", example.identified, err)
					}
				})
			}
			ordinary := summarySelectionObjectXML(tc.kind, name)
			writeSummarySelectionXML(t, root, path, ordinary)
			summary, err := ReadMetadataSummary(t.Context(), root, selection)
			if err != nil {
				t.Fatal(err)
			}
			assertSummarySelectionSource(t, summary, name, path, ordinary)
		})
	}
}

func TestMetadataSummaryRefusesExplicitExternalTypes(t *testing.T) {
	root := summaryFixture(t)
	for _, kind := range []string{"ExternalDataProcessor", "ExternalReport"} {
		selection := MetadataSelection{Kind: "object", ObjectType: kind, Name: "Absent"}
		_, err := ReadMetadataSummary(t.Context(), root, selection)
		if err == nil || !strings.Contains(err.Error(), kind) {
			t.Errorf("expected refusal naming the requested kind %q even with no descriptor, got %v", kind, err)
		}
	}
}

func TestMetadataSummaryObjectCaseAndSourceSpelling(t *testing.T) {
	for _, tc := range []struct {
		label, query, name, path string
		wrapped, caseInsensitive bool
	}{
		{label: "exact", query: "Currencies", name: "Currencies", path: "Catalogs/Currencies.xml"},
		{label: "mixed Latin", query: "cUrReNcIeS", name: "Currencies", path: "Catalogs/Currencies.xml"},
		{label: "lower Cyrillic wrapped", query: "валюты", name: "Валюты", path: "Wrapped/Catalogs/Валюты.xml", wrapped: true},
		{label: "legacy singular", query: "LeGaCy", name: "Legacy", path: "Catalog/lEgAcY/Ext/LEGACY.xml"},
		{label: "fixed layout spelling", query: "Legacy", name: "Legacy", path: "catalogs/Legacy/eXT/Legacy.xml", caseInsensitive: true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			root := t.TempDir()
			config := "Configuration.xml"
			if tc.wrapped {
				config = "Wrapped/Configuration.xml"
			}
			writeSummarySelectionXML(t, root, config, summarySelectionObjectXML("Configuration", "Fixture"))
			xml := summarySelectionObjectXML("Catalog", tc.name)
			writeSummarySelectionXML(t, root, tc.path, xml)
			if tc.caseInsensitive {
				if _, err := os.Stat(filepath.Join(root, "Catalogs", "Legacy", "Ext")); os.IsNotExist(err) {
					t.Skip("filesystem requires the fixed layout components to match case")
				} else if err != nil {
					t.Fatal(err)
				}
			}
			selection := MetadataSelection{Kind: "object", ObjectType: "Catalog", Name: tc.query}
			got, err := ReadMetadataSummary(t.Context(), root, selection)
			if err != nil {
				t.Fatal(err)
			}
			if got.Selection != selection {
				t.Fatalf("selection %+v, want %+v", got.Selection, selection)
			}
			assertSummarySelectionSource(t, got, tc.name, tc.path, xml)
		})
	}
}

func TestMetadataSummaryObjectCaseVariantsAreAmbiguous(t *testing.T) {
	root := summaryFixture(t)
	first := "Catalogs/Currencies.xml"
	second := "Catalogs/currencies.xml"
	writeSummarySelectionXML(t, root, first, summarySelectionObjectXML("Catalog", "Currencies"))
	if _, err := os.Stat(filepath.Join(root, second)); !os.IsNotExist(err) {
		if err != nil {
			t.Fatal(err)
		}
		t.Skip("fixture filesystem does not distinguish case variants")
	}
	writeSummarySelectionXML(t, root, second, summarySelectionObjectXML("Catalog", "currencies"))
	selection := MetadataSelection{Kind: "object", ObjectType: "Catalog", Name: "Currencies"}
	if _, err := ReadMetadataSummary(t.Context(), root, selection); err == nil || !strings.Contains(err.Error(), "не удалось однозначно определить объект") {
		t.Fatalf("two descriptors for an exact-case request must be ambiguous, got %v", err)
	}
}

func TestMetadataSummaryUsesPrimaryBesideAuxiliary(t *testing.T) {
	for _, tc := range []struct{ folder, kind, name, auxiliary string }{
		{"Catalogs", "Catalog", "Help", nativeHelpDescriptor},
		{"Roles", "Role", "Rights", `<Rights xmlns="http://v8.1c.ru/8.2/roles"/>`},
		{"CommonForms", "CommonForm", "Form", `<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"/>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := summaryFixture(t)
			primary := tc.folder + "/" + tc.name + ".xml"
			legacy := tc.folder + "/" + tc.name + "/Ext/" + tc.name + ".xml"
			description := summarySelectionObjectXML(tc.kind, tc.name)
			writeSummarySelectionXML(t, root, primary, description)
			writeSummarySelectionXML(t, root, legacy, tc.auxiliary)
			selection := MetadataSelection{Kind: "object", ObjectType: tc.kind, Name: tc.name}
			assertPrimary := func() {
				t.Helper()
				got, err := ReadMetadataSummary(t.Context(), root, selection)
				if err != nil {
					t.Fatal(err)
				}
				assertSummarySelectionSource(t, got, tc.name, primary, description)
				if len(got.Properties) != 1 || got.Properties[0] != (MetadataProperty{Name: "Comment", Value: "description"}) {
					t.Fatalf("wrong primary properties: %+v", got.Properties)
				}
			}
			assertPrimary()
			if tc.name == "Help" {
				writeSummarySelectionXML(t, root, legacy, tc.auxiliary+" ordinary text")
				if _, err := ReadMetadataSummary(t.Context(), root, selection); err == nil {
					t.Error("auxiliary with trailing text was accepted")
				}
				writeSummarySelectionXML(t, root, legacy, tc.auxiliary)
				assertPrimary()
				writeSummarySelectionXML(t, root, primary, description+" ordinary text")
				if _, err := ReadMetadataSummary(t.Context(), root, selection); err == nil {
					t.Error("primary XML with trailing text was accepted beside the valid auxiliary")
				}
				writeSummarySelectionXML(t, root, primary, description)
				assertPrimary()
			}
		})
	}
}

func TestMetadataSummaryObjectSelectionRefusalsRecover(t *testing.T) {
	description := summarySelectionObjectXML("Catalog", "Help")
	for _, tc := range []struct{ name, primary, legacy string }{
		{"missing", "", ""},
		{"auxiliary alone", "", nativeHelpDescriptor},
		{"wrong name", summarySelectionObjectXML("Catalog", "Other"), ""},
		{"malformed primary beside description", "<Catalog>", description},
		{"wrong kind beside primary", description, summarySelectionObjectXML("Role", "Help")},
		{"unknown auxiliary root", description, `<Notice/>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := summaryFixture(t)
			primary, legacy := "Catalogs/Help.xml", "Catalogs/Help/Ext/Help.xml"
			files := map[string]string{primary: tc.primary, legacy: tc.legacy}
			for rel, data := range files {
				if data != "" {
					writeSummarySelectionXML(t, root, rel, data)
				}
			}
			selection := MetadataSelection{Kind: "object", ObjectType: "Catalog", Name: "Help"}
			if _, err := ReadMetadataSummary(t.Context(), root, selection); err == nil {
				t.Error("invalid object source was accepted")
			}
			for rel, want := range files {
				path := filepath.Join(root, rel)
				got, err := os.ReadFile(path)
				if want == "" {
					if !os.IsNotExist(err) {
						t.Fatalf("absent %s changed: %v", rel, err)
					}
				} else if err != nil || string(got) != want {
					t.Fatalf("fixture %s changed: %v", rel, err)
				}
			}
			writeSummarySelectionXML(t, root, primary, description)
			writeSummarySelectionXML(t, root, legacy, nativeHelpDescriptor)
			got, err := ReadMetadataSummary(t.Context(), root, selection)
			if err != nil {
				t.Fatalf("repaired source refused: %v", err)
			}
			assertSummarySelectionSource(t, got, "Help", primary, description)
		})
	}
}

func TestMetadataSummarySubsystemCanonicalAlternatives(t *testing.T) {
	root := summaryFixture(t)
	parent := "Subsystems/Administration.xml"
	child := "Subsystems/Administration/Subsystems/Administration.xml"
	invalidParent := "Subsystems/Spare.xml"
	repeatedOne := "Subsystems/RepeatedOne.xml"
	repeatedTwo := "Subsystems/RepeatedTwo.xml"
	parentXML := summarySelectionObjectXML("Subsystem", "Administration")
	childXML := `<MetaDataObject><Subsystem><Properties><Name>Administration</Name><Content><Item>Catalog.Items</Item></Content></Properties></Subsystem></MetaDataObject>`
	for rel, xml := range map[string]string{
		parent:        parentXML,
		child:         childXML,
		invalidParent: summarySelectionObjectXML("Subsystem", "Spare.Area"),
		"Subsystems/Spare/Subsystems/Administration.xml": childXML,
		repeatedOne:                 summarySelectionObjectXML("Subsystem", "Repeated"),
		repeatedTwo:                 summarySelectionObjectXML("Subsystem", "Repeated"),
		"Subsystems/Shadowed.xml":   summarySelectionObjectXML("Subsystem", "Shadowed"),
		"Subsystems/Operations.xml": summarySelectionObjectXML("Subsystem", "Operations"),
		"Subsystems/Operations/Subsystems/Shadowed.xml": summarySelectionObjectXML("Subsystem", "Shadowed"),
		"Subsystems/OperationsLabel.xml":                summarySelectionObjectXML("Subsystem", "Operations.Shadowed"),
	} {
		writeSummarySelectionXML(t, root, rel, xml)
	}
	selectSubsystem := func(name string) (MetadataSummary, error) {
		return ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "subsystem", Name: name})
	}
	parentName, childName := "Подсистема.Administration", "Подсистема.Administration.Administration"
	const ambiguous = "Значению name соответствует несколько подсистем. Сверьте полный путь нужной подсистемы с XML-выгрузкой."
	const choose = " Если подходящий путь есть в списке, передайте его в name.\n"
	for _, tc := range []struct{ name, want string }{
		{"Absent", errSubsystemNotFound.Error()},
		{"Administration", ambiguous + choose + parentName + ", " + childName},
		{"administration", ambiguous + choose + parentName + ", " + childName},
		{"Repeated", ambiguous},
		{"Shadowed", ambiguous + choose + "Подсистема.Shadowed"},
		{"Подсистема.Operations.Shadowed", ambiguous},
	} {
		if _, err := selectSubsystem(tc.name); err == nil || err.Error() != tc.want {
			t.Errorf("select %q returned %v, want %q", tc.name, err, tc.want)
		}
	}
	got, err := selectSubsystem(parentName)
	if err != nil {
		t.Fatal(err)
	}
	assertSummarySelectionSource(t, got, "Administration", parent, parentXML)
	if len(got.Children) != 1 || got.Children[0] != childName {
		t.Fatalf("parent has wrong children: %v", got.Children)
	}
	got, err = selectSubsystem(childName)
	if err != nil {
		t.Fatal(err)
	}
	assertSummarySelectionSource(t, got, "Administration", child, childXML)
	if len(got.Content) != 1 || got.Content[0] != "Справочник.Items" {
		t.Fatalf("child has wrong content: %v", got.Content)
	}
	if got, err := selectSubsystem("Подсистема.Shadowed"); err != nil || got.Name != "Shadowed" {
		t.Fatalf("unshadowed alternative returned %q, %v", got.Name, err)
	}
	if got, err := selectSubsystem("main"); err != nil || got.Name != "Main" {
		t.Fatalf("unique short name returned %q, %v", got.Name, err)
	}
}
