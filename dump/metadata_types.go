package dump

import "strings"

// MetadataType describes a single 1C metadata kind with its English singular
// name (used in tool input), English plural (the dump directory name), and
// the Russian singular display name.
type MetadataType struct {
	SingularEng string // e.g. "Catalog"
	PluralEng   string // e.g. "Catalogs"   (dump directory)
	RussianName string // e.g. "Справочник"  (display prefix)
}

// metadataTypes is the single source of truth for all 1C metadata type
// mappings. Both objectTypeToDumpDir and dumpDirNames are derived from it.
var metadataTypes = []MetadataType{
	{"Catalog", "Catalogs", "Справочник"},
	{"Document", "Documents", "Документ"},
	{"DataProcessor", "DataProcessors", "Обработка"},
	{"Report", "Reports", "Отчет"},
	{"InformationRegister", "InformationRegisters", "РегистрСведений"},
	{"AccumulationRegister", "AccumulationRegisters", "РегистрНакопления"},
	{"AccountingRegister", "AccountingRegisters", "РегистрБухгалтерии"},
	{"CalculationRegister", "CalculationRegisters", "РегистрРасчета"},
	{"ChartOfAccounts", "ChartsOfAccounts", "ПланСчетов"},
	{"ChartOfCharacteristicTypes", "ChartsOfCharacteristicTypes", "ПланВидовХарактеристик"},
	{"ChartOfCalculationTypes", "ChartsOfCalculationTypes", "ПланВидовРасчета"},
	{"ExchangePlan", "ExchangePlans", "ПланОбмена"},
	{"BusinessProcess", "BusinessProcesses", "БизнесПроцесс"},
	{"Task", "Tasks", "Задача"},
	{"Enum", "Enums", "Перечисление"},
	{"Constant", "Constants", "Константа"},
}

// objectTypeToDumpDir maps singular English type name to plural English dump
// directory name (e.g. "Catalog" -> "Catalogs"). Derived from metadataTypes.
var objectTypeToDumpDir map[string]string

// categoryNames is the SET of strings this package ever puts in the category slot
// of a key: every Russian display name in dumpDirNames, plus the configuration's
// own configModulePrefix.
//
// It exists because "ext.<Имя>." cannot be stripped off a key on faith. A dump root
// may hold a directory literally named «ext» (the customer whose tree started all
// of this had one), an unknown top-level directory becomes the category slot
// verbatim, and such a key really can reach five segments. What settles whether the
// two leading segments may be consumed is the segment AFTER them: only a category
// this package emits can stand there. See splitModuleKey.
//
// IT NO LONGER DECIDES THE NAMESPACE, only the category. Membership of the
// extension namespace is the "ext." prefix (extKeyPrefix), which is the same test
// every consumer of a module id already applies. While this set decided both, a
// producer whose ids are four segments long — the live .cfe ingest — was outside
// the namespace entirely, and its modules were dropped from every extensions-only
// search without a word. The two questions are asked separately now.
//
// DERIVED, never typed. A kind added to metadataTypes joins this set on the same
// line it joins dumpDirNames, so a new kind cannot silently stop having its
// category derived after an "ext." prefix. It is populated at the END of init
// below, after every entry has been added, which is why it is not built anywhere
// else in the package: init order across files would decide whether it was
// complete.
var categoryNames map[string]struct{}

// dumpDirNames maps plural English dump directory name to Russian display
// name (e.g. "Catalogs" -> "Справочник"). Derived from metadataTypes.
//
// CommonModules is added separately because it has no singular form in
// objectTypeToDumpDir (no form tool takes a "CommonModule" object type).
var dumpDirNames map[string]string

func init() {
	objectTypeToDumpDir = make(map[string]string, len(metadataTypes))
	dumpDirNames = make(map[string]string, len(metadataTypes)+1)

	for _, mt := range metadataTypes {
		objectTypeToDumpDir[mt.SingularEng] = mt.PluralEng
		dumpDirNames[mt.PluralEng] = mt.RussianName
	}

	// CommonModules has no corresponding singular object type. It only
	// appears as a dump directory, so we add it to dumpDirNames directly.
	dumpDirNames["CommonModules"] = "ОбщийМодуль"

	// CommonForms / CommonCommands are Common-typed metadata: like
	// CommonModules they have no singular object type in objectTypeToDumpDir, so
	// they are added to dumpDirNames directly. Without them the indexer emitted
	// raw-English-prefix keys (e.g. "CommonForms.X.МодульФормы") that no
	// resolver ever queries. On-disk these subtrees never contain a plural
	// "Forms"/"Commands" segment, so the keys stay FLAT (no .Форма./.Команда.
	// infix): "ОбщаяФорма.X.МодульФормы", "ОбщаяКоманда.X.МодульКоманды".
	dumpDirNames["CommonForms"] = "ОбщаяФорма"
	dumpDirNames["CommonCommands"] = "ОбщаяКоманда"

	// DocumentJournals: same missing-prefix root cause. The Russian singular
	// "ЖурналДокументов" is the canonical NameRu for DocumentJournal (verified
	// against the metadata type table). Kept on its own line so it can be
	// dropped trivially if a future dump shape ever proves otherwise.
	dumpDirNames["DocumentJournals"] = "ЖурналДокументов"

	// Five service kinds with the same missing-prefix root cause. Each was
	// enumerated on a real demo Бухгалтерия dump (13243 .bsl) as a top-level
	// directory holding modules while having no dumpDirNames entry, so the
	// indexer emitted raw-English-prefix keys such as
	// "SettingsStorages.НастройкиНовостей.МодульМенеджера".
	//
	// Every Russian singular below is taken verbatim from serviceKindEnToRu in
	// subsystem_kinds.go, keyed by the English SINGULAR (the dump directory is
	// plural). They are added here rather than to metadataTypes because that
	// slice also feeds objectTypeToDumpDir, the tool-input type -> form-directory
	// map used by formparser, and none of them is added there. Two of them,
	// SettingsStorages and FilterCriteria, do carry object forms, as
	// DocumentJournals above does: FindFormFiles reaches those
	// three through serviceFormDumpDirs in formparser.go, not through this table.
	//
	// One line each, so any single kind can be dropped if a future dump shape
	// ever contradicts it.
	dumpDirNames["HTTPServices"] = "HTTPСервис"            // 5 modules measured
	dumpDirNames["WebServices"] = "WebСервис"              // 16 modules measured
	dumpDirNames["SettingsStorages"] = "ХранилищеНастроек" // 22 modules measured
	dumpDirNames["FilterCriteria"] = "КритерийОтбора"      // 3 modules measured
	dumpDirNames["Sequences"] = "Последовательность"       // 5 modules measured

	// The eighteen kinds a real configuration DECLARES that the table still did
	// not know. Measured: the Configuration.xml of dumps/dump_2 lists 41 distinct
	// kinds in <ChildObjects>, the table held 25, and all eighteen directories
	// below exist on disk in that same dump.
	//
	// EVERY ONE OF THEM HOLDS ZERO .bsl FILES, and saying so is the point rather
	// than an aside. That is why no module census could ever have found them: a
	// role, a style, a subsystem, a language, a picture and a defined type have no
	// module by construction, so the fixture behind guard 1 in
	// module_key_guard_test.go — which records directories caught holding modules —
	// is structurally blind to them.
	//
	// They are added because dumpDirNames is no longer only a display table. It is
	// what dumpRootMarker reads to decide whether a path segment can be the top of a
	// dump, so a kind missing here is a shape that cannot be recognised as a dump
	// root and cannot be anchored past a wrapper. The entry earns its place through
	// recognition, not through any key it changes.
	//
	// NO RUSSIAN NAME HERE WAS WRITTEN FROM KNOWLEDGE. Each is the string this
	// package already uses for that kind in serviceKindEnToRu (subsystem_kinds.go),
	// which is the table that canonicalises subsystem membership against the live
	// platform full name. TestDumpDirRussianNamesMatchTheKindTables asserts that
	// correspondence for all 41 kinds, so a name typed here rather than copied
	// fails the build.
	dumpDirNames["CommandGroups"] = "ГруппаКоманд"
	dumpDirNames["CommonAttributes"] = "ОбщийРеквизит"
	dumpDirNames["CommonPictures"] = "ОбщаяКартинка"
	dumpDirNames["CommonTemplates"] = "ОбщийМакет"
	dumpDirNames["DefinedTypes"] = "ОпределяемыйТип"
	dumpDirNames["DocumentNumerators"] = "НумераторДокументов"
	dumpDirNames["EventSubscriptions"] = "ПодпискаНаСобытие"
	dumpDirNames["FunctionalOptions"] = "ФункциональнаяОпция"
	dumpDirNames["FunctionalOptionsParameters"] = "ПараметрФункциональныхОпций"
	dumpDirNames[languagesDumpDir] = "Язык"
	dumpDirNames["Roles"] = "Роль"
	dumpDirNames["ScheduledJobs"] = "РегламентноеЗадание"
	dumpDirNames["SessionParameters"] = "ПараметрСеанса"
	dumpDirNames["StyleItems"] = "ЭлементСтиля"
	dumpDirNames["Styles"] = "Стиль"
	dumpDirNames["Subsystems"] = "Подсистема"
	dumpDirNames["WSReferences"] = "WSСсылка"
	dumpDirNames["XDTOPackages"] = "ПакетXDTO"

	// Bots stands apart, and the difference is stated rather than hidden.
	//
	// It is a genuine configuration child class, but it is absent from the ERP
	// manifest measured above, so it is not in the fixture.
	//
	// IT IS READ ALL THE SAME, and the wording here used to say otherwise. The
	// platform type reference carries a page titled «ОбъектМетаданных: Бот»,
	// snapshotted in testdata/metadata_kind_properties.txt, and the singular below
	// is that page's own word rather than the collection plural «Боты» with its
	// ending taken off. TestBotsRussianNameIsCitedNotDerived is where that source
	// is asserted; the plural still appears in
	// testdata/config_metadata_properties.txt and is still the wrong register for
	// this table, whose values are singular.
	//
	// The DIRECTORY name is the half that is still a convention rather than an
	// observation: no dump on this machine holds a Bots directory and dumps/dump_2's
	// Configuration.xml declares no such kind, so the plural English spelling below
	// follows the same rule every other entry uses and nothing has confirmed it.
	//
	// ExternalDataProcessors is deliberately NOT here. It is not a configuration
	// child class at all but a standalone root mdclass, and its projects carry no
	// Configuration.mdo; admitting it would make dumpRootMarker accept a directory
	// that can never be the top of a configuration dump.
	dumpDirNames["Bots"] = "Бот"

	//
	// СервисИнтеграции and WebSocketКлиент are cited from the platform type
	// reference, whose «ОбъектМетаданных: <Вид>» property tables are snapshotted in
	// testdata/metadata_kind_properties.txt. Both pages give the singular directly,
	// so neither name is a plural with its ending taken off.
	//
	// ВнешнийИсточникДанных is not a new name at all: it is a copy of the string
	// serviceKindEnToRu (subsystem_kinds.go) already maps ExternalDataSource to, and
	// the test asserts the two agree rather than trusting the copy.
	//
	// A NARROWER DECISION ABOUT THE SAME TWO KINDS IS REVERSED HERE, not overlooked.
	// The tree used to hold that an unconfirmed directory name was reason enough to
	// keep the entry out. The Bots entry already settled that question the other
	// way, and these three now follow it.
	//
	// The integration service gets a dump directory here and NOTHING in
	// serviceKindEnToRu, where the universe-classification pin still forbids it.
	// The two tables answer different questions, and only that one feeds the
	// orphans universe.
	dumpDirNames["IntegrationServices"] = "СервисИнтеграции"
	dumpDirNames["WebSocketClients"] = "WebSocketКлиент"
	dumpDirNames["ExternalDataSources"] = "ВнешнийИсточникДанных"

	// LAST, and the position is the point: every entry above has to be in place
	// before the set is taken, and a table completed after this line would leave
	// its kinds unrecognised behind an "ext." prefix.
	categoryNames = make(map[string]struct{}, len(dumpDirNames)+1)
	for _, ru := range dumpDirNames {
		categoryNames[ru] = struct{}{}
	}
	categoryNames[configModulePrefix] = struct{}{}

	// English spellings of the same categories, for CategoryNameRu. Both the
	// singular kind names and the plural dump directory names resolve; keys are
	// lowercase so the lookup is case-insensitive.
	categoryEnToRu = make(map[string]string, len(metadataTypes)+len(serviceKindEnToRu)+len(dumpDirNames))
	for _, mt := range metadataTypes {
		categoryEnToRu[strings.ToLower(mt.SingularEng)] = mt.RussianName
	}
	for en, ru := range serviceKindEnToRu {
		categoryEnToRu[strings.ToLower(en)] = ru
	}
	// A kind neither table names in the singular (Bots, IntegrationServices,
	// WebSocketClients) is known by its dump directory alone. Those directory
	// names are regular English plurals, so the singular is the name without the
	// final "s". TestCategoryNameRuKnowsBothNumbersOfEveryKind fails for a future
	// kind the rule does not fit, instead of leaving it resolvable in the plural
	// only.
	hasSingular := make(map[string]bool, len(categoryEnToRu))
	for _, ru := range categoryEnToRu {
		hasSingular[ru] = true
	}
	for dir, ru := range dumpDirNames {
		if singular, ok := strings.CutSuffix(dir, "s"); ok && !hasSingular[ru] {
			categoryEnToRu[strings.ToLower(singular)] = ru
		}
		categoryEnToRu[strings.ToLower(dir)] = ru
	}
	// The configuration's own modules are stored under configModulePrefix, which
	// is not a kind and has no dump directory; its English name is the metadata
	// class the root of Configuration.xml is named after.
	categoryEnToRu["configuration"] = configModulePrefix

	// The Russian plural of a kind is the name of its metadata collection
	// (Метаданные.Документы) and of its manager in code (Документы.ЗаказКлиента),
	// so a caller writes it as readily as the singular. Kept apart from
	// categoryEnToRu: TestCategoryNameRuKnowsBothNumbersOfEveryKind reads that
	// map for the English spellings alone.
	categoryRuPluralToRu = make(map[string]string, len(categoryRuPlurals))
	for ru, plural := range categoryRuPlurals {
		categoryRuPluralToRu[strings.ToLower(plural)] = ru
	}

	// The kinds an object summary is read for, for summaryKindOf: every kind
	// dumpDirNames holds, keyed by its lowercase Russian singular, with the name
	// of its element in the dump XML. That name is the English singular, found
	// as categoryEnToRu above finds it: in metadataTypes or serviceKindEnToRu,
	// and for a kind neither names, the directory without the final "s".
	element := make(map[string]string, len(metadataTypes)+len(serviceKindEnToRu))
	for _, mt := range metadataTypes {
		element[mt.RussianName] = mt.SingularEng
	}
	for en, ru := range serviceKindEnToRu {
		element[ru] = en
	}
	summaryKinds = make(map[string]summaryKind, len(dumpDirNames))
	for dir, ru := range dumpDirNames {
		en, ok := element[ru]
		if !ok {
			en = strings.TrimSuffix(dir, "s")
		}
		summaryKinds[strings.ToLower(ru)] = summaryKind{en, dir}
	}
}

// categoryRuPluralToRu maps a lowercase Russian plural ("документы") to the
// Russian singular, from categoryRuPlurals. Populated in init above.
var categoryRuPluralToRu map[string]string

// categoryRuPlurals maps the Russian singular of every kind dumpDirNames knows
// to its Russian plural, the name of the platform's metadata collection.
// TestCategoryNameRuKnowsRussianPluralOfEveryKind fails for a kind added to
// dumpDirNames without one, TestCategoryRuPluralsAreRealMetadataProperties for
// a plural the platform does not have.
var categoryRuPlurals = map[string]string{
	"Справочник":                  "Справочники",
	"Документ":                    "Документы",
	"Обработка":                   "Обработки",
	"Отчет":                       "Отчеты",
	"РегистрСведений":             "РегистрыСведений",
	"РегистрНакопления":           "РегистрыНакопления",
	"РегистрБухгалтерии":          "РегистрыБухгалтерии",
	"РегистрРасчета":              "РегистрыРасчета",
	"ПланСчетов":                  "ПланыСчетов",
	"ПланВидовХарактеристик":      "ПланыВидовХарактеристик",
	"ПланВидовРасчета":            "ПланыВидовРасчета",
	"ПланОбмена":                  "ПланыОбмена",
	"БизнесПроцесс":               "БизнесПроцессы",
	"Задача":                      "Задачи",
	"Перечисление":                "Перечисления",
	"Константа":                   "Константы",
	"ОбщийМодуль":                 "ОбщиеМодули",
	"ОбщаяФорма":                  "ОбщиеФормы",
	"ОбщаяКоманда":                "ОбщиеКоманды",
	"ЖурналДокументов":            "ЖурналыДокументов",
	"HTTPСервис":                  "HTTPСервисы",
	"WebСервис":                   "WebСервисы",
	"ХранилищеНастроек":           "ХранилищаНастроек",
	"КритерийОтбора":              "КритерииОтбора",
	"Последовательность":          "Последовательности",
	"ГруппаКоманд":                "ГруппыКоманд",
	"ОбщийРеквизит":               "ОбщиеРеквизиты",
	"ОбщаяКартинка":               "ОбщиеКартинки",
	"ОбщийМакет":                  "ОбщиеМакеты",
	"ОпределяемыйТип":             "ОпределяемыеТипы",
	"НумераторДокументов":         "НумераторыДокументов",
	"ПодпискаНаСобытие":           "ПодпискиНаСобытия",
	"ФункциональнаяОпция":         "ФункциональныеОпции",
	"ПараметрФункциональныхОпций": "ПараметрыФункциональныхОпций",
	"Роль":                  "Роли",
	"РегламентноеЗадание":   "РегламентныеЗадания",
	"ПараметрСеанса":        "ПараметрыСеанса",
	"ЭлементСтиля":          "ЭлементыСтиля",
	"Язык":                  "Языки",
	"Стиль":                 "Стили",
	"Подсистема":            "Подсистемы",
	"WSСсылка":              "WSСсылки",
	"ПакетXDTO":             "ПакетыXDTO",
	"Бот":                   "Боты",
	"СервисИнтеграции":      "СервисыИнтеграции",
	"WebSocketКлиент":       "WebSocketКлиенты",
	"ВнешнийИсточникДанных": "ВнешниеИсточникиДанных",
}

// categoryEnToRu maps a lowercase English kind name, singular ("document") or
// plural dump directory ("documents"), to the Russian category the index stores.
// Populated in init above, after categoryNames is complete.
var categoryEnToRu map[string]string

// CategoryNameRu resolves a metadata kind name to the Russian singular the
// index stores as a module category and the platform full name (ПолноеИмя())
// starts with. It is the one translation of a kind name: the search index
// recognises a kind through it (categoryKind), analyze_subsystems compares kind
// prefixes and object_type through it.
//
// A Russian singular, the name the index stores, is returned unchanged, and only
// an exact spelling is recognised as one. The other spellings of a kind are
// mapped case-insensitively to its Russian singular: English, singular
// ("Document", "CommonModule") or plural dump directory ("Documents",
// "Catalogs"), and the Russian plural ("Документы", "ОбщиеМодули");
// "Configuration" maps to the category of the configuration's own modules.
// Anything else is returned unchanged, so an unknown value still selects nothing
// but its own exact spelling.
func CategoryNameRu(category string) string {
	if _, ok := categoryNames[category]; ok {
		return category
	}
	lower := strings.ToLower(category)
	if ru, ok := categoryEnToRu[lower]; ok {
		return ru
	}
	if ru, ok := categoryRuPluralToRu[lower]; ok {
		return ru
	}
	return category
}

// categoryKind returns the kind a category names, the Russian singular
// CategoryNameRu resolves it to, and false when it names none. It is the one
// place a category is recognised as a kind, a stored one and a filter alike: the
// value is composed (NFC) and the spaces around it are ignored. A value it does
// not recognise is no alias, and a filter so spelled selects by its exact
// spelling alone.
func categoryKind(category string) (string, bool) {
	kind := CategoryNameRu(strings.TrimSpace(NFC(category)))
	_, ok := categoryNames[kind]
	return kind, ok
}
