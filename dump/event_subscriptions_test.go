package dump

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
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

func TestOfflineMetadataReportsUnaccountedExtensions(t *testing.T) {
	root := t.TempDir()
	if _, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{}); !errors.Is(err, errMetadataSource) {
		t.Fatalf("missing metadata source error = %v", err)
	}
	selected := filepath.Join(root, "Wrapped")
	writeSummarySelectionXML(t, selected, "Configuration.xml", eventConfigXML(
		`<Catalog>Goods</Catalog><EventSubscription>BaseWrite</EventSubscription>`))
	writeSummarySelectionXML(t, selected, "Catalogs/Goods.xml", eventObjectXML("Catalog", "Goods", ""))
	writeSummarySelectionXML(t, selected, "EventSubscriptions/BaseWrite.xml",
		eventSubXML("BaseWrite", `<v8:Type>cfg:CatalogObject.Goods</v8:Type>`))
	mkExtensionDump(t, filepath.Join(selected, "export"), extManifestClassic, "Discounts")

	subs, err := ReadEventSubscriptions(t.Context(), root, EventSubscriptionSelection{Name: "Goods", ObjectType: "Catalog"})
	if err != nil || subs.Complete || subs.Count != 1 || len(subs.Subscriptions) != 1 || subs.Subscriptions[0].Name != "BaseWrite" {
		t.Fatalf("subscriptions = %+v, error %v", subs, err)
	}
	if len(subs.Warnings) != 1 || subs.Warnings[0].Name != "Discounts" || subs.Warnings[0].Code != "extension_not_included" ||
		subs.Subscriptions[0].Source.Path != "Wrapped/EventSubscriptions/BaseWrite.xml" {
		t.Fatalf("subscriptions = %+v", subs)
	}

	got, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: "Catalog", Name: "Goods"})
	if err != nil || got.Name != "Goods" || !strings.Contains(strings.Join(got.Warnings, " "), "Discounts") {
		t.Fatalf("metadata summary = %+v, error %v", got, err)
	}
	_, err = ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: "Catalog", Name: "Unknown"})
	if !errors.Is(err, errMetadataMatch) || !strings.Contains(err.Error(), "Discounts") {
		t.Fatalf("missing object error = %v", err)
	}
	_, err = ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "subsystem", Name: "Unknown"})
	if !errors.Is(err, errSubsystemNotFound) || !strings.Contains(err.Error(), "Discounts") {
		t.Fatalf("missing subsystem error = %v", err)
	}
	writeSummarySelectionXML(t, root, "Other/Configuration.xml", eventConfigXML(""))
	if _, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{}); !errors.Is(err, errMetadataSourceAmbiguous) {
		t.Fatalf("ambiguous metadata source error = %v", err)
	}
}

func TestEventSubscriptionsExtensionDumpOmitsBase(t *testing.T) {
	base := eventConfigXML(`<Catalog>Goods</Catalog><EventSubscription>OwnWrite</EventSubscription>`)
	// No ConfigurationExtensionPurpose: exports older than format 2.16 carry none.
	extension := strings.Replace(base, "<Properties>", "<Properties><ObjectBelonging>Adopted</ObjectBelonging>", 1)
	for _, tc := range []struct {
		label, dir, config, belonging string
		advice                        string
	}{
		{"base", "", base, "", ""},
		{"own object", "", extension, "", "Подписки на весь его вид проверьте в основной конфигурации отдельно. Если там есть другой объект того же вида, выполните поиск по нему"},
		{"adopted object", "", extension, "<ObjectBelonging>Adopted</ObjectBelonging>", "Повторите вызов на выгрузке основной конфигурации"},
		{"wrapped extension", "Wrapped", extension, "", "Подписки на весь его вид проверьте в основной конфигурации отдельно. Если там есть другой объект того же вида, выполните поиск по нему"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			root := t.TempDir()
			selected := filepath.Join(root, tc.dir)
			writeSummarySelectionXML(t, selected, "Configuration.xml", tc.config)
			writeSummarySelectionXML(t, selected, "Catalogs/Goods.xml", eventObjectXML("Catalog", "Goods", tc.belonging))
			writeSummarySelectionXML(t, selected, "EventSubscriptions/OwnWrite.xml",
				eventSubXML("OwnWrite", `<v8:Type>cfg:CatalogObject.Goods</v8:Type>`))

			got, err := ReadEventSubscriptions(t.Context(), root, EventSubscriptionSelection{Name: "Goods", ObjectType: "Catalog"})
			if err != nil || got.Count != 1 || len(got.Subscriptions) != 1 || got.Subscriptions[0].Name != "OwnWrite" {
				t.Fatalf("subscriptions = %+v, error %v", got, err)
			}
			if tc.advice == "" {
				if !got.Complete || len(got.Warnings) != 0 {
					t.Fatalf("base configuration reported incomplete: %+v", got)
				}
				return
			}
			if got.Complete || len(got.Warnings) != 1 || got.Warnings[0].Name != "Fixture" ||
				got.Warnings[0].Code != "base_not_included" || !strings.Contains(got.Warnings[0].Message, tc.advice) {
				t.Fatalf("extension dump: complete = %v, warnings = %+v", got.Complete, got.Warnings)
			}
		})
	}
}

func TestEventSubscriptionsExtensionDumpRecalculation(t *testing.T) {
	root := t.TempDir()
	register := strings.Replace(eventObjectXML("CalculationRegister", "Accruals", "<ObjectBelonging>Adopted</ObjectBelonging>"),
		"</CalculationRegister>", "<ChildObjects><Recalculation>Again</Recalculation></ChildObjects></CalculationRegister>", 1)
	writeSummarySelectionXML(t, root, "Configuration.xml", strings.Replace(eventConfigXML(`<CalculationRegister>Accruals</CalculationRegister>`),
		"<Properties>", "<Properties><ObjectBelonging>Adopted</ObjectBelonging>", 1))
	writeSummarySelectionXML(t, root, "CalculationRegisters/Accruals.xml", register)
	got, err := ReadEventSubscriptions(t.Context(), root, EventSubscriptionSelection{Name: "Accruals.Again", ObjectType: "Recalculation"})
	if err != nil || got.Complete || len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0].Message, "Если перерасчёт объявлен") {
		t.Fatalf("recalculation of an adopted register = %+v, error %v", got, err)
	}
}

func TestEventSubscriptions(t *testing.T) {
	root := t.TempDir()
	fixtures := map[string]string{
		"Configuration.xml": eventConfigXML(`
			<Document>Orders</Document><Catalog>Orders</Catalog><Catalog>Новый</Catalog><InformationRegister>Sales</InformationRegister><CalculationRegister>Payroll</CalculationRegister>
			<EventSubscription>Register</EventSubscription><EventSubscription>None</EventSubscription><EventSubscription>Mixed</EventSubscription><EventSubscription>All</EventSubscription><EventSubscription>Direct</EventSubscription><EventSubscription>Catalog</EventSubscription><EventSubscription>Manager</EventSubscription>
			<DefinedType>A</DefinedType><DefinedType>B</DefinedType><DefinedType>Shared</DefinedType><DefinedType>Unused</DefinedType><DefinedType>ς</DefinedType><DefinedType>Mgr</DefinedType>`),
		"Documents/Orders.xml":             eventObjectXML("Document", "Orders", ""),
		"Catalogs/Orders.xml":              eventObjectXML("Catalog", "Orders", ""),
		"Catalogs/Новыи\u0306.xml":         eventObjectXML("Catalog", "Новый", ""),
		"InformationRegisters/Sales.xml":   eventObjectXML("InformationRegister", "Sales", ""),
		"CalculationRegisters/Payroll.xml": eventObjectXML("CalculationRegister", "Payroll", ""),
		"EventSubscriptions/Direct.xml":    eventSubXML("Direct", `<v8:Type>cfg:DocumentObject.Orders</v8:Type><v8:Type>cfg:DocumentJournalManager</v8:Type><v8:Type>cfg:DocumentJournalManager.Sales</v8:Type><v8:Type>cfg:DocumentManager</v8:Type>`),
		"EventSubscriptions/All.xml":       eventSubXML("All", `<v8:TypeSet>cfg:DocumentObject</v8:TypeSet>`),
		"EventSubscriptions/Mixed.xml":     eventSubXML("Mixed", `<v8:TypeSet>cfg:DefinedType.A</v8:TypeSet><v8:TypeSet>cfg:DefinedType.B</v8:TypeSet><v8:Type>cfg:DocumentObject.ORDERS</v8:Type><v8:Type>cfg:DocumentObject.Orders</v8:Type><v8:TypeSet>cfg:DocumentObject</v8:TypeSet>`),
		"EventSubscriptions/Register.xml":  eventSubXML("Register", `<v8:Type>cfg:InformationRegisterRecordSet.Sales</v8:Type><v8:TypeSet>cfg:InformationRegisterRecordSet</v8:TypeSet><v8:Type>cfg:InformationRegisterManager.Sales</v8:Type><v8:Type>cfg:InformationRegisterManager</v8:Type>`),
		"EventSubscriptions/None.xml":      eventSubXML("None", `<v8:Type>cfg:DocumentRef.Orders</v8:Type><v8:Type>cfg:InformationRegisterRecordManager.Sales</v8:Type><v8:Type>cfg:ConstantValueManager.Test</v8:Type><v8:Type>cfg:RecalculationRecordSet.Payroll.Order</v8:Type><v8:TypeSet>cfg:DefinedType.Σ</v8:TypeSet>`),
		"EventSubscriptions/Catalog.xml":   eventObjectXML("EventSubscription", "Catalog", `<Event>OnWrite</Event><Handler>UnparsedHandler</Handler><Source><v8:Type>cfg:CatalogObject.Orders</v8:Type><v8:Type>cfg:CatalogObject.Новыи&#x306;</v8:Type><v8:Type>cfg:CatalogManager.ORDERS</v8:Type><v8:Type>cfg:CatalogManager.Новыи&#x306;</v8:Type></Source>`),
		"EventSubscriptions/Manager.xml":   eventSubXML("Manager", `<v8:Type>cfg:DocumentManager.Other</v8:Type><v8:Type>cfg:DocumentManager.ORDERS</v8:Type><v8:Type>cfg:DocumentManager.Orders</v8:Type><v8:Type>cfg:DocumentManager</v8:Type><v8:TypeSet>cfg:DefinedType.Mgr</v8:TypeSet>`),
		"EventSubscriptions/Orphan.xml":    eventSubXML("Orphan", `<v8:TypeSet>cfg:DocumentObject</v8:TypeSet>`),
		"DefinedTypes/A.xml":               eventObjectXML("DefinedType", "A", `<Type><v8:TypeSet>cfg:DefinedType.shared</v8:TypeSet><v8:TypeSet>cfg:DefinedType.B</v8:TypeSet><v8:Type>xs:string</v8:Type><v8:StringQualifiers><v8:Length>9</v8:Length></v8:StringQualifiers></Type>`),
		"DefinedType/B/Ext/B.xml":          eventObjectXML("DefinedType", "B", `<Type><v8:TypeSet>cfg:DefinedType.Shared</v8:TypeSet></Type>`),
		"DefinedTypes/Shared.xml":          eventObjectXML("DefinedType", "Shared", `<Type><v8:Type>cfg:DocumentObject.Orders</v8:Type></Type>`),
		"DefinedTypes/ς.xml":               eventObjectXML("DefinedType", "ς", `<Type><v8:Type>xs:boolean</v8:Type></Type>`),
		"DefinedTypes/Unused.xml":          `broken unused XML`,
		"DefinedTypes/Mgr.xml":             eventObjectXML("DefinedType", "Mgr", `<Type><v8:Type>cfg:DocumentManager.Orders</v8:Type></Type>`),
	}
	for path, xml := range fixtures {
		writeSummarySelectionXML(t, root, path, xml)
	}
	got, err := ReadEventSubscriptions(t.Context(), root, EventSubscriptionSelection{Name: "orders", ObjectType: "Документ"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Complete || len(got.Warnings) != 0 || got.Selection != (EventSubscriptionSelection{Name: "Orders", ObjectType: "Document"}) || got.Count != 4 || len(got.Subscriptions) != 4 || len(got.Sources) != 2 || got.Sources[0].Path != "Configuration.xml" || got.Sources[1].Path != "Documents/Orders.xml" {
		t.Fatalf("selection, sources and count: %+v", got)
	}
	want := map[string][]EventSubscriptionMatch{
		"All": {{Kind: "type_set", Path: []string{"cfg:DocumentObject"}}},
		"Direct": {
			{Kind: "direct", Path: []string{"cfg:DocumentObject.Orders"}},
			{Kind: "manager_type_set", Path: []string{"cfg:DocumentManager"}},
		},
		"Manager": {
			{Kind: "manager", Path: []string{"cfg:DocumentManager.ORDERS"}},
			{Kind: "manager_type_set", Path: []string{"cfg:DocumentManager"}},
			{Kind: "manager", Path: []string{"cfg:DefinedType.Mgr", "cfg:DocumentManager.Orders"}},
		},
		"Mixed": {
			{Kind: "direct", Path: []string{"cfg:DefinedType.A", "cfg:DefinedType.Shared", "cfg:DocumentObject.Orders"}},
			{Kind: "direct", Path: []string{"cfg:DefinedType.B", "cfg:DefinedType.Shared", "cfg:DocumentObject.Orders"}},
			{Kind: "direct", Path: []string{"cfg:DocumentObject.ORDERS"}},
			{Kind: "type_set", Path: []string{"cfg:DocumentObject"}},
		},
	}
	for i, sub := range got.Subscriptions {
		if sub.Name != []string{"All", "Direct", "Manager", "Mixed"}[i] || !reflect.DeepEqual(sub.Matches, want[sub.Name]) || sub.Event != "BeforeWrite" || sub.Handler != "CommonModule.Events.OnWrite" || sub.CommonModule != "Events" || sub.Procedure != "OnWrite" || sub.Source.Path != "EventSubscriptions/"+sub.Name+".xml" || len(sub.Source.SHA256) != 64 {
			t.Errorf("unexpected subscription: %+v", sub)
		}
	}
	wantGraph := map[string][]string{
		"cfg:DefinedType.A":      {"cfg:DefinedType.Shared", "cfg:DefinedType.B"},
		"cfg:DefinedType.B":      {"cfg:DefinedType.Shared"},
		"cfg:DefinedType.Shared": {"cfg:DocumentObject.Orders"},
		"cfg:DefinedType.Mgr":    {"cfg:DocumentManager.Orders"},
	}
	if !reflect.DeepEqual(got.DefinedTypeSources, wantGraph) {
		t.Errorf("defined type edges %v, want %v", got.DefinedTypeSources, wantGraph)
	}
	for _, selection := range []EventSubscriptionSelection{
		{Name: "Документ.Orders", ObjectType: "Document"},
		{Name: "Document.Orders"},
	} {
		qualified, err := ReadEventSubscriptions(t.Context(), root, selection)
		if err != nil || !reflect.DeepEqual(qualified, got) {
			t.Errorf("qualified selection %+v differs from bare name: %+v, %v", selection, qualified, err)
		}
	}
	for _, tc := range []struct {
		name, kind, sub string
		matches         int
	}{
		{"Orders", "Catalogs", "Catalog", 2},
		{"Новыи\u0306", "", "Catalog", 2},
		{"Sales", "InformationRegister", "Register", 4},
		{"Payroll", "CalculationRegister", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ReadEventSubscriptions(t.Context(), root, EventSubscriptionSelection{Name: tc.name, ObjectType: tc.kind})
			if err != nil || !res.Complete || len(res.Warnings) != 0 || tc.sub == "" && (res.Count != 0 || res.Subscriptions == nil) || tc.sub != "" && (res.Count != 1 || res.Subscriptions[0].Name != tc.sub || len(res.Subscriptions[0].Matches) != tc.matches) {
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
		{"Документ.Orders", "Catalog", "не совпадает с object_type"},
		{"Document.Orders.Other", "Document", "передайте name"},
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
		if err == nil || !strings.Contains(err.Error(), want) || !reflect.DeepEqual(got, EventSubscriptions{}) || root != "" && strings.Contains(err.Error(), root) {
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
	writeSummarySelectionXML(t, root, "Configuration.xml", strings.Replace(config, "</ChildObjects>", "<EventSubscription>Second</EventSubscription></ChildObjects>", 1))
	writeSummarySelectionXML(t, root, "EventSubscriptions/Second.xml", eventSubXML("Second", fixed))
	got, err := ReadEventSubscriptions(t.Context(), root, selection)
	wantMatches := []EventSubscriptionMatch{{Kind: "direct", Path: []string{"cfg:DocumentObject.Orders"}}}
	if err != nil || got.Complete || got.Count != 1 || len(got.Subscriptions) != 1 || got.Subscriptions[0].Name != "Second" || !reflect.DeepEqual(got.Subscriptions[0].Matches, wantMatches) || len(got.Warnings) != 1 || got.Warnings[0].Name != "First" || got.Warnings[0].Code != "subscription_xml" {
		t.Fatalf("mixed symlink refusal: %+v, %v", got, err)
	}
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
	if err != nil || !got.Complete || len(got.Warnings) != 0 || got.Count != 0 || got.Subscriptions == nil || got.Sources[1].Path != "Wrapper/Sequence/Processing/Ext/Processing.xml" {
		t.Fatalf("empty collection: %+v, %v", got, err)
	}
	writeSummarySelectionXML(t, root, "Wrapper/Configuration.xml", eventConfigXML(`<Sequence>Processing</Sequence><EventSubscription>One</EventSubscription>`))
	writeSummarySelectionXML(t, root, "Wrapper/EventSubscriptions/One.xml", eventSubXML("One", `<v8:Type>cfg:SequenceRecordSet.Processing</v8:Type><v8:TypeSet>cfg:SequenceRecordSet</v8:TypeSet><v8:Type>cfg:SequenceManager.Processing</v8:Type>`))
	got, err = ReadEventSubscriptions(t.Context(), root, selection)
	if err != nil || got.Count != 1 || len(got.Subscriptions[0].Matches) != 3 || got.Subscriptions[0].Matches[2].Kind != "manager" {
		t.Fatalf("sequence subscription: %+v, %v", got, err)
	}
}

func TestEventSubscriptionsConstantsAndManagers(t *testing.T) {
	root := t.TempDir()
	for path, xml := range map[string]string{
		"Configuration.xml": eventConfigXML(`
			<Constant>Rate</Constant><Report>Balance</Report><DataProcessor>Import</DataProcessor><DocumentJournal>Orders</DocumentJournal>
			<EventSubscription>All</EventSubscription><EventSubscription>One</EventSubscription><EventSubscription>Other</EventSubscription><EventSubscription>Shared</EventSubscription>
			<DefinedType>Options</DefinedType>`),
		"Constants/Rate.xml":            eventObjectXML("Constant", "Rate", ""),
		"Reports/Balance.xml":           eventObjectXML("Report", "Balance", ""),
		"DataProcessors/Import.xml":     eventObjectXML("DataProcessor", "Import", ""),
		"DocumentJournals/Orders.xml":   eventObjectXML("DocumentJournal", "Orders", ""),
		"DefinedTypes/Options.xml":      eventObjectXML("DefinedType", "Options", `<Type><v8:Type>cfg:ConstantValueManager.Rate</v8:Type></Type>`),
		"EventSubscriptions/All.xml":    eventSubXML("All", `<v8:TypeSet>cfg:ConstantValueManager</v8:TypeSet><v8:Type>cfg:ReportManager</v8:Type><v8:Type>cfg:DataProcessorManager</v8:Type><v8:Type>cfg:DocumentJournalManager</v8:Type>`),
		"EventSubscriptions/One.xml":    eventSubXML("One", `<v8:Type>cfg:ConstantValueManager.RATE</v8:Type><v8:Type>cfg:ReportManager.Balance</v8:Type><v8:Type>cfg:DataProcessorManager.Import</v8:Type><v8:Type>cfg:DocumentJournalManager.Orders</v8:Type>`),
		"EventSubscriptions/Other.xml":  eventSubXML("Other", `<v8:Type>cfg:ConstantValueManager.Tax</v8:Type><v8:Type>cfg:ReportManager.Rate</v8:Type><v8:Type>cfg:DataProcessorManager.Balance</v8:Type><v8:Type>cfg:DocumentJournalManager.Import</v8:Type><v8:Type>cfg:DocumentManager.Orders</v8:Type>`),
		"EventSubscriptions/Shared.xml": eventSubXML("Shared", `<v8:TypeSet>cfg:DefinedType.Options</v8:TypeSet>`),
	} {
		writeSummarySelectionXML(t, root, path, xml)
	}
	for _, tc := range []struct {
		kind, name string
		want       map[string][]EventSubscriptionMatch
	}{
		{"Константа", "Rate", map[string][]EventSubscriptionMatch{
			"All":    {{Kind: "type_set", Path: []string{"cfg:ConstantValueManager"}}},
			"One":    {{Kind: "direct", Path: []string{"cfg:ConstantValueManager.RATE"}}},
			"Shared": {{Kind: "direct", Path: []string{"cfg:DefinedType.Options", "cfg:ConstantValueManager.Rate"}}},
		}},
		{"Report", "Balance", map[string][]EventSubscriptionMatch{
			"All": {{Kind: "manager_type_set", Path: []string{"cfg:ReportManager"}}},
			"One": {{Kind: "manager", Path: []string{"cfg:ReportManager.Balance"}}},
		}},
		{"DataProcessor", "Import", map[string][]EventSubscriptionMatch{
			"All": {{Kind: "manager_type_set", Path: []string{"cfg:DataProcessorManager"}}},
			"One": {{Kind: "manager", Path: []string{"cfg:DataProcessorManager.Import"}}},
		}},
		{"", "Orders", map[string][]EventSubscriptionMatch{
			"All": {{Kind: "manager_type_set", Path: []string{"cfg:DocumentJournalManager"}}},
			"One": {{Kind: "manager", Path: []string{"cfg:DocumentJournalManager.Orders"}}},
		}},
	} {
		got, err := ReadEventSubscriptions(t.Context(), root, EventSubscriptionSelection{Name: tc.name, ObjectType: tc.kind})
		if err != nil || !got.Complete || got.Count != len(tc.want) {
			t.Errorf("%s: %+v, error %v", tc.name, got, err)
			continue
		}
		for _, sub := range got.Subscriptions {
			if !reflect.DeepEqual(sub.Matches, tc.want[sub.Name]) {
				t.Errorf("%s, %s: matches %+v, want %+v", tc.name, sub.Name, sub.Matches, tc.want[sub.Name])
			}
		}
	}
}

// The sources are spelled as Configurator 8.3.24 writes them to the dump.
func TestEventSubscriptionsRecalculationsAndServiceManagers(t *testing.T) {
	root := t.TempDir()
	register := strings.Replace(eventObjectXML("CalculationRegister", "Accruals", ""), "</CalculationRegister>",
		"<ChildObjects><Recalculation>Again</Recalculation><Recalculation>Later</Recalculation></ChildObjects></CalculationRegister>", 1)
	for path, xml := range map[string]string{
		"Configuration.xml": eventConfigXML(`
			<CalculationRegister>Accruals</CalculationRegister><CalculationRegister>Again</CalculationRegister>
			<Enum>Kinds</Enum><FilterCriterion>ByGoods</FilterCriterion><SettingsStorage>Store</SettingsStorage>
			<EventSubscription>All</EventSubscription><EventSubscription>One</EventSubscription><EventSubscription>Other</EventSubscription><EventSubscription>Register</EventSubscription>`),
		"CalculationRegisters/Accruals.xml": register,
		"CalculationRegisters/Again.xml":    eventObjectXML("CalculationRegister", "Again", ""),
		"Enums/Kinds.xml":                   eventObjectXML("Enum", "Kinds", ""),
		"FilterCriteria/ByGoods.xml":        eventObjectXML("FilterCriterion", "ByGoods", ""),
		"SettingsStorages/Store.xml":        eventObjectXML("SettingsStorage", "Store", ""),
		"EventSubscriptions/All.xml":        eventSubXML("All", `<v8:TypeSet>cfg:RecalculationRecordSet</v8:TypeSet><v8:Type>cfg:EnumManager</v8:Type><v8:Type>cfg:SettingsStorageManager</v8:Type>`),
		"EventSubscriptions/One.xml":        eventSubXML("One", `<v8:Type>cfg:RecalculationRecordSet.Accruals.Again</v8:Type><v8:Type>cfg:EnumManager.Kinds</v8:Type><v8:Type>cfg:FilterCriterionManager.ByGoods</v8:Type><v8:Type>cfg:SettingsStorageManager.Store</v8:Type>`),
		"EventSubscriptions/Other.xml":      eventSubXML("Other", `<v8:Type>cfg:RecalculationRecordSet.Accruals.Later</v8:Type><v8:Type>cfg:RecalculationRecordSet.Again.Again</v8:Type><v8:Type>cfg:EnumManager.Store</v8:Type><v8:Type>cfg:FilterCriterionManager.Kinds</v8:Type><v8:Type>cfg:SettingsStorageManager.ByGoods</v8:Type>`),
		"EventSubscriptions/Register.xml":   eventSubXML("Register", `<v8:Type>cfg:CalculationRegisterRecordSet.Accruals</v8:Type>`),
	} {
		writeSummarySelectionXML(t, root, path, xml)
	}
	match := func(kind, token string) []EventSubscriptionMatch {
		return []EventSubscriptionMatch{{Kind: kind, Path: []string{token}}}
	}
	for _, tc := range []struct {
		selection, selected EventSubscriptionSelection
		want                map[string][]EventSubscriptionMatch
	}{
		{EventSubscriptionSelection{Name: "accruals.again", ObjectType: "Перерасчет"}, EventSubscriptionSelection{Name: "Accruals.Again", ObjectType: "Recalculation"}, map[string][]EventSubscriptionMatch{
			"All": match("type_set", "cfg:RecalculationRecordSet"), "One": match("direct", "cfg:RecalculationRecordSet.Accruals.Again"),
		}},
		{EventSubscriptionSelection{Name: "Accruals"}, EventSubscriptionSelection{Name: "Accruals", ObjectType: "CalculationRegister"}, map[string][]EventSubscriptionMatch{
			"Register": match("direct", "cfg:CalculationRegisterRecordSet.Accruals"),
		}},
		{EventSubscriptionSelection{Name: "Kinds", ObjectType: "Перечисление"}, EventSubscriptionSelection{Name: "Kinds", ObjectType: "Enum"}, map[string][]EventSubscriptionMatch{
			"All": match("manager_type_set", "cfg:EnumManager"), "One": match("manager", "cfg:EnumManager.Kinds"),
		}},
		{EventSubscriptionSelection{Name: "ByGoods", ObjectType: "КритерийОтбора"}, EventSubscriptionSelection{Name: "ByGoods", ObjectType: "FilterCriterion"}, map[string][]EventSubscriptionMatch{
			"One": match("manager", "cfg:FilterCriterionManager.ByGoods"),
		}},
		{EventSubscriptionSelection{Name: "Store", ObjectType: "ХранилищеНастроек"}, EventSubscriptionSelection{Name: "Store", ObjectType: "SettingsStorage"}, map[string][]EventSubscriptionMatch{
			"All": match("manager_type_set", "cfg:SettingsStorageManager"), "One": match("manager", "cfg:SettingsStorageManager.Store"),
		}},
	} {
		got, err := ReadEventSubscriptions(t.Context(), root, tc.selection)
		if err != nil || !got.Complete || got.Count != len(tc.want) || got.Selection != tc.selected {
			t.Errorf("%+v: %+v, error %v", tc.selection, got, err)
			continue
		}
		for _, sub := range got.Subscriptions {
			if !reflect.DeepEqual(sub.Matches, tc.want[sub.Name]) {
				t.Errorf("%+v, %s: matches %+v, want %+v", tc.selection, sub.Name, sub.Matches, tc.want[sub.Name])
			}
		}
	}
	for name, want := range map[string]string{
		"Again":            "РегистрРасчета.Перерасчет",
		"Accruals.Missing": "перерасчёт с указанным именем не объявлен",
		"Missing.Again":    "не объявлен в Configuration.xml",
	} {
		if _, err := ReadEventSubscriptions(t.Context(), root, EventSubscriptionSelection{Name: name, ObjectType: "Recalculation"}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", name, err, want)
		}
	}
}

func TestEventSubscriptionsPartial(t *testing.T) {
	root := t.TempDir()
	const match = "<v8:Type>cfg:DocumentObject.Orders</v8:Type>"
	const secret = "ControlMarker"
	objects := map[string]string{
		"Before":      eventSubXML("Before", match),
		"Broken":      "<" + secret,
		"BadEvent":    eventObjectXML("EventSubscription", "BadEvent", "<Source>"+match+"</Source>"),
		"BadSource":   eventSubXML("BadSource", "<v8:Future>"+secret+"</v8:Future>"),
		"BrokenToken": eventSubXML("BrokenToken", match+"<v8:Type>cfg:"+secret+"Manager</v8:Type>"),
		"DependsOne":  eventSubXML("DependsOne", "<v8:TypeSet>cfg:DefinedType.Damaged</v8:TypeSet>"),
		"DependsTwo":  eventSubXML("DependsTwo", "<v8:TypeSet>cfg:DefinedType.Damaged</v8:TypeSet>"),
		"Undeclared":  eventSubXML("Undeclared", "<v8:TypeSet>cfg:DefinedType.Missing</v8:TypeSet>"),
		"Last":        eventSubXML("Last", match),
	}
	children := "<Document>Orders</Document><DefinedType>Damaged</DefinedType><EventSubscription>Missing</EventSubscription>"
	for name, xml := range objects {
		children += "<EventSubscription>" + name + "</EventSubscription>"
		writeSummarySelectionXML(t, root, "EventSubscriptions/"+name+".xml", xml)
	}
	writeSummarySelectionXML(t, root, "Configuration.xml", eventConfigXML(children))
	writeSummarySelectionXML(t, root, "Documents/Orders.xml", eventObjectXML("Document", "Orders", ""))
	writeSummarySelectionXML(t, root, "DefinedTypes/Damaged.xml", "<"+secret)
	selection := EventSubscriptionSelection{Name: "Orders"}
	got, err := ReadEventSubscriptions(t.Context(), root, selection)
	if err != nil || got.Complete || got.Count != 2 || len(got.Subscriptions) != 2 || got.Subscriptions[0].Name != "Before" || got.Subscriptions[1].Name != "Last" {
		t.Fatalf("independent matches lost: %+v, %v", got, err)
	}
	want := [][2]string{
		{"BadEvent", "event_handler"},
		{"BadSource", "source"},
		{"Broken", "subscription_xml"},
		{"BrokenToken", "unsupported_source"},
		{"DependsOne", "defined_type"},
		{"DependsTwo", "defined_type"},
		{"Missing", "subscription_xml"},
		{"Undeclared", "defined_type"},
	}
	data, err := json.Marshal(got)
	if err != nil || strings.Contains(string(data), secret) || strings.Contains(string(data), root) {
		t.Fatalf("unexpected JSON: %s, %v", data, err)
	}
	var raw struct {
		Complete *bool
		Warnings []map[string]string
	}
	if err := json.Unmarshal(data, &raw); err != nil || raw.Complete == nil || *raw.Complete || len(raw.Warnings) != len(want) {
		t.Fatalf("partial JSON: %s, %v", data, err)
	}
	for i, warning := range raw.Warnings {
		if len(warning) != 3 || warning["name"] != want[i][0] || warning["code"] != want[i][1] || warning["message"] == "" {
			t.Fatalf("unexpected warning %d: %+v", i, warning)
		}
	}
	// A fully checked nonmatching subscription still establishes partial success.
	for _, name := range []string{"Before", "Last"} {
		writeSummarySelectionXML(t, root, "EventSubscriptions/"+name+".xml", eventSubXML(name, ""))
	}
	got, err = ReadEventSubscriptions(t.Context(), root, selection)
	if err != nil || got.Complete || got.Count != 0 || got.Subscriptions == nil || len(got.Warnings) != len(want) {
		t.Fatalf("partial zero: %+v, %v", got, err)
	}
	writeSummarySelectionXML(t, root, "Configuration.xml", eventConfigXML(strings.ReplaceAll(strings.ReplaceAll(children, "<EventSubscription>Before</EventSubscription>", ""), "<EventSubscription>Last</EventSubscription>", "")))
	got, err = ReadEventSubscriptions(t.Context(), root, selection)
	if err == nil || !strings.Contains(err.Error(), "BadEvent.xml: требуются свойства Event и Handler") || !reflect.DeepEqual(got, EventSubscriptions{}) {
		t.Fatalf("all failed, first error: %+v, %v", got, err)
	}
	writeSummarySelectionXML(t, root, "Configuration.xml", eventConfigXML(children+"<DefinedType>Missing</DefinedType>"))
	for _, name := range []string{"BadEvent", "BadSource", "Broken", "BrokenToken", "Missing"} {
		writeSummarySelectionXML(t, root, "EventSubscriptions/"+name+".xml", eventSubXML(name, match))
	}
	for _, name := range []string{"Damaged", "Missing"} {
		writeSummarySelectionXML(t, root, "DefinedTypes/"+name+".xml", eventObjectXML("DefinedType", name, "<Type>"+match+"</Type>"))
	}
	got, err = ReadEventSubscriptions(t.Context(), root, selection)
	if err != nil || !got.Complete || got.Count != 8 || len(got.Warnings) != 0 {
		t.Fatalf("recovered: %+v, %v", got, err)
	}
}

func TestEventSubscriptionsPartialGraph(t *testing.T) {
	root := t.TempDir()
	const match = "<v8:Type>cfg:DocumentObject.Orders</v8:Type>"
	defined := func(name string) string { return "<v8:TypeSet>cfg:DefinedType." + name + "</v8:TypeSet>" }
	writeSummarySelectionXML(t, root, "Configuration.xml", eventConfigXML("<Document>Orders</Document><DefinedType>Unique</DefinedType><DefinedType>Shared</DefinedType><DefinedType>Branch</DefinedType><DefinedType>Cycle</DefinedType><EventSubscription>Broken</EventSubscription><EventSubscription>Cycle</EventSubscription><EventSubscription>Valid</EventSubscription>"))
	writeSummarySelectionXML(t, root, "Documents/Orders.xml", eventObjectXML("Document", "Orders", ""))
	for name, types := range map[string]string{
		"Unique": match, "Shared": match + defined("Branch"), "Branch": match, "Cycle": match + defined("Cycle"),
	} {
		writeSummarySelectionXML(t, root, "DefinedTypes/"+name+".xml", eventObjectXML("DefinedType", name, "<Type>"+types+"</Type>"))
	}
	writeSummarySelectionXML(t, root, "EventSubscriptions/Broken.xml", eventSubXML("Broken", defined("Unique")+defined("Shared")+"<v8:Type>cfg:UnknownManager</v8:Type>"))
	writeSummarySelectionXML(t, root, "EventSubscriptions/Cycle.xml", eventSubXML("Cycle", defined("Cycle")))
	writeSummarySelectionXML(t, root, "EventSubscriptions/Valid.xml", eventSubXML("Valid", defined("Shared")))
	got, err := ReadEventSubscriptions(t.Context(), root, EventSubscriptionSelection{Name: "Orders"})
	want := map[string][]string{
		"cfg:DefinedType.Shared": {"cfg:DocumentObject.Orders", "cfg:DefinedType.Branch"},
		"cfg:DefinedType.Branch": {"cfg:DocumentObject.Orders"},
	}
	if err != nil || got.Complete || got.Count != 1 || got.Subscriptions[0].Name != "Valid" || len(got.Warnings) != 2 || !reflect.DeepEqual(got.DefinedTypeSources, want) {
		t.Fatalf("partial graph: %+v, %v", got, err)
	}
}

func TestEventSubscriptionsCommonLayoutFailure(t *testing.T) {
	for _, folder := range []string{"DefinedTypes", "DefinedType"} {
		for _, alias := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/alias=%v", folder, alias), func(t *testing.T) {
				dir := t.TempDir()
				const match = "<v8:Type>cfg:DocumentObject.Orders</v8:Type>"
				writeSummarySelectionXML(t, dir, "Configuration.xml", eventConfigXML("<Document>Orders</Document><DefinedType>A</DefinedType><EventSubscription>First</EventSubscription><EventSubscription>Interim</EventSubscription><EventSubscription>Last</EventSubscription>"))
				writeSummarySelectionXML(t, dir, "Documents/Orders.xml", eventObjectXML("Document", "Orders", ""))
				writeSummarySelectionXML(t, dir, "EventSubscriptions/First.xml", eventSubXML("First", match))
				writeSummarySelectionXML(t, dir, "EventSubscriptions/Interim.xml", eventSubXML("Interim", "<v8:Type>cfg:UnknownManager</v8:Type>"))
				writeSummarySelectionXML(t, dir, "EventSubscriptions/Last.xml", eventSubXML("Last", "<v8:TypeSet>cfg:DefinedType.A</v8:TypeSet>"))
				actual := folder
				if alias {
					actual = strings.ToLower(folder)
				}
				writeSummarySelectionXML(t, dir, actual, "file instead of directory")
				root, err := os.OpenRoot(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer root.Close()
				entries, err := readDirInRoot(root, ".")
				if err != nil {
					t.Fatal(err)
				}
				parent, resolveErr := summaryFixedDir(root, ".", folder, entries)
				if alias && resolveErr == nil {
					// Case-sensitive filesystem: inject a listing missing the exact entry.
					t.Log("case alias unavailable; checking fixed-directory resolution with omitted entry")
					if err := os.Rename(filepath.Join(dir, actual), filepath.Join(dir, folder)); err != nil {
						t.Fatal(err)
					}
					_, _, _, err := summaryObjectPaths(t.Context(), root, ".", "DefinedTypes", "DefinedType", "A", func(rel string) ([]os.DirEntry, error) {
						if rel == "." {
							return entries, nil
						}
						return readDirInRoot(root, rel)
					})
					if !errors.Is(err, errMetadataLayout) || !errors.Is(err, errMetadataSource) {
						t.Fatalf("resolution: %v", err)
					}
					t.Skip("case alias cannot be reproduced end-to-end on this filesystem")
				}
				if alias {
					if !errors.Is(resolveErr, errMetadataSource) {
						t.Fatalf("resolution: %q, %v", parent, resolveErr)
					}
				} else {
					if resolveErr != nil || parent == "" {
						t.Fatalf("resolution: %q, %v", parent, resolveErr)
					}
					if _, err := readDirInRoot(root, parent); err == nil {
						t.Fatal("expected directory read failure")
					}
				}
				got, err := ReadEventSubscriptions(t.Context(), dir, EventSubscriptionSelection{Name: "Orders"})
				if !errors.Is(err, errMetadataSource) || !errors.Is(err, errMetadataLayout) || !reflect.DeepEqual(got, EventSubscriptions{}) {
					t.Fatalf("common failure: %+v, %v", got, err)
				}
				writeSummarySelectionXML(t, dir, "EventSubscriptions/Interim.xml", eventSubXML("Interim", ""))
				if err := os.Remove(filepath.Join(dir, actual)); err != nil {
					t.Fatal(err)
				}
				path := folder + "/A.xml"
				if folder == "DefinedType" {
					path = folder + "/A/Ext/A.xml"
				}
				writeSummarySelectionXML(t, dir, path, eventObjectXML("DefinedType", "A", "<Type>"+match+"</Type>"))
				got, err = ReadEventSubscriptions(t.Context(), dir, EventSubscriptionSelection{Name: "Orders"})
				if err != nil || !got.Complete || got.Count != 2 || len(got.Warnings) != 0 {
					t.Fatalf("absent alternate layout: %+v, %v", got, err)
				}
				if folder == "DefinedType" {
					if err := os.Remove(filepath.Join(dir, path)); err != nil {
						t.Fatal(err)
					}
					if err := os.Remove(filepath.Join(dir, folder, "A", "Ext")); err != nil {
						t.Fatal(err)
					}
				}
				writeSummarySelectionXML(t, dir, folder+"/A/Ext", "file instead of directory")
				got, err = ReadEventSubscriptions(t.Context(), dir, EventSubscriptionSelection{Name: "Orders"})
				if err != nil || got.Complete || got.Count != 1 || len(got.Warnings) != 1 || got.Warnings[0].Name != "Last" || got.Warnings[0].Code != "defined_type" {
					t.Fatalf("local Ext failure: %+v, %v", got, err)
				}
			})
		}
	}
}

// A context that expires at a specified Err check makes cancellation during XML
// traversal deterministic, including after a valid subscription was processed.
type eventCheckContext struct {
	context.Context
	checks, failAt int
	failure        error
}

func (ctx *eventCheckContext) Err() error {
	ctx.checks++
	if ctx.failAt > 0 && ctx.checks >= ctx.failAt {
		return ctx.failure
	}
	return ctx.Context.Err()
}

func TestEventSubscriptionsCancellation(t *testing.T) {
	root := t.TempDir()
	writeSummarySelectionXML(t, root, "Configuration.xml", eventConfigXML("<Document>Orders</Document><EventSubscription>First</EventSubscription><EventSubscription>Last</EventSubscription>"))
	writeSummarySelectionXML(t, root, "Documents/Orders.xml", eventObjectXML("Document", "Orders", ""))
	writeSummarySelectionXML(t, root, "EventSubscriptions/First.xml", eventSubXML("First", "<v8:Type>cfg:DocumentObject.Orders</v8:Type>"))
	writeSummarySelectionXML(t, root, "EventSubscriptions/Last.xml", eventSubXML("Last", "<v8:Type>cfg:UnknownManager</v8:Type>"))
	selection := EventSubscriptionSelection{Name: "Orders"}
	probe := &eventCheckContext{Context: t.Context()}
	got, err := ReadEventSubscriptions(probe, root, selection)
	if err != nil || got.Complete || got.Count != 1 {
		t.Fatalf("baseline: %+v, %v", got, err)
	}
	for _, failure := range []error{context.Canceled, context.DeadlineExceeded} {
		for i := 1; i <= probe.checks; i++ {
			ctx := &eventCheckContext{Context: t.Context(), failAt: i, failure: failure}
			got, err := ReadEventSubscriptions(ctx, root, selection)
			if !errors.Is(err, failure) || !reflect.DeepEqual(got, EventSubscriptions{}) {
				t.Fatalf("check %d of %d: %+v, %v", i, probe.checks, got, err)
			}
		}
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	got, err = ReadEventSubscriptions(ctx, root, selection)
	if !errors.Is(err, context.DeadlineExceeded) || !reflect.DeepEqual(got, EventSubscriptions{}) {
		t.Fatalf("expired: %+v, %v", got, err)
	}
}

func TestEventSubscriptionsAtRootObservesChosenFiles(t *testing.T) {
	dir := t.TempDir()
	selected := filepath.Join(dir, "Wrapped")
	const direct = "<v8:Type>cfg:DocumentObject.Orders</v8:Type>"
	writeSummarySelectionXML(t, selected, "Configuration.xml", eventConfigXML(
		"<Document>Orders</Document><DefinedType>Scope</DefinedType><EventSubscription>Write</EventSubscription><EventSubscription>Missing</EventSubscription>"))
	writeSummarySelectionXML(t, selected, "Documents/Orders.xml", eventObjectXML("Document", "Orders", ""))
	writeSummarySelectionXML(t, selected, "DefinedTypes/Scope.xml", eventObjectXML("DefinedType", "Scope", "<Type>"+direct+"</Type>"))
	writeSummarySelectionXML(t, selected, "EventSubscriptions/Write.xml", eventSubXML("Write", "<v8:TypeSet>cfg:DefinedType.Scope</v8:TypeSet>"))
	root, err := os.OpenRoot(selected)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Another export has the same object name under the outer directory.
	writeSummarySelectionXML(t, dir, "Configuration.xml", eventConfigXML(
		"<Document>Orders</Document><EventSubscription>NeighborWrite</EventSubscription>"))
	writeSummarySelectionXML(t, dir, "Documents/Orders.xml", eventObjectXML("Document", "Orders", ""))
	writeSummarySelectionXML(t, dir, "EventSubscriptions/NeighborWrite.xml", eventSubXML("NeighborWrite", direct))

	sel := EventSubscriptionSelection{Name: "Orders"}
	read := func(witness *ReadObservation) EventSubscriptions {
		t.Helper()
		got, err := ReadEventSubscriptionsAtRoot(t.Context(), root, sel, witness)
		if err != nil || !witness.Current(t.Context(), root) {
			t.Fatalf("borrowed read = %+v, %v", got, err)
		}
		return got
	}
	var before ReadObservation
	got := read(&before)
	if got.Complete || got.Count != 1 || got.Subscriptions[0].Name != "Write" ||
		got.Subscriptions[0].Source.Path != "EventSubscriptions/Write.xml" ||
		len(got.Warnings) != 1 || got.Warnings[0].Name != "Missing" {
		t.Fatalf("wrong partial result: %+v", got)
	}
	writeSummarySelectionXML(t, dir, "EventSubscriptions/NeighborWrite.xml", "<broken")
	if !before.Current(t.Context(), root) {
		t.Fatal("changing the neighbor affected the borrowed export")
	}
	writeSummarySelectionXML(t, selected, "DefinedTypes/Scope.xml", eventObjectXML("DefinedType", "Scope", "<Type><v8:Type>cfg:DocumentObject.OtherOrders</v8:Type></Type>"))
	if before.Current(t.Context(), root) {
		t.Fatal("a changed referenced type did not invalidate the answer")
	}
	var missing ReadObservation
	got = read(&missing)
	if got.Complete || got.Count != 0 {
		t.Fatalf("expected no currently confirmed matches: %+v", got)
	}
	writeSummarySelectionXML(t, selected, "EventSubscriptions/Missing.xml", eventSubXML("Missing", direct))
	if missing.Current(t.Context(), root) {
		t.Fatal("a late declaration file did not invalidate the partial answer")
	}
	var fresh ReadObservation
	got = read(&fresh)
	if !got.Complete || got.Count != 1 || got.Subscriptions[0].Name != "Missing" {
		t.Fatalf("wrong recovered result: %+v", got)
	}
	if err := os.Remove(filepath.Join(selected, "Configuration.xml")); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadEventSubscriptionsAtRoot(t.Context(), root, sel, &ReadObservation{}); err == nil || got.Count != 0 {
		t.Fatalf("borrowed root fell back to the neighboring export: %+v, %v", got, err)
	}
}
