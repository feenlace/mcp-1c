package dump

import (
	"path"
	"path/filepath"
	"slices"
	"sort"
)

// PathEntry represents a single BSL module with its decomposed path components.
type PathEntry struct {
	DocID      string // e.g. "Документ.РеализацияТоваров.МодульОбъекта"
	Namespace  string // "ext" for a module belonging to an extension, else ""
	Category   string // e.g. "Документ"
	ObjectName string // e.g. "РеализацияТоваров"
	ModuleType string // effective module type or literal name

	// kind and moduleType are what the entry IS: the kind its category names
	// (categoryKind) and the module type of its module. A dump module is typed by
	// its file (fileModuleType), a runtime one without a file by its key. An entry
	// whose slots its caller supplied (AddEntryWithMeta) is of no kind and no
	// type: its values are names, whatever they spell.
	kind       string
	moduleType string
	rawModule  string // keyword stored in the Bleve v12 document
}

// PathIndex provides fast in-memory lookups over decomposed BSL module paths.
// It indexes modules by namespace, category, object name, and module type for
// instant filtering without filesystem walks or Bleve queries.
type PathIndex struct {
	entries     []PathEntry
	byNamespace map[string][]int // namespace -> indices into entries
	byCategory  map[string][]int // category -> indices into entries
	byModule    map[string][]int // literal module name -> indices into entries
	byRawModule map[string][]int // rawModule -> indices into entries
	byKind      map[string][]int // PathEntry.kind -> indices into entries
	byType      map[string][]int // PathEntry.moduleType -> indices into entries
	byObject    map[string][]int // objectName -> indices into entries
	docIDSet    map[string]int   // docID -> index in entries (for fast membership checks)
}

// NewPathIndex builds a PathIndex from a slice of docIDs (human-readable module names).
// Each docID is expected to have the form "Category.ObjectName.ModuleType" (or longer
// for form modules like "Category.Object.Форма.FormName.ModuleType").
func NewPathIndex(names []string) *PathIndex {
	return NewPathIndexWithFiles(names, nil)
}

// NewPathIndexWithFiles is NewPathIndex for the modules of a dump: files maps a
// docID to the file it was read from, and an entry with a file is typed by that
// file (fileModuleType). The keys are not changed.
func NewPathIndexWithFiles(names []string, files map[string]string) *PathIndex {
	pi := &PathIndex{
		entries:     make([]PathEntry, 0, len(names)),
		byNamespace: make(map[string][]int, 2),
		byCategory:  make(map[string][]int, 32),
		byModule:    make(map[string][]int, 16),
		byRawModule: make(map[string][]int, 16),
		byKind:      make(map[string][]int, 32),
		byType:      make(map[string][]int, 8),
		byObject:    make(map[string][]int, len(names)/3),
		docIDSet:    make(map[string]int, len(names)),
	}

	for _, name := range names {
		pi.setEntry(derivedEntry(name, files[name]))
	}

	return pi
}

// Filter returns all entries matching the given filters.
// Empty string means no filtering on that field.
func (pi *PathIndex) Filter(category, objectName, moduleType string) []PathEntry {
	if pi == nil || len(pi.entries) == 0 {
		return nil
	}

	// Defensive: normalise lookup args to NFC so an NFD-supplied filter matches
	// NFC keys built from docID parts and literal module names.
	// No-op on already-NFC input.
	category = NFC(category)
	objectName = NFC(objectName)
	moduleType = NFC(moduleType)

	// If no filters, return all non-deleted entries.
	if category == "" && objectName == "" && moduleType == "" {
		result := make([]PathEntry, 0, len(pi.entries))
		for _, e := range pi.entries {
			if e.DocID != "" {
				result = append(result, e)
			}
		}
		return result
	}

	// Start with the smallest candidate set for efficiency.
	var candidates []int
	initialized := false

	if category != "" {
		idxs := pi.categoryIdxs(category)
		if len(idxs) == 0 {
			return nil
		}
		candidates = idxs
		initialized = true
	}

	if objectName != "" {
		idxs, ok := pi.byObject[objectName]
		if !ok {
			return nil
		}
		if !initialized {
			candidates = idxs
			initialized = true
		} else {
			candidates = intersect(candidates, idxs)
			if len(candidates) == 0 {
				return nil
			}
		}
	}

	if moduleType != "" {
		idxs := pi.moduleIdxs(moduleType)
		if len(idxs) == 0 {
			return nil
		}
		if !initialized {
			candidates = idxs
		} else {
			candidates = intersect(candidates, idxs)
			if len(candidates) == 0 {
				return nil
			}
		}
	}

	result := make([]PathEntry, len(candidates))
	for i, idx := range candidates {
		result[i] = pi.entries[idx]
	}
	return result
}

// FilterDocIDs returns just the docIDs matching the given category/module filters,
// across BOTH namespaces. It is the namespace-agnostic form of FilterDocIDsIn.
func (pi *PathIndex) FilterDocIDs(category, moduleType string) []string {
	return pi.FilterDocIDsIn("", category, moduleType)
}

// FilterDocIDsIn returns just the docIDs matching the given filters.
// This is more efficient than Filter when only IDs are needed.
//
// An empty namespace means BOTH namespaces, not «the base configuration». A
// module's namespace is a slot it either fills or does not, and there is no way to
// ask for «only the modules with no namespace» here — that question has never been
// asked and inventing an answer for it would put a third meaning on the empty
// string, which already means «no filter» for the other two.
func (pi *PathIndex) FilterDocIDsIn(namespace, category, moduleType string) []string {
	if pi == nil || len(pi.entries) == 0 {
		return nil
	}

	if namespace == "" && category == "" && moduleType == "" {
		result := make([]string, 0, len(pi.entries))
		for i := range pi.entries {
			if pi.entries[i].DocID != "" {
				result = append(result, pi.entries[i].DocID)
			}
		}
		return result
	}

	var candidates []int
	initialized := false

	if namespace != "" {
		idxs, ok := pi.byNamespace[namespace]
		if !ok {
			return nil
		}
		candidates = idxs
		initialized = true
	}

	if category != "" {
		idxs := pi.categoryIdxs(category)
		if len(idxs) == 0 {
			return nil
		}
		if !initialized {
			candidates = idxs
			initialized = true
		} else {
			candidates = intersect(candidates, idxs)
			if len(candidates) == 0 {
				return nil
			}
		}
	}

	if moduleType != "" {
		idxs := pi.moduleIdxs(moduleType)
		if len(idxs) == 0 {
			return nil
		}
		if !initialized {
			candidates = idxs
		} else {
			candidates = intersect(candidates, idxs)
		}
	}

	result := make([]string, len(candidates))
	for i, idx := range candidates {
		result[i] = pi.entries[idx].DocID
	}
	return result
}

// Categories returns all unique category names, sorted alphabetically.
func (pi *PathIndex) Categories() []string {
	if pi == nil {
		return nil
	}
	cats := make([]string, 0, len(pi.byCategory))
	for cat := range pi.byCategory {
		cats = append(cats, cat)
	}
	sort.Strings(cats)
	return cats
}

// categoryIdxs returns the entries a category filter selects, ascending: every
// entry whose category is the filter exactly as given, and, when the filter
// names a kind (categoryKind), every entry that is of that kind. An entry of a
// kind whose category is the filter as given is of the kind the filter names,
// so the first half adds only entries of no kind. That is the ONE
// rule every category filter goes through. A kind is so selected under each
// spelling a dump stores it with (the Russian name of the current layout, the
// directory name an older layout keeps as given, "Document", in any case) by
// each spelling a caller may type, and a value that names no kind, or a name a
// caller stored in the slot (AddEntryWithMeta), only by its own spelling.
func (pi *PathIndex) categoryIdxs(filter string) []int {
	idxs := pi.byCategory[NFC(filter)]
	if kind, ok := categoryKind(filter); ok {
		idxs = unionIdxs(idxs, pi.byKind[kind])
	}
	return idxs
}

// moduleIdxs is categoryIdxs for the module type slot: the entries of no type
// stored under the filter exactly as given, and the entries whose file holds a
// module type the filter names (moduleTypesOf). So objectmodule.bsl is selected
// by "МодульОбъекта" and "objectmodule", and module.bsl by "МодульФормы" in a
// form and by "Модуль" in a common module, never the other way round; a handler
// a caller named МодульОбъекта is selected by "МодульОбъекта" as entered and not
// by "objectmodule".
func (pi *PathIndex) moduleIdxs(filter string) []int {
	idxs := pi.byModule[NFC(filter)]
	for _, moduleType := range moduleTypesOf(filter) {
		idxs = unionIdxs(idxs, pi.byType[moduleType])
	}
	return idxs
}

// unionIdxs merges two ascending lists of entry indices into one without
// repeats, ascending, which is the order intersect needs and the order results
// are reported in. Neither input is modified.
func unionIdxs(a, b []int) []int {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	out := make([]int, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case j == len(b) || (i < len(a) && a[i] < b[j]):
			out = append(out, a[i])
			i++
		case i == len(a) || b[j] < a[i]:
			out = append(out, b[j])
			j++
		default:
			out = append(out, a[i])
			i++
			j++
		}
	}
	return out
}

// fullTextFilter returns what the full-text path needs to select the entries
// the two filters select (categoryIdxs, moduleIdxs) by the keyword fields it
// stores: the categories and the module types those entries are stored under,
// sorted, and the docIDs stored under one of those values that a filter does
// not select. An empty filter yields nothing for its slot.
func (pi *PathIndex) fullTextFilter(category, moduleType string) (categories, moduleTypes, others []string) {
	if pi == nil {
		return nil, nil, nil
	}
	if category != "" {
		categories, others = pi.storedUnder(pi.categoryIdxs(category), pi.byCategory, func(e PathEntry) string { return e.Category })
	}
	if moduleType != "" {
		var more []string
		moduleTypes, more = pi.storedUnder(pi.moduleIdxs(moduleType), pi.byRawModule, func(e PathEntry) string { return e.rawModule })
		others = append(others, more...)
	}
	return categories, moduleTypes, others
}

// storedUnder returns the distinct values slot gives the selected entries,
// sorted, and the docIDs byValue holds under those values outside the
// selection.
func (pi *PathIndex) storedUnder(selected []int, byValue map[string][]int, slot func(PathEntry) string) (values, others []string) {
	in := make(map[int]bool, len(selected))
	for _, i := range selected {
		in[i] = true
		if v := slot(pi.entries[i]); !slices.Contains(values, v) {
			values = append(values, v)
		}
	}
	sort.Strings(values)
	for _, v := range values {
		for _, i := range byValue[v] {
			if !in[i] {
				others = append(others, pi.entries[i].DocID)
			}
		}
	}
	return values, others
}

// Objects returns all unique object names within a category, sorted alphabetically.
// If category is empty, returns all object names across all categories.
func (pi *PathIndex) Objects(category string) []string {
	if pi == nil {
		return nil
	}

	seen := make(map[string]struct{})

	if category == "" {
		for obj := range pi.byObject {
			seen[obj] = struct{}{}
		}
	} else {
		idxs := pi.categoryIdxs(category)
		if len(idxs) == 0 {
			return nil
		}
		for _, i := range idxs {
			seen[pi.entries[i].ObjectName] = struct{}{}
		}
	}

	result := make([]string, 0, len(seen))
	for obj := range seen {
		result = append(result, obj)
	}
	sort.Strings(result)
	return result
}

// ModuleTypes returns all unique module types for a given category and object name,
// sorted alphabetically. Empty category/objectName means no filtering on that field.
func (pi *PathIndex) ModuleTypes(category, objectName string) []string {
	if pi == nil {
		return nil
	}

	entries := pi.Filter(category, objectName, "")
	seen := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		if e.ModuleType != "" {
			seen[e.ModuleType] = struct{}{}
		}
	}

	result := make([]string, 0, len(seen))
	for mt := range seen {
		result = append(result, mt)
	}
	sort.Strings(result)
	return result
}

// Count returns the total number of entries in the index.
func (pi *PathIndex) Count() int {
	if pi == nil {
		return 0
	}
	return len(pi.docIDSet)
}

// Contains reports whether the given docID is present in the index.
func (pi *PathIndex) Contains(docID string) bool {
	if pi == nil {
		return false
	}
	// Defensive: normalise to NFC so an NFD docID matches the NFC keys. No-op on
	// already-NFC input.
	_, ok := pi.docIDSet[NFC(docID)]
	return ok
}

// AddEntry adds a new entry to the path index by parsing the docID.
// If the docID already exists, this is a no-op.
func (pi *PathIndex) AddEntry(docID string) {
	pi.AddEntryWithFile(docID, "")
}

// AddEntryWithFile is AddEntry for a module read from file, which types the
// entry (fileModuleType); an empty file types it by its key.
func (pi *PathIndex) AddEntryWithFile(docID, file string) {
	if pi == nil {
		return
	}
	if _, exists := pi.docIDSet[docID]; exists {
		return
	}
	pi.setEntry(derivedEntry(docID, file))
}

// AddEntryWithMeta adds a new entry with explicit category and module type,
// bypassing docID parsing. Used by IndexDocWithMeta where metadata differs
// from what would be derived from the docID.
func (pi *PathIndex) AddEntryWithMeta(docID, category, moduleType string) {
	if pi == nil {
		return
	}
	if _, exists := pi.docIDSet[docID]; exists {
		return
	}

	pi.setEntry(entryWithMeta(docID, category, moduleType))
}

func entryWithMeta(docID, category, moduleType string) PathEntry {
	// The category and the module type are the caller's; the OBJECT NAME and the
	// NAMESPACE are still derived, and they are derived by the same splitter as
	// everywhere else. A fourth private copy of that rule is how the first three
	// came to disagree.
	//
	// The namespace is derived rather than taken from the caller on purpose: it is a
	// property of the KEY, readable from the key alone, and a caller that supplied a
	// namespace contradicting its own docID would make the same module answer the
	// namespace filter differently depending on which entry point built it.
	namespace, _, objectName, _ := splitModuleKey(docID)

	// The caller's values are names, not a kind or a type, whatever they spell:
	// one may be the literal name of an extension (a handler named МодульОбъекта
	// or ObjectModule), and nothing tells it from a type. They are matched as
	// entered.
	return PathEntry{
		DocID:      docID,
		Namespace:  namespace,
		Category:   category,
		ObjectName: objectName,
		ModuleType: moduleType,
		rawModule:  moduleType,
	}
}

// derivedEntry returns the entry of a module whose slots are derived from its
// key, with what it is filled in: the kind its category names, and the module
// type its file holds (fileModuleType), or, without a file, the module type its
// key carries.
func derivedEntry(docID, file string) PathEntry {
	var entry PathEntry
	entry.DocID = docID
	entry.Namespace, entry.Category, entry.ObjectName, entry.rawModule = splitModuleKey(docID)
	entry.ModuleType = entry.rawModule
	if kind, ok := categoryKind(entry.Category); ok {
		entry.kind = kind
	}
	if file != "" {
		base := path.Base(filepath.ToSlash(file))
		entry.moduleType = fileModuleType(docID, entry.Category, base)
		entry.ModuleType = entry.moduleType
		if entry.ModuleType == "" {
			entry.ModuleType = NFC(bslStem(base))
		}
	} else if moduleTypeNames[entry.ModuleType] {
		entry.moduleType = entry.ModuleType
	}
	return entry
}

func (pi *PathIndex) setEntry(entry PathEntry) {
	idx, exists := pi.docIDSet[entry.DocID]
	if exists {
		pi.removeReverseIndexes(pi.entries[idx], idx)
		pi.entries[idx] = entry
	} else {
		idx = len(pi.entries)
		pi.entries = append(pi.entries, entry)
		pi.docIDSet[entry.DocID] = idx
	}
	addPathIndex(pi.byNamespace, entry.Namespace, idx)
	addPathIndex(pi.byCategory, entry.Category, idx)
	addPathIndex(pi.byRawModule, entry.rawModule, idx)
	addPathIndex(pi.byObject, entry.ObjectName, idx)
	addPathIndex(pi.byKind, entry.kind, idx)
	if entry.moduleType == "" {
		addPathIndex(pi.byModule, entry.ModuleType, idx)
	} else {
		addPathIndex(pi.byType, entry.moduleType, idx)
	}
}

// A replacement can rejoin a reverse index before its last slot.
func addPathIndex(index map[string][]int, value string, idx int) {
	if value == "" {
		return
	}
	indices := index[value]
	if len(indices) == 0 || indices[len(indices)-1] < idx {
		index[value] = append(indices, idx)
	} else {
		index[value] = slices.Insert(indices, sort.SearchInts(indices, idx), idx)
	}
}

// RemoveEntry removes an entry from the path index by docID.
// Uses lazy deletion: marks the entry as removed by clearing its DocID.
// The index maps are updated to remove references to the deleted entry.
func (pi *PathIndex) RemoveEntry(docID string) {
	if pi == nil {
		return
	}
	idx, exists := pi.docIDSet[docID]
	if !exists {
		return
	}

	entry := pi.entries[idx]
	delete(pi.docIDSet, docID)

	// Clear the entry (lazy deletion -- slot remains but is empty).
	pi.entries[idx] = PathEntry{}

	pi.removeReverseIndexes(entry, idx)
}

func (pi *PathIndex) removeReverseIndexes(entry PathEntry, idx int) {
	removePathIndex(pi.byNamespace, entry.Namespace, idx)
	removePathIndex(pi.byCategory, entry.Category, idx)
	removePathIndex(pi.byRawModule, entry.rawModule, idx)
	removePathIndex(pi.byObject, entry.ObjectName, idx)
	removePathIndex(pi.byKind, entry.kind, idx)
	if entry.moduleType == "" {
		removePathIndex(pi.byModule, entry.ModuleType, idx)
	} else {
		removePathIndex(pi.byType, entry.moduleType, idx)
	}
}

func removePathIndex(index map[string][]int, value string, idx int) {
	if value == "" {
		return
	}
	indices := index[value]
	pos := sort.SearchInts(indices, idx)
	if len(indices) == 1 {
		delete(index, value)
	} else {
		index[value] = slices.Delete(indices, pos, pos+1)
	}
}

// intersect returns the sorted intersection of two sorted int slices.
// Both inputs must be sorted in ascending order.
func intersect(a, b []int) []int {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}

	// Use set-based intersection for small slices against large ones.
	if len(a) > len(b)*4 {
		return intersectSmallInLarge(b, a)
	}
	if len(b) > len(a)*4 {
		return intersectSmallInLarge(a, b)
	}

	// Merge-based intersection for similarly-sized slices.
	result := make([]int, 0, min(len(a), len(b)))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] < b[j]:
			i++
		case a[i] > b[j]:
			j++
		default:
			result = append(result, a[i])
			i++
			j++
		}
	}
	return result
}

// intersectSmallInLarge finds elements of small that exist in large using binary search.
// large must be sorted.
func intersectSmallInLarge(small, large []int) []int {
	result := make([]int, 0, len(small))
	for _, v := range small {
		idx := sort.SearchInts(large, v)
		if idx < len(large) && large[idx] == v {
			result = append(result, v)
		}
	}
	return result
}
