package dump

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// FormAttribute describes a declared managed-form attribute.
type FormAttribute struct {
	Name  string
	Types []string
	Main  bool
	// Columns holds the attribute's own columns by name and the columns the form
	// adds to a table inside it with that table's path, e.g. "Товары.Всего".
	Columns []string
}

// FormInfo holds parsed form structure from a dump XML file.
type FormInfo struct {
	Attributes []FormAttribute
	// Name is filled by no branch of this parser, ever: a form's identity
	// comes from the directory it was found in, not from its own XML (see
	// tools/form.go convertDumpForm, which takes the name as a separate
	// parameter and never reads this field). Kept because it is an exported
	// field of a published module.
	Name     string
	Title    string
	Elements []FormElementInfo
	Commands []FormCommandInfo
	Handlers []FormHandlerInfo

	// ParseIncomplete reports that the XML decoder stopped on a syntax error
	// before the end of the document, so the collections above hold only what
	// was read up to that point and the rest of the file was never seen.
	//
	// It is NOT an error flag and does not change the parse contract: a form
	// that parses "well enough" today keeps returning exactly the same data,
	// with this field set alongside it. The field exists because that
	// tolerance is otherwise invisible - parseFormXMLData reports success
	// either way, so without it no caller can tell a fully read file from one
	// the decoder abandoned halfway, and the answer built from the remains
	// looks exactly as confident as a complete one.
	//
	// SCOPE, deliberately narrow: this records a decoder SYNTAX error, nothing
	// else. A file that the decoder consumes to a normal end is never flagged
	// here, even when it is useless as a form: an empty file, a file of plain
	// text and a well formed document whose root is not <Form> all finish on
	// io.EOF and all yield an empty FormInfo. Those are reported by NoFormRoot
	// below, so do not read this field as "the file was a valid form".
	ParseIncomplete bool

	// NoFormRoot reports that the decoder consumed the whole document to its
	// normal end without the parser ever entering a <Form> element, so the file
	// was read in full and simply does not describe a form. Everything this
	// parser records is only ever read inside <Form>, so when this is set every
	// recorded field is guaranteed empty and a caller may say so without
	// checking them.
	//
	// THE FIELDS ARE NOT COUNTED HERE, and the reason is that they were. This
	// sentence used to name Title, Elements, Commands and Handlers and conclude
	// «all four are guaranteed empty»; DynamicLists then joined them, read in the
	// same place under the same condition, and the enumeration went stale without
	// a single test noticing, because the claim it made about the four was still
	// true. The property is derived from the TYPE instead, in
	// TestParseFormXML_NoFormRootLeavesEveryRecordedFieldEmpty, which walks
	// FormInfo by reflection and covers a field nobody has added yet.
	//
	// It closes the class ParseIncomplete cannot see: an empty Form.xml, a file
	// of plain text, whitespace or an XML comment alone, and a well formed
	// document whose root element is something other than <Form>. Each of those
	// finishes on a clean io.EOF, and before this field they were as silent as
	// the truncation case used to be.
	//
	// MUTUALLY EXCLUSIVE with ParseIncomplete by construction: this is set only
	// on the io.EOF branch. After a syntax error the read was ABANDONED, so a
	// <Form> further into the file would never have been reached and calling the
	// file formless would be a guess, not a finding. That exclusivity is what
	// lets each of the two describe its own cause without contradicting the
	// other, and it is pinned by a test.
	//
	// SCOPE: it records that no <Form> element was entered ANYWHERE, not that
	// the document had no root. A <Form> nested inside some other element is
	// still entered by the loop below (measured), and such a file is therefore
	// not flagged.
	NoFormRoot bool

	// DynamicLists holds the form's dynamic-list attributes, in the order the
	// file declares them. A dynamic list is not a form ELEMENT and is not in
	// Elements above: it is an attribute of the form, declared in <Attributes>,
	// and a table on the screen merely displays it.
	//
	// EMPTY IS THE ORDINARY ANSWER. Measured on a 2.9 GB reference dump: 1918
	// lists live in 1628 of 5665 Form.xml files, so more than two thirds of all
	// forms have none, and an empty slice here says the form declares no dynamic
	// list rather than that the section went unread.
	DynamicLists []FormDynamicList

	// UnknownElements lists, by tag, the elements under <ChildItems> whose XML
	// tag this parser does not recognise, with how many of each the form holds.
	// Sorted by tag. Empty when every element was recognised.
	//
	// Such elements are NOT dropped: each one is in Elements with its raw tag as
	// Type, and its own nested ChildItems are read as usual. This field exists
	// so a caller can say that the form holds element kinds the parser does not
	// know, instead of presenting them as if they were ordinary ones.
	UnknownElements []FormUnknownElement
}

// FormUnknownElement is one unrecognised element tag and the number of
// elements with that tag in the form.
type FormUnknownElement struct {
	Tag   string
	Count int
}

// FormDynamicList describes one dynamic list declared as a form attribute.
//
// The four fields are everything the section is read for and everything that is
// kept. The <Settings> block also carries a <ListSettings> child, and none of it
// is recorded: it is the designer's saved filters and ordering, it says nothing
// about what the list reads, and carrying it would put an unbounded stretch of
// foreign markup into every answer about a form.
//
// What is measured about it, WITH THE CONVENTION IT IS MEASURED UNDER, because
// the figure means nothing without one and stating it without one is what went
// wrong here before. The child is present on 1918 lists of 1918, and the largest
// single block is 13681 BYTES OF THE FILE'S OWN TEXT, counted from the `<` of
// <ListSettings> through the `>` of its closing tag, the tags included. It
// belongs to DataProcessors/ДокументооборотСКонтролирующимиОрганами, form
// Документ_ЗаявлениеАбонентаСпецоператораСвязи_ФормаСписка, attribute Список.
//
// ANOTHER CONVENTION IS ANOTHER NUMBER AND BOTH ARE RIGHT. The same block
// measured BETWEEN the tags instead of across them is 13652 bytes, and
// re-serialised through an XML writer it is smaller again and moves with the
// writer, which is why no re-serialised figure is quoted here at all: it is a
// fact about a writer, not about the dump.
//
// WHAT DOES NOT REPRODUCE IS THE CORPUS TOTAL, and it is the total that was
// mistaken for the size. Four runs produced four sums for it while the maximum
// and the holder of the record came out identical every time, so the total is
// stated nowhere and pinned nowhere. Presence, the maximum and the holder are
// pinned, in TestParseFormXML_CorpusCensus, which prints the convention in the
// same line as the numbers it refuses on.
type FormDynamicList struct {
	// Name is the "name" attribute of the owning <Attribute>, which is the
	// identifier the form's own module uses (Список.ТекстЗапроса and so on).
	Name string

	// ManualQuery is the <ManualQuery> flag as the file records it. It decides
	// whether QueryText below is the query the platform runs: with it false the
	// platform composes the query from the main table and the text, if any, is
	// left over from an earlier edit. Measured: 986 lists carry true with a
	// text, 5 carry false WITH a text, 927 carry false without one, and the
	// element itself is absent in 0 of 1918.
	ManualQuery bool

	// MainTable is the <MainTable> value, empty when the element is absent.
	// Empty unambiguously means absent: measured over the whole dump, the
	// element is missing on 154 of 1918 lists and its value is the empty string
	// on 0 of 1918.
	MainTable string

	// QueryText is the static query text as written in the file, empty when the
	// element is absent. IT IS NOT A PROMISE ABOUT WHAT THE BASE RUNS: a form
	// module may overwrite it at run time, and this reader looks at one file.
	QueryText string
}

// FormElementInfo represents a parsed form element.
type FormElementInfo struct {
	Name        string
	Type        string // XML element tag name (InputField, Table, etc.)
	Title       string
	DataPath    string
	CommandName string
	ParentName  string // Nearest named element in the flattened list.
	// Events lists this element's own direct <Events> handlers (e.g. an
	// InputField's OnChange, a Table's OnActivateRow). Handlers belonging
	// to nested ChildItems are attached to their own elements, not propagated
	// up - each element keeps only its direct events. The handlers of the
	// element's extended tooltip, which is not an element of its own, are here
	// too, with the event name prefixed: "ExtendedTooltip.URLProcessing".
	Events []FormHandlerInfo
}

// FormCommandInfo represents one action of a parsed form command. A command of an
// extension form may have several and then takes several entries in a row; a command
// without an action takes one.
type FormCommandInfo struct {
	Name   string
	Action string
	// CallType is the attribute of an action added by an extension: Before, After or
	// Override. It is empty for an ordinary command.
	CallType string
}

// FormHandlerInfo represents a parsed form event handler.
type FormHandlerInfo struct {
	Event    string
	Handler  string
	CallType string
}

// objectTypeToDumpDir is defined in metadata_types.go and maps 1C object type
// names (as used in the tool input) to dump directory names.

// serviceFormDumpDirs extends objectTypeToDumpDir, for FindFormFiles only, with
// the dump directories of the kinds that carry object forms but are not in
// metadataTypes (see metadata_types.go). Their forms have the object-form path
// shape, <Kind>/<Object>/Forms/<Form>/Ext/Form.xml: 11 DocumentJournals, 13
// SettingsStorages and 1 FilterCriteria form in an English ERP dump, 64, 20
// and 3 in a Russian one. The kind names come from the tables that already
// name these directories: dumpDirNames for the Russian one, serviceKindEnToRu
// for the English singular.
var serviceFormDumpDirs = []string{"DocumentJournals", "SettingsStorages", "FilterCriteria"}

// appliedKind resolves an English or Russian kind name to its dump lookup key.
func appliedKind(objectType string) (string, bool) {
	ru := CategoryNameRu(NFC(objectType))
	for _, kind := range metadataTypes {
		if strings.EqualFold(kind.SingularEng, objectType) || strings.EqualFold(kind.RussianName, ru) {
			return kind.SingularEng, true
		}
	}
	return "", false
}

// serviceTableKinds are the kinds the 1C service's table of kinds holds besides
// the applied ones, as it spells them.
var serviceTableKinds = []string{"DefinedType", "Subsystem"}

// CanonicalKind resolves English and Russian aliases to the exact English key
// used by the 1C service. It also retains the applied dump kind Constant for
// compatibility. Other names are returned in NFC.
func CanonicalKind(objectType string) string {
	if kind, ok := appliedKind(objectType); ok {
		return kind
	}
	ru := CategoryNameRu(NFC(objectType))
	for _, kind := range serviceTableKinds {
		if strings.EqualFold(kind, objectType) || strings.EqualFold(serviceKindEnToRu[kind], ru) {
			return kind
		}
	}
	return NFC(objectType)
}

// serviceFormDumpDir returns the dump directory of a kind serviceFormDumpDirs
// names, by kindOfDumpDir.
func serviceFormDumpDir(objectType string) (string, bool) {
	for _, dir := range serviceFormDumpDirs {
		if kindOfDumpDir(objectType, dir) {
			return dir, true
		}
	}
	return "", false
}

// kindOfDumpDir reports whether objectType names the kind of the dump directory
// dir, for service forms and the common form that the dump reader supports.
func kindOfDumpDir(objectType, dir string) bool {
	return SameName(CategoryNameRu(NFC(objectType)), dumpDirNames[dir])
}

// FormKindNames returns English and Russian singular examples for each kind of
// serviceFormDumpDirs and for the common form, for the unknown_type message.
func FormKindNames() []string {
	dirs := append(slices.Clone(serviceFormDumpDirs), commonFormsDumpDir)
	names := make([]string, 0, 2*len(dirs))
	for _, dir := range dirs {
		ru := dumpDirNames[dir]
		for en, name := range serviceKindEnToRu {
			if name == ru {
				names = append(names, en)
			}
		}
		names = append(names, ru)
	}
	return names
}

// IsServiceFormKind reports whether objectType is one of the kinds
// serviceFormDumpDirs adds to FindFormFiles, including aliases.
func IsServiceFormKind(objectType string) bool {
	_, ok := serviceFormDumpDir(objectType)
	return ok
}

// IsDumpOnlyFormKind reports whether the form is read without a 1C transport.
func IsDumpOnlyFormKind(objectType string) bool {
	return IsServiceFormKind(objectType) || isCommonFormType(objectType)
}

// commonFormsDumpDir is the dump directory holding common forms.
//
// It is a separate constant and NOT an entry in metadataTypes, because a common
// form does not have the object-form path shape. See findCommonFormFile.
const commonFormsDumpDir = "CommonForms"

// ErrFormsDirUnreadable is the path-free RU refusal returned when an object's
// Forms directory cannot be read through the dump root: a symlink that escapes
// the dump at any path component (refused by os.Root), a non-directory standing
// in for a directory position, or a permission error. It replaces a wrapped OS
// error because that error carries the absolute path it failed on, which must
// never reach the caller. Customer-facing RU: no тире, no absolute path.
var ErrFormsDirUnreadable = errors.New("каталог форм объекта недоступен")

// ErrFormExtensionUnresolved means no unique extension source could be proven.
// It carries no filesystem path and includes incomplete bounded enumeration.
var ErrFormExtensionUnresolved = errors.New("источник формы расширения не определён однозначно")

// ErrFormXMLNotRegular is the path-free RU refusal returned when a form file is
// not a plain regular file: a symlink, FIFO, socket, device or directory.
// Customer-facing RU: no тире, no absolute path.
var ErrFormXMLNotRegular = errors.New("файл формы имеет неверный тип")

// ErrFormObjectNameRejected classifies every refusal of objectName made on the
// name alone, before the filesystem is touched at all.
//
// It is a sentinel so callers and tests can tell this refusal from the others
// with errors.Is instead of reading the message. That distinction is not
// cosmetic: an unrecognised object type is ALSO an error, so a test asserting
// only that something came back was green before the lookup existed.
var ErrFormObjectNameRejected = errors.New("object name rejected before any filesystem access")

// ErrFormUnknownObjectType classifies a lookup for a kind this package does not
// serve forms for.
//
// EVERY ErrForm SENTINEL IN THIS FILE IS EXPORTED SO THE CALLER CAN CLASSIFY
// WITHOUT READING A MESSAGE. That is not a convenience: the only other way to
// tell these apart from outside the package is to match the text, and the text
// is precisely what may not be forwarded, because one of these failures used to
// be reported wrapped around the absolute path it happened on. A caller that has
// to choose between leaking the message and guessing the cause will leak the
// message.
//
// THEY ARE ENUMERATED AND NOT COUNTED: ErrFormsDirUnreadable,
// ErrFormXMLNotRegular, ErrFormObjectNameRejected, ErrFormUnknownObjectType,
// ErrFormXMLUnreadable, ErrFormXMLTooLarge, ErrFormExtensionUnresolved. This paragraph used to open with
// «THE FOUR SENTINELS ABOVE AND THIS ONE», which was wrong in both halves at
// once: three stood above it, and the file held six. A numeral over a set that
// grows is a claim nobody re-reads, so the membership is derived rather than
// written down, in TestFormSentinelsAreEnumeratedWhereTheyAreClaimed, which
// reads the declarations back out of this file and fails on any this list does
// not name.
var ErrFormUnknownObjectType = errors.New("unknown object type for dump lookup")

// ErrFormXMLUnreadable is the path-free RU refusal returned when the form file
// cannot be opened or read at all: it is missing, permission was refused, or the
// read failed part way.
//
// IT REPLACES A WRAPPED OS ERROR FOR THE REASON ErrFormsDirUnreadable ALREADY
// RECORDS: that error carries the absolute path it failed on, and the path names
// the dump root and through it the OS account the server runs under. This end of
// the same channel stayed open after the directory end was closed, so an
// unreadable Form.xml still reported the operator's layout into an answer a model
// reads and into server.log under --debug. The cause is not lost, only the path:
// what a caller can act on is the CLASS of the failure, and the sentinel is what
// carries it.
//
// Customer-facing RU: no тире, no absolute path.
var ErrFormXMLUnreadable = errors.New("файл формы не удалось прочитать")

// ErrFormXMLTooLarge is the path-free RU refusal returned when a form file is
// larger than maxFormFileBytes. Nothing partial comes back with it: half a
// Form.xml parses into a form that looks complete, and answering from it would
// be worse than refusing. Customer-facing RU: no тире, no absolute path.
var ErrFormXMLTooLarge = errors.New("файл формы слишком велик и не прочитан")

// maxFormFileBytes bounds one form read. Tests can tighten it to exercise the
// boundary without building full-size files.
var maxFormFileBytes int64 = 128 << 20

// FindFormFiles locates all Form.xml files for the given object in the dump directory.
// It returns a map of form name to absolute file path. An object form is named as
// its directory is listed, one key per name in the SameName sense (FormNamed); a
// common form is named by objectName as given. The object's own directory is found
// by objectName in either normal form and either case (objectDirInRoot); the
// path is the one the file was opened by: the name as asked when the filesystem
// finds it so, else the spelling the directory lists.
//
// objectName reaches this function from the get_form_structure tool input, so the
// lookup is confined twice over. The lexical guard below keeps objectName a single
// path component (rejecting ".." and both separators, on POSIX and Windows), and
// the whole walk then runs through an os.Root opened on the dump: the OS primitive
// (openat2 RESOLVE_BENEATH on Linux, equivalents elsewhere) refuses a symlink that
// escapes the dump at ANY component, which the lexical guard cannot see. That is
// the same containment the subsystem readers use, and it closes the vector named in
// index.go: a malicious dump smuggling an outside host file in as a symlink.
//
// A form is reported only when its Form.xml is a plain regular file genuinely
// inside the dump. Because root.Lstat does not follow the final component, a
// symlinked Form.xml is neither read NOR listed, so the return value cannot serve
// as an existence oracle for paths outside the dump.
func FindFormFiles(dumpDir, objectType, objectName string) (map[string]string, error) {
	return findFormFiles(dumpDir, objectType, objectName, "", nil)
}

// FormFiles describes the XML selection and the cause of an absent XML form.
type FormFiles struct {
	XML           map[string]string
	HasBinaryForm bool
	dumpDir       string
	extensionName string
	singleSource  bool
}

// ExtensionFor returns the extension name only when the selected XML comes
// through ordinary directories of the known source.
func (f FormFiles) ExtensionFor(formName string) string {
	path, exists := f.XML[formName]
	if f.extensionName == "" || !exists || dumpDirIsNonDir(f.dumpDir) {
		return ""
	}
	rel, err := filepath.Rel(f.dumpDir, path)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	root, err := os.OpenRoot(f.dumpDir)
	if err != nil {
		return ""
	}
	defer root.Close()
	if !ordinaryFormDir(root, filepath.Dir(rel)) {
		return ""
	}
	info, err := root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return f.extensionName
}

// Check each directory before looking through it. Legacy XML lookup may cross
// an internal link, which supplies a form but cannot establish its provenance.
func ordinaryFormDir(root *os.Root, dir string) bool {
	if dir == "." {
		return true
	}
	if !filepath.IsLocal(dir) || !ordinaryFormDir(root, filepath.Dir(dir)) {
		return false
	}
	info, err := root.Lstat(dir)
	return err == nil && info.IsDir()
}

// LookupFormFiles selects XML like FindFormFiles. If no XML matches formName,
// it checks for a binary form in the same source, or the dump root if XML
// selected no source. With no formName this check is only for objects with no XML.
func LookupFormFiles(dumpDir, objectType, objectName, formName string) (FormFiles, error) {
	result := FormFiles{dumpDir: dumpDir}
	files, err := findFormFiles(dumpDir, objectType, objectName, formName, &result)
	result.XML = files
	return result, err
}

func findFormFiles(dumpDir, objectType, objectName, formName string, details *FormFiles) (map[string]string, error) {
	kind, known := appliedKind(objectType)
	dirName := objectTypeToDumpDir[kind]
	if !known {
		dirName, known = serviceFormDumpDir(objectType)
	}
	commonForm := isCommonFormType(objectType)
	if !known && !commonForm {
		return nil, fmt.Errorf("%w: unknown object type %q for dump lookup",
			ErrFormUnknownObjectType, objectType)
	}

	// An empty name is refused rather than joined. Joined, it collapses its own
	// segment and the lookup then addresses the PARENT directory: for a common
	// form that is CommonForms/Ext/Form.xml, for an object form it is the type
	// directory's own Forms. Neither is the form anybody asked about, and both
	// answer without saying they are answering about something else.
	if objectName == "" {
		return nil, fmt.Errorf("%w: object name is empty", ErrFormObjectNameRejected)
	}
	// A NUL is refused HERE, on the name, and not left to the filesystem.
	//
	// It reaches this function: object_name is decoded from JSON, and JSON spells
	// the byte as an escape, so a perfectly well formed request decodes to a Go
	// string carrying it, which no lexical check below notices.
	//
	// WITHOUT THIS GUARD THE OUTCOME IS NOT DECIDED BY OBJECT FORM VERSUS COMMON
	// FORM, it is decided by whether the kind's OWN top-level directory exists.
	// Re-run over all four combinations of Catalogs/ and CommonForms/ presence:
	// the two branches behave IDENTICALLY, each returning ErrFormsDirUnreadable
	// once its own top-level directory exists (the walk reaches the component
	// carrying the NUL byte and the OS refuses it) and "no forms" (nil, nil)
	// when it does not (the walk fails on the missing top-level directory first
	// and never reaches the NUL byte at all). A prior version of this comment
	// reported an object form as ErrFormsDirUnreadable against a common form's
	// "no error at all and an empty map" - true only of the fixture it was
	// measured on, which built Catalogs/ and no CommonForms/. The reference
	// dump carries 386 CommonForms directories, so on it the pre-guard
	// common-form case would ALSO have come back ErrFormsDirUnreadable, which
	// the caller renders as advice to check directory permissions: wrong either
	// way, for a name no filesystem can hold in the first place.
	//
	// The name is NOT interpolated into the message, unlike the traversal case
	// below: the whole point is that the value carries a control byte, and the
	// one place this message can end up is an operator's log line.
	if strings.ContainsRune(objectName, 0) {
		return nil, fmt.Errorf("%w: object name contains a NUL byte", ErrFormObjectNameRejected)
	}
	if strings.Contains(objectName, "..") ||
		strings.Contains(objectName, "/") ||
		strings.Contains(objectName, "\\") {
		return nil, fmt.Errorf("%w: invalid object name %q: contains path traversal characters",
			ErrFormObjectNameRejected, objectName)
	}

	// A dumpDir that exists but is not a directory (FIFO, socket, device, plain
	// file) is refused BEFORE os.OpenRoot: on a writer-less FIFO the open blocks
	// forever and cannot be interrupted. Mirrors ParseAllSubsystemsCtx.
	if dumpDirIsNonDir(dumpDir) {
		return nil, errDumpDirNotDirectory
	}

	root, err := os.OpenRoot(dumpDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil // Absent dump - no forms, not an error.
		}
		return nil, ErrFormsDirUnreadable
	}
	defer func() { _ = root.Close() }()

	forms, err := findFormsAtRoot(root, dumpDir, "", dirName, objectName, commonForm)
	if err != nil || len(forms) != 0 {
		if err == nil && details != nil {
			verdict, name, _ := manifestVerdictInRoot(root, ".", &extensionScanCost{})
			if verdict == manifestExtension {
				details.extensionName = name
			}
			if formName != "" {
				if _, found := FormNamed(forms, formName); !found {
					details.HasBinaryForm = hasBinaryForm(root, dirName, objectName, formName, commonForm)
				}
			}
		}
		return forms, err
	}

	// Existing main forms take precedence. Only a complete extension scan may
	// supply an otherwise missing object; never merge different objects by name.
	layout := detectExtensionLayoutMode(dumpDir, root)
	if len(layout.doubts) != 0 {
		return nil, ErrFormExtensionUnresolved
	}
	prefixes := make([]string, 0, len(layout.byDir)+len(layout.byPrefix))
	for prefix := range layout.byDir {
		prefixes = append(prefixes, prefix)
	}
	for prefix := range layout.byPrefix {
		prefixes = append(prefixes, prefix)
	}
	slices.Sort(prefixes)
	var selected map[string]string
	var selectedPrefix string
	for _, prefix := range prefixes {
		candidate, err := findFormsAtRoot(root, dumpDir, filepath.FromSlash(prefix), dirName, objectName, commonForm)
		if err != nil {
			return nil, ErrFormExtensionUnresolved
		}
		if len(candidate) == 0 {
			continue
		}
		if selected != nil {
			return nil, ErrFormExtensionUnresolved
		}
		selected = candidate
		selectedPrefix = prefix
	}
	if details == nil {
		return selected, nil
	}
	if len(selected) == 0 {
		details.HasBinaryForm = hasBinaryForm(root, dirName, objectName, formName, commonForm)
		details.singleSource = len(prefixes) == 0
		details.extensionName = layout.self
		return selected, nil
	}
	details.extensionName = layout.byDir[selectedPrefix]
	if details.extensionName == "" {
		details.extensionName = layout.byPrefix[selectedPrefix]
	}
	if formName != "" {
		prefix := filepath.FromSlash(selectedPrefix)
		if _, found := FormNamed(selected, formName); !found && ordinaryFormDir(root, prefix) {
			source, err := root.OpenRoot(prefix)
			if err == nil {
				defer source.Close()
				details.HasBinaryForm = hasBinaryForm(source, dirName, objectName, formName, commonForm)
			}
		}
	}
	return selected, nil
}

// hasBinaryForm only supplies a diagnosis. It neither opens binary contents
// nor treats an unreadable or non-regular XML file as absent.
func hasBinaryForm(root *os.Root, dirName, objectName, formName string, commonForm bool) bool {
	if commonForm {
		if formName != "" && !SameName(formName, objectName) {
			return false
		}
		dirName = commonFormsDumpDir
	}
	if !ordinaryFormDir(root, dirName) {
		return false
	}
	objectDir := objectDirInRoot(root, dirName, objectName, &extensionScanCost{})
	info, err := root.Lstat(objectDir)
	if err != nil || !info.IsDir() {
		return false
	}
	// Scope this probe to the object so an internal link cannot supply evidence
	// from a different object, even if its target is also inside the dump.
	object, err := root.OpenRoot(objectDir)
	if err != nil {
		return false
	}
	defer object.Close()

	binaryOnly := func(dir string) bool {
		if !ordinaryFormDir(object, dir) {
			return false
		}
		if _, err := object.Lstat(filepath.Join(dir, "Form.xml")); !errors.Is(err, os.ErrNotExist) {
			return false
		}
		info, err := object.Lstat(filepath.Join(dir, "Form.bin"))
		return err == nil && info.Mode().IsRegular()
	}
	if commonForm {
		return binaryOnly("Ext")
	}
	if !ordinaryFormDir(object, "Forms") {
		return false
	}
	entries, err := readDirInRoot(object, "Forms")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() && (formName == "" || SameName(entry.Name(), formName)) &&
			binaryOnly(filepath.Join("Forms", entry.Name(), "Ext")) {
			return true
		}
	}
	return false
}

func findFormsAtRoot(root *os.Root, dumpDir, prefix, dirName, objectName string, commonForm bool) (map[string]string, error) {
	if commonForm {
		return findCommonFormFileAt(root, dumpDir, prefix, objectName)
	}

	relForms := filepath.Join(objectDirInRoot(root, filepath.Join(prefix, dirName), objectName, &extensionScanCost{}), "Forms")
	entries, err := readDirInRoot(root, relForms)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil // No forms directory - not an error.
		}
		// Containment refusal, non-directory position, or unreadable: never
		// silent, but named without disclosing the path it failed on.
		return nil, ErrFormsDirUnreadable
	}

	var listed []string
	paths := make(map[string]string)
	unreadable := false
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		relXML := filepath.Join(relForms, entry.Name(), "Ext", "Form.xml")
		st, statErr := root.Lstat(relXML)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				continue // This entry has no Ext/Form.xml - not an error.
			}
			// A mode-000 Ext/ directory (or any other permission or containment
			// refusal) used to fall through this same continue, indistinguishable
			// from an entry that genuinely has no Ext/Form.xml. That collapsed an
			// unreadable entry into an absent one: with no other form, the object
			// came back with an empty map and a nil error, which the caller reads
			// as "this object has no forms" rather than "this entry could not be
			// read" - the live instance of the class the NUL-byte guard above was
			// written against.
			//
			// Recorded and skipped here rather than returned immediately: a
			// SIBLING form that DID read is real, answerable data, and one
			// unreadable entry must not erase it for a multi-form object. Only
			// surfaced as ErrFormsDirUnreadable once every entry has been seen
			// and none of them produced a readable form, mirroring the
			// readDirInRoot handling just above and never silent even then.
			unreadable = true
			continue
		}
		if st.Mode().IsRegular() {
			listed = append(listed, entry.Name())
			paths[entry.Name()] = filepath.Join(dumpDir, relXML)
		}
	}

	// A form is reported under its name as the directory lists it and read from
	// that path. Names SameName finds equal are one form, as they are to 1C: a
	// dump unpacked on macOS lists a name with a short I or an IO decomposed.
	// Of such spellings preferredSpelling picks the one, the rule the language
	// file and the object directory are found by.
	result := make(map[string]string)
	for i, name := range listed {
		if _, taken := FormNamed(result, name); taken {
			continue
		}
		var same []string
		for _, other := range listed[i:] {
			if SameName(other, name) {
				same = append(same, other)
			}
		}
		chosen := preferredSpelling(same, "")
		result[chosen] = paths[chosen]
	}

	if len(result) == 0 && unreadable {
		return nil, ErrFormsDirUnreadable
	}
	return result, nil
}

// objectDirInRoot returns the path of the object directory name in dir under
// root: dir/name when that path exists, or cannot be told absent, else the
// spelling entrySameName finds in the listing of dir, equal to name after NFC
// and up to case. object_name arrives composed and in the caller's case, and a
// dump unpacked on macOS lists an object directory decomposed, which a
// filesystem that tells the spellings apart does not find by the name as
// asked. The listing is read only when the object directory itself is absent,
// not for an object that merely has no forms; cost counts that read. The map
// FindFormFiles returns keeps the object name as asked; the path is the one the
// file was opened by, so with two directories of one object on disk the
// filesystem decides which.
func objectDirInRoot(root *os.Root, dir, name string, cost *extensionScanCost) string {
	path := filepath.Join(dir, name)
	if _, err := root.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return path
	}
	if listed, ok := entrySameName(root, dir, name, cost); ok {
		return filepath.Join(dir, listed)
	}
	return path
}

// FormNamed returns the key of forms, a map FindFormFiles returned, that names
// the form name: the key spelled exactly so, else the one SameName finds equal.
// FindFormFiles keeps at most one key per name in that sense, so the answer
// does not depend on map order, and a name it does not find is equal to none
// of the keys.
func FormNamed(forms map[string]string, name string) (string, bool) {
	if _, ok := forms[name]; ok {
		return name, true
	}
	for key := range forms {
		if SameName(key, name) {
			return key, true
		}
	}
	return "", false
}

// isCommonFormType reports whether objectType names the common-form kind, by
// kindOfDumpDir: the English name is what the schema advertises and the Russian
// one is what the metadata tree shows, and they name the same kind.
func isCommonFormType(objectType string) bool {
	return kindOfDumpDir(objectType, commonFormsDumpDir)
}

// findCommonFormFile resolves the single Form.xml of a common form.
//
// THE PATH SHAPE IS DIFFERENT AND THAT IS THE WHOLE REASON THIS BRANCH EXISTS:
//
//	object form   <Вид>/<Объект>/Forms/<Форма>/Ext/Form.xml    six segments
//	common form   CommonForms/<Имя>/Ext/Form.xml               four segments
//
// There is no "Forms" directory and no directory named after the form, because
// the form IS the metadata object: its name is the object's name, which is why
// the returned map is keyed by objectName. Measured on the reference dump: 386
// CommonForms directories, none of them holding a Forms segment, 22 of them
// carrying 42 dynamic lists between them.
//
// Registering the kind in metadataTypes instead would have been the smaller
// diff and the worse fix: the walk would then build <...>/Forms, fail to find
// it, and take the "No forms directory, not an error" exit, turning a loud
// unknown-type refusal into a silent empty answer.
//
// Containment is the object-form branch's, unchanged and deliberately shared.
// The value is joined onto dumpDir exactly as the object-form branch joins it,
// because the one consumer of this map hands the value straight to ParseFormXML,
// whose contract states it performs no containment of its own. root.Lstat does
// not follow the final component, so a symlinked Form.xml is neither read nor
// listed and the map cannot serve as an existence oracle for anything outside
// the dump.
func findCommonFormFile(root *os.Root, dumpDir, objectName string) (map[string]string, error) {
	return findCommonFormFileAt(root, dumpDir, "", objectName)
}

func findCommonFormFileAt(root *os.Root, dumpDir, prefix, objectName string) (map[string]string, error) {
	relXML := filepath.Join(objectDirInRoot(root, filepath.Join(prefix, commonFormsDumpDir), objectName, &extensionScanCost{}), "Ext", "Form.xml")

	st, err := root.Lstat(relXML)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil // No such common form - not an error, same as an object with no forms.
		}
		// Containment refusal, a non-directory in the path, or an unreadable
		// component: never silent, and never naming the path it failed on.
		return nil, ErrFormsDirUnreadable
	}
	if !st.Mode().IsRegular() {
		return nil, nil // Symlink, FIFO, directory: dropped exactly as for an object form.
	}

	return map[string]string{objectName: filepath.Join(dumpDir, relXML)}, nil
}

// ParseFormXML parses a 1C form XML file and extracts elements, commands, and handlers.
//
// CONTRACT: path must already be a dump-contained path, normally a value returned
// by FindFormFiles, which resolves every component through an os.Root so none of
// them can escape the dump. ParseFormXML performs no containment of its own: given
// a path to a regular file anywhere it will read that file. Any caller that lets a
// user influence the path must obtain it from FindFormFiles rather than building it
// - the get_form_structure handler, which reads through ParseFormXMLLang, does
// exactly that.
//
// The final component must be a plain regular file. That refuses a form file
// swapped for a symlink in the window between FindFormFiles vetting it and this
// read, and it refuses a writer-less FIFO whose read would otherwise block forever.
func ParseFormXML(path string) (*FormInfo, error) {
	return ParseFormXMLLang(path, "")
}

// ParseFormXMLLang is ParseFormXML with a preferred language for localized
// titles: the item in lang, else the Russian item, else the first non-empty
// one. An empty lang keeps ParseFormXML's order, the first non-empty item.
// FormLanguage supplies the language of the configuration that owns a dumped
// form.
func ParseFormXMLLang(path, lang string) (*FormInfo, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, ErrFormXMLUnreadable
	}
	if !st.Mode().IsRegular() {
		return nil, ErrFormXMLNotRegular
	}

	f, err := os.OpenFile(path, os.O_RDONLY|nonblockOpenFlag, 0)
	if err != nil {
		return nil, ErrFormXMLUnreadable
	}
	defer func() { _ = f.Close() }()

	opened, err := f.Stat()
	if err != nil {
		return nil, ErrFormXMLUnreadable
	}
	if !opened.Mode().IsRegular() {
		return nil, ErrFormXMLNotRegular
	}
	if !os.SameFile(st, opened) {
		return nil, ErrFormXMLUnreadable
	}
	if opened.Size() > maxFormFileBytes {
		return nil, ErrFormXMLTooLarge
	}
	return parseBoundedFormXML(f, lang, maxFormFileBytes)
}

func parseBoundedFormXML(r io.Reader, lang string, limit int64) (*FormInfo, error) {
	source := &formXMLReader{reader: r}
	bounded := &io.LimitedReader{R: source, N: limit + 1}
	form := parseFormXMLReader(bounded, lang)

	// A syntax error may stop parsing before the file's actual end. Check
	// the rest of the same bounded input before keeping the partial result.
	if form.ParseIncomplete && source.err == nil {
		_, _ = io.Copy(io.Discard, bounded)
	}
	if source.err != nil && source.err != io.EOF {
		return nil, ErrFormXMLUnreadable
	}
	if bounded.N == 0 {
		return nil, ErrFormXMLTooLarge
	}
	return form, nil
}

// formXMLReader keeps the terminal read error even if the decoder has buffer
// left or stops on malformed XML before surfacing that error.
type formXMLReader struct {
	reader io.Reader
	err    error
}

func (r *formXMLReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	n, err := r.reader.Read(p)
	r.err = err
	return n, err
}

// parseFormXMLData parses XML data from a 1C form dump file.
//
// The dump uses the xcf/logform schema:
//
//	<Form xmlns="http://v8.1c.ru/8.3/xcf/logform" ...>
//	  <Title><v8:item><v8:lang>ru</v8:lang><v8:content>...</v8:content></v8:item></Title>
//	  <Events><Event name="OnOpen">ПриОткрытии</Event></Events>
//	  <ChildItems>
//	    <InputField name="Поле1" id="1">
//	      <DataPath>Объект.Поле1</DataPath>
//	      <Title>...localized...</Title>
//	      <Events><Event name="OnChange">Поле1ПриИзменении</Event></Events>
//	    </InputField>
//	    <UsualGroup name="Группа" id="2">
//	      <ChildItems>...recursive...</ChildItems>
//	    </UsualGroup>
//	  </ChildItems>
//	  <Commands>
//	    <Command name="Сохранить" id="1"><Action>СохранитьВыполнить</Action></Command>
//	  </Commands>
//	</Form>
//
// Notes:
//   - Element name comes from the "name" attribute, not from a <Name> child.
//   - <Event name="X">handler</Event> wraps handler name as text content.
//   - Form-level <Events> are reported as FormInfo.Handlers; element-level
//     <Events> are attached to the owning FormElementInfo.Events and are
//     NOT duplicated into FormInfo.Handlers.
//   - <ChildItems> are recursive - elements at any depth are flattened.
//   - The Go xml.Decoder resolves prefixed names so we match on Local only.
func parseFormXMLData(data []byte) (*FormInfo, error) {
	return parseFormXMLDataLang(data, "")
}

// parseFormXMLDataLang is parseFormXMLData with the preferred title language
// described at ParseFormXMLLang.
func parseFormXMLDataLang(data []byte, lang string) (*FormInfo, error) {
	return parseFormXMLReader(bytes.NewReader(data), lang), nil
}

func parseFormXMLReader(r io.Reader, lang string) *FormInfo {
	decoder := xml.NewDecoder(r)
	form := &FormInfo{}

	// We track XML depth so we can disambiguate top-level vs nested sections
	// (only form-level <Events> become Handlers; element-level <Events>
	// are ignored for now to keep the flat list focused on UI structure).
	depth := 0
	// formDepth is the depth at which we observed the <Form> element, and the
	// sentinel -1 means we have not entered one yet. For the normal dump, where
	// <Form> is the document root, it becomes 1. It is also the whole basis of
	// FormInfo.NoFormRoot: if it is still -1 when the document ends, the file
	// held no form and nothing below was ever recorded.
	formDepth := -1
	// formNS holds the namespace prefixes declared on <Form> itself. Only the
	// <Attributes> branch needs them, and only because xsi:type carries a QName
	// in an attribute VALUE, which the decoder does not expand (see
	// isDynamicListSettings). Everything else in this parser matches on Local.
	var formNS map[string]string

	for {
		tok, err := decoder.Token()
		if err != nil {
			// io.EOF is the decoder's normal end of document and is the only
			// error that means the file was read in full: xml.Decoder.Token
			// returns the io.EOF sentinel itself once the input is consumed.
			// Every other error is a *xml.SyntaxError raised part way through,
			// so the loop is abandoning a file it has not finished reading.
			// Truncation reports "unexpected EOF" as a *xml.SyntaxError and NOT
			// as io.ErrUnexpectedEOF, so an io.EOF test is the correct and
			// sufficient one here.
			//
			// This also catches breakage below the top level. Each nested
			// reader in this file swallows the decoder error and returns what
			// it collected, but the decoder latches the syntax error and
			// returns it again on every later call, so the loop above lands
			// here on its next Token() rather than on a clean EOF.
			if !errors.Is(err, io.EOF) {
				form.ParseIncomplete = true
			} else if formDepth == -1 {
				// Clean end of document and we never entered a <Form>: the file
				// was read whole and does not describe a form. Reachable for an
				// empty file, plain text, whitespace or a comment alone, and a
				// well formed document rooted at something else.
				//
				// Deliberately on the io.EOF branch ONLY. After a syntax error
				// the read was abandoned, so a <Form> beyond the break was never
				// reached and calling the file formless would be a guess. Keeping
				// it here is also what makes the two flags mutually exclusive, so
				// a caller can state each cause without the second answer
				// contradicting the first.
				form.NoFormRoot = true
			}
			break
		}

		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			local := t.Name.Local

			// Capture root form depth so direct children can be recognised
			// regardless of any XML prologue / leading whitespace.
			if formDepth == -1 && local == "Form" {
				formDepth = depth
				formNS = namespaceScope(nil, t)
				continue
			}

			// Direct children of <Form>.
			if depth == formDepth+1 {
				switch local {
				case "Title":
					form.Title = readLocalizedString(decoder, &depth, lang)
				case "Events":
					form.Handlers = parseEventsSection(decoder, &depth)
				case "ChildItems":
					form.Elements = append(form.Elements, parseChildItemsRecursive(decoder, &depth, lang, "")...)
				case "Commands":
					form.Commands = parseCommandsSection(decoder, &depth)
				case "Attributes":
					form.Attributes, form.DynamicLists = parseAttributesSection(decoder, &depth, namespaceScope(formNS, t))
				default:
					if isTransparentContainerTag(local) {
						// The form's own AutoCommandBar: the bar itself is not
						// recorded, but its buttons are, the same as for a
						// table's command bar in parseFormElement.
						form.Elements = append(form.Elements, descendIntoChildItems(decoder, &depth, lang, "")...)
					} else if isFormElementTag(local) {
						// Form has a direct UI child without a <ChildItems>
						// wrapper (rare but possible).
						appendElement(&form.Elements, t, decoder, &depth, lang, "")
					} else {
						skipElement(decoder, &depth)
					}
				}
			}

		case xml.EndElement:
			depth--
		}
	}

	form.UnknownElements = unknownElements(form.Elements)
	return form
}

// unknownElements counts the recorded elements whose tag is not in
// formElementTags. Only parseChildItemsRecursive records such elements, so
// every entry here came from inside a <ChildItems> block.
func unknownElements(elements []FormElementInfo) []FormUnknownElement {
	counts := make(map[string]int)
	for _, e := range elements {
		if !isFormElementTag(e.Type) {
			counts[e.Type]++
		}
	}
	if len(counts) == 0 {
		return nil
	}
	out := make([]FormUnknownElement, 0, len(counts))
	for tag, n := range counts {
		out = append(out, FormUnknownElement{Tag: tag, Count: n})
	}
	slices.SortFunc(out, func(a, b FormUnknownElement) int { return strings.Compare(a.Tag, b.Tag) })
	return out
}

// parseChildItemsRecursive reads a <ChildItems> block and flattens every
// descendant element (and its own ChildItems, recursively) into a single
// slice. Service decorations (ContextMenu, ExtendedTooltip, …) are skipped.
// Transparent containers (e.g. AutoCommandBar) are not recorded themselves
// but their nested ChildItems are descended into so buttons inside command
// bars surface in the flat list.
func parseChildItemsRecursive(decoder *xml.Decoder, depth *int, lang, parentName string) []FormElementInfo {
	var elements []FormElementInfo
	sectionDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return elements
		}

		switch t := tok.(type) {
		case xml.StartElement:
			*depth++
			local := t.Name.Local

			switch {
			case isServiceElementTag(local):
				skipElement(decoder, depth)
			case isTransparentContainerTag(local):
				elements = append(elements, descendIntoChildItems(decoder, depth, lang, parentName)...)
			case isFormElementTag(local):
				appendElement(&elements, t, decoder, depth, lang, parentName)
			default:
				// Unknown tag inside ChildItems: record it under its raw tag
				// rather than drop it, so the form is not shown smaller than it
				// is. FormInfo.UnknownElements reports it separately.
				appendElement(&elements, t, decoder, depth, lang, parentName)
			}

		case xml.EndElement:
			*depth--
			if *depth < sectionDepth {
				return elements
			}
		}
	}
}

// descendIntoChildItems reads an element subtree and returns only the
// elements discovered inside its <ChildItems> child (if any). The
// surrounding element itself is not recorded. Used for transparent
// containers such as AutoCommandBar where the wrapper is noise but its
// inner buttons are meaningful.
func descendIntoChildItems(decoder *xml.Decoder, depth *int, lang, parentName string) []FormElementInfo {
	var elements []FormElementInfo
	containerDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return elements
		}

		switch t := tok.(type) {
		case xml.StartElement:
			*depth++
			if *depth == containerDepth+1 && t.Name.Local == "ChildItems" {
				elements = append(elements, parseChildItemsRecursive(decoder, depth, lang, parentName)...)
			} else {
				skipElement(decoder, depth)
			}

		case xml.EndElement:
			*depth--
			if *depth < containerDepth {
				return elements
			}
		}
	}
}

// appendElement parses one form element starting at its xml.StartElement and
// appends it (plus any nested ChildItems descendants) into elements.
func appendElement(elements *[]FormElementInfo, start xml.StartElement, decoder *xml.Decoder, depth *int, lang, parentName string) {
	elem, nested := parseFormElement(decoder, start, depth, lang, parentName)
	*elements = append(*elements, elem)
	*elements = append(*elements, nested...)
}

// parseFormElement reads a single form element. It returns the element itself
// plus any descendants found inside nested <ChildItems> blocks.
func parseFormElement(decoder *xml.Decoder, start xml.StartElement, depth *int, lang, parentName string) (FormElementInfo, []FormElementInfo) {
	elem := FormElementInfo{
		Type:       start.Name.Local,
		Name:       attr(start, "name"),
		ParentName: parentName,
	}
	if elem.Name != "" {
		parentName = elem.Name
	}
	var nested []FormElementInfo
	elemDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return elem, nested
		}

		switch t := tok.(type) {
		case xml.StartElement:
			*depth++
			local := t.Name.Local

			// Only inspect direct children of this element.
			if *depth == elemDepth+1 {
				switch {
				case local == "Title":
					elem.Title = readLocalizedString(decoder, depth, lang)
				case local == "DataPath":
					elem.DataPath = readName(decoder, depth)
				case local == "CommandName" && elem.Type == "Button":
					elem.CommandName = readName(decoder, depth)
				case local == "Events":
					// Element-level <Events> belong to this element only.
					// Nested ChildItems will keep their own <Events> attached
					// to their own elements via the same code path.
					// Appended: <ExtendedTooltip> precedes <Events> in the file.
					elem.Events = append(elem.Events, parseEventsSection(decoder, depth)...)
				case local == "ExtendedTooltip":
					elem.Events = append(elem.Events, parseTooltipEvents(decoder, depth)...)
				case local == "ChildItems":
					nested = append(nested, parseChildItemsRecursive(decoder, depth, lang, parentName)...)
				case local == "Table" && elem.Type == "GanttChartField":
					appendElement(&nested, t, decoder, depth, lang, parentName)
				case isTransparentContainerTag(local):
					// e.g. a Table containing <AutoCommandBar><ChildItems>...</ChildItems></AutoCommandBar>
					// - surface its buttons in the flat list.
					nested = append(nested, descendIntoChildItems(decoder, depth, lang, parentName)...)
				default:
					skipElement(decoder, depth)
				}
			} else {
				// Defensive: any deeper start (shouldn't normally happen
				// because direct-child handlers consume their subtree)
				// is skipped to keep the depth counter balanced.
				skipElement(decoder, depth)
			}

		case xml.EndElement:
			*depth--
			if *depth < elemDepth {
				return elem, nested
			}
		}
	}
}

// xsiNamespace is the XML Schema instance namespace. The type discriminator this
// section turns on is the attribute {xsiNamespace}type, matched by its resolved
// namespace and not by the spelling "xsi:type": the prefix is a local choice of
// the document and only the namespace it is bound to is fixed.
const xsiNamespace = "http://www.w3.org/2001/XMLSchema-instance"

// dynamicListTypeName is the local part of the xsi:type value that marks a form
// attribute as a dynamic list.
const dynamicListTypeName = "DynamicList"

// parseAttributesSection reads declared attributes and dynamic-list settings in file order.
func parseAttributesSection(decoder *xml.Decoder, depth *int, scope map[string]string) ([]FormAttribute, []FormDynamicList) {
	var attributes []FormAttribute
	var lists []FormDynamicList
	sectionDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return attributes, lists
		}

		switch t := tok.(type) {
		case xml.StartElement:
			*depth++
			// Every start seen here is a direct child of <Attributes>, because
			// both branches below consume the whole subtree they open.
			if t.Name.Local == "Attribute" {
				attribute, list, ok := parseFormAttribute(decoder, t, depth, namespaceScope(scope, t))
				attributes = append(attributes, attribute)
				if ok {
					lists = append(lists, list)
				}
			} else {
				skipElement(decoder, depth)
			}

		case xml.EndElement:
			*depth--
			if *depth < sectionDepth {
				return attributes, lists
			}
		}
	}
}

// parseFormAttribute reads a declaration and any dynamic-list settings.
func parseFormAttribute(decoder *xml.Decoder, start xml.StartElement, depth *int, scope map[string]string) (FormAttribute, FormDynamicList, bool) {
	attribute := FormAttribute{Name: attr(start, "name")}
	list := FormDynamicList{Name: attr(start, "name")}
	found := false
	attrDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return attribute, list, found
		}

		switch t := tok.(type) {
		case xml.StartElement:
			*depth++
			// Direct children only: <Settings> is one level under <Attribute>,
			// and a settings block nested deeper belongs to something else.
			if *depth == attrDepth+1 && isDynamicListSettings(t, namespaceScope(scope, t)) {
				readDynamicListSettings(decoder, depth, &list)
				found = true
			} else if *depth == attrDepth+1 && t.Name.Local == "Type" {
				var value struct {
					Values []struct {
						XMLName xml.Name
						Text    string `xml:",chardata"`
					} `xml:",any"`
				}
				_ = decoder.DecodeElement(&value, &t)
				*depth--
				for _, v := range value.Values {
					if v.XMLName.Local == "Type" || v.XMLName.Local == "TypeSet" {
						attribute.Types = append(attribute.Types, v.Text)
					}
				}
			} else if *depth == attrDepth+1 && t.Name.Local == "MainAttribute" {
				var value string
				_ = decoder.DecodeElement(&value, &t)
				*depth--
				attribute.Main = strings.TrimSpace(value) == "true"
			} else if *depth == attrDepth+1 && t.Name.Local == "Columns" {
				var value struct {
					Columns []struct {
						Name string `xml:"name,attr"`
					} `xml:"Column"`
					Additional []struct {
						Table   string `xml:"table,attr"`
						Columns []struct {
							Name string `xml:"name,attr"`
						} `xml:"Column"`
					} `xml:"AdditionalColumns"`
				}
				_ = decoder.DecodeElement(&value, &t)
				*depth--
				for _, column := range value.Columns {
					attribute.Columns = append(attribute.Columns, column.Name)
				}
				for _, additional := range value.Additional {
					// The path starts at the attribute ("Объект.Товары") and is the
					// attribute alone when it is the table itself, as a record set is.
					table := strings.TrimPrefix(additional.Table+".", attribute.Name+".")
					for _, column := range additional.Columns {
						attribute.Columns = append(attribute.Columns, table+column.Name)
					}
				}
			} else {
				skipElement(decoder, depth)
			}

		case xml.EndElement:
			*depth--
			if *depth < attrDepth {
				return attribute, list, found
			}
		}
	}
}

// readDynamicListSettings fills the three recorded fields from the children of a
// <Settings xsi:type="DynamicList"> block.
//
// Everything else in the block is skipped, and <ListSettings> is the reason that
// matters: it is present on 1918 lists out of 1918, so admitting it would attach
// the designer's saved composer state to EVERY list this parser reports, at a
// size that is bounded by nothing in the schema. See FormDynamicList for what is
// and is not measured about that size.
func readDynamicListSettings(decoder *xml.Decoder, depth *int, list *FormDynamicList) {
	settingsDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return
		}

		switch t := tok.(type) {
		case xml.StartElement:
			*depth++
			if *depth == settingsDepth+1 {
				switch t.Name.Local {
				case "ManualQuery":
					// The file spells the flag "true" or "false"; anything else
					// is not the flag being set, so it reads as false.
					list.ManualQuery = readCharData(decoder, depth) == "true"
				case "QueryText":
					list.QueryText = readCharData(decoder, depth)
				case "MainTable":
					list.MainTable = readCharData(decoder, depth)
				default:
					skipElement(decoder, depth)
				}
			} else {
				skipElement(decoder, depth)
			}

		case xml.EndElement:
			*depth--
			if *depth < settingsDepth {
				return
			}
		}
	}
}

// isDynamicListSettings reports whether start is a <Settings> element typed as a
// dynamic list.
//
// THE DECISION IS ON THE VALUE OF xsi:type, NEVER ON THE TAG NAME. <Settings> is
// the same tag for every kind of attribute settings in this schema, so a tag
// match answers yes to all of them: measured over the dump, 2891 <Settings>
// elements carry an xsi:type and only 1918 of them are dynamic lists.
//
// AND THE VALUE IS A QName, WHICH THE DECODER DOES NOT EXPAND. Go resolves
// prefixes in element and attribute NAMES, not in attribute VALUES, so the value
// arrives as written: "DynamicList" bare, "v8:TypeDescription" prefixed. The
// prefix is therefore resolved here, against the declarations in scope, and the
// EXPANDED name is compared. Comparing the text after the colon would be wrong,
// not merely loose: the dump carries 92 machine-generated prefix declarations
// and the single prefix d5p1 is bound to five different namespaces across the
// corpus, so a prefix says nothing about which type it names.
//
// The expanded namespace is compared against the namespace of the <Settings>
// element ITSELF rather than a hard-coded URI. An xsi:type names a type in the
// schema of the element it types, so the element carries the answer, and no
// constant here can drift from the schema version a future dump declares.
// Measured: all 5665 Form.xml files in the reference dump declare the same
// default namespace, and under this rule the walk accepts exactly 1918 lists.
func isDynamicListSettings(start xml.StartElement, scope map[string]string) bool {
	if start.Name.Local != "Settings" {
		return false
	}

	var raw string
	found := false
	for _, a := range start.Attr {
		if a.Name.Space == xsiNamespace && a.Name.Local == "type" {
			raw, found = a.Value, true
			break
		}
	}
	if !found {
		return false
	}

	prefix, local, hasPrefix := strings.Cut(raw, ":")
	if !hasPrefix {
		// An unprefixed QName in a value resolves through the DEFAULT namespace,
		// which is the empty-prefix entry of the scope.
		prefix, local = "", prefix
	}
	if local != dynamicListTypeName {
		return false
	}

	space, declared := scope[prefix]
	if prefix != "" && !declared {
		// A prefix nothing binds names nothing. Guessing that it meant this
		// schema is how a suffix match sneaks back in.
		return false
	}
	return space == start.Name.Space
}

// namespaceScope returns the prefix-to-namespace bindings in force inside start,
// which are the parent's bindings plus any this element declares.
//
// The parent map is returned UNCHANGED when the element declares nothing, which
// is the overwhelmingly common case, so the walk allocates only at the handful
// of elements that actually carry an xmlns attribute. The map is never mutated
// in place for the same reason a scope is not global: a declaration on one
// element must not be visible to its siblings.
func namespaceScope(parent map[string]string, start xml.StartElement) map[string]string {
	var scope map[string]string
	for _, a := range start.Attr {
		prefix, ok := xmlnsDeclaration(a)
		if !ok {
			continue
		}
		if scope == nil {
			scope = make(map[string]string, len(parent)+len(start.Attr))
			for k, v := range parent {
				scope[k] = v
			}
		}
		scope[prefix] = a.Value
	}
	if scope == nil {
		return parent
	}
	return scope
}

// xmlnsDeclaration reports whether a is a namespace declaration and which prefix
// it binds, with the DEFAULT declaration reported under the empty prefix.
//
// The two shapes are what the Go decoder produces and were confirmed by reading
// its output rather than assumed: xmlns:v8="..." arrives as {Space: "xmlns",
// Local: "v8"}, and xmlns="..." arrives as {Space: "", Local: "xmlns"}.
func xmlnsDeclaration(a xml.Attr) (string, bool) {
	switch {
	case a.Name.Space == "xmlns":
		return a.Name.Local, true
	case a.Name.Space == "" && a.Name.Local == "xmlns":
		return "", true
	}
	return "", false
}

// parseCommandsSection reads all commands from the top-level <Commands> block.
// Each <Command name="X" id="Y"><Action>Z</Action></Command> becomes
// FormCommandInfo{Name: "X", Action: "Z"}, with one entry for every <Action>.
func parseCommandsSection(decoder *xml.Decoder, depth *int) []FormCommandInfo {
	var commands []FormCommandInfo
	sectionDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return commands
		}

		switch t := tok.(type) {
		case xml.StartElement:
			*depth++
			if t.Name.Local == "Command" {
				name := attr(t, "name")
				actions := parseCommandActions(decoder, name, depth)
				if len(actions) == 0 {
					actions = []FormCommandInfo{{Name: name}}
				}
				if name != "" {
					commands = append(commands, actions...)
				}
			} else {
				skipElement(decoder, depth)
			}

		case xml.EndElement:
			*depth--
			if *depth < sectionDepth {
				return commands
			}
		}
	}
}

// parseCommandActions reads the <Action> children of the <Command> called name, in the
// order of the file.
func parseCommandActions(decoder *xml.Decoder, name string, depth *int) []FormCommandInfo {
	var actions []FormCommandInfo
	cmdDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return actions
		}

		switch t := tok.(type) {
		case xml.StartElement:
			*depth++
			if *depth == cmdDepth+1 && t.Name.Local == "Action" {
				if action := readName(decoder, depth); action != "" {
					actions = append(actions, FormCommandInfo{Name: name, Action: action, CallType: attr(t, "callType")})
				}
			} else {
				skipElement(decoder, depth)
			}

		case xml.EndElement:
			*depth--
			if *depth < cmdDepth {
				return actions
			}
		}
	}
}

// parseEventsSection reads <Event name="X">handler</Event> entries.
// Used for both the form-level <Events> block (FormInfo.Handlers) and
// element-level <Events> (FormElementInfo.Events).
func parseEventsSection(decoder *xml.Decoder, depth *int) []FormHandlerInfo {
	var handlers []FormHandlerInfo
	sectionDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return handlers
		}

		switch t := tok.(type) {
		case xml.StartElement:
			*depth++
			if t.Name.Local == "Event" {
				h := FormHandlerInfo{
					Event:    attr(t, "name"),
					Handler:  readName(decoder, depth),
					CallType: attr(t, "callType"),
				}
				if h.Event != "" && h.Handler != "" {
					handlers = append(handlers, h)
				}
			} else {
				skipElement(decoder, depth)
			}

		case xml.EndElement:
			*depth--
			if *depth < sectionDepth {
				return handlers
			}
		}
	}
}

// parseTooltipEvents reads an <ExtendedTooltip> and returns only its own
// events, prefixed with the tag so they differ from the same events of the
// element the tooltip belongs to.
func parseTooltipEvents(decoder *xml.Decoder, depth *int) []FormHandlerInfo {
	var handlers []FormHandlerInfo
	tooltipDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return handlers
		}

		switch t := tok.(type) {
		case xml.StartElement:
			*depth++
			if t.Name.Local == "Events" {
				for _, h := range parseEventsSection(decoder, depth) {
					h.Event = "ExtendedTooltip." + h.Event
					handlers = append(handlers, h)
				}
			} else {
				skipElement(decoder, depth)
			}

		case xml.EndElement:
			*depth--
			if *depth < tooltipDepth {
				return handlers
			}
		}
	}
}

// readCharData reads the text content of the current element and consumes its
// end tag. Nested elements (if any) are skipped to keep the depth balanced.
func readCharData(decoder *xml.Decoder, depth *int) string {
	text, _ := readClosedText(decoder, depth)
	return text
}

// readName is readCharData for a name: a handler, a command action, a data path. It
// returns "" unless the end tag was read, because a part of a name left by a file
// that is cut short reads as the name of something else.
func readName(decoder *xml.Decoder, depth *int) string {
	name, closed := readClosedText(decoder, depth)
	if !closed {
		return ""
	}
	return name
}

// readClosedText does the reading for readCharData and reports whether it got to the
// end tag of the element.
func readClosedText(decoder *xml.Decoder, depth *int) (text string, closed bool) {
	var sb strings.Builder

	for {
		tok, err := decoder.Token()
		if err != nil {
			return strings.TrimSpace(sb.String()), false
		}

		switch t := tok.(type) {
		case xml.CharData:
			sb.Write(t)
		case xml.StartElement:
			*depth++
			skipElement(decoder, depth)
		case xml.EndElement:
			*depth--
			return strings.TrimSpace(sb.String()), true
		}
	}
}

// readLocalizedString reads a 1C localized string (v8:LocalStringType).
// With lang known it returns the <v8:item><v8:content> value in lang, else the
// Russian one, else the first non-empty one - the order subsystem_reader.go
// pick() uses, with the configuration's own language put in front. With lang
// empty (the language could not be read) it returns the first non-empty value,
// as it did before languages were read at all. Language codes are compared
// without regard to case: LanguageCode EN and <v8:lang>en</v8:lang> are one
// language. Go's xml.Decoder resolves
// prefixed names so we only inspect the Local part.
func readLocalizedString(decoder *xml.Decoder, depth *int, lang string) string {
	var first, ru, preferred string
	titleDepth := *depth

	result := func() string {
		switch {
		case preferred != "":
			return preferred
		case lang != "" && ru != "":
			return ru
		}
		return first
	}

	for {
		tok, err := decoder.Token()
		if err != nil {
			return result()
		}

		switch t := tok.(type) {
		case xml.CharData:
			text := strings.TrimSpace(string(t))
			if text != "" && first == "" {
				first = text
			}
		case xml.StartElement:
			*depth++
			if t.Name.Local == "item" {
				itemLang, val := readLocalizedItem(decoder, depth)
				if val == "" {
					break
				}
				if first == "" {
					first = val
				}
				if strings.EqualFold(itemLang, "ru") && ru == "" {
					ru = val
				}
				if lang != "" && strings.EqualFold(itemLang, lang) && preferred == "" {
					preferred = val
				}
			} else {
				skipElement(decoder, depth)
			}

		case xml.EndElement:
			*depth--
			if *depth < titleDepth {
				return result()
			}
		}
	}
}

// readLocalizedItem reads a single <v8:item> entry and returns its
// <v8:lang> and <v8:content> child texts.
func readLocalizedItem(decoder *xml.Decoder, depth *int) (lang, content string) {
	itemDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return lang, content
		}

		switch t := tok.(type) {
		case xml.StartElement:
			*depth++
			switch t.Name.Local {
			case "content":
				content = readCharData(decoder, depth)
			case "lang":
				lang = readCharData(decoder, depth)
			default:
				skipElement(decoder, depth)
			}

		case xml.EndElement:
			*depth--
			if *depth < itemDepth {
				return lang, content
			}
		}
	}
}

// skipElement consumes all tokens until the matching end element.
func skipElement(decoder *xml.Decoder, depth *int) {
	skipDepth := *depth

	for {
		tok, err := decoder.Token()
		if err != nil {
			return
		}

		switch tok.(type) {
		case xml.StartElement:
			*depth++
		case xml.EndElement:
			*depth--
			if *depth < skipDepth {
				return
			}
		}
	}
}

// attr returns the value of an attribute by local name, ignoring namespace.
func attr(start xml.StartElement, name string) string {
	for _, a := range start.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// formElementTags lists XML tag names that represent meaningful form elements.
// Service tags and transparent containers are handled separately; any other
// tag inside ChildItems is still recorded and reported in
// FormInfo.UnknownElements.
//
// The spelling is the one DumpConfigToFiles writes: SpreadSheetDocumentField
// with a capital S in Sheet. The table used to carry only
// "SpreadsheetDocumentField", which no measured dump contains, so every
// spreadsheet field was dropped. The old spelling is kept as an alias so a
// caller passing it to DisplayType gets the same answer as before.
var formElementTags = map[string]bool{
	"InputField":               true,
	"LabelField":               true,
	"CheckBoxField":            true,
	"RadioButtonField":         true,
	"NumberField":              true,
	"TextDocumentField":        true,
	"SpreadSheetDocumentField": true,
	"SpreadsheetDocumentField": true,
	"PDFDocumentField":         true,
	"GraphicalSchemaField":     true,
	"GeographicalSchemaField":  true,
	"PictureField":             true,
	"Table":                    true,
	"FormattedDocumentField":   true,
	"PlannerField":             true,
	"DendrogramField":          true,
	"ChartField":               true,
	"GanttChartField":          true,
	"PeriodField":              true,
	"ProgressBarField":         true,
	"TrackBarField":            true,
	"CalendarField":            true,
	"HTMLDocumentField":        true,
	"Button":                   true,
	"UsualGroup":               true,
	"Pages":                    true,
	"Page":                     true,
	"CommandBar":               true,
	"Popup":                    true,
	"ColumnGroup":              true,
	"LabelDecoration":          true,
	"PictureDecoration":        true,
	"Hyperlink":                true,
	"Addition":                 true,
	"ButtonGroup":              true,
}

func isFormElementTag(tag string) bool {
	return formElementTags[tag]
}

// serviceElementTags lists XML tag names that are purely decorative or
// auxiliary and should never appear in the user-facing element list.
// They are emitted by the 1C designer behind almost every UI control
// and would otherwise drown out the meaningful structure.
var serviceElementTags = map[string]bool{
	"ContextMenu":           true,
	"ExtendedTooltip":       true,
	"ShortTooltip":          true,
	"SearchStringAddition":  true,
	"ViewStatusAddition":    true,
	"SearchControlAddition": true,
}

func isServiceElementTag(tag string) bool {
	return serviceElementTags[tag]
}

// transparentContainerTags are wrappers whose own presence is uninteresting
// but whose nested <ChildItems> contain real UI elements (e.g. command-bar
// buttons). We descend into them without recording the wrapper itself.
var transparentContainerTags = map[string]bool{
	"AutoCommandBar": true,
}

func isTransparentContainerTag(tag string) bool {
	return transparentContainerTags[tag]
}

// elementTypeDisplayName maps XML element types to Russian display names.
//
// Every value here is a real 1C platform name: a member of the managed-form
// element-kind enumeration the corresponding XML tag encodes (ВидПоляФормы,
// ВидГруппыФормы, ВидКнопкиФормы or ВидДекорацииФормы), or one of the five
// base element types those enumerations describe. See
// TestElementTypeDisplayNamesResolveToPlatformVocabulary for the vocabulary
// and where it was sourced. NumberField carries the same value as InputField
// because the platform's own field-kind enumeration has no numeric-specific
// member: a numeric edit box is, at this level, an input field like any
// other.
var elementTypeDisplayName = map[string]string{
	"InputField":               "ПолеВвода",
	"LabelField":               "ПолеНадписи",
	"CheckBoxField":            "ПолеФлажка",
	"RadioButtonField":         "ПолеПереключателя",
	"NumberField":              "ПолеВвода",
	"TextDocumentField":        "ПолеТекстовогоДокумента",
	"SpreadSheetDocumentField": "ПолеТабличногоДокумента",
	"SpreadsheetDocumentField": "ПолеТабличногоДокумента",
	"PDFDocumentField":         "ПолеPDFДокумента",
	"GraphicalSchemaField":     "ПолеГрафическойСхемы",
	"GeographicalSchemaField":  "ПолеГеографическойСхемы",
	"PictureField":             "ПолеКартинки",
	"FormattedDocumentField":   "ПолеФорматированногоДокумента",
	"PlannerField":             "ПолеПланировщика",
	"DendrogramField":          "ПолеДендрограммы",
	"ChartField":               "ПолеДиаграммы",
	"GanttChartField":          "ПолеДиаграммыГанта",
	"PeriodField":              "ПолеПериода",
	"ProgressBarField":         "ПолеИндикатора",
	"TrackBarField":            "ПолеПолосыРегулирования",
	"CalendarField":            "ПолеКалендаря",
	"HTMLDocumentField":        "ПолеHTMLДокумента",
	"Table":                    "ТаблицаФормы",
	"Button":                   "Кнопка",
	"ButtonGroup":              "ГруппаКнопок",
	"UsualGroup":               "ОбычнаяГруппа",
	"Pages":                    "Страницы",
	"Page":                     "Страница",
	"CommandBar":               "КоманднаяПанель",
	"Popup":                    "Подменю",
	"ColumnGroup":              "ГруппаКолонок",
	"LabelDecoration":          "Надпись",
	"PictureDecoration":        "Картинка",
	"Hyperlink":                "Гиперссылка",
}

// DisplayType returns a Russian name for the element type, or the raw tag if unknown.
func DisplayType(elementType string) string {
	if name, ok := elementTypeDisplayName[elementType]; ok {
		return name
	}
	return elementType
}
