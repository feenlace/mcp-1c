package dump

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"
)

// MetadataSelection selects configuration, object, or subsystem XML, never code modules.
type MetadataSelection struct {
	CommonContentOffset    *int   `json:"common_content_offset,omitempty"`
	CommonContentLimit     *int   `json:"common_content_limit,omitempty"`
	SubsystemContentOffset *int   `json:"subsystem_content_offset,omitempty"`
	SubsystemContentLimit  *int   `json:"subsystem_content_limit,omitempty"`
	Kind                   string `json:"kind"`
	ObjectType             string `json:"object_type,omitempty"`
	Name                   string `json:"name,omitempty"`
	PredefinedOffset       *int   `json:"predefined_offset,omitempty"`
	PredefinedLimit        *int   `json:"predefined_limit,omitempty"`
	ExchangeContentOffset  *int   `json:"exchange_content_offset,omitempty"`
	ExchangeContentLimit   *int   `json:"exchange_content_limit,omitempty"`
}
type MetadataSource struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}
type MetadataProperty struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}
type MetadataAttribute struct {
	Name    string   `json:"name"`
	Types   []string `json:"types"`
	Synonym string   `json:"synonym,omitempty"`

	// AddressingDimension is set only for the addressing attributes of a task.
	AddressingDimension string `json:"addressing_dimension,omitempty"`
}
type MetadataTablePart struct {
	Name       string              `json:"name"`
	Attributes []MetadataAttribute `json:"attributes"`
	Synonym    string              `json:"synonym,omitempty"`
}
type MetadataEnumValue struct {
	Name    string `json:"name"`
	Synonym string `json:"synonym"`
}
type MetadataURLTemplate struct {
	Name     string               `json:"name"`
	Template string               `json:"template"`
	Methods  []MetadataHTTPMethod `json:"methods"`
}
type MetadataHTTPMethod struct {
	Name       string `json:"name"`
	HTTPMethod string `json:"http_method"`
	Handler    string `json:"handler"`
}
type MetadataOperation struct {
	Name      string `json:"name"`
	Procedure string `json:"procedure"`
}

// MetadataColumn is a document journal column and the document fields it shows.
type MetadataColumn struct {
	Name       string   `json:"name"`
	References []string `json:"references"`
	Synonym    string   `json:"synonym,omitempty"`
}
type MetadataSummary struct {
	CommonContent          *MetadataCommonContent   `json:"common_content,omitempty"`
	SubsystemContentOffset *int                     `json:"subsystem_content_offset,omitempty"`
	SubsystemContentLimit  *int                     `json:"subsystem_content_limit,omitempty"`
	SubsystemContentTotal  *int                     `json:"subsystem_content_total,omitempty"`
	Selection              MetadataSelection        `json:"selection"`
	Name                   string                   `json:"name"`
	Version                string                   `json:"version,omitempty"`
	Vendor                 string                   `json:"vendor,omitempty"`
	ObjectCounts           map[string]int           `json:"object_counts,omitempty"`
	Properties             []MetadataProperty       `json:"properties,omitempty"`
	Attributes             []MetadataAttribute      `json:"attributes,omitempty"`
	Dimensions             []MetadataAttribute      `json:"dimensions,omitempty"`
	Resources              []MetadataAttribute      `json:"resources,omitempty"`
	Values                 []MetadataEnumValue      `json:"values,omitempty"`
	Types                  []string                 `json:"types,omitempty"`
	TableParts             []MetadataTablePart      `json:"table_parts,omitempty"`
	Forms                  []string                 `json:"forms,omitempty"`
	Templates              []string                 `json:"templates,omitempty"`
	Commands               []string                 `json:"commands,omitempty"`
	ReferenceLists         map[string][]string      `json:"reference_lists,omitempty"`
	TypeProperties         map[string][]string      `json:"type_properties,omitempty"`
	Content                []string                 `json:"content,omitempty"`
	Children               []string                 `json:"children,omitempty"`
	Sources                []MetadataSource         `json:"sources"`
	Warnings               []string                 `json:"warnings,omitempty"`
	Predefined             *MetadataPredefined      `json:"predefined,omitempty"`
	ExchangeContent        *MetadataExchangeContent `json:"exchange_content,omitempty"`
	Schedule               *MetadataSchedule        `json:"schedule,omitempty"`
	URLTemplates           []MetadataURLTemplate    `json:"url_templates,omitempty"`
	Operations             []MetadataOperation      `json:"operations,omitempty"`

	AddressingAttributes        []MetadataAttribute `json:"addressing_attributes,omitempty"`
	AccountingFlags             []MetadataAttribute `json:"accounting_flags,omitempty"`
	ExtDimensionAccountingFlags []MetadataAttribute `json:"ext_dimension_accounting_flags,omitempty"`
	Columns                     []MetadataColumn    `json:"columns,omitempty"`
	Recalculations              []string            `json:"recalculations,omitempty"`
}

var (
	errMetadataSource = errors.New("XML-выгрузка или её файлы недоступны. Проверьте путь в параметре --dump или --project-root, если он указан вместо --dump. Укажите папку выгрузки с файлом Configuration.xml, проверьте доступность файлов и права на чтение, затем перезапустите AI-клиент")
	// Layout failures invalidate a whole kind of metadata objects.
	errMetadataLayout    = fmt.Errorf("%w", errMetadataSource)
	errMetadataMatch     = errors.New("selected metadata XML is missing or ambiguous")
	errMetadataNotFound  = fmt.Errorf("%w", errMetadataMatch)
	errSubsystemNotFound = errors.New("Подсистема не найдена в XML-выгрузке. Проверьте name или укажите полный путь, например Подсистема.Продажи.Заказы.")
)

type metadataSummaryMatchError struct{ error }

func (e metadataSummaryMatchError) Error() string {
	return "В XML-выгрузке не удалось однозначно определить объект. Проверьте object_type и name."
}

func (e metadataSummaryMatchError) Unwrap() error { return e.error }

const summaryMaxXML = 8 << 20

type summaryXML struct {
	name            string
	text            string
	children        []*summaryXML
	singletonNames  map[string]bool
	outsideText     bool
	space           string
	xsiType         *string
	predefined      *summarySidecarSource
	exchangeContent *summarySidecarSource
	styleFont       *summaryFontValue
	schedule        *summarySidecarSource
	attrs           []xml.Attr // kept only for the two levels below a JobSchedule root
}

type summaryFontValue struct {
	properties  []MetadataProperty
	unsupported bool
}

type malformedSummaryXML struct{ jobSchedule bool }

func (malformedSummaryXML) Error() string { return "malformed metadata XML" }

func (n *summaryXML) child(name string) *summaryXML {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.name == name {
			return c
		}
	}
	return nil
}
func (n *summaryXML) value(name string) string {
	c := n.child(name)
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.text)
}
func summaryIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r != '_' && !unicode.IsLetter(r) && (i == 0 || !unicode.IsDigit(r)) {
			return false
		}
	}
	return true
}

func summaryRead(ctx context.Context, root dumpReadRoot, rel string) (*summaryXML, MetadataSource, error) {
	source := MetadataSource{Kind: "dump_xml", Path: filepath.ToSlash(rel)}
	// Refuse every symlink, including in-root links: source identities stay unambiguous.
	var selected os.FileInfo
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i := range parts {
		st, err := root.Lstat(filepath.Join(parts[:i+1]...))
		if err != nil {
			return nil, source, errMetadataSource
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return nil, source, errors.New("metadata source symlinks are unsupported")
		}
		if i == len(parts)-1 {
			selected = st
		}
		if i == len(parts)-1 && (!st.Mode().IsRegular() || st.Size() > summaryMaxXML) {
			return nil, source, errors.New("metadata XML must be a bounded regular file")
		}
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|nonblockOpenFlag, 0)
	if errors.Is(err, ErrDumpSourceChanged) {
		return nil, source, err
	}
	if err != nil {
		return nil, source, errMetadataSource
	}
	defer f.Close()
	current, statErr := f.Stat()
	if statErr != nil || !current.Mode().IsRegular() || !os.SameFile(selected, current) {
		return nil, source, errors.New("metadata source changed during read")
	}
	data, err := io.ReadAll(io.LimitReader(f, summaryMaxXML+1))
	if err != nil || len(data) > summaryMaxXML {
		return nil, source, errors.New("metadata XML read limit exceeded")
	}
	hash := sha256.Sum256(data)
	source.SHA256 = hex.EncodeToString(hash[:])
	dec := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	base := &summaryXML{}
	stack := []*summaryXML{base}
	var styleScopes [4][]xml.Attr
	nodes := 0
	outsideText := false
	for {
		if err := ctx.Err(); err != nil {
			return nil, source, err
		}
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, source, malformedSummaryXML{jobSchedule: len(base.children) == 1 && base.children[0].name == "JobSchedule"}
		}
		switch t := tok.(type) {
		case xml.StartElement:
			nodes++
			if len(stack) > 64 || nodes > 50000 {
				return nil, source, errors.New("metadata XML depth or element limit exceeded")
			}
			n := &summaryXML{name: t.Name.Local, space: t.Name.Space}
			if depth := len(stack); depth <= len(styleScopes) {
				styleScopes[depth-1] = t.Attr
				if depth >= 3 && n.name == "Value" && stack[depth-1].name == "Properties" && stack[depth-2].name == "StyleItem" {
					n.styleFont = readSummaryFontValue(styleScopes[:depth])
				}
			}
			if len(stack) == 1 {
				for _, attr := range t.Attr {
					if attr.Name.Space == "http://www.w3.org/2001/XMLSchema-instance" && attr.Name.Local == "type" {
						if n.xsiType != nil && n.name == "PredefinedData" {
							return nil, source, errors.New("duplicate predefined document type")
						}
						value := attr.Value
						n.xsiType = &value
					}
				}
			}
			parent := stack[len(stack)-1]
			if (len(stack) == 2 || len(stack) == 3) && stack[1].name == "JobSchedule" {
				n.attrs = t.Attr
			}
			if parent.name == "Properties" || n.name == "Properties" || n.name == "ChildObjects" {
				if parent.singletonNames == nil {
					parent.singletonNames = map[string]bool{}
				}
				if parent.singletonNames[n.name] {
					return nil, source, errors.New("duplicate metadata property or singleton container")
				}
				parent.singletonNames[n.name] = true
			}
			parent.children = append(parent.children, n)
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) == 1 {
				outsideText = outsideText || strings.Trim(string(t), " \t\r\n") != ""
			} else {
				stack[len(stack)-1].text += string(t)
			}
		case xml.Directive:
			return nil, source, errors.New("metadata XML directives are unsupported")
		}
	}
	if len(base.children) != 1 {
		return nil, source, errors.New("metadata XML must contain one document element")
	}
	var checkChildren func(*summaryXML) error
	checkChildren = func(n *summaryXML) error {
		if n.name == "ChildObjects" {
			seen := map[string]bool{}
			for _, c := range n.children {
				identity := c.child("Properties").value("Name")
				if identity == "" {
					identity = strings.TrimSpace(c.text)
				}
				key := c.name + "." + identity
				if seen[key] {
					return errors.New("duplicate declared child identity")
				}
				seen[key] = true
			}
		}
		for _, c := range n.children {
			if err := checkChildren(c); err != nil {
				return err
			}
		}
		return nil
	}
	if err := checkChildren(base.children[0]); err != nil {
		return nil, source, err
	}
	base.children[0].outsideText = outsideText
	return base.children[0], source, nil
}
func readSummaryFontValue(scopes [][]xml.Attr) *summaryFontValue {
	const xsiNamespace = "http://www.w3.org/2001/XMLSchema-instance"
	const uiNamespace = "http://v8.1c.ru/8.1/data/ui"
	attributes := scopes[len(scopes)-1]
	typeIndex := slices.IndexFunc(attributes, func(attr xml.Attr) bool {
		return attr.Name == (xml.Name{Space: xsiNamespace, Local: "type"})
	})
	if typeIndex < 0 {
		return nil
	}
	prefix, local, qualified := strings.Cut(attributes[typeIndex].Value, ":")
	if !qualified {
		prefix, local = "", prefix
	}
	// The XML decoder resolves attribute names but leaves QName attribute values as text.
	declaration := xml.Name{Space: "xmlns", Local: prefix}
	if prefix == "" {
		declaration = xml.Name{Local: "xmlns"}
	}
	if local != "Font" || summaryStyleNamespace(scopes, declaration) != uiNamespace {
		return nil
	}
	font := &summaryFontValue{}
	for i, attr := range attributes {
		if i == typeIndex || attr.Name.Space == "xmlns" || attr.Name == (xml.Name{Local: "xmlns"}) {
			continue
		}
		if attr.Name.Space == "" && (attr.Name.Local == "faceName" || attr.Name.Local == "height" || attr.Name.Local == "bold") {
			font.properties = append(font.properties, MetadataProperty{"Value." + attr.Name.Local, attr.Value})
		} else {
			font.unsupported = true
		}
	}
	return font
}

func summaryStyleNamespace(scopes [][]xml.Attr, declaration xml.Name) string {
	for i := len(scopes) - 1; i >= 0; i-- {
		for _, attr := range scopes[i] {
			if attr.Name == declaration {
				return attr.Value
			}
		}
	}
	return ""
}

func summaryObject(n *summaryXML, kind string) (*summaryXML, error) {
	if n.name == "MetaDataObject" {
		if len(n.children) != 1 {
			return nil, errors.New("ambiguous metadata XML identity")
		}
		n = n.children[0]
	}
	if n.name != kind {
		return nil, errors.New("unsupported metadata XML document kind")
	}
	props := 0
	for _, c := range n.children {
		if c.name == "Properties" {
			props++
		}
	}
	if props != 1 || n.child("Properties").value("Name") == "" {
		return nil, errors.New("metadata XML requires one declared identity")
	}
	seen := map[string]bool{}
	for _, p := range n.child("Properties").children {
		if seen[p.name] {
			return nil, errors.New("duplicate metadata property")
		}
		seen[p.name] = true
	}
	return n, nil
}

var errMetadataSourceAmbiguous = errors.New("metadata source root is missing or ambiguous; select one configuration or extension directory")

func summarySourcePrefix(root *os.Root) (string, error) {
	if _, err := root.Lstat("Configuration.xml"); err == nil {
		return "", nil
	}
	// Existing layout resolver owns extension recognition, including wrapped extensions.
	layout := detectExtensionLayoutMode(root.Name(), root)
	candidates := make([]string, 0, len(layout.byDir)+len(layout.byPrefix))
	for p := range layout.byDir {
		candidates = append(candidates, p)
	}
	for p := range layout.byPrefix {
		candidates = append(candidates, p)
	}
	// An ordinary configuration may sit immediately beneath a declared wrapper.
	entries, err := readDirInRoot(root, ".")
	if err != nil {
		return "", errMetadataSource
	}
	for _, entry := range entries {
		if entry.IsDir() {
			p := filepath.Join(entry.Name(), "Configuration.xml")
			if st, e := root.Lstat(p); e == nil && st.Mode().IsRegular() {
				candidates = append(candidates, entry.Name())
			}
		}
	}
	sort.Strings(candidates)
	candidates = uniqueSummary(candidates)
	if len(candidates) == 0 {
		return "", errMetadataSource
	}
	if len(candidates) > 1 {
		return "", errMetadataSourceAmbiguous
	}
	return candidates[0], nil
}
func uniqueSummary(v []string) []string {
	out := v[:0]
	for _, s := range v {
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}

// summaryKind is one metadata kind an object summary is read for: the name of
// its element in the dump XML, which is the name Configuration.xml lists its
// objects under (a key of object_counts), and its dump directory.
type summaryKind struct {
	element string
	folder  string
}

// summaryKinds maps the lowercase Russian singular of a kind, the name
// categoryKind resolves every spelling of it to, to that kind. It holds every
// kind dumpDirNames knows and is populated at the end of init in
// metadata_types.go.
var summaryKinds map[string]summaryKind

// summaryKindOf returns the kind objectType names, in any spelling categoryKind
// recognises, and the Russian singular in any case too, as the object_type of
// analyze_subsystems takes it. A search_code category keeps that one spelling
// case-sensitive for its literal fallback; a summary has none.
func summaryKindOf(objectType string) (summaryKind, bool) {
	ru, _ := categoryKind(objectType)
	kind, ok := summaryKinds[strings.ToLower(ru)]
	return kind, ok
}

// IsMetadataObjectKind reports whether the dump's kind dictionary names an object.
func IsMetadataObjectKind(name string) bool {
	_, ok := summaryKindOf(name)
	return ok
}

// QualifiedMetadataName strips one known kind from a technical name.
// Subsystem paths and names without a single identifier after the dot are left intact.
func QualifiedMetadataName(objectType, name, argument string) (string, error) {
	if objectType == "" {
		return name, nil
	}
	_, short, err := ResolveQualifiedMetadataName(objectType, name, argument)
	return short, err
}

// ResolveQualifiedMetadataName also infers the kind if objectType is omitted.
func ResolveQualifiedMetadataName(objectType, name, argument string) (string, string, error) {
	prefix, short, qualified := strings.Cut(NFC(name), ".")
	if !qualified || prefix != strings.TrimSpace(prefix) || !summaryIdentifier(short) {
		return objectType, name, nil
	}
	prefixKind, prefixKnown := summaryKindOf(prefix)
	if !prefixKnown {
		return objectType, name, nil
	}
	if objectType == "" && prefixKind.element != "Subsystem" {
		return prefixKind.element, short, nil
	}
	kind, known := summaryKindOf(objectType)
	if !known || kind.element == "Subsystem" {
		return objectType, name, nil
	}
	if kind != prefixKind {
		return objectType, name, fmt.Errorf("Вид объекта в %s не совпадает с object_type. Проверьте вид или укажите техническое имя без префикса", argument)
	}
	return objectType, short, nil
}

// ReadMetadataSummary reads only declared XML through a confined root; no index or live client is used.
func ReadMetadataSummary(ctx context.Context, dir string, sel MetadataSelection) (MetadataSummary, error) {
	result, err := prepareMetadataSummary(ctx, sel)
	if err != nil {
		return result, err
	}
	if dir == "" {
		return result, errMetadataSource
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return result, errMetadataSource
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return result, errMetadataSource
	}
	defer root.Close()
	prefix, err := summarySourcePrefix(root)
	if err != nil {
		return result, err
	}
	if prefix == "" {
		return readMetadataSummary(ctx, root, result, false)
	}
	var before os.FileInfo
	parts := strings.Split(filepath.ToSlash(prefix), "/")
	for i := range parts {
		before, err = root.Lstat(filepath.Join(parts[:i+1]...))
		if err != nil || !before.IsDir() {
			return result, errMetadataSource
		}
	}
	selected, err := root.OpenRoot(prefix)
	if err != nil {
		return result, errMetadataSource
	}
	defer selected.Close()
	if after, err := selected.Stat("."); err != nil || !os.SameFile(before, after) {
		return result, ErrDumpSourceChanged
	}
	result, err = readMetadataSummary(ctx, selected, result, false)
	for i := range result.Sources {
		result.Sources[i].Path = filepath.ToSlash(filepath.Join(prefix, result.Sources[i].Path))
	}
	return result, err
}

// ReadMetadataSummaryAtRoot reads the exact configuration at the borrowed root.
// It never searches another directory or closes the supplied root. Returned
// sources are relative to that configuration.
func ReadMetadataSummaryAtRoot(ctx context.Context, root *os.Root, sel MetadataSelection, read *ReadObservation) (MetadataSummary, error) {
	result, err := prepareMetadataSummary(ctx, sel)
	if err != nil {
		return result, err
	}
	return readMetadataSummary(ctx, withReadObservation(root, read), result, true)
}

func prepareMetadataSummary(ctx context.Context, sel MetadataSelection) (MetadataSummary, error) {
	// Technical names in the dump use composed Unicode.
	sel.Name = NFC(sel.Name)
	result := MetadataSummary{Selection: sel, Sources: []MetadataSource{}}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := validateSubsystemContentSelection(sel); err != nil {
		return result, err
	}
	if err := validateExchangeContentSelection(sel); err != nil {
		return result, err
	}
	if err := validatePredefinedSelection(sel); err != nil {
		return result, err
	}
	if err := validateCommonContentSelection(sel); err != nil {
		return result, err
	}
	return result, nil
}

func readMetadataSummary(ctx context.Context, root dumpReadRoot, result MetadataSummary, selected bool) (MetadataSummary, error) {
	summary, err := readMetadataSummarySelection(ctx, root, result, selected)
	if len(summary.Warnings) > 1 {
		seen := make(map[string]bool, len(summary.Warnings))
		warnings := summary.Warnings[:0]
		for _, warning := range summary.Warnings {
			if !seen[warning] {
				warnings = append(warnings, warning)
				seen[warning] = true
			}
		}
		summary.Warnings = warnings
	}
	return summary, err
}

func readMetadataSummarySelection(ctx context.Context, root dumpReadRoot, result MetadataSummary, selected bool) (MetadataSummary, error) {
	sel := result.Selection
	conf, source, err := readConfigurationXML(ctx, root, "Configuration.xml", selected)
	if err != nil {
		return result, err
	}
	var extensionWarning string
	if names := unaccountedExtensionNamesInRoot(root); len(names) != 0 {
		extensionWarning = UnaccountedExtensionsWarning(names)
		result.Warnings = append(result.Warnings, extensionWarning)
	}
	if sel.Kind == "" || sel.Kind == "configuration" {
		result.Selection.Kind = "configuration"
		result.Sources = append(result.Sources, source)
		props := conf.child("Properties")
		result.Name = props.value("Name")
		result.Version = props.value("Version")
		result.Vendor = props.value("Vendor")
		result.ObjectCounts = map[string]int{}
		seen := map[string]bool{}
		children := conf.child("ChildObjects")
		if children == nil {
			result.Warnings = append(result.Warnings, "configuration ChildObjects is missing")
		} else {
			for _, c := range children.children {
				key := c.name + "." + strings.TrimSpace(c.text)
				if seen[key] {
					return result, errors.New("duplicate declared metadata identity")
				}
				seen[key] = true
				result.ObjectCounts[c.name]++
			}
		}
		if result.Version == "" {
			result.Warnings = append(result.Warnings, "configuration Version is unavailable")
		}
		if result.Vendor == "" {
			result.Warnings = append(result.Warnings, "configuration Vendor is unavailable")
		}
		return result, nil
	}
	kind, folder := sel.ObjectType, ""
	if sel.Kind == "subsystem" {
		kind = "Subsystem"
	} else if sel.Kind != "object" {
		return result, errors.New("В kind укажите configuration, object или subsystem.")
	} else if found, ok := summaryKindOf(sel.ObjectType); ok {
		kind, folder = found.element, found.folder
	}
	if kind == "Subsystem" {
		return readSubsystemSummary(ctx, root, sel, result, conf.child("ChildObjects"), extensionWarning)
	}
	if folder == "" {
		switch kind {
		case "ExternalDataProcessor", "ExternalReport":
			return result, fmt.Errorf("Сводка недоступна для внешних объектов вида %s. Для объекта конфигурации укажите в object_type его вид (например, DataProcessor или Report), а в name его техническое имя.", kind)
		}
		return result, errors.New("В object_type укажите поддерживаемый вид объекта, например Catalog, Document или CommonModule. Не для всех видов из object_counts доступна сводка по объекту.")
	}
	name, nameErr := QualifiedMetadataName(sel.ObjectType, sel.Name, "name")
	if nameErr != nil || !summaryIdentifier(name) {
		if nameErr == nil {
			nameErr = errors.New("В name укажите техническое имя объекта, например Товары или Справочник.Товары для object_type=Catalog.")
		}
		return result, summaryObjectSynonymHint(ctx, root, "", folder, kind, sel.Name, conf.child("ChildObjects"), nameErr, "")
	}
	obj, source, err := readSummarySelectedObject(ctx, root, "", folder, kind, name)
	if err != nil {
		if errors.Is(err, errMetadataMatch) {
			err = metadataSummaryMatchError{err}
		}
		if errors.Is(err, errMetadataNotFound) {
			return result, summaryObjectSynonymHint(ctx, root, "", folder, kind, sel.Name, conf.child("ChildObjects"), err, extensionWarning)
		}
		return result, summarySelectionFailure(err, extensionWarning)
	}
	result.Sources = append(result.Sources, source)
	if predefinedType(kind) != "" {
		if err := readSummaryPredefined(ctx, root, folder, kind, source, obj.predefined, sel, &result); err != nil {
			return result, err
		}
	}
	if kind == "ExchangePlan" {
		if err := readSummaryExchangeContent(ctx, root, source, obj.exchangeContent, sel, &result); err != nil {
			return result, err
		}
	}
	if kind == "ScheduledJob" {
		if err := readSummarySchedule(ctx, root, source, obj.schedule, &result); err != nil {
			return result, err
		}
	}
	props := obj.child("Properties")
	result.Name = props.value("Name")
	for _, p := range props.children {
		if p.name == "Name" {
			continue
		}
		if kind == "CommonAttribute" && p.name == "Content" {
			if err := readSummaryCommonContent(ctx, p, sel, &result); err != nil {
				return result, err
			}
			continue
		}
		if font := p.styleFont; font != nil {
			if value := strings.TrimSpace(p.text); value != "" {
				result.Properties = append(result.Properties, MetadataProperty{p.name, value})
			}
			result.Properties = append(result.Properties, font.properties...)
			if font.unsupported || len(p.children) != 0 {
				result.Warnings = append(result.Warnings, "unsupported complex property: "+p.name)
			}
			continue
		}
		if len(p.children) == 0 {
			result.Properties = append(result.Properties, MetadataProperty{p.name, strings.TrimSpace(p.text)})
			continue
		}
		if p.name == "Type" {
			values, unsupported := summaryList(p, "Type", "TypeSet", "NumberQualifiers", "StringQualifiers", "DateQualifiers")
			result.Types = values
			if unsupported || len(values) == 0 {
				result.Warnings = append(result.Warnings, "unsupported complex property: "+p.name)
			}
			continue
		}
		if p.name == "Synonym" {
			appendSummarySynonymProperties(&result, p)
			continue
		}
		itemName := ""
		switch p.name {
		case "RegisterRecords", "BasedOn", "Owners", "RegisteredDocuments", "Content", "Documents", "Use":
			itemName = "Item"
		case "InputByString", "DataLockFields":
			itemName = "Field"
		}
		if itemName != "" {
			otherItem := ""
			if p.name == "Content" {
				otherItem = "Object"
			}
			values, unsupported := summaryList(p, itemName, otherItem)
			if len(values) > 0 {
				if result.ReferenceLists == nil {
					result.ReferenceLists = map[string][]string{}
				}
				result.ReferenceLists[p.name] = values
			}
			if unsupported || len(values) == 0 {
				result.Warnings = append(result.Warnings, "unsupported complex property: "+p.name)
			}
			continue
		}
		if kind == "EventSubscription" && p.name == "Source" || kind == "CommonCommand" && p.name == "CommandParameterType" {
			values, unsupported := summaryList(p, "Type", "TypeSet", "NumberQualifiers", "StringQualifiers", "DateQualifiers")
			if len(values) > 0 {
				if result.TypeProperties == nil {
					result.TypeProperties = map[string][]string{}
				}
				result.TypeProperties[p.name] = values
			}
			if unsupported || len(values) == 0 {
				result.Warnings = append(result.Warnings, "unsupported complex property: "+p.name)
			}
			continue
		}
		if strings.HasSuffix(p.name, "Presentation") || p.name == "Explanation" || p.name == "ToolTip" {
			appendSummaryLocalizedProperty(&result, p)
			continue
		}
		result.Warnings = append(result.Warnings, "unsupported complex property: "+p.name)
	}
	if children := obj.child("ChildObjects"); children != nil {
		seen := map[string]bool{}
		for _, c := range children.children {
			declaredName := c.child("Properties").value("Name")
			name := declaredName
			if name == "" {
				name = strings.TrimSpace(c.text)
			}
			key := c.name + "." + name
			if seen[key] {
				return result, errors.New("duplicate declared child identity")
			}
			seen[key] = true
			switch c.name {
			case "URLTemplate":
				if kind != "HTTPService" {
					result.Warnings = append(result.Warnings, summaryUnsupportedChild(c.name, declaredName))
					continue
				}
				template, warnings := summaryURLTemplate(c)
				result.URLTemplates = append(result.URLTemplates, template)
				result.Warnings = append(result.Warnings, warnings...)
			case "Operation":
				if kind != "WebService" {
					result.Warnings = append(result.Warnings, summaryUnsupportedChild(c.name, declaredName))
					continue
				}
				operation, warnings := summaryOperation(c)
				result.Operations = append(result.Operations, operation)
				result.Warnings = append(result.Warnings, warnings...)
			case "Attribute":
				result.Attributes = append(result.Attributes, summaryAttribute(c, &result.Warnings))
			case "Dimension":
				result.Dimensions = append(result.Dimensions, summaryAttribute(c, &result.Warnings))
			case "Resource":
				result.Resources = append(result.Resources, summaryAttribute(c, &result.Warnings))
			case "AddressingAttribute", "AccountingFlag", "ExtDimensionAccountingFlag", "Column":
				if declaredName == "" {
					result.Warnings = append(result.Warnings, "unsupported child node: "+c.name)
					continue
				}
				switch c.name {
				case "AddressingAttribute":
					attribute := summaryAttribute(c, &result.Warnings)
					attribute.AddressingDimension = c.child("Properties").value("AddressingDimension")
					result.AddressingAttributes = append(result.AddressingAttributes, attribute)
				case "AccountingFlag":
					result.AccountingFlags = append(result.AccountingFlags, summaryAttribute(c, &result.Warnings))
				case "ExtDimensionAccountingFlag":
					result.ExtDimensionAccountingFlags = append(result.ExtDimensionAccountingFlags, summaryAttribute(c, &result.Warnings))
				case "Column":
					column, unsupported := summaryColumn(c)
					result.Columns = append(result.Columns, column)
					if unsupported {
						result.Warnings = append(result.Warnings, "unsupported Column property: References")
					}
				}
			case "EnumValue":
				result.Values = append(result.Values, MetadataEnumValue{Name: name, Synonym: summarySynonym(c.child("Properties"))})
			case "TabularSection":
				part := MetadataTablePart{Name: name, Attributes: []MetadataAttribute{}, Synonym: summarySynonym(c.child("Properties"))}
				if cs := c.child("ChildObjects"); cs != nil {
					for _, a := range cs.children {
						if a.name == "Attribute" {
							part.Attributes = append(part.Attributes, summaryAttribute(a, &result.Warnings))
						}
					}
				}
				result.TableParts = append(result.TableParts, part)
			case "Subsystem":
				result.Children = append(result.Children, strings.TrimSpace(c.text))
			case "Form", "Template", "Recalculation":
				if len(c.children) != 0 || name == "" {
					result.Warnings = append(result.Warnings, summaryUnsupportedChild(c.name, declaredName))
					continue
				}
				switch c.name {
				case "Form":
					result.Forms = append(result.Forms, name)
				case "Template":
					result.Templates = append(result.Templates, name)
				case "Recalculation":
					result.Recalculations = append(result.Recalculations, name)
				}
			case "Command":
				if declaredName == "" {
					result.Warnings = append(result.Warnings, "unsupported child node: "+c.name)
				} else {
					result.Commands = append(result.Commands, name)
				}
			default:
				result.Warnings = append(result.Warnings, summaryUnsupportedChild(c.name, declaredName))
			}
		}
	}
	return result, nil
}

// ReadConfigurationObjectsAtRoot reads the declared top-level XML object names
// from the exact selected configuration and requires a complete ChildObjects section.
func ReadConfigurationObjectsAtRoot(ctx context.Context, root *os.Root, read *ReadObservation) (map[string][]string, error) {
	conf, _, err := readConfigurationXML(ctx, withReadObservation(root, read), "Configuration.xml", true)
	if err != nil {
		return nil, err
	}
	objects := make(map[string][]string)
	children := conf.child("ChildObjects")
	if children == nil || strings.TrimSpace(children.text) != "" {
		return nil, errors.New("configuration XML requires a declared ChildObjects section")
	}
	for _, child := range children.children {
		name := NFC(strings.TrimSpace(child.text))
		if len(child.children) != 0 || !summaryIdentifier(name) {
			return nil, errors.New("unsupported configuration child declaration")
		}
		objects[child.name] = append(objects[child.name], name)
	}
	return objects, nil
}

func readConfigurationXML(ctx context.Context, root dumpReadRoot, path string, selected bool) (*summaryXML, MetadataSource, error) {
	conf, source, err := summaryRead(ctx, root, path)
	if err != nil {
		return nil, source, err
	}
	if selected && conf.outsideText {
		return nil, source, errors.New("non-whitespace text outside the configuration XML root")
	}
	conf, err = summaryObject(conf, "Configuration")
	return conf, source, err
}

func summarySelectionFailure(cause error, extensionWarning string) error {
	if extensionWarning != "" && (errors.Is(cause, errMetadataMatch) || errors.Is(cause, errSubsystemNotFound)) {
		if strings.HasSuffix(cause.Error(), ".") {
			return fmt.Errorf("%w %s", cause, extensionWarning)
		}
		return fmt.Errorf("%w. %s", cause, extensionWarning)
	}
	return cause
}

func summaryList(n *summaryXML, itemName, otherItem string, qualifiers ...string) ([]string, bool) {
	var values []string
	unsupported := strings.TrimSpace(n.text) != ""
	for _, item := range n.children {
		if slices.Contains(qualifiers, item.name) {
			if !summaryQualifierKnown(item) {
				unsupported = true
			}
			continue
		}
		value := strings.TrimSpace(item.text)
		if (item.name == itemName || otherItem != "" && item.name == otherItem) && len(item.children) == 0 && value != "" {
			values = append(values, value)
		} else {
			unsupported = true
		}
	}
	return values, unsupported
}
func summaryQualifierKnown(n *summaryXML) bool {
	var fields []string
	switch n.name {
	case "NumberQualifiers":
		fields = []string{"Digits", "FractionDigits", "AllowedSign"}
	case "StringQualifiers":
		fields = []string{"Length", "AllowedLength"}
	case "DateQualifiers":
		fields = []string{"DateFractions"}
	default:
		return false
	}
	if strings.TrimSpace(n.text) != "" {
		return false
	}
	for _, field := range n.children {
		if !slices.Contains(fields, field.name) || len(field.children) != 0 {
			return false
		}
	}
	return true
}
func summaryUnsupportedChild(kind, name string) string {
	if name != "" {
		return "unsupported child node: " + kind + ": " + name
	}
	return "unsupported child node: " + kind
}

func appendSummarySynonymProperties(result *MetadataSummary, property *summaryXML) {
	for _, item := range property.children {
		if item.name == "item" {
			result.Properties = append(result.Properties, MetadataProperty{"Synonym." + item.value("lang"), item.value("content")})
		}
	}
}

func appendSummaryLocalizedProperty(result *MetadataSummary, property *summaryXML) {
	found := false
	unsupported := strings.TrimSpace(property.text) != ""
	for _, item := range property.children {
		lang, content := item.child("lang"), item.child("content")
		if item.name != "item" || lang == nil || content == nil || len(lang.children) != 0 || len(content.children) != 0 {
			unsupported = true
			continue
		}
		for _, field := range item.children {
			if (field.name != "lang" && field.name != "content") || len(field.children) != 0 {
				unsupported = true
			}
		}
		result.Properties = append(result.Properties, MetadataProperty{property.name + "." + item.value("lang"), item.value("content")})
		found = true
	}
	if unsupported || !found {
		result.Warnings = append(result.Warnings, "unsupported complex property: "+property.name)
	}
}

func summarySynonym(props *summaryXML) string {
	var synonym xmlLocalizedString
	if field := props.child("Synonym"); field != nil {
		for _, item := range field.children {
			if item.name == "item" {
				synonym.Items = append(synonym.Items, xmlLocalizedItem{Lang: item.value("lang"), Content: item.value("content")})
			}
		}
	}
	return synonym.pick()
}

func summaryAttribute(n *summaryXML, warnings *[]string) MetadataAttribute {
	p := n.child("Properties")
	if p != nil {
		for _, property := range p.children {
			if len(property.children) != 0 && property.name != "Name" && property.name != "Type" && property.name != "Synonym" {
				*warnings = append(*warnings, "unsupported complex property: "+property.name)
			}
		}
	}
	return MetadataAttribute{Name: p.value("Name"), Types: summaryTypes(p.child("Type")), Synonym: summarySynonym(p)}
}

// summaryColumn reads a document journal column and the document fields it shows.
// It also reports whether some of its references could not be read.
func summaryColumn(n *summaryXML) (MetadataColumn, bool) {
	p := n.child("Properties")
	column := MetadataColumn{Name: p.value("Name"), References: []string{}, Synonym: summarySynonym(p)}
	references := p.child("References")
	if references == nil {
		return column, false
	}
	values, unsupported := summaryList(references, "Item", "")
	column.References = append(column.References, values...)
	return column, unsupported
}
func summaryTypes(typ *summaryXML) []string {
	types := []string{}
	if typ != nil {
		for _, v := range typ.children {
			if v.name == "Type" || v.name == "TypeSet" {
				types = append(types, strings.TrimSpace(v.text))
			}
		}
	}
	return types
}

// summaryFixedDir keeps the layout's existing lookup semantics and resolves any
// case alias to the real directory entry for the source path.
func summaryFixedDir(root dumpReadRoot, parent, name string, entries []os.DirEntry) (string, error) {
	path := filepath.Join(parent, name)
	for _, entry := range entries {
		if entry.Name() == name {
			return path, nil
		}
	}
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || !info.IsDir() {
		return "", errMetadataSource
	}
	for _, entry := range entries {
		if entry.IsDir() && SameName(entry.Name(), name) {
			actual := filepath.Join(parent, entry.Name())
			if listed, err := root.Lstat(actual); err == nil && os.SameFile(info, listed) {
				return actual, nil
			}
		}
	}
	return "", errMetadataSource
}

func summaryObjectPaths(ctx context.Context, root dumpReadRoot, prefix, folder, kind, name string, readDir func(string) ([]os.DirEntry, error)) (primary, legacy, objectDirs []string, err error) {
	prefix = filepath.Join(prefix, ".")
	layout, err := readDir(prefix)
	if err != nil {
		return nil, nil, nil, errMetadataLayout
	}
	folders := []string{folder}
	if kind != folder {
		folders = append(folders, kind)
	}
	filename := name + ".xml"
	for _, folderName := range folders {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		parent, err := summaryFixedDir(root, prefix, folderName, layout)
		if err != nil {
			return nil, nil, nil, errMetadataLayout
		}
		if parent == "" {
			continue
		}
		entries, err := readDir(parent)
		if err != nil {
			return nil, nil, nil, errMetadataLayout
		}
		for _, entry := range entries {
			if SameName(entry.Name(), filename) {
				primary = append(primary, filepath.Join(parent, entry.Name()))
			}
			if !SameName(entry.Name(), name) {
				continue
			}
			if !entry.IsDir() {
				if entry.Type().IsRegular() {
					continue
				}
				return nil, nil, nil, errMetadataSource
			}
			objectDir := filepath.Join(parent, entry.Name())
			objectDirs = append(objectDirs, objectDir)
			children, err := readDir(objectDir)
			if err != nil {
				return nil, nil, nil, errMetadataSource
			}
			ext, err := summaryFixedDir(root, objectDir, "Ext", children)
			if err != nil {
				return nil, nil, nil, err
			}
			if ext == "" {
				continue
			}
			files, err := readDir(ext)
			if err != nil {
				return nil, nil, nil, errMetadataSource
			}
			for _, file := range files {
				if SameName(file.Name(), filename) {
					legacy = append(legacy, filepath.Join(ext, file.Name()))
				}
			}
		}
	}
	return primary, legacy, objectDirs, nil
}

func readSummarySelectedObject(ctx context.Context, root dumpReadRoot, prefix, folder, kind, name string) (*summaryXML, MetadataSource, error) {
	return readSummarySelectedObjectWithListing(ctx, root, prefix, folder, kind, name, func(dir string) ([]os.DirEntry, error) {
		return readDirInRoot(root, dir)
	})
}

func readSummarySelectedObjectWithListing(ctx context.Context, root dumpReadRoot, prefix, folder, kind, name string, readDir func(string) ([]os.DirEntry, error)) (*summaryXML, MetadataSource, error) {
	primary, legacy, _, err := summaryObjectPaths(ctx, root, prefix, folder, kind, name, readDir)
	if err != nil {
		return nil, MetadataSource{}, err
	}
	return readSummarySelectedObjectPaths(ctx, root, kind, name, primary, legacy)
}

func readSummarySelectedObjectPaths(ctx context.Context, root dumpReadRoot, kind, name string, primary, legacy []string) (*summaryXML, MetadataSource, error) {
	if len(primary) > 1 {
		return nil, MetadataSource{}, errMetadataMatch
	}
	var selected *summaryXML
	var selectedOutsideText bool
	var source MetadataSource
	for i, rel := range append(primary, legacy...) {
		doc, current, err := summaryRead(ctx, root, rel)
		var malformed malformedSummaryXML
		if i > 0 && len(primary) == 1 && selected != nil && kind == "ScheduledJob" &&
			SameName(filepath.Base(rel), "Schedule.xml") &&
			filepath.Dir(filepath.Dir(filepath.Dir(rel))) == filepath.Dir(primary[0]) &&
			SameName(filepath.Base(filepath.Dir(filepath.Dir(rel))), strings.TrimSuffix(filepath.Base(primary[0]), filepath.Ext(primary[0]))) &&
			((doc != nil && doc.name == "JobSchedule") || (errors.As(err, &malformed) && malformed.jobSchedule)) {
			if selectedOutsideText || selected.schedule != nil {
				return nil, MetadataSource{}, errMetadataMatch
			}
			selected.schedule = &summarySidecarSource{doc: doc, source: current}
			continue
		}
		if err != nil {
			return nil, MetadataSource{}, err
		}
		if i > 0 && len(primary) == 1 && doc.name != kind && SameName(filepath.Base(rel), doc.name+".xml") {
			switch doc.name {
			case "Help", "Rights", "Form":
				if selectedOutsideText || doc.outsideText {
					return nil, MetadataSource{}, errors.New("malformed metadata XML")
				}
				continue
			}
		}
		if i > 0 && len(primary) == 1 && selected != nil &&
			SameName(filepath.Base(rel), "Predefined.xml") &&
			filepath.Dir(filepath.Dir(filepath.Dir(rel))) == filepath.Dir(primary[0]) &&
			SameName(filepath.Base(filepath.Dir(filepath.Dir(rel))), strings.TrimSuffix(filepath.Base(primary[0]), filepath.Ext(primary[0]))) &&
			predefinedType(kind) != "" && predefinedRootMatches(doc, kind) {
			if selectedOutsideText || doc.outsideText || selected.predefined != nil {
				return nil, MetadataSource{}, errMetadataMatch
			}
			selected.predefined = &summarySidecarSource{doc: doc, source: current}
			continue
		}
		if i > 0 && len(primary) == 1 && selected != nil && kind == "ExchangePlan" &&
			SameName(filepath.Base(rel), "Content.xml") &&
			filepath.Dir(filepath.Dir(filepath.Dir(rel))) == filepath.Dir(primary[0]) &&
			SameName(filepath.Base(filepath.Dir(filepath.Dir(rel))), strings.TrimSuffix(filepath.Base(primary[0]), filepath.Ext(primary[0]))) &&
			exchangeContentRootMatches(doc) {
			if selectedOutsideText || doc.outsideText || selected.exchangeContent != nil {
				return nil, MetadataSource{}, errMetadataMatch
			}
			selected.exchangeContent = &summarySidecarSource{doc: doc, source: current}
			continue
		}
		object, err := summaryObject(doc, kind)
		if err != nil {
			if (kind == "DataProcessor" || kind == "Report") && !doc.outsideText {
				externalKind := "External" + kind
				external, externalErr := summaryObject(doc, externalKind)
				if externalErr == nil && SameName(external.child("Properties").value("Name"), name) {
					return nil, MetadataSource{}, fmt.Errorf("В XML указан вид %s, запрошен %s. Чтение внешних объектов не поддерживается. Проверьте, что XML-файл соответствует выбранному объекту конфигурации.", externalKind, kind)
				}
			}
			return nil, MetadataSource{}, err
		}
		if !SameName(object.child("Properties").value("Name"), name) {
			return nil, MetadataSource{}, errors.New("selected metadata XML identity does not match its name")
		}
		if selected != nil {
			return nil, MetadataSource{}, errMetadataMatch
		}
		selected, source, selectedOutsideText = object, current, doc.outsideText
	}
	if selected == nil {
		return nil, MetadataSource{}, errMetadataNotFound
	}
	selected.outsideText = selectedOutsideText
	return selected, source, nil
}

// HasMissingSubsystemDeclarations checks the tree against the declarations in
// the selected dump. Roots without Configuration.xml can still declare children.
func HasMissingSubsystemDeclarations(ctx context.Context, dumpDir string, subs []Subsystem) bool {
	if dumpDirIsNonDir(dumpDir) {
		return true
	}
	root, err := os.OpenRoot(dumpDir)
	if err != nil {
		return true
	}
	defer root.Close()

	var declarations *summaryXML
	if _, err := root.Lstat("Configuration.xml"); !errors.Is(err, os.ErrNotExist) {
		conf, _, err := summaryRead(ctx, root, "Configuration.xml")
		if err != nil {
			return true
		}
		conf, err = summaryObject(conf, "Configuration")
		if err != nil {
			return true
		}
		declarations = conf.child("ChildObjects")
	}
	return summarySubsystemTreeMissing(subs, summarySubsystemNames(declarations))
}

func readSubsystemSummary(ctx context.Context, root dumpReadRoot, sel MetadataSelection, result MetadataSummary, declarations *summaryXML, extensionWarning string) (MetadataSummary, error) {
	subs, warnings, err := parseAllSubsystems(ctx, root)
	if err != nil {
		return result, err
	}
	result.Warnings = append(result.Warnings, warnings...)
	type match struct {
		node             Subsystem
		validIdentifiers bool
	}
	var matches []match
	same := func(s Subsystem) bool { return NFC(s.Name) == sel.Name || NFC(s.Path) == sel.Name }
	var walk func([]Subsystem, bool, string)
	walk = func(nodes []Subsystem, validAncestors bool, parentSource string) {
		for _, s := range nodes {
			if s.sourcePath == "" {
				s.sourcePath = parentSource
			}
			name := NFC(s.Name)
			valid := validAncestors && summaryIdentifier(name)
			if same(s) {
				matches = append(matches, match{node: s, validIdentifiers: valid})
			}
			walk(s.Children, valid, s.sourcePath)
		}
	}
	short := summaryIdentifier(sel.Name)
	walk(subs, short, "")
	if len(matches) == 0 && !short {
		same = func(s Subsystem) bool { return SubsystemPathIs(s.Path, sel.Name) }
		walk(subs, short, "")
	}
	incomplete := len(warnings) != 0
	if len(matches) == 0 {
		incomplete = incomplete || summarySubsystemTreeMissing(subs, summarySubsystemNames(declarations))
		if !incomplete {
			same = func(s Subsystem) bool {
				if short {
					return SameName(s.Name, sel.Name)
				}
				return SubsystemPathIsFold(s.Path, sel.Name)
			}
			walk(subs, short, "")
		}
	}
	if len(matches) == 0 {
		for _, warning := range warnings {
			if strings.HasSuffix(warning, ": "+ambiguousSubsystemDirectory) {
				return result, errSubsystemSummarySource
			}
		}
		return result, summarySubsystemSynonymHint(ctx, root, "", subs, warnings, sel.Name, extensionWarning, incomplete)
	}
	if len(matches) > 1 {
		message := "Значению name соответствует несколько подсистем. Сверьте полный путь нужной подсистемы с XML-выгрузкой."
		if short {
			counts := make(map[string]int, len(matches))
			for _, m := range matches {
				if m.validIdentifiers && strings.HasPrefix(m.node.Path, "Подсистема.") {
					counts[NFC(m.node.Path)] = 0
				}
			}
			if len(counts) > 0 {
				// Retrying a full path can match a node outside the initial short-name set.
				var count func([]Subsystem)
				count = func(nodes []Subsystem) {
					for _, s := range nodes {
						path, name := NFC(s.Path), NFC(s.Name)
						if n, ok := counts[path]; ok {
							counts[path] = n + 1
						}
						if n, ok := counts[name]; ok && name != path {
							counts[name] = n + 1
						}
						count(s.Children)
					}
				}
				count(subs)
				var paths []string
				for path, n := range counts {
					if n == 1 {
						paths = append(paths, path)
					}
				}
				if len(paths) > 0 {
					sort.Strings(paths)
					message += " Если подходящий путь есть в списке, передайте его в name.\n" + strings.Join(paths, ", ")
				}
			}
		}
		return result, errors.New(message)
	}
	selected := matches[0].node
	path, identity, err := summarySubsystemSourcePath(root, "", selected, func(dir, _ string) ([]os.DirEntry, error) {
		return readDirInRoot(root, dir)
	})
	if err != nil {
		return result, err
	}
	node, source, err := readSummarySubsystemSource(ctx, root, path, identity[0])
	if err != nil {
		return result, err
	}
	node, err = selectSummarySubsystemNode(node, identity[1:])
	if err != nil {
		return result, err
	}
	result.Name = selected.Name
	for _, property := range node.child("Properties").children {
		switch property.name {
		case "Synonym", "Comment", "Explanation", "IncludeInCommandInterface":
			if len(property.children) == 0 {
				result.Properties = append(result.Properties, MetadataProperty{property.name, strings.TrimSpace(property.text)})
			} else {
				switch property.name {
				case "Synonym":
					appendSummarySynonymProperties(&result, property)
				case "Explanation":
					appendSummaryLocalizedProperty(&result, property)
				default:
					result.Warnings = append(result.Warnings, "unsupported complex property: "+property.name)
				}
			}
		}
	}
	result.Content = selected.Content
	if sel.SubsystemContentOffset != nil || sel.SubsystemContentLimit != nil {
		offset, limit := 0, 50
		if sel.SubsystemContentOffset != nil {
			offset = *sel.SubsystemContentOffset
		}
		if sel.SubsystemContentLimit != nil {
			limit = *sel.SubsystemContentLimit
		}
		total := len(selected.Content)
		start := min(offset, total)
		end := min(start+limit, total)
		result.Content = selected.Content[start:end]
		result.SubsystemContentOffset, result.SubsystemContentLimit, result.SubsystemContentTotal = &offset, &limit, &total
	}
	result.Sources = append(result.Sources, source)
	for _, child := range selected.Children {
		result.Children = append(result.Children, child.Path)
	}
	return result, nil
}

func summarySubsystemSourcePath(root dumpReadRoot, prefix string, selected Subsystem, readDir func(string, string) ([]os.DirEntry, error)) (string, []string, error) {
	names := strings.Split(strings.TrimPrefix(NFC(selected.Path), "Подсистема."), ".")
	for _, n := range names {
		if !summaryIdentifier(n) {
			return "", nil, errors.New("unsupported subsystem identity")
		}
	}
	if names[len(names)-1] != NFC(selected.Name) {
		return "", nil, errSubsystemSummaryIdentity
	}
	hierarchicalParts := []string{"Subsystems"}
	for _, name := range names[:len(names)-1] {
		hierarchicalParts = append(hierarchicalParts, name, "Subsystems")
	}
	hierarchicalParts = append(hierarchicalParts, names[len(names)-1]+".xml")
	hierarchical, err := summarySubsystemPath(root, prefix, readDir, hierarchicalParts...)
	if err != nil {
		return "", nil, err
	}
	legacy, err := summarySubsystemPath(root, prefix, readDir, "Subsystems", names[0], "Ext", "Subsystem.xml")
	if err != nil {
		return "", nil, err
	}
	if (hierarchical == "") == (legacy == "") {
		return "", nil, errSubsystemSummarySource
	}
	path, identity := legacy, names
	if hierarchical != "" {
		path, identity = hierarchical, names[len(names)-1:]
	}
	// The walker may reach a directory through a case alias of its XML filename.
	if walked := filepath.Join(prefix, selected.sourcePath); path != walked {
		if !SameName(path, walked) {
			return "", nil, errSubsystemSummaryIdentity
		}
		parts := strings.Split(filepath.ToSlash(NFC(selected.sourcePath)), "/")
		walkedPath, err := summarySubsystemPath(root, prefix, readDir, parts...)
		if err != nil {
			return "", nil, err
		}
		if path != walkedPath {
			return "", nil, errSubsystemSummaryIdentity
		}
	}
	return path, identity, nil
}

func readSummarySubsystemSource(ctx context.Context, root dumpReadRoot, path, expected string) (*summaryXML, MetadataSource, error) {
	obj, source, err := summaryRead(ctx, root, path)
	if err != nil {
		return nil, MetadataSource{}, err
	}
	obj, err = summaryObject(obj, "Subsystem")
	if err != nil {
		return nil, MetadataSource{}, err
	}
	if NFC(obj.child("Properties").value("Name")) != expected {
		return nil, MetadataSource{}, errSubsystemSummaryIdentity
	}
	return obj, source, nil
}

func selectSummarySubsystemNode(obj *summaryXML, descendants []string) (*summaryXML, error) {
	for _, name := range descendants {
		children := obj.child("ChildObjects")
		if children == nil {
			return nil, errSubsystemSummaryIdentity
		}
		var selected *summaryXML
		for _, child := range children.children {
			if child.name == "Subsystem" && NFC(child.child("Properties").value("Name")) == name {
				if selected != nil {
					return nil, errSubsystemSummarySource
				}
				selected = child
			}
		}
		if selected == nil {
			return nil, errSubsystemSummaryIdentity
		}
		obj = selected
	}
	return obj, nil
}

var errSubsystemSummarySource = errors.New("selected subsystem source is missing or ambiguous")
var errSubsystemSummaryIdentity = errors.New("subsystem source identity does not match selection")

// Resolve the real spelling of every component, without arbitrarily choosing an NFC alias.
func summarySubsystemPath(root dumpReadRoot, parent string, readDir func(string, string) ([]os.DirEntry, error), parts ...string) (string, error) {
	parent = filepath.Join(parent, ".")
	for i, part := range parts {
		entries, err := readDir(parent, part)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, errNotDirectory) {
				return "", nil
			}
			return "", errSubsystemSummarySource
		}
		var found os.DirEntry
		for _, entry := range entries {
			if NFC(entry.Name()) != part {
				continue
			}
			if found != nil {
				return "", errSubsystemSummarySource
			}
			found = entry
		}
		if found == nil {
			// A case alias is accepted only when the filesystem resolves the old literal lookup.
			info, err := root.Lstat(filepath.Join(parent, part))
			if err != nil {
				return "", nil
			}
			for _, entry := range entries {
				if !SameName(entry.Name(), part) {
					continue
				}
				if listed, err := root.Lstat(filepath.Join(parent, entry.Name())); err == nil && os.SameFile(info, listed) {
					found = entry
					break
				}
			}
		}
		if found == nil || i < len(parts)-1 && !found.IsDir() {
			return "", nil
		}
		parent = filepath.Join(parent, found.Name())
	}
	return parent, nil
}
