package dump

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

// objBody is a minimal applied-object XML file. Enumeration only confirms the
// file exists (it never parses it), so the body content is immaterial.
func objBody(name string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses">
  <Properties><Name>` + name + `</Name></Properties>
</MetaDataObject>
`
}

func TestEnumerateAppliedObjects_MixedKindsAndShapes(t *testing.T) {
	dir := t.TempDir()
	// Root shape.
	secWrite(t, filepath.Join(dir, "Catalogs", "Контрагенты.xml"), objBody("Контрагенты"))
	secWrite(t, filepath.Join(dir, "Documents", "Реализация.xml"), objBody("Реализация"))
	// Ext shape (<Folder>/<Name>/Ext/<Name>.xml).
	secWrite(t, filepath.Join(dir, "Reports", "Продажи", "Ext", "Продажи.xml"), objBody("Продажи"))

	got := EnumerateAppliedObjects(dir)
	want := []string{"Документ.Реализация", "Отчет.Продажи", "Справочник.Контрагенты"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EnumerateAppliedObjects = %v, want %v", got, want)
	}
}

// NEW CONTRACT (broadened universe): the orphans universe now covers the full set of
// top-level, independently-enumerable, Состав-eligible metadata kinds, not just the 15
// applied kinds. A Константа, ОбщийМодуль, Роль, ОпределяемыйТип (and the other service
// kinds) that `containing` already recognises is now ALSO in the universe, so `orphans`
// can report it when it belongs to no subsystem. The ONLY top-level exclusion is the
// container itself (Подсистема).
func TestEnumerateAppliedObjects_IncludesServiceKindsExcludesContainer(t *testing.T) {
	dir := t.TempDir()
	// Applied (still enumerated).
	secWrite(t, filepath.Join(dir, "Catalogs", "Валюты.xml"), objBody("Валюты"))
	// Service / extra kinds that MUST now appear (previously excluded).
	secWrite(t, filepath.Join(dir, "Constants", "Ставка.xml"), objBody("Ставка"))
	secWrite(t, filepath.Join(dir, "CommonModules", "Обмен", "Ext", "Обмен.xml"), objBody("Обмен")) // Ext shape
	secWrite(t, filepath.Join(dir, "Roles", "Администратор.xml"), objBody("Администратор"))
	secWrite(t, filepath.Join(dir, "DefinedTypes", "ЗначениеДоступа.xml"), objBody("ЗначениеДоступа"))
	// The container itself MUST NOT appear (a subsystem is not a member object).
	secWrite(t, filepath.Join(dir, "Subsystems", "Продажи.xml"), objBody("Продажи"))

	got := EnumerateAppliedObjects(dir)
	want := []string{
		"Константа.Ставка",
		"ОбщийМодуль.Обмен",
		"ОпределяемыйТип.ЗначениеДоступа",
		"Роль.Администратор",
		"Справочник.Валюты",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EnumerateAppliedObjects = %v,\n want %v (service kinds included; container Подсистема excluded)", got, want)
	}
}

func TestEnumerateAppliedObjects_LegacySingularFolder(t *testing.T) {
	dir := t.TempDir()
	// Legacy singular ConfigurationDump folder name.
	secWrite(t, filepath.Join(dir, "Document", "Реализация.xml"), objBody("Реализация"))
	got := EnumerateAppliedObjects(dir)
	want := []string{"Документ.Реализация"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EnumerateAppliedObjects(singular folder) = %v, want %v", got, want)
	}
}

func TestEnumerateAppliedObjects_NFCNormalisesName(t *testing.T) {
	nfdName := string([]rune{'М', 'о', 'и', 0x0306}) // "Мой" NFD
	nfcName := string([]rune{'М', 'о', 0x0439})      // "Мой" NFC
	dir := t.TempDir()
	secWrite(t, filepath.Join(dir, "Catalogs", nfdName+".xml"), objBody(nfdName))
	got := EnumerateAppliedObjects(dir)
	want := []string{"Справочник." + nfcName}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EnumerateAppliedObjects(NFD name) = %v, want NFC %v", got, want)
	}
}

func TestEnumerateAppliedObjects_EmptyWhenNoAppliedFolders(t *testing.T) {
	dir := t.TempDir()
	secWrite(t, filepath.Join(dir, "Subsystems", "S.xml"), objBody("S"))
	if got := EnumerateAppliedObjects(dir); len(got) != 0 {
		t.Errorf("EnumerateAppliedObjects = %v, want empty when there are no applied folders", got)
	}
}

func TestEnumerateAppliedObjects_StrayNonXmlIgnored(t *testing.T) {
	dir := t.TempDir()
	secWrite(t, filepath.Join(dir, "Catalogs", "Валюты.xml"), objBody("Валюты"))
	secWrite(t, filepath.Join(dir, "Catalogs", "README.txt"), "not an object")
	got := EnumerateAppliedObjects(dir)
	want := []string{"Справочник.Валюты"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EnumerateAppliedObjects = %v, want %v (stray non-.xml ignored)", got, want)
	}
}

// The orphans cancellation invariant: an applied object's UNIVERSE string must be
// byte-identical to the MEMBERSHIP string canonicalizeContentPath produces for the
// same object referenced from a subsystem Состав. If they ever diverge, a
// distributed object would be miscounted as an orphan.
func TestEnumerateAppliedObjects_CancellationInvariant(t *testing.T) {
	dir := t.TempDir()
	secWrite(t, filepath.Join(dir, "Documents", "Реализация.xml"), objBody("Реализация"))
	secWrite(t, filepath.Join(dir, "Catalogs", "Контрагенты", "Ext", "Контрагенты.xml"), objBody("Контрагенты"))

	universe := EnumerateAppliedObjects(dir)
	uni := map[string]bool{}
	for _, u := range universe {
		uni[u] = true
	}
	for raw := range map[string]bool{"Document.Реализация": true, "Catalog.Контрагенты": true} {
		membership := canonicalizeContentPath(raw)
		if !uni[membership] {
			t.Errorf("cancellation broken: membership %q (from %q) not byte-present in universe %v",
				membership, raw, universe)
		}
	}
}

func TestEnumerateAppliedObjects_SymlinkFileEscapeSkipped(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	secretXML := filepath.Join(outside, "Secret.xml")
	if err := os.WriteFile(secretXML, []byte(objBody("Secret")), 0o644); err != nil {
		t.Fatal(err)
	}
	secWrite(t, filepath.Join(dir, "Catalogs", "Real.xml"), objBody("Real"))
	// Catalogs/Evil.xml -> outside/Secret.xml (escapes the dump).
	if err := os.Symlink(secretXML, filepath.Join(dir, "Catalogs", "Evil.xml")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	got := EnumerateAppliedObjects(dir)
	want := []string{"Справочник.Real"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EnumerateAppliedObjects = %v, want %v (escaping symlink must be skipped)", got, want)
	}
}

// Performance guard: a root-shape <Name>.xml is judged by its directory listing,
// with no second lookup per object (on Windows that lookup dominated the walk of a
// large dump). The root is closed before the call, so any lookup through it would
// fail and drop the object.
func TestEnumerateAppliedObjects_RootShapeJudgedByListing(t *testing.T) {
	dir := t.TempDir()
	secWrite(t, filepath.Join(dir, "Catalogs", "Real.xml"), objBody("Real"))
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := readDirInRoot(root, "Catalogs")
	if err != nil || len(entries) != 1 {
		t.Fatalf("readDirInRoot = %v, %v; want one entry", entries, err)
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	if name, ok := appliedObjectName(root, "Catalogs", entries[0], false); !ok || name != "Real" {
		t.Errorf("appliedObjectName = %q, %v; want \"Real\", true from the listing alone", name, ok)
	}
}

// Only a regular <Name>.xml is a root-shape object: a directory named <Name>.xml, a
// symlink (inside the dump or dangling) and, on Windows, a junction are neither
// counted nor followed.
func TestEnumerateAppliedObjects_NonRegularRootShapeNotCounted(t *testing.T) {
	newDump := func(t *testing.T) (dir, cat string) {
		dir = t.TempDir()
		cat = filepath.Join(dir, "Catalogs")
		secWrite(t, filepath.Join(cat, "Real.xml"), objBody("Real"))
		return dir, cat
	}
	want := []string{"Справочник.Real"}

	t.Run("dir-named-xml", func(t *testing.T) {
		dir, cat := newDump(t)
		secWrite(t, filepath.Join(cat, "Folder.xml", "Ext", "Folder.xml"), objBody("Folder"))
		if got := EnumerateAppliedObjects(dir); !reflect.DeepEqual(got, want) {
			t.Errorf("EnumerateAppliedObjects = %v, want %v (a directory named .xml is not an object)", got, want)
		}
	})

	t.Run("symlink", func(t *testing.T) {
		dir, cat := newDump(t)
		if err := os.Symlink("Real.xml", filepath.Join(cat, "Link.xml")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if err := os.Symlink("Missing.xml", filepath.Join(cat, "Dangling.xml")); err != nil {
			t.Fatal(err)
		}
		if got := EnumerateAppliedObjects(dir); !reflect.DeepEqual(got, want) {
			t.Errorf("EnumerateAppliedObjects = %v, want %v (a symlinked .xml is not an object)", got, want)
		}
	})

	t.Run("junction", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("junctions are a Windows reparse point")
		}
		dir, _ := newDump(t)
		secWrite(t, filepath.Join(dir, "outside", "Ext", "Junction.xml"), objBody("Junction"))
		for _, name := range []string{"Junction", "Junction.xml"} {
			mklinkJunction(t, dir, `Catalogs\`+name, "outside")
		}
		if got := EnumerateAppliedObjects(dir); !reflect.DeepEqual(got, want) {
			t.Errorf("EnumerateAppliedObjects = %v, want %v (a junction is neither counted nor followed)", got, want)
		}
	})
}

// An object directory is skipped only beside a REGULAR <Name>.xml: when the
// root-shape file is a link, the Ext shape still counts the object.
func TestEnumerateAppliedObjects_ExtShapeBesideNonRegularRootFile(t *testing.T) {
	dir := t.TempDir()
	cat := filepath.Join(dir, "Catalogs")
	secWrite(t, filepath.Join(cat, "Both.xml"), objBody("Both"))
	secWrite(t, filepath.Join(cat, "Both", "Ext", "ObjectModule.bsl"), "")
	secWrite(t, filepath.Join(cat, "Linked", "Ext", "Linked.xml"), objBody("Linked"))
	outside := filepath.Join(dir, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(cat, "Linked.xml")); err != nil {
		if runtime.GOOS != "windows" {
			t.Skipf("symlink unsupported: %v", err)
		}
		mklinkJunction(t, dir, `Catalogs\Linked.xml`, "outside")
	}

	got := EnumerateAppliedObjects(dir)
	want := []string{"Справочник.Both", "Справочник.Linked"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EnumerateAppliedObjects = %v, want %v", got, want)
	}
}

// mklinkJunction creates a Windows junction (a mount-point reparse point, which
// needs no symlink privilege) at link pointing to the directory target. Both are
// fixed names relative to dir, which becomes the working directory, so a temp path
// holding a cmd metacharacter such as & never reaches the cmd command line.
func mklinkJunction(t *testing.T, dir, link, target string) {
	t.Helper()
	cmd := exec.Command("cmd", "/c", "mklink", "/J", link, target)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, out)
	}
}

func TestEnumerateAppliedObjects_CapBounded(t *testing.T) {
	old := maxUniverseObjects
	maxUniverseObjects = 3
	defer func() { maxUniverseObjects = old }()

	dir := t.TempDir()
	for i := 0; i < 10; i++ {
		name := "Об" + string(rune('А'+i))
		secWrite(t, filepath.Join(dir, "Catalogs", name+".xml"), objBody(name))
	}
	if got := EnumerateAppliedObjects(dir); len(got) > maxUniverseObjects {
		t.Errorf("cap not enforced: got %d objects, cap %d", len(got), maxUniverseObjects)
	}
}

// Skipping an object directory beside its <Name>.xml must not change which objects
// fit under the cap: with A/, A!.xml and A.xml sorted in that order, A is still the
// object taken at cap 1, as when every directory was looked up.
func TestEnumerateAppliedObjects_CapKeepsPairOrder(t *testing.T) {
	old := maxUniverseObjects
	maxUniverseObjects = 1
	defer func() { maxUniverseObjects = old }()

	dir := t.TempDir()
	cat := filepath.Join(dir, "Catalogs")
	secWrite(t, filepath.Join(cat, "A", "Ext", "A.xml"), objBody("A"))
	secWrite(t, filepath.Join(cat, "A!.xml"), objBody("A!"))
	secWrite(t, filepath.Join(cat, "A.xml"), objBody("A"))

	want := []string{"Справочник.A"}
	if got := EnumerateAppliedObjects(dir); !reflect.DeepEqual(got, want) {
		t.Errorf("EnumerateAppliedObjects = %v, want %v", got, want)
	}
}

func TestSubsystemObjectAbsentCoverage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Configuration.xml")
	write := func(children string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("<MetaDataObject><Configuration><Properties><Name>Demo</Name></Properties><ChildObjects>"+children+"</ChildObjects></Configuration></MetaDataObject>"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	valid := "<Catalog>Goods</Catalog><Catalog>Prices</Catalog>"
	write(valid)
	all := []string{"Справочник.Goods", "Справочник.Prices"}
	check := func(want bool, kind, name string, objects []string) {
		t.Helper()
		if got := SubsystemObjectAbsent(t.Context(), dir, kind, name, objects); got != want {
			t.Errorf("%s.%s %v: got %v want %v", kind, name, objects, got, want)
		}
	}
	check(true, "Catalog", "Godos", all)
	check(false, "Catalog", "Goods", all)
	check(false, "Catalog", "Godos", all[1:])
	check(false, "Catalog", "Godos", []string{"Справочник.Other", "Справочник.Prices"})
	check(false, "Unknown", "Godos", all)
	check(false, "Catalog", "A.B", all)
	check(false, "Catalog", "Godos", nil)
	write("<Catalog>Prices</Catalog><Catalogs>Goods</Catalogs>")
	check(false, "Catalog", "Goods", []string{"Справочник.Prices"})
	write(valid + "<Catalog>goods</Catalog>")
	check(false, "Catalog", "Godos", all)
	write("<Catalog><Name>Goods</Name></Catalog><Catalog>Prices</Catalog>")
	check(false, "Catalog", "Godos", all)
	write(valid)
	old := maxUniverseObjects
	maxUniverseObjects = len(all)
	defer func() { maxUniverseObjects = old }()
	check(false, "Catalog", "Godos", all)
}

func TestSubsystemObjectAbsentManifestUnavailable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Configuration.xml")
	objects := []string{"Справочник.Goods"}
	check := func() {
		t.Helper()
		if SubsystemObjectAbsent(t.Context(), dir, "Catalog", "Godos", objects) {
			t.Fatal("unavailable manifest cannot prove absence")
		}
	}
	check()
	if err := os.WriteFile(path, []byte("<broken"), 0600); err != nil {
		t.Fatal(err)
	}
	check()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target.xml")
	if err := os.WriteFile(target, []byte(`<MetaDataObject><Configuration><Properties><Name>Demo</Name></Properties><ChildObjects><Catalog>Goods</Catalog></ChildObjects></Configuration></MetaDataObject>`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	check()
}
