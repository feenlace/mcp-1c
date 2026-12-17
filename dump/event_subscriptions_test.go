package dump

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func eventConfigXML(children string) string {
	return `<MetaDataObject><Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects>` + children + `</ChildObjects></Configuration></MetaDataObject>`
}

func eventObjectXML(kind, name, properties string) string {
	return fmt.Sprintf(`<MetaDataObject xmlns:v8="urn:v8" xmlns:cfg="urn:cfg" xmlns:xs="http://www.w3.org/2001/XMLSchema"><%s><Properties><Name>%s</Name>%s</Properties></%s></MetaDataObject>`, kind, name, properties, kind)
}

func eventSubXML(name, types string) string {
	return eventObjectXML("EventSubscription", name, `<Event>BeforeWrite</Event><Handler>CommonModule.Events.OnWrite</Handler><Source>`+types+`</Source>`)
}

func TestEventSubscriptions(t *testing.T) {
	root := t.TempDir()
	fixtures := map[string]string{
		"Configuration.xml": eventConfigXML(`
			<Document>Orders</Document><Catalog>Orders</Catalog><Catalog>Новый</Catalog><InformationRegister>Sales</InformationRegister><CalculationRegister>Payroll</CalculationRegister>
			<EventSubscription>Register</EventSubscription><EventSubscription>None</EventSubscription><EventSubscription>Mixed</EventSubscription><EventSubscription>All</EventSubscription><EventSubscription>Direct</EventSubscription><EventSubscription>Catalog</EventSubscription>
			<DefinedType>A</DefinedType><DefinedType>B</DefinedType><DefinedType>Shared</DefinedType><DefinedType>Unused</DefinedType><DefinedType>ς</DefinedType>`),
		"Documents/Orders.xml":             eventObjectXML("Document", "Orders", ""),
		"Catalogs/Orders.xml":              eventObjectXML("Catalog", "Orders", ""),
		"Catalogs/Новыи\u0306.xml":         eventObjectXML("Catalog", "Новый", ""),
		"InformationRegisters/Sales.xml":   eventObjectXML("InformationRegister", "Sales", ""),
		"CalculationRegisters/Payroll.xml": eventObjectXML("CalculationRegister", "Payroll", ""),
		"EventSubscriptions/Direct.xml":    eventSubXML("Direct", `<v8:Type>cfg:DocumentObject.Orders</v8:Type><v8:Type>cfg:DocumentJournalManager</v8:Type><v8:Type>cfg:DocumentJournalManager.Sales</v8:Type><v8:Type>cfg:DocumentManager</v8:Type>`),
		"EventSubscriptions/All.xml":       eventSubXML("All", `<v8:TypeSet>cfg:DocumentObject</v8:TypeSet>`),
		"EventSubscriptions/Mixed.xml":     eventSubXML("Mixed", `<v8:TypeSet>cfg:DefinedType.A</v8:TypeSet><v8:TypeSet>cfg:DefinedType.B</v8:TypeSet><v8:Type>cfg:DocumentObject.ORDERS</v8:Type><v8:Type>cfg:DocumentObject.Orders</v8:Type><v8:TypeSet>cfg:DocumentObject</v8:TypeSet>`),
		"EventSubscriptions/Register.xml":  eventSubXML("Register", `<v8:Type>cfg:InformationRegisterRecordSet.Sales</v8:Type><v8:TypeSet>cfg:InformationRegisterRecordSet</v8:TypeSet>`),
		"EventSubscriptions/None.xml":      eventSubXML("None", `<v8:Type>cfg:DocumentManager.Orders</v8:Type><v8:TypeSet>cfg:DocumentManager</v8:TypeSet><v8:Type>cfg:DocumentRef.Orders</v8:Type><v8:Type>cfg:ConstantValueManager.Test</v8:Type><v8:Type>cfg:RecalculationRecordSet.Payroll.Order</v8:Type><v8:TypeSet>cfg:DefinedType.Σ</v8:TypeSet>`),
		"EventSubscriptions/Catalog.xml":   eventObjectXML("EventSubscription", "Catalog", `<Event>OnWrite</Event><Handler>UnparsedHandler</Handler><Source><v8:Type>cfg:CatalogObject.Orders</v8:Type><v8:Type>cfg:CatalogObject.Новыи&#x306;</v8:Type></Source>`),
		"EventSubscriptions/Orphan.xml":    eventSubXML("Orphan", `<v8:TypeSet>cfg:DocumentObject</v8:TypeSet>`),
		"DefinedTypes/A.xml":               eventObjectXML("DefinedType", "A", `<Type><v8:TypeSet>cfg:DefinedType.shared</v8:TypeSet><v8:TypeSet>cfg:DefinedType.B</v8:TypeSet><v8:Type>xs:string</v8:Type><v8:StringQualifiers><v8:Length>9</v8:Length></v8:StringQualifiers></Type>`),
		"DefinedType/B/Ext/B.xml":          eventObjectXML("DefinedType", "B", `<Type><v8:TypeSet>cfg:DefinedType.Shared</v8:TypeSet></Type>`),
		"DefinedTypes/Shared.xml":          eventObjectXML("DefinedType", "Shared", `<Type><v8:Type>cfg:DocumentObject.Orders</v8:Type></Type>`),
		"DefinedTypes/ς.xml":               eventObjectXML("DefinedType", "ς", `<Type><v8:Type>xs:boolean</v8:Type></Type>`),
		"DefinedTypes/Unused.xml":          `broken unused XML`,
	}
	for path, xml := range fixtures {
		writeSummarySelectionXML(t, root, path, xml)
	}
	got, err := ReadEventSubscriptions(t.Context(), root, EventSubscriptionSelection{Name: "orders", ObjectType: "Документ"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Selection != (EventSubscriptionSelection{Name: "Orders", ObjectType: "Document"}) || got.Count != 3 || len(got.Subscriptions) != 3 || len(got.Sources) != 2 || got.Sources[0].Path != "Configuration.xml" || got.Sources[1].Path != "Documents/Orders.xml" {
		t.Fatalf("selection, sources and count: %+v", got)
	}
	want := map[string][]EventSubscriptionMatch{
		"All":    {{Kind: "type_set", Path: []string{"cfg:DocumentObject"}}},
		"Direct": {{Kind: "direct", Path: []string{"cfg:DocumentObject.Orders"}}},
		"Mixed": {
			{Kind: "direct", Path: []string{"cfg:DefinedType.A", "cfg:DefinedType.Shared", "cfg:DocumentObject.Orders"}},
			{Kind: "direct", Path: []string{"cfg:DefinedType.B", "cfg:DefinedType.Shared", "cfg:DocumentObject.Orders"}},
			{Kind: "direct", Path: []string{"cfg:DocumentObject.ORDERS"}},
			{Kind: "type_set", Path: []string{"cfg:DocumentObject"}},
		},
	}
	for i, sub := range got.Subscriptions {
		if sub.Name != []string{"All", "Direct", "Mixed"}[i] || !reflect.DeepEqual(sub.Matches, want[sub.Name]) || sub.Event != "BeforeWrite" || sub.Handler != "CommonModule.Events.OnWrite" || sub.CommonModule != "Events" || sub.Procedure != "OnWrite" || sub.Source.Path != "EventSubscriptions/"+sub.Name+".xml" || len(sub.Source.SHA256) != 64 {
			t.Errorf("unexpected subscription: %+v", sub)
		}
	}
	wantGraph := map[string][]string{
		"cfg:DefinedType.A":      {"cfg:DefinedType.Shared", "cfg:DefinedType.B"},
		"cfg:DefinedType.B":      {"cfg:DefinedType.Shared"},
		"cfg:DefinedType.Shared": {"cfg:DocumentObject.Orders"},
	}
	if !reflect.DeepEqual(got.DefinedTypeSources, wantGraph) {
		t.Errorf("defined type edges %v, want %v", got.DefinedTypeSources, wantGraph)
	}
	for _, tc := range []struct {
		name, kind, sub string
		matches         int
	}{
		{"Orders", "Catalogs", "Catalog", 1},
		{"Новыи\u0306", "", "Catalog", 1},
		{"Sales", "InformationRegister", "Register", 2},
		{"Payroll", "CalculationRegister", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ReadEventSubscriptions(t.Context(), root, EventSubscriptionSelection{Name: tc.name, ObjectType: tc.kind})
			if err != nil || tc.sub == "" && (res.Count != 0 || res.Subscriptions == nil) || tc.sub != "" && (res.Count != 1 || res.Subscriptions[0].Name != tc.sub || len(res.Subscriptions[0].Matches) != tc.matches) {
				t.Fatalf("result %+v, error %v", res, err)
			}
			if tc.sub == "Catalog" && (res.Subscriptions[0].Handler != "UnparsedHandler" || res.Subscriptions[0].CommonModule != "" || res.Subscriptions[0].Procedure != "") {
				t.Fatalf("unexpected handler parsing: %+v", res.Subscriptions[0])
			}
		})
	}
	for _, tc := range []struct{ name, kind, err string }{
		{"Orders", "", "неоднозначное объявление"},
		{"Ghost", "Document", "не объявлен"},
		{"Orders", "DocumentManager", "неподдерживаемый object_type"},
	} {
		_, err := ReadEventSubscriptions(t.Context(), root, EventSubscriptionSelection{Name: tc.name, ObjectType: tc.kind})
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("selecting %s/%s returned %v; want %q", tc.kind, tc.name, err, tc.err)
		}
	}
}

func TestEventSubscriptionsFailuresAndRecovery(t *testing.T) {
	root := t.TempDir()
	config := eventConfigXML(`<Document>Orders</Document><DefinedType>A</DefinedType><DefinedType>B</DefinedType><EventSubscription>First</EventSubscription>`)
	writeSummarySelectionXML(t, root, "Configuration.xml", config)
	writeSummarySelectionXML(t, root, "Documents/Orders.xml", eventObjectXML("Document", "Orders", ""))
	const sub = "EventSubscriptions/First.xml"
	const fixed = `<v8:Type>cfg:DocumentObject.Orders</v8:Type>`
	writeSummarySelectionXML(t, root, sub, eventSubXML("First", `<v8:TypeSet>cfg:DefinedType.A</v8:TypeSet>`))
	writeSummarySelectionXML(t, root, "DefinedTypes/A.xml", eventObjectXML("DefinedType", "A", `<Type><v8:TypeSet>cfg:DefinedType.B</v8:TypeSet></Type>`))
	writeSummarySelectionXML(t, root, "DefinedTypes/B.xml", eventObjectXML("DefinedType", "B", `<Type><v8:Type>cfg:DefinedType.A</v8:Type></Type>`))
	selection := EventSubscriptionSelection{Name: "Orders"}
	checkError := func(root, want string) {
		t.Helper()
		got, err := ReadEventSubscriptions(t.Context(), root, selection)
		if err == nil || !strings.Contains(err.Error(), want) || got.Count != 0 || root != "" && strings.Contains(err.Error(), root) {
			t.Fatalf("got %+v and %v, want error %q and no partial matches", got, err, want)
		}
	}
	checkError(root, "цикл определяемых типов")
	writeSummarySelectionXML(t, root, "DefinedTypes/B.xml", eventObjectXML("DefinedType", "B", `<Type>`+fixed+`</Type>`))
	if got, err := ReadEventSubscriptions(t.Context(), root, selection); err != nil || got.Count != 1 || len(got.Subscriptions[0].Matches[0].Path) != 3 {
		t.Fatalf("repair returned %+v, %v", got, err)
	}
	writeSummarySelectionXML(t, root, "Configuration.xml", strings.Replace(config, `</ChildObjects>`, `<DefinedType>a</DefinedType></ChildObjects>`, 1))
	checkError(root, "неоднозначное объявление DefinedType.A")
	writeSummarySelectionXML(t, root, "Configuration.xml", config)
	for _, tc := range []struct{ xml, want string }{
		{"<bad", "malformed metadata XML"},
		{eventSubXML("First", fixed) + "outside", "malformed metadata XML"},
		{eventSubXML("Second", fixed), "identity does not match"},
		{eventSubXML("First", fixed+`<v8:Future>Unknown</v8:Future>`), "описание типов"},
		{eventSubXML("First", `<v8:TypeSet>cfg:DefinedType.Undeclared</v8:TypeSet>`), "DefinedType.Undeclared не объявлен"},
		{eventSubXML("First", fixed+`<v8:Type>cfg:UnknownManager</v8:Type>`), "неподдерживаемый тип"},
		{eventSubXML("First", fixed+`<v8:Type>cfg:DocumentJournalManager.Bad.Name</v8:Type>`), "неподдерживаемый тип"},
		{eventSubXML("First", `<v8:Type>cfg:NewObject.Orders</v8:Type>`), "неподдерживаемый тип"},
		{eventSubXML("First", `<v8:Type>cfg:DocumentObject.Orders.Invalid</v8:Type>`), "неподдерживаемый тип"},
		{eventObjectXML("EventSubscription", "First", ""), "описание типов"},
	} {
		writeSummarySelectionXML(t, root, sub, tc.xml)
		checkError(root, tc.want)
	}
	writeSummarySelectionXML(t, root, sub, eventSubXML("First", fixed))
	writeSummarySelectionXML(t, root, "EventSubscription/First/Ext/First.xml", eventSubXML("First", fixed))
	checkError(root, "missing or ambiguous")
	if err := os.Remove(filepath.Join(root, "EventSubscription/First/Ext/First.xml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, sub)); err != nil {
		t.Fatal(err)
	}
	checkError(root, "missing or ambiguous")
	writeSummarySelectionXML(t, root, "EventSubscriptions/Actual.xml", eventSubXML("First", fixed))
	if err := os.Symlink("Actual.xml", filepath.Join(root, sub)); err != nil {
		t.Fatal(err)
	}
	checkError(root, "symlinks are unsupported")
	checkError("", "--dump")
	wrapped := t.TempDir()
	writeSummarySelectionXML(t, wrapped, "First/Configuration.xml", config)
	writeSummarySelectionXML(t, wrapped, "Second/Configuration.xml", config)
	checkError(wrapped, "root is missing or ambiguous")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ReadEventSubscriptions(ctx, root, selection); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request: %v", err)
	}
}

func TestEventSubscriptionsEmptyAndSequence(t *testing.T) {
	root := t.TempDir()
	writeSummarySelectionXML(t, root, "Wrapper/Configuration.xml", eventConfigXML(`<Sequence>Processing</Sequence>`))
	writeSummarySelectionXML(t, root, "Wrapper/Sequence/Processing/Ext/Processing.xml", eventObjectXML("Sequence", "Processing", ""))
	selection := EventSubscriptionSelection{Name: "Processing", ObjectType: "Последовательность"}
	got, err := ReadEventSubscriptions(t.Context(), root, selection)
	if err != nil || got.Count != 0 || got.Subscriptions == nil || got.Sources[1].Path != "Wrapper/Sequence/Processing/Ext/Processing.xml" {
		t.Fatalf("empty collection: %+v, %v", got, err)
	}
	writeSummarySelectionXML(t, root, "Wrapper/Configuration.xml", eventConfigXML(`<Sequence>Processing</Sequence><EventSubscription>One</EventSubscription>`))
	writeSummarySelectionXML(t, root, "Wrapper/EventSubscriptions/One.xml", eventSubXML("One", `<v8:Type>cfg:SequenceRecordSet.Processing</v8:Type><v8:TypeSet>cfg:SequenceRecordSet</v8:TypeSet>`))
	got, err = ReadEventSubscriptions(t.Context(), root, selection)
	if err != nil || got.Count != 1 || len(got.Subscriptions[0].Matches) != 2 {
		t.Fatalf("sequence subscription: %+v, %v", got, err)
	}
}
