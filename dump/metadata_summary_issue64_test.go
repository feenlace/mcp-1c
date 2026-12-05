package dump

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMetadataSummaryObjectTypesAndValues(t *testing.T) {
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
	write("Configuration.xml", `<MetaDataObject><Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects/></Configuration></MetaDataObject>`)

	type enumValue struct {
		Name    string `json:"name"`
		Synonym string `json:"synonym"`
	}
	type response struct {
		Dimensions []MetadataAttribute `json:"dimensions"`
		Resources  []MetadataAttribute `json:"resources"`
		Values     []enumValue         `json:"values"`
		Types      []string            `json:"types"`
		Attributes []MetadataAttribute `json:"attributes"`
		TableParts []MetadataTablePart `json:"table_parts"`
		Warnings   []string            `json:"warnings"`
	}
	read := func(kind, name, properties, children string) response {
		t.Helper()
		doc := fmt.Sprintf(`<MetaDataObject xmlns:v8="http://v8.1c.ru/8.1/data/core"><%s><Properties><Name>%s</Name>%s</Properties><ChildObjects>%s</ChildObjects></%s></MetaDataObject>`, kind, name, properties, children, kind)
		write(filepath.Join(objectTypeToDumpDir[kind], name+".xml"), doc)
		got, err := ReadMetadataSummary(context.Background(), root, MetadataSelection{Kind: "object", ObjectType: kind, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var result response
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	check := func(label string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %#v, want %#v", label, got, want)
		}
	}

	for _, kind := range []string{"InformationRegister", "AccumulationRegister", "AccountingRegister", "CalculationRegister"} {
		t.Run(kind, func(t *testing.T) {
			got := read(kind, "Stock", "", `<Dimension><Properties><Name>Warehouse</Name><Type><v8:Type>cfg:CatalogRef.Warehouses</v8:Type><v8:TypeSet>cfg:DefinedType.GTIN</v8:TypeSet></Type></Properties></Dimension><Resource><Properties><Name>Amount</Name><Type><v8:Type>xs:decimal</v8:Type></Type></Properties></Resource><Attribute><Properties><Name>Note</Name><Type><v8:Type>xs:string</v8:Type></Type></Properties></Attribute><FutureNode/>`)
			check("dimensions", got.Dimensions, []MetadataAttribute{{Name: "Warehouse", Types: []string{"cfg:CatalogRef.Warehouses", "cfg:DefinedType.GTIN"}}})
			check("resources", got.Resources, []MetadataAttribute{{Name: "Amount", Types: []string{"xs:decimal"}}})
			check("attributes", got.Attributes, []MetadataAttribute{{Name: "Note", Types: []string{"xs:string"}}})
			check("warnings", got.Warnings, []string{"unsupported child node: FutureNode"})
		})
	}
	t.Run("Enum", func(t *testing.T) {
		got := read("Enum", "Status", "", `<EnumValue><Properties><Name>Open</Name><Synonym><v8:item><v8:lang>en</v8:lang><v8:content>Open</v8:content></v8:item><v8:item><v8:lang>ru</v8:lang><v8:content>Открыт</v8:content></v8:item></Synonym></Properties></EnumValue><EnumValue><Properties><Name>Closed</Name><Synonym><v8:item><v8:lang>en</v8:lang><v8:content>Closed</v8:content></v8:item></Synonym></Properties></EnumValue><EnumValue><Properties><Name>Empty</Name><Synonym/></Properties></EnumValue>`)
		check("values", got.Values, []enumValue{{"Open", "Открыт"}, {"Closed", "Closed"}, {"Empty", ""}})
		check("warnings", got.Warnings, []string(nil))
	})
	t.Run("Constant", func(t *testing.T) {
		got := read("Constant", "Currency", `<Type><v8:Type>cfg:CatalogRef.Currencies</v8:Type><v8:TypeSet>cfg:DefinedType.Money</v8:TypeSet></Type>`, "")
		check("types", got.Types, []string{"cfg:CatalogRef.Currencies", "cfg:DefinedType.Money"})
		check("warnings", got.Warnings, []string(nil))
	})
	t.Run("Catalog", func(t *testing.T) {
		got := read("Catalog", "Items", "", `<Attribute><Properties><Name>Barcode</Name><Type><v8:TypeSet>cfg:DefinedType.GTIN</v8:TypeSet></Type></Properties></Attribute><Attribute><Properties><Name>PropertyValue</Name><Type><v8:TypeSet>cfg:Characteristic.Properties</v8:TypeSet></Type></Properties></Attribute><Attribute><Properties><Name>Untyped</Name></Properties></Attribute><TabularSection><Properties><Name>Lines</Name></Properties><ChildObjects><Attribute><Properties><Name>Quantity</Name><Type><v8:Type>xs:decimal</v8:Type><v8:TypeSet>cfg:DefinedType.Quantity</v8:TypeSet></Type></Properties></Attribute></ChildObjects></TabularSection><FutureNode/>`)
		check("attributes", got.Attributes, []MetadataAttribute{{Name: "Barcode", Types: []string{"cfg:DefinedType.GTIN"}}, {Name: "PropertyValue", Types: []string{"cfg:Characteristic.Properties"}}, {Name: "Untyped", Types: []string{}}})
		check("table parts", got.TableParts, []MetadataTablePart{{Name: "Lines", Attributes: []MetadataAttribute{{Name: "Quantity", Types: []string{"xs:decimal", "cfg:DefinedType.Quantity"}}}}})
		check("warnings", got.Warnings, []string{"unsupported child node: FutureNode"})
	})
}
