package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ---- dump fixture helpers (Hierarchical / Root shape) ----

func dumpWrite(t *testing.T, dir, body string, segs ...string) {
	t.Helper()
	p := filepath.Join(append([]string{dir}, segs...)...)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func subBody(name string, content ...string) string {
	items := ""
	for _, c := range content {
		items += "      <Item>" + c + "</Item>\n"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses">
  <Subsystem>
    <Properties>
      <Name>` + name + `</Name>
      <Content>
` + items + `      </Content>
    </Properties>
  </Subsystem>
</MetaDataObject>
`
}

func applObj(name string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses">
  <Properties><Name>` + name + `</Name></Properties>
</MetaDataObject>
`
}

// ---- nil source when there is no dump ----

func TestDumpSources_NilWhenNoDump(t *testing.T) {
	if DumpSubsystemForestFunc("") != nil {
		t.Errorf("DumpSubsystemForestFunc(\"\") must be nil (selects live path)")
	}
	if DumpObjectStructFunc("") != nil {
		t.Errorf("DumpObjectStructFunc(\"\") must be nil (selects live path)")
	}
}

// ---- forest func: tree shape + universe ----

func TestDumpSubsystemForestFunc_ForestShapeAndUniverse(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, subBody("Продажи", "Document.Реализация"), "Subsystems", "Продажи.xml")
	dumpWrite(t, dir, applObj("Реализация"), "Documents", "Реализация.xml")
	dumpWrite(t, dir, applObj("Возврат"), "Documents", "Возврат.xml")

	forest, err := DumpSubsystemForestFunc(dir)(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(forest.Subsystems) != 1 {
		t.Fatalf("Subsystems = %d, want 1: %+v", len(forest.Subsystems), forest.Subsystems)
	}
	root := forest.Subsystems[0]
	if root.Name != "Продажи" || root.FullName != "Подсистема.Продажи" {
		t.Errorf("root = {Name:%q FullName:%q}, want {Продажи, Подсистема.Продажи}", root.Name, root.FullName)
	}
	if len(root.Content) != 1 || root.Content[0] != "Документ.Реализация" {
		t.Errorf("root.Content = %v, want [Документ.Реализация]", root.Content)
	}
	uni := map[string]bool{}
	for _, o := range forest.AllObjects {
		uni[o] = true
	}
	if !uni["Документ.Реализация"] || !uni["Документ.Возврат"] {
		t.Errorf("AllObjects = %v, want to include Документ.Реализация and Документ.Возврат", forest.AllObjects)
	}
}

// ---- forest func: end-to-end through the analyze_subsystems handler ----

func TestDumpSubsystemsReportedIncompleteWithUnaccountedExtension(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, `<MetaDataObject><Configuration><Properties><Name>Base</Name></Properties><ChildObjects><Catalog>Goods</Catalog></ChildObjects></Configuration></MetaDataObject>`, "Configuration.xml")
	dumpWrite(t, dir, applObj("Goods"), "Catalogs", "Goods.xml")
	dumpWrite(t, dir, `<MetaDataObject><Configuration><Properties><ObjectBelonging>Adopted</ObjectBelonging><Name>Discounts</Name></Properties></Configuration></MetaDataObject>`, "cfe", "export", "Configuration.xml")
	dumpWrite(t, dir, subBody("Sales", "Catalog.SpecialGoods"), "cfe", "export", "Subsystems", "Sales.xml")

	link := filepath.Join(t.TempDir(), "dump")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	h := NewAnalyzeSubsystemsHandlerWithSources(nil, nil, link)
	got, err := runHandlerText(t, h, "analyze_subsystems", map[string]any{"action": "containing", "object": "Catalog.SpecialGoods"})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, got, "Выгрузки расширений не учтены: Discounts")
	mustContain(t, got, "Существование объекта в конфигурации не проверено.")
	mustNotContain(t, got, "Объекта с таким именем в конфигурации нет.")
}

func TestDumpSubsystemForestFunc_EndToEndOrphansContaining(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, subBody("Продажи", "Document.Реализация"), "Subsystems", "Продажи.xml")
	dumpWrite(t, dir, applObj("Реализация"), "Documents", "Реализация.xml")
	dumpWrite(t, dir, applObj("Возврат"), "Documents", "Возврат.xml")

	// nil client: a source is present, so HTTP is never contacted.
	h := NewAnalyzeSubsystemsHandlerWithSource(nil, DumpSubsystemForestFunc(dir))

	orphans, err := runHandlerText(t, h, "analyze_subsystems", map[string]any{"action": "orphans"})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, orphans, "Документ.Возврат")       // orphan (in no subsystem)
	mustNotContain(t, orphans, "Документ.Реализация") // distributed

	containing, err := runHandlerText(t, h, "analyze_subsystems", map[string]any{"action": "containing", "object": "Реализация"})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, containing, "Продажи")
}

func TestDumpSubsystemsDistinguishSameNamedLeaves(t *testing.T) {
	dir := t.TempDir()
	const object = "XDTOPackage.КонвертацияUTC"
	dumpWrite(t, dir, applObj("КонвертацияUTC"), "XDTOPackages", "КонвертацияUTC.xml")
	dumpWrite(t, dir, subBody("ГосИС"), "Subsystems", "ГосИС.xml")
	for _, branch := range []string{"БазоваяФункциональность", "ИСМП"} {
		dumpWrite(t, dir, subBody(branch), "Subsystems", "ГосИС", "Subsystems", branch+".xml")
		dumpWrite(t, dir, subBody("Расширенная", object, object), "Subsystems", "ГосИС", "Subsystems", branch, "Subsystems", "Расширенная.xml")
	}

	handler := NewAnalyzeSubsystemsHandlerWithSources(nil, nil, dir)
	for _, action := range []string{"containing", "intersections"} {
		t.Run(action, func(t *testing.T) {
			got, err := runHandlerText(t, handler, "analyze_subsystems", map[string]any{"action": action, "object": object})
			if err != nil {
				t.Fatal(err)
			}
			mustContain(t, got, "## ПакетXDTO.КонвертацияUTC\n- ГосИС.БазоваяФункциональность.Расширенная (корень: ГосИС)\n- ГосИС.ИСМП.Расширенная (корень: ГосИС)\n\n")
			if action == "containing" {
				mustContain(t, got, "# Подсистемы, содержащие `"+object+"` (2)")
			}
		})
	}
}

// TDD (broadened universe): orphans must now report an out-of-subsystem SERVICE-kind
// object (common module, constant, role) exactly like an applied object, because the
// universe now spans the full Состав-eligible kind set. A service-kind object that IS a
// subsystem member must still be excluded. This is the end-to-end proof of the fix on
// the offline (dump) path.
func TestDumpForest_OrphansIncludeServiceKinds(t *testing.T) {
	dir := t.TempDir()
	// One common module IS in a subsystem's Состав (English dump prefix), one is not.
	dumpWrite(t, dir, subBody("Учет", "CommonModule.ВСоставе"), "Subsystems", "Учет.xml")
	dumpWrite(t, dir, applObj("ВСоставе"), "CommonModules", "ВСоставе.xml")
	dumpWrite(t, dir, applObj("ВнеСостава"), "CommonModules", "ВнеСостава.xml")
	dumpWrite(t, dir, applObj("ОдинокаяКонстанта"), "Constants", "ОдинокаяКонстанта.xml")
	dumpWrite(t, dir, applObj("Аудитор"), "Roles", "Аудитор.xml")
	dumpWrite(t, dir, applObj("Товар"), "Catalogs", "Товар.xml")

	h := NewAnalyzeSubsystemsHandlerWithSource(nil, DumpSubsystemForestFunc(dir))
	orphans, err := runHandlerText(t, h, "analyze_subsystems", map[string]any{"action": "orphans"})
	if err != nil {
		t.Fatal(err)
	}
	// Out-of-subsystem service kinds and the applied catalog are orphans now.
	mustContain(t, orphans,
		"ОбщийМодуль.ВнеСостава",
		"Константа.ОдинокаяКонстанта",
		"Роль.Аудитор",
		"Справочник.Товар",
	)
	// The common module that IS a member must not be an orphan.
	mustNotContain(t, orphans, "ОбщийМодуль.ВСоставе")
	// A clean, complete dump must not emit the coverage diagnostic.
	mustNotContain(t, orphans, "Диагностика")
}

// TDD (non-silent coverage diagnostic): when a subsystem references a universe kind
// whose dump folder is ABSENT, the orphans output must carry a diagnostic that NAMES the
// kind, so a partial dump or a universe folder-name error is visible instead of silently
// under-reporting that kind's orphans. Customer-facing RU: no тире.
func TestDumpForest_OrphansCoverageDiagnosticNamesMissingKind(t *testing.T) {
	dir := t.TempDir()
	// A subsystem references a common module, but there is NO CommonModules folder.
	dumpWrite(t, dir, subBody("Учет", "CommonModule.Скрытый"), "Subsystems", "Учет.xml")
	dumpWrite(t, dir, applObj("Товар"), "Catalogs", "Товар.xml") // a present applied object

	h := NewAnalyzeSubsystemsHandlerWithSource(nil, DumpSubsystemForestFunc(dir))
	orphans, err := runHandlerText(t, h, "analyze_subsystems", map[string]any{"action": "orphans"})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, orphans, "Диагностика", "ОбщийМодуль")
	if strings.ContainsRune(orphans, '—') || strings.ContainsRune(orphans, '–') {
		t.Errorf("coverage diagnostic contains a dash (тире):\n%s", orphans)
	}
}

// TDD (FULL Состав-eligible finalization): the orphans universe now spans EVERY
// Состав-eligible top-level kind, so an out-of-subsystem Стиль, ЭлементСтиля, КритерийОтбора,
// ОбщийРеквизит, НумераторДокументов, WSСсылка and Последовательность are each reported; a kind object
// that IS a member is excluded; and Язык (NOT Состав-eligible) is never emitted even when a
// Languages/ folder is physically present. End-to-end proof through the orphans handler.
func TestDumpForest_OrphansFinalizedFullSet(t *testing.T) {
	dir := t.TempDir()
	// One style and one common attribute ARE in a subsystem's Состав (English dump prefix).
	dumpWrite(t, dir, subBody("Оформление", "Style.ВСоставе", "CommonAttribute.ВСоставе"), "Subsystems", "Оформление.xml")
	dumpWrite(t, dir, applObj("ВСоставе"), "Styles", "ВСоставе.xml")
	dumpWrite(t, dir, applObj("ВнеСостава"), "Styles", "ВнеСостава.xml")
	dumpWrite(t, dir, applObj("ВСоставе"), "CommonAttributes", "ВСоставе.xml")
	dumpWrite(t, dir, applObj("ВнеСоставаРеквизит"), "CommonAttributes", "ВнеСоставаРеквизит.xml")
	dumpWrite(t, dir, applObj("ЦветАкцента"), "StyleItems", "ЦветАкцента.xml")
	dumpWrite(t, dir, applObj("ПоКонтрагенту"), "FilterCriteria", "ПоКонтрагенту.xml")
	dumpWrite(t, dir, applObj("НалоговыеДокументы"), "DocumentNumerators", "НалоговыеДокументы.xml")
	dumpWrite(t, dir, applObj("WSОбмен"), "WSReferences", "WSОбмен.xml")
	dumpWrite(t, dir, applObj("ДвижениеТоваров"), "Sequences", "ДвижениеТоваров.xml")
	// Язык: physically present but NOT Состав-eligible -> must never surface as an orphan.
	dumpWrite(t, dir, applObj("Русский"), "Languages", "Русский.xml")

	h := NewAnalyzeSubsystemsHandlerWithSource(nil, DumpSubsystemForestFunc(dir))
	orphans, err := runHandlerText(t, h, "analyze_subsystems", map[string]any{"action": "orphans"})
	if err != nil {
		t.Fatal(err)
	}
	// Out-of-subsystem finalized-set objects are orphans now.
	mustContain(t, orphans,
		"Стиль.ВнеСостава",
		"ЭлементСтиля.ЦветАкцента",
		"КритерийОтбора.ПоКонтрагенту",
		"ОбщийРеквизит.ВнеСоставаРеквизит",
		"НумераторДокументов.НалоговыеДокументы",
		"WSСсылка.WSОбмен",
		"Последовательность.ДвижениеТоваров",
	)
	// Members must not be orphans.
	mustNotContain(t, orphans, "Стиль.ВСоставе", "ОбщийРеквизит.ВСоставе")
	// Язык is not Состав-eligible: never emitted, even with a Languages/ folder present.
	mustNotContain(t, orphans, "Язык.")
	// The corrected prefix must be used: the bare "Нумератор." candidate does not resolve on a
	// real 8.3.27 base and must never be emitted.
	mustNotContain(t, orphans, "Нумератор.")
	// A clean, complete dump (every referenced kind folder present) emits no diagnostic.
	mustNotContain(t, orphans, "Диагностика")
}

// ---- object_structure func: the type-routing (fall-through) contract ----

func TestDumpObjectStructFunc_SubsystemHandled(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, subBody("Продажи", "Document.Реализация"), "Subsystems", "Продажи.xml")
	dumpWrite(t, dir, subBody("Розница", "Catalog.Склады"), "Subsystems", "Продажи", "Subsystems", "Розница.xml")

	obj, handled, err := DumpObjectStructFunc(dir)(context.Background(), "Subsystem", "Продажи")
	if !handled {
		t.Fatal("handled = false, want true (offline owns the Subsystem type)")
	}
	if err != nil {
		t.Fatal(err)
	}
	if obj.Name != "Продажи" {
		t.Errorf("obj.Name = %q, want Продажи", obj.Name)
	}
	if len(obj.Content) != 1 || obj.Content[0] != "Документ.Реализация" {
		t.Errorf("obj.Content = %v, want [Документ.Реализация]", obj.Content)
	}
	if len(obj.Subsystems) != 1 || obj.Subsystems[0].Name != "Розница" {
		t.Errorf("obj.Subsystems = %+v, want one child Розница", obj.Subsystems)
	}
}

func TestDumpObjectStructHandlerMatchesDecomposedXML(t *testing.T) {
	const name = "Раи\u0306он"
	root := t.TempDir()
	dumpWrite(t, root, subBody(name, "Document.GateUnicodeWitness"), "Subsystems", "Район.xml")
	h := NewObjectStructureHandlerWithSource(nil, DumpObjectStructFunc(root))
	for _, input := range []string{name, "Подсистема." + name, "Район", "район", "подсистема.РАЙОН"} {
		out, err := runHandlerText(t, h, "get_object_structure", map[string]any{"object_type": "Subsystem", "object_name": input})
		if err != nil || !strings.Contains(out, "Документ.GateUnicodeWitness") {
			t.Errorf("subsystem XML with decomposed name, input %q: %s (%v)", input, out, err)
		}
	}
}

func TestDumpObjectStructFunc_SubsystemExactNameBeforeFold(t *testing.T) {
	dir := t.TempDir()
	for branch, leaf := range map[string]string{"Продажи": "Склад", "Закупки": "склад"} {
		dumpWrite(t, dir, subBody(branch), "Subsystems", branch+".xml")
		dumpWrite(t, dir, subBody(leaf), "Subsystems", branch, "Subsystems", leaf+".xml")
	}
	selectSubsystem := DumpObjectStructFunc(dir)
	for _, name := range []string{"Склад", "подсистема.продажи.подсистема.СКЛАД"} {
		obj, handled, err := selectSubsystem(t.Context(), "Subsystem", name)
		if !handled || err != nil || obj.Name != "Склад" || len(obj.Ambiguous) != 0 {
			t.Errorf("selection %q = %+v, %v", name, obj, err)
		}
	}
	obj, handled, err := selectSubsystem(t.Context(), "Subsystem", "СКЛАД")
	if !handled || err != nil || obj.Name != "" || len(obj.Ambiguous) != 2 {
		t.Errorf("ambiguous selection = %+v, %v", obj, err)
	}
}

func TestDumpObjectStructFunc_NonSubsystemFallsThrough(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, subBody("Продажи"), "Subsystems", "Продажи.xml")

	obj, handled, err := DumpObjectStructFunc(dir)(context.Background(), "Catalog", "Контрагенты")
	if handled {
		t.Errorf("handled = true for Catalog, want false (must fall through to live)")
	}
	if err != nil {
		t.Errorf("err = %v, want nil on fall-through", err)
	}
	if obj.Name != "" {
		t.Errorf("obj = %+v, want zero value on fall-through", obj)
	}
}

func TestDumpObjectStructFunc_GenuineNotFound(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, subBody("Продажи"), "Subsystems", "Продажи.xml")

	_, handled, err := DumpObjectStructFunc(dir)(context.Background(), "Subsystem", "НетТакой")
	if !handled {
		t.Fatal("handled = false, want true")
	}
	if err == nil || err.Error() != "подсистема НетТакой не найдена в дампе" {
		t.Fatalf("err = %v, want the plain not-found error", err)
	}
}

// R-23: object_structure on a dropped (malformed) subsystem must not masquerade as
// a clean 404; the drop is surfaced (named in warnings) instead.
func TestDumpObjectStructFunc_DroppedSubsystemCarriesWarnings(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir,
		`<?xml version="1.0"?><MetaDataObject><Subsystem><Properties><Name>Продажи</Name>`,
		"Subsystems", "Продажи.xml")

	obj, handled, err := DumpObjectStructFunc(dir)(context.Background(), "Subsystem", "Продажи")
	if !handled {
		t.Fatal("handled = false, want true")
	}
	if err == nil && len(obj.Warnings) == 0 {
		t.Fatal("a dropped subsystem surfaced as a clean result with no diagnostic")
	}
	if len(obj.Warnings) > 0 && !strings.Contains(strings.Join(obj.Warnings, "; "), "Продажи") {
		t.Errorf("warnings must NAME the dropped subsystem Продажи; got %v", obj.Warnings)
	}
}

func TestDumpObjectStructFunc_Ambiguous(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, subBody("Продажи"), "Subsystems", "Продажи.xml")
	dumpWrite(t, dir, subBody("Отчеты"), "Subsystems", "Продажи", "Subsystems", "Отчеты.xml")
	dumpWrite(t, dir, subBody("Закупки"), "Subsystems", "Закупки.xml")
	dumpWrite(t, dir, subBody("Отчеты"), "Subsystems", "Закупки", "Subsystems", "Отчеты.xml")

	obj, handled, err := DumpObjectStructFunc(dir)(context.Background(), "Subsystem", "Отчеты")
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v, want handled=true err=nil", handled, err)
	}
	want := []string{"Подсистема.Закупки.Отчеты", "Подсистема.Продажи.Отчеты"}
	if len(obj.Ambiguous) != 2 || obj.Ambiguous[0] != want[0] || obj.Ambiguous[1] != want[1] {
		t.Errorf("Ambiguous = %v, want %v (sorted full paths)", obj.Ambiguous, want)
	}
}

func TestDumpObjectStructFunc_ByFullPath(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, subBody("Продажи"), "Subsystems", "Продажи.xml")
	dumpWrite(t, dir, subBody("Отчеты"), "Subsystems", "Продажи", "Subsystems", "Отчеты.xml")
	dumpWrite(t, dir, subBody("Закупки"), "Subsystems", "Закупки.xml")
	dumpWrite(t, dir, subBody("Отчеты"), "Subsystems", "Закупки", "Subsystems", "Отчеты.xml")

	obj, handled, err := DumpObjectStructFunc(dir)(context.Background(), "Subsystem", "Подсистема.Продажи.Отчеты")
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v, want handled=true err=nil", handled, err)
	}
	if obj.Name != "Отчеты" || len(obj.Ambiguous) != 0 {
		t.Errorf("by-full-path resolve = {Name:%q Ambiguous:%v}, want a single Отчеты", obj.Name, obj.Ambiguous)
	}
}

// ---- panic recovery: a panic becomes a bounded, path-free error ----

func TestRecoverToDumpError_ConvertsPanicPathFree(t *testing.T) {
	err := func() (err error) {
		defer recoverToDumpError(&err)
		panic("boom /var/lib/onec/secret/path")
	}()
	if err == nil {
		t.Fatal("want an error from a recovered panic")
	}
	if strings.Contains(err.Error(), "boom") || strings.Contains(err.Error(), "secret") {
		t.Errorf("recovered error leaks panic detail: %v", err)
	}
}

func TestRecoverToStructError_ConvertsPanicHandledTruePathFree(t *testing.T) {
	obj := onec.ObjectStructure{Name: "before"} // non-zero, must be reset on panic
	var handled bool
	err := func() (err error) {
		defer recoverToStructError(&obj, &handled, &err)
		panic("boom /secret/path")
	}()
	if !handled {
		t.Error("handled = false, want true (offline owns the type even on panic)")
	}
	if err == nil {
		t.Fatal("want an error from a recovered panic")
	}
	if strings.Contains(err.Error(), "boom") || strings.Contains(err.Error(), "secret") {
		t.Errorf("recovered struct error leaks panic detail: %v", err)
	}
	if obj.Name != "" {
		t.Errorf("obj must be reset to zero on recovered panic, got %+v", obj)
	}
}

// ---- end-to-end parity vectors through the handlers ----

// R-40: an NFD-authored Content reference cancels against the NFC universe key, so
// a distributed object is not falsely reported as an orphan.
func TestDumpForest_NFDContentCancels(t *testing.T) {
	nfcMoy := string([]rune{'М', 'о', 0x0439})      // "Мой" NFC
	nfdMoy := string([]rune{'М', 'о', 'и', 0x0306}) // "Мой" NFD

	dir := t.TempDir()
	dumpWrite(t, dir, applObj(nfcMoy), "Catalogs", nfcMoy+".xml")
	dumpWrite(t, dir, subBody("Учет", "Catalog."+nfdMoy), "Subsystems", "Учет.xml")

	h := NewAnalyzeSubsystemsHandlerWithSource(nil, DumpSubsystemForestFunc(dir))
	out, err := runHandlerText(t, h, "analyze_subsystems", map[string]any{"action": "orphans"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Все применимые объекты распределены по подсистемам.") {
		t.Errorf("R-40: NFD-referenced object should cancel to zero orphans, got:\n%s", out)
	}
}

// R-38: object_structure shows the real synonym parsed from the dump.
func TestDumpObjectStruct_SynonymRendered(t *testing.T) {
	dir := t.TempDir()
	body := `<?xml version="1.0" encoding="UTF-8"?>
<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses">
  <Subsystem>
    <Properties>
      <Name>Продажи</Name>
      <Synonym>
        <v8:item xmlns:v8="http://v8.1c.ru/8.1/data/core">
          <v8:lang>ru</v8:lang>
          <v8:content>Управление продажами</v8:content>
        </v8:item>
      </Synonym>
    </Properties>
  </Subsystem>
</MetaDataObject>`
	dumpWrite(t, dir, body, "Subsystems", "Продажи.xml")

	h := NewObjectStructureHandlerWithSource(nil, DumpObjectStructFunc(dir))
	out, err := runHandlerText(t, h, "get_object_structure", map[string]any{"object_type": "Subsystem", "object_name": "Продажи"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "# `Продажи` (`Управление продажами`)") {
		t.Errorf("R-38: header must show the real synonym from the dump:\n%s", out)
	}
}

func TestContainingDumpExistence(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, `<MetaDataObject><Configuration><Properties><Name>Demo</Name></Properties><ChildObjects><Catalog>Goods</Catalog><Catalog>Prices</Catalog></ChildObjects></Configuration></MetaDataObject>`, "Configuration.xml")
	dumpWrite(t, dir, subBody("Sales", "Catalog.Prices"), "Subsystems", "Sales.xml")
	dumpWrite(t, dir, applObj("Goods"), "Catalogs", "Goods.xml")
	dumpWrite(t, dir, applObj("Prices"), "Catalogs", "Prices.xml")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := NewAnalyzeSubsystemsHandlerWithSources(nil, nil, dir)
	call := func(obj string) string {
		t.Helper()
		args := map[string]any{"action": "containing", "object": obj}
		out, err := runHandlerText(t, h, "analyze_subsystems", args)
		if err != nil {
			t.Fatal(err)
		}
		var read dump.ReadObservation
		pinned, err := runHandlerText(t, NewAnalyzeSubsystemsHandlerAtRoot(root, &read), "analyze_subsystems", args)
		if err != nil || pinned != out || !read.Current(t.Context(), root) {
			t.Fatalf("selected source differs for %q: %v\n%s\n%s", obj, err, pinned, out)
		}
		return out
	}
	mustContain(t, call("Catalog.Prices"), "Sales")
	mustContain(t, call("Catalog.Goods"), "Объект найден в конфигурации")
	mustContain(t, call("Catalog.Godos"), "Объекта с таким именем в конфигурации нет")
	mustContain(t, call("Unknown.Godos"), "Существование объекта в конфигурации не проверено")
	if err := os.Remove(filepath.Join(dir, "Catalogs", "Goods.xml")); err != nil {
		t.Fatal(err)
	}
	mustContain(t, call("Catalog.Goods"), "Существование объекта в конфигурации не проверено")
	mustContain(t, call("Catalog.Godos"), "Существование объекта в конфигурации не проверено")
}

func TestContainingExternalSourceCannotProveAbsence(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, `<MetaDataObject><Configuration><Properties><Name>Demo</Name></Properties><ChildObjects><Catalog>Goods</Catalog></ChildObjects></Configuration></MetaDataObject>`, "Configuration.xml")
	src := func(context.Context) (onec.SubsystemForest, error) {
		return onec.SubsystemForest{AllObjects: []string{"Справочник.Goods"}}, nil
	}
	h := NewAnalyzeSubsystemsHandlerWithSources(nil, src, dir)
	out, err := runHandlerText(t, h, "analyze_subsystems", map[string]any{"action": "containing", "object": "Catalog.Godos"})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "Существование объекта в конфигурации не проверено")
	mustNotContain(t, out, "Объекта с таким именем в конфигурации нет")
}

func TestContainingIncompleteForestDoesNotAssertAbsence(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, `<MetaDataObject><Configuration><Properties><Name>Demo</Name></Properties><ChildObjects><Catalog>Goods</Catalog></ChildObjects></Configuration></MetaDataObject>`, "Configuration.xml")
	cases := []struct {
		name         string
		forest       onec.SubsystemForest
		object, want string
	}{
		{"empty", onec.SubsystemForest{}, "Catalog.Godos", "Существование объекта в конфигурации не проверено"},
		{"warning", onec.SubsystemForest{AllObjects: []string{"Справочник.Goods"}, Warnings: []string{"ошибка"}}, "Catalog.Godos", "Существование объекта в конфигурации не проверено"},
		{"warning positive", onec.SubsystemForest{AllObjects: []string{"Справочник.Goods"}, Warnings: []string{"ошибка"}}, "Catalog.Goods", "Объект найден в конфигурации"},
		{"contradictory membership", onec.SubsystemForest{AllObjects: []string{"Справочник.Goods"}, Subsystems: []onec.SubsystemNode{{Name: "Sales", Content: []string{"Справочник.Other"}}}}, "Catalog.Godos", "Существование объекта в конфигурации не проверено"},
		{"contradictory membership spaced kind", onec.SubsystemForest{AllObjects: []string{"Справочник.Goods"}, Subsystems: []onec.SubsystemNode{{Name: "Sales", Content: []string{"Справочник.Other"}}}}, "Catalog .Other", "Существование объекта в конфигурации не проверено"},
		{"nested", onec.SubsystemForest{AllObjects: []string{"Справочник.Goods"}}, "Catalog.Godos.Part", "Существование объекта в конфигурации не проверено"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := computeContainingWithSource(context.Background(), tc.forest, tc.object, "", func(kind, name string) bool {
				return dump.SubsystemObjectAbsent(t.Context(), dir, kind, name, tc.forest.AllObjects)
			})
			if err != nil {
				t.Fatal(err)
			}
			mustContain(t, out, tc.want)
			mustNotContain(t, out, "Объекта с таким именем в конфигурации нет")
		})
	}
}

func TestDumpSubsystems_IncompleteDeclarationsPreventFold(t *testing.T) {
	for _, nested := range []bool{false, true} {
		name := "top"
		if nested {
			name = "nested"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			declared := "<Subsystem>Склад</Subsystem><Subsystem>B</Subsystem>"
			if nested {
				declared = "<Subsystem>A</Subsystem><Subsystem>B</Subsystem>"
				a := strings.Replace(subBody("A"), "</Subsystem>", "<ChildObjects><Subsystem>Склад</Subsystem></ChildObjects></Subsystem>", 1)
				dumpWrite(t, root, a, "Subsystems", "A.xml")
			}
			config := `<MetaDataObject><Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects>` + declared + `</ChildObjects></Configuration></MetaDataObject>`
			dumpWrite(t, root, config, "Configuration.xml")
			dumpWrite(t, root, subBody("B"), "Subsystems", "B.xml")
			dumpWrite(t, root, subBody("склад", "Document.Witness"), "Subsystems", "B", "Subsystems", "склад.xml")
			selectStructure := NewObjectStructureHandlerWithSource(nil, DumpObjectStructFunc(root))
			selectSummary := NewMetadataSummaryHandler(root)
			for _, sel := range []struct {
				tool    string
				handler mcp.ToolHandler
				args    func(string) map[string]any
			}{
				{"get_object_structure", selectStructure, func(n string) map[string]any { return map[string]any{"object_type": "Subsystem", "object_name": n} }},
				{"metadata_summary", selectSummary, func(n string) map[string]any { return map[string]any{"kind": "subsystem", "name": n} }},
			} {
				for _, input := range []string{"Склад", "подсистема.b.подсистема.СКЛАД"} {
					out, err := runHandlerText(t, sel.handler, sel.tool, sel.args(input))
					if err == nil {
						t.Errorf("%s matched %q in an incomplete dump: %s", sel.tool, input, out)
					}
				}
				for _, input := range []string{"склад", "B.склад", "Подсистема.B.склад"} {
					out, err := runHandlerText(t, sel.handler, sel.tool, sel.args(input))
					if err != nil {
						t.Fatal(err)
					}
					mustContain(t, out, "Witness")
				}
			}
		})
	}
}
