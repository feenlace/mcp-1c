package dump

import (
	"slices"
	"testing"
)

var testNames = []string{
	"Документ.РеализацияТоваров.МодульОбъекта",
	"Документ.РеализацияТоваров.МодульМенеджера",
	"Документ.ПоступлениеТоваров.МодульОбъекта",
	"Документ.ПоступлениеТоваров.МодульМенеджера",
	"Документ.ПоступлениеТоваров.Форма.ФормаДокумента.МодульФормы",
	"Справочник.Номенклатура.МодульОбъекта",
	"Справочник.Номенклатура.МодульМенеджера",
	"Справочник.Контрагенты.МодульОбъекта",
	"ОбщийМодуль.ОбщегоНазначения.Модуль",
	"ОбщийМодуль.РаботаСФайлами.Модуль",
	"РегистрСведений.КурсыВалют.МодульНабораЗаписей",
}

func TestNewPathIndex(t *testing.T) {
	pi := NewPathIndex(testNames)

	if pi.Count() != len(testNames) {
		t.Errorf("Count() = %d, want %d", pi.Count(), len(testNames))
	}

	// Verify categories are indexed.
	cats := pi.Categories()
	if len(cats) != 4 {
		t.Errorf("Categories() = %v, want 4 categories", cats)
	}

	// Verify all entries are present.
	for _, name := range testNames {
		if !pi.Contains(name) {
			t.Errorf("Contains(%q) = false, want true", name)
		}
	}
}

func TestNewPathIndexEmpty(t *testing.T) {
	pi := NewPathIndex(nil)
	if pi.Count() != 0 {
		t.Errorf("Count() = %d, want 0", pi.Count())
	}
	if cats := pi.Categories(); len(cats) != 0 {
		t.Errorf("Categories() = %v, want empty", cats)
	}
}

func TestNewPathIndexNil(t *testing.T) {
	var pi *PathIndex
	if pi.Count() != 0 {
		t.Errorf("nil PathIndex Count() = %d, want 0", pi.Count())
	}
	if cats := pi.Categories(); cats != nil {
		t.Errorf("nil PathIndex Categories() = %v, want nil", cats)
	}
	if entries := pi.Filter("", "", ""); entries != nil {
		t.Errorf("nil PathIndex Filter() = %v, want nil", entries)
	}
}

func TestPathIndexFilterByCategory(t *testing.T) {
	pi := NewPathIndex(testNames)

	entries := pi.Filter("Документ", "", "")
	if len(entries) != 5 {
		t.Errorf("Filter(Документ) = %d entries, want 5", len(entries))
	}
	for _, e := range entries {
		if e.Category != "Документ" {
			t.Errorf("entry %q has category %q, want Документ", e.DocID, e.Category)
		}
	}
}

func TestPathIndexFilterByModuleType(t *testing.T) {
	pi := NewPathIndex(testNames)

	entries := pi.Filter("", "", "МодульОбъекта")
	if len(entries) != 4 {
		t.Errorf("Filter(МодульОбъекта) = %d entries, want 4", len(entries))
	}
	for _, e := range entries {
		if e.ModuleType != "МодульОбъекта" {
			t.Errorf("entry %q has moduleType %q, want МодульОбъекта", e.DocID, e.ModuleType)
		}
	}
}

func TestPathIndexFilterByObjectName(t *testing.T) {
	pi := NewPathIndex(testNames)

	entries := pi.Filter("", "Номенклатура", "")
	if len(entries) != 2 {
		t.Errorf("Filter(Номенклатура) = %d entries, want 2", len(entries))
	}
	for _, e := range entries {
		if e.ObjectName != "Номенклатура" {
			t.Errorf("entry %q has objectName %q, want Номенклатура", e.DocID, e.ObjectName)
		}
	}
}

func TestPathIndexFilterCombined(t *testing.T) {
	pi := NewPathIndex(testNames)

	// Category + ModuleType
	entries := pi.Filter("Документ", "", "МодульОбъекта")
	if len(entries) != 2 {
		t.Errorf("Filter(Документ, МодульОбъекта) = %d entries, want 2", len(entries))
	}

	// Category + ObjectName
	entries = pi.Filter("Документ", "РеализацияТоваров", "")
	if len(entries) != 2 {
		t.Errorf("Filter(Документ, РеализацияТоваров) = %d entries, want 2", len(entries))
	}

	// All three filters
	entries = pi.Filter("Документ", "РеализацияТоваров", "МодульОбъекта")
	if len(entries) != 1 {
		t.Errorf("Filter(Документ, РеализацияТоваров, МодульОбъекта) = %d entries, want 1", len(entries))
	}
	if len(entries) == 1 && entries[0].DocID != "Документ.РеализацияТоваров.МодульОбъекта" {
		t.Errorf("expected Документ.РеализацияТоваров.МодульОбъекта, got %q", entries[0].DocID)
	}
}

func TestPathIndexFilterNoMatch(t *testing.T) {
	pi := NewPathIndex(testNames)

	entries := pi.Filter("НесуществующаяКатегория", "", "")
	if len(entries) != 0 {
		t.Errorf("Filter(НесуществующаяКатегория) = %d entries, want 0", len(entries))
	}
}

func TestPathIndexFilterDocIDs(t *testing.T) {
	pi := NewPathIndex(testNames)

	ids := pi.FilterDocIDs("Справочник", "")
	if len(ids) != 3 {
		t.Errorf("FilterDocIDs(Справочник) = %d, want 3", len(ids))
	}

	ids = pi.FilterDocIDs("Справочник", "МодульОбъекта")
	if len(ids) != 2 {
		t.Errorf("FilterDocIDs(Справочник, МодульОбъекта) = %d, want 2", len(ids))
	}
}

func TestPathIndexCategories(t *testing.T) {
	pi := NewPathIndex(testNames)

	cats := pi.Categories()
	expected := []string{"Документ", "ОбщийМодуль", "РегистрСведений", "Справочник"}
	if len(cats) != len(expected) {
		t.Fatalf("Categories() = %v, want %v", cats, expected)
	}
	for i, c := range cats {
		if c != expected[i] {
			t.Errorf("Categories()[%d] = %q, want %q", i, c, expected[i])
		}
	}
}

func TestPathIndexObjects(t *testing.T) {
	pi := NewPathIndex(testNames)

	objs := pi.Objects("Документ")
	expected := []string{"ПоступлениеТоваров", "РеализацияТоваров"}
	if len(objs) != len(expected) {
		t.Fatalf("Objects(Документ) = %v, want %v", objs, expected)
	}
	for i, o := range objs {
		if o != expected[i] {
			t.Errorf("Objects(Документ)[%d] = %q, want %q", i, o, expected[i])
		}
	}
}

func TestPathIndexObjectsAll(t *testing.T) {
	pi := NewPathIndex(testNames)

	objs := pi.Objects("")
	if len(objs) != 7 {
		t.Errorf("Objects('') = %d, want 7 unique object names", len(objs))
	}
}

func TestPathIndexModuleTypes(t *testing.T) {
	pi := NewPathIndex(testNames)

	types := pi.ModuleTypes("Документ", "ПоступлениеТоваров")
	expected := []string{"МодульМенеджера", "МодульОбъекта", "МодульФормы"}
	if len(types) != len(expected) {
		t.Fatalf("ModuleTypes(Документ, ПоступлениеТоваров) = %v, want %v", types, expected)
	}
	for i, mt := range types {
		if mt != expected[i] {
			t.Errorf("ModuleTypes()[%d] = %q, want %q", i, mt, expected[i])
		}
	}
}

func TestPathIndexCount(t *testing.T) {
	pi := NewPathIndex(testNames)
	if pi.Count() != 11 {
		t.Errorf("Count() = %d, want 11", pi.Count())
	}
}

func TestPathIndexFormModuleParsing(t *testing.T) {
	pi := NewPathIndex([]string{
		"Документ.ПоступлениеТоваров.Форма.ФормаДокумента.МодульФормы",
	})

	entries := pi.Filter("Документ", "", "МодульФормы")
	if len(entries) != 1 {
		t.Fatalf("Filter for form module = %d entries, want 1", len(entries))
	}
	e := entries[0]
	if e.Category != "Документ" {
		t.Errorf("Category = %q, want Документ", e.Category)
	}
	if e.ObjectName != "ПоступлениеТоваров" {
		t.Errorf("ObjectName = %q, want ПоступлениеТоваров", e.ObjectName)
	}
	if e.ModuleType != "МодульФормы" {
		t.Errorf("ModuleType = %q, want МодульФормы", e.ModuleType)
	}
}

func BenchmarkPathIndexFilter(b *testing.B) {
	// Generate a realistic set of names.
	categories := []string{"Документ", "Справочник", "Обработка", "Отчет", "РегистрСведений"}
	moduleTypes := []string{"МодульОбъекта", "МодульМенеджера", "МодульФормы"}
	var names []string
	for _, cat := range categories {
		for i := range 1000 {
			for _, mt := range moduleTypes {
				name := cat + ".Объект" + string(rune('A'+i%26)) + "." + mt
				names = append(names, name)
			}
		}
	}
	pi := NewPathIndex(names)

	b.ResetTimer()
	for range b.N {
		pi.Filter("Документ", "", "МодульОбъекта")
	}
}

// TestPathIndexFiltersMatchEverySpellingOfAKind pins that every lookup of the
// path index compares a category and a module type the same way (categoryIdxs,
// moduleIdxs): a kind stored under several spellings is selected as one,
// across namespaces, in entry order, and an entry removed from one spelling
// leaves the others selected.
func TestPathIndexFiltersMatchEverySpellingOfAKind(t *testing.T) {
	names := []string{
		"Документ.Новый.МодульОбъекта",
		"Справочник.Прочее.МодульОбъекта",
		"Document.Старый.МодульОбъекта",
		"Документ.Буквальный.МодульОбъекта",
		"ext.Расш.Документ.Свой.МодульОбъекта",
		"Документ.Новый.МодульМенеджера",
	}
	documents := []string{names[0], names[2], names[3], names[4]}
	pi := NewPathIndex(names)

	for _, category := range []string{"Документ", "Document", "documents", "Документы", "документы"} {
		for _, module := range []string{"МодульОбъекта", "ObjectModule", "objectmodule"} {
			if got := pi.FilterDocIDs(category, module); !slices.Equal(got, documents) {
				t.Errorf("FilterDocIDs(%q, %q) = %v, want %v", category, module, got, documents)
			}
			var filtered []string
			for _, e := range pi.Filter(category, "", module) {
				filtered = append(filtered, e.DocID)
			}
			if !slices.Equal(filtered, documents) {
				t.Errorf("Filter(%q, \"\", %q) = %v, want %v", category, module, filtered, documents)
			}
			if got := pi.FilterDocIDsIn("ext", category, module); !slices.Equal(got, []string{names[4]}) {
				t.Errorf("FilterDocIDsIn(ext, %q, %q) = %v, want the extension module", category, module, got)
			}
		}
		if got, want := pi.Objects(category), []string{"Буквальный", "Новый", "Свой", "Старый"}; !slices.Equal(got, want) {
			t.Errorf("Objects(%q) = %v, want %v", category, got, want)
		}
		if got, _, others := pi.fullTextFilter(category, ""); !slices.Equal(got, []string{"Document", "Документ"}) || others != nil {
			t.Errorf("fullTextFilter(%q) = %v, others %v, want [Document Документ] and no others", category, got, others)
		}
	}
	if got := pi.FilterDocIDs("документ", ""); got != nil {
		t.Errorf("a Russian kind name in another case selected %v, want nothing", got)
	}

	pi.RemoveEntry(names[2])
	if got, want := pi.FilterDocIDs("Document", "ObjectModule"), []string{names[0], names[3], names[4]}; !slices.Equal(got, want) {
		t.Errorf("after removing the older-layout module FilterDocIDs = %v, want %v", got, want)
	}
}

// TestPathIndexFiltersSelectByWhatAnEntryIs pins the rule every filter goes
// through: an entry is selected when it is of the kind or the module type the
// filter names, or, when it is of none, when its stored value is the filter as
// entered. The keys are the ones the path has always derived, and a module of a
// dump is typed by its file: module.bsl is a form module in a form and the
// object's own module of a common module, in the older layout's CommonModule
// directory too, whose key reads МодульФормы, of the base configuration and of
// an extension alike, and a common module named Forms is
// no form. A file that is no module file, МодульОбъекта.bsl included, is of no
// type. The values a caller supplied are names: a handler named ObjectModule or
// МодульОбъекта is found by that name as entered only. Spaces are ignored around
// a name the filter recognises and nowhere else, and a decomposed filter is
// composed, a name it does not recognise included.
// TestPathIndexRussianPluralTopDirectoryIsAKind: a top-level directory named by
// the Russian plural of a kind (sources of external data processors kept in
// Обработки) is that kind to a filter, as Documents is; its key is unchanged.
func TestPathIndexRussianPluralTopDirectoryIsAKind(t *testing.T) {
	path := "Обработки/Внешняя/Ext/ObjectModule.bsl"
	key := bslPathToModuleName(path)
	pi := NewPathIndexWithFiles([]string{key}, map[string]string{key: "/dump/" + path})
	for _, category := range []string{"Обработка", "DataProcessor", "Обработки"} {
		if got := pi.FilterDocIDs(category, ""); !slices.Equal(got, []string{key}) {
			t.Errorf("FilterDocIDs(%q) = %v, want [%s]", category, got, key)
		}
	}
}

func TestPathIndexFiltersSelectByWhatAnEntryIs(t *testing.T) {
	files := map[string]string{}
	key := func(path string) string {
		k := bslPathToModuleName(path)
		files[k] = "/dump/" + path
		return k
	}
	var (
		common      = key("CommonModules/Общий/Ext/Module.bsl")
		commonLower = key("CommonModules/CommonLower/Ext/module.bsl")
		commonOld   = key("CommonModule/OldCM/Ext/Module.bsl")
		commonForms = key("CommonModules/Forms/Ext/Module.bsl")
		form        = key("Documents/Док/Forms/Ф/Ext/Form/Module.bsl")
		formLower   = key("Documents/FormLower/Forms/Main/Ext/Form/module.bsl")
		commonForm  = key("CommonForms/ФормаL/Ext/Form/module.bsl")
		session     = key("Ext/SessionModule.bsl")
		literal     = key("Documents/Literal/Ext/objectmodule.bsl")
		standard    = key("Documents/Standard/Ext/ObjectModule.bsl")
		custom      = key("Documents/Custom/Ext/МодульОбъекта.bsl")
		odd         = key("OddCustom/Объект/Ext/ObjectModule.bsl")
		formModule  = key("Documents/Док/Forms/Ф2/Ext/Form/FormModule.bsl")
		oldDocument = key("Document/Старый/Ext/ObjectModule.bsl")
		ownKind     = key("СвойВид/Объект/Ext/Мой.bsl")
		extOld      = key("Расширения/E/CommonModule/C/Ext/Module.bsl")
	)
	if commonOld != "CommonModule.OldCM.МодульФормы" || commonLower != "ОбщийМодуль.CommonLower.module" ||
		extOld != "ext.E.CommonModule.C.МодульФормы" {
		t.Fatalf("keys changed: %q, %q, %q; this filter must not change a key", commonOld, commonLower, extOld)
	}
	const (
		handler    = "ext.ObjectModule.HTTPHandler.Обработчик"
		handlerRu  = "ext.МодульОбъекта.HTTPHandler.Обработчик"
		callerRu   = "ext.Live.Документ.Свой.МодульОбъекта"
		liveEnglsh = "ext.Live.Document.Чужой"
	)
	pi := NewPathIndexWithFiles([]string{common, commonLower, commonOld, commonForms, form, formLower, commonForm, session,
		literal, standard, custom, odd, formModule, oldDocument, ownKind, extOld}, files)
	pi.AddEntryWithMeta(handler, "Расширение", "ObjectModule")
	pi.AddEntryWithMeta(handlerRu, "Расширение", "МодульОбъекта")
	pi.AddEntryWithMeta(callerRu, "Документ", "МодульОбъекта")
	pi.AddEntryWithMeta(liveEnglsh, "Document", "Live")

	plain := []string{common, commonLower, commonOld, commonForms, session, extOld}
	forms := []string{form, formLower, commonForm}
	both := slices.Concat(plain, forms)
	objects := []string{literal, standard, odd, oldDocument}
	documents := []string{form, formLower, literal, standard, custom, formModule, oldDocument}
	for _, tt := range []struct {
		category, module string
		want             []string
	}{
		{"", "Модуль", plain},
		{"", " Модуль ", plain},
		{"", "МодульФормы", forms},
		{"", "Module", both},
		{"", "module", both},
		{"", " MODULE ", both},
		{"", "МодульОбъекта", slices.Concat(objects, []string{custom, handlerRu, callerRu})},
		{"", "objectmodule", objects},
		{"", "OBJECTMODULE", objects},
		{"", "ObjectModule", append([]string{handler}, objects...)},
		{"", "   ", nil},
		{"", "FormModule", []string{formModule}},
		{"CommonModule", "МодульФормы", nil},
		{"CommonModule", "Модуль", []string{common, commonLower, commonOld, commonForms}},
		{"Документ", "", append([]string{callerRu}, documents...)},
		{"Document", "", append([]string{liveEnglsh}, documents...)},
		{"Документ", "module", []string{form, formLower}},
		{"OddCustom", "", []string{odd}},
		{" OddCustom ", "", nil},
		{"Расширение", "", []string{handler, handlerRu}},
		{"Расширение", "objectmodule", nil},
		{"Свои\u0306Вид", "Мои\u0306", []string{ownKind}},
		{"Общи\u0438\u0306Модуль", "Модуль", []string{common, commonLower, commonOld, commonForms}},
	} {
		got := pi.FilterDocIDs(tt.category, tt.module)
		slices.Sort(got)
		want := slices.Clone(tt.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("FilterDocIDs(%q, %q) = %v, want %v", tt.category, tt.module, got, want)
		}
	}

	// The full-text path filters by stored values, and a stored value can be
	// shared by entries the filter selects and entries it does not: "Document" by
	// a module of the older layout, of the kind Документ, and by a caller's name;
	// МодульФормы by forms and by common modules whose key reads it; МодульОбъекта
	// by object modules and by names. Those it does not select are named for
	// exclusion.
	for _, tt := range []struct {
		category, module string
		stored, others   []string
	}{
		{"Документ", "", []string{"Document", "Документ"}, []string{liveEnglsh}},
		{"", "МодульОбъекта", []string{"objectmodule", "МодульОбъекта"}, nil},
		{"", "objectmodule", []string{"objectmodule", "МодульОбъекта"}, []string{callerRu, custom, handlerRu}},
		{"", "МодульФормы", []string{"module", "МодульФормы"}, []string{commonLower, commonForms, commonOld, extOld}},
	} {
		categories, modules, others := pi.fullTextFilter(tt.category, tt.module)
		stored := categories
		if tt.module != "" {
			stored = modules
		}
		slices.Sort(others)
		want := slices.Clone(tt.others)
		slices.Sort(want)
		if !slices.Equal(stored, tt.stored) || !slices.Equal(others, want) {
			t.Errorf("fullTextFilter(%q, %q) = %v, others %v, want %v and %v", tt.category, tt.module, stored, others, tt.stored, want)
		}
	}

	pi.RemoveEntry(formLower)
	if got := pi.FilterDocIDs("", "МодульФормы"); !slices.Equal(got, []string{form, commonForm}) {
		t.Errorf("after removing a typed entry FilterDocIDs(МодульФормы) = %v, want %v", got, []string{form, commonForm})
	}
}

func TestPathIndexListsTheEffectiveModuleType(t *testing.T) {
	const commonPath = "CommonModule/Only/Ext/Module.bsl"
	const formPath = "Documents/Item/Forms/Editor/Ext/Form/Module.bsl"
	const commonID = "CommonModule.Only.МодульФормы"
	const formID = "Документ.Item.Форма.Editor.МодульФормы"
	pi := NewPathIndexWithFiles([]string{commonID, formID}, map[string]string{
		commonID: commonPath,
		formID:   formPath,
	})

	for _, tt := range []struct {
		category, object, id, module string
	}{
		{"ОбщийМодуль", "Only", commonID, "Модуль"},
		{"Документ", "Item", formID, "МодульФормы"},
	} {
		got := pi.Filter(tt.category, tt.object, "")
		if len(got) != 1 || got[0].DocID != tt.id || got[0].ModuleType != tt.module {
			t.Errorf("Filter(%q, %q) = %v, want %s of type %s", tt.category, tt.object, got, tt.id, tt.module)
		}
		if types := pi.ModuleTypes(tt.category, tt.object); !slices.Equal(types, []string{tt.module}) {
			t.Errorf("ModuleTypes(%q, %q) = %v, want [%s]", tt.category, tt.object, types, tt.module)
		}
	}
	got := pi.Filter("", "", "")
	if len(got) != 2 || got[0].ModuleType != "Модуль" || got[1].ModuleType != "МодульФормы" {
		t.Errorf("unfiltered listing = %v, want the same effective types", got)
	}
}
