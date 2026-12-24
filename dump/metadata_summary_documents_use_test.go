package dump

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

const (
	sequenceDocumentsXML = `<Documents><xr:Item xsi:type="xr:MDObjectRef">Document.Orders</xr:Item><xr:Item xsi:type="xr:MDObjectRef">Document.Возврат</xr:Item></Documents>`
	optionsParameterXML  = `<Use><xr:Item xsi:type="xr:MDObjectRef">Catalog.Stores</xr:Item><xr:Item xsi:type="xr:MDObjectRef">InformationRegister.Limits.Dimension.Store</xr:Item></Use>`
)

// TestMetadataSummaryDocumentsAndUse pins that the documents of a sequence and the
// composition of a functional options parameter are listed in the order of the XML,
// for every accepted spelling of the kind and any case of the name.
func TestMetadataSummaryDocumentsAndUse(t *testing.T) {
	root := summaryFixture(t)
	for _, tc := range []struct {
		kind, name, property, xml string
		want                      []string
		spellings                 []string
	}{
		{"Sequence", "Posting", "Documents", sequenceDocumentsXML, []string{"Document.Orders", "Document.Возврат"},
			[]string{"Sequence", "sequences", "Последовательность", "последовательности"}},
		{"FunctionalOptionsParameter", "Склад", "Use", optionsParameterXML, []string{"Catalog.Stores", "InformationRegister.Limits.Dimension.Store"},
			[]string{"FunctionalOptionsParameter", "functionaloptionsparameters", "ПараметрФункциональныхОпций", "параметрыфункциональныхопций"}},
	} {
		want := map[string][]string{tc.property: tc.want}
		got, _ := issue79Object(t, root, tc.kind, tc.name, tc.xml, "")
		if !reflect.DeepEqual(got.ReferenceLists, want) || len(got.Warnings) != 0 || len(got.Properties) != 0 {
			t.Errorf("%s: %+v", tc.kind, got)
		}
		for _, objectType := range tc.spellings {
			for _, name := range []string{tc.name, strings.ToUpper(tc.name)} {
				summary, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: objectType, Name: name})
				if err != nil || summary.Name != tc.name || !reflect.DeepEqual(summary.ReferenceLists, want) {
					t.Errorf("%s %s: %+v, error %v", objectType, name, summary, err)
				}
			}
		}
		if _, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: tc.kind, Name: "Absent"}); !errors.Is(err, errMetadataMatch) {
			t.Errorf("%s: missing object error = %v", tc.kind, err)
		}
	}
}

func TestMetadataSummaryDocumentsAndUseInExtension(t *testing.T) {
	root := t.TempDir()
	writeSummarySelectionXML(t, root, "Configuration.xml", strings.Replace(eventConfigXML(`<Sequence>Posting</Sequence><FunctionalOptionsParameter>Posting</FunctionalOptionsParameter>`),
		"<Properties>", "<Properties><ObjectBelonging>Adopted</ObjectBelonging>", 1))
	for _, tc := range []struct {
		kind, property, xml string
		want                []string
	}{
		{"Sequence", "Documents", sequenceDocumentsXML, []string{"Document.Orders", "Document.Возврат"}},
		{"FunctionalOptionsParameter", "Use", optionsParameterXML, []string{"Catalog.Stores", "InformationRegister.Limits.Dimension.Store"}},
	} {
		got, _ := issue79Object(t, root, tc.kind, "Posting", `<ObjectBelonging>Adopted</ObjectBelonging>`+tc.xml, "")
		if !reflect.DeepEqual(got.ReferenceLists, map[string][]string{tc.property: tc.want}) || len(got.Warnings) != 0 ||
			!reflect.DeepEqual(got.Properties, []MetadataProperty{{"ObjectBelonging", "Adopted"}}) {
			t.Errorf("%s: %+v", tc.kind, got)
		}
	}
}

// TestMetadataSummaryDocumentsAndUseEdges pins that an empty or scalar property stays
// in properties, as the Use flag of a scheduled job does, and that an unknown node
// keeps its warning beside the values that were read.
func TestMetadataSummaryDocumentsAndUseEdges(t *testing.T) {
	root := summaryFixture(t)
	for _, tc := range []struct {
		label, kind, xml string
		lists            map[string][]string
		properties       []MetadataProperty
		warnings         []string
	}{
		{"empty documents", "Sequence", `<Documents/>`, nil, []MetadataProperty{{"Documents", ""}}, nil},
		{"empty use", "FunctionalOptionsParameter", `<Use/>`, nil, []MetadataProperty{{"Use", ""}}, nil},
		{"scalar use", "ScheduledJob", `<Use>true</Use>`, nil, []MetadataProperty{{"Use", "true"}}, nil},
		{"mixed documents", "Sequence", `<Documents><xr:Item>Document.Orders</xr:Item><xr:Future>value</xr:Future></Documents>`,
			map[string][]string{"Documents": {"Document.Orders"}}, nil, []string{"unsupported complex property: Documents"}},
		{"unknown use", "FunctionalOptionsParameter", `<Use><xr:Future>value</xr:Future></Use>`, nil, nil, []string{"unsupported complex property: Use"}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			got, _ := issue79Object(t, root, tc.kind, "Edge", tc.xml, "")
			if !reflect.DeepEqual(got.ReferenceLists, tc.lists) || !reflect.DeepEqual(got.Properties, tc.properties) || !reflect.DeepEqual(got.Warnings, tc.warnings) {
				t.Errorf("lists %v, properties %v, warnings %v", got.ReferenceLists, got.Properties, got.Warnings)
			}
		})
	}
}
