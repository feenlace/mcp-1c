package dump

import (
	"slices"
	"sort"
)

// PathEntry represents a single BSL module with its decomposed path components.
type PathEntry struct {
	DocID      string // e.g. "Документ.РеализацияТоваров.МодульОбъекта"
	Namespace  string // "ext" for a module belonging to an extension, else ""
	Category   string // e.g. "Документ"
	ObjectName string // e.g. "РеализацияТоваров"
	ModuleType string // e.g. "МодульОбъекта"
}

// PathIndex provides fast in-memory lookups over decomposed BSL module paths.
// It indexes modules by namespace, category, object name, and module type for
// instant filtering without filesystem walks or Bleve queries.
type PathIndex struct {
	entries     []PathEntry
	byNamespace map[string][]int // namespace -> indices into entries
	byCategory  map[string][]int // category -> indices into entries
	byModule    map[string][]int // moduleType -> indices into entries
	byObject    map[string][]int // objectName -> indices into entries
	docIDSet    map[string]int   // docID -> index in entries (for fast membership checks)
}

// NewPathIndex builds a PathIndex from a slice of docIDs (human-readable module names).
// Each docID is expected to have the form "Category.ObjectName.ModuleType" (or longer
// for form modules like "Category.Object.Форма.FormName.ModuleType").
func NewPathIndex(names []string) *PathIndex {
	pi := &PathIndex{
		entries:     make([]PathEntry, 0, len(names)),
		byNamespace: make(map[string][]int, 2),
		byCategory:  make(map[string][]int, 32),
		byModule:    make(map[string][]int, 16),
		byObject:    make(map[string][]int, len(names)/3),
		docIDSet:    make(map[string]int, len(names)),
	}

	for _, name := range names {
		var entry PathEntry
		entry.DocID = name
		entry.Namespace, entry.Category, entry.ObjectName, entry.ModuleType = splitModuleKey(name)

		pi.addEntryInternal(entry)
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
	// the NFC keys (byCategory/byObject/byModule are keyed by NFC docID parts).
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

// sameCategory reports whether a stored category and a category filter name the
// same metadata kind: CategoryNameRu resolves both to one name. That is the ONE
// comparison every category filter goes through, entry by entry, so a kind is
// selected under each spelling a dump stores it with (the Russian name of the
// current layout, the directory name an older layout keeps as given, "Document",
// in any case) by each spelling a caller may type. A value CategoryNameRu does
// not know resolves to itself and so matches its own exact spelling only.
func sameCategory(stored, filter string) bool {
	return CategoryNameRu(stored) == CategoryNameRu(NFC(filter))
}

// sameModuleType is sameCategory for the module type slot: a module whose file
// is not spelled the platform's way (objectmodule.bsl) is stored under that file
// name, and names the same type as "МодульОбъекта". A name can stand for two
// types (moduleTypesOf), so the two sides are the same when they share one.
func sameModuleType(stored, filter string) bool {
	filterTypes := moduleTypesOf(NFC(filter))
	for _, storedType := range moduleTypesOf(stored) {
		if slices.Contains(filterTypes, storedType) {
			return true
		}
	}
	return false
}

// variantsOf returns the keys of byKey that same equates with filter, sorted.
func variantsOf(byKey map[string][]int, same func(stored, filter string) bool, filter string) []string {
	var keys []string
	for key := range byKey {
		if same(key, filter) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// unionIdxs returns the entry indices stored under any of keys, ascending, which
// is the order intersect needs and the order results are reported in. An entry
// sits under exactly one key, so the lists never overlap.
func unionIdxs(byKey map[string][]int, keys []string) []int {
	if len(keys) == 1 {
		return byKey[keys[0]]
	}
	var idxs []int
	for _, key := range keys {
		idxs = append(idxs, byKey[key]...)
	}
	sort.Ints(idxs)
	return idxs
}

// CategoryVariants returns every category the index stores that names the same
// kind as filter (see sameCategory), sorted. The full-text path filters by
// these, so it selects the same modules as the path index does.
func (pi *PathIndex) CategoryVariants(filter string) []string {
	if pi == nil {
		return nil
	}
	return variantsOf(pi.byCategory, sameCategory, filter)
}

// ModuleTypeVariants is CategoryVariants for the module type slot.
func (pi *PathIndex) ModuleTypeVariants(filter string) []string {
	if pi == nil {
		return nil
	}
	return variantsOf(pi.byModule, sameModuleType, filter)
}

// categoryIdxs returns the entries a category filter selects.
func (pi *PathIndex) categoryIdxs(filter string) []int {
	return unionIdxs(pi.byCategory, pi.CategoryVariants(filter))
}

// moduleIdxs returns the entries a module type filter selects.
func (pi *PathIndex) moduleIdxs(filter string) []int {
	return unionIdxs(pi.byModule, pi.ModuleTypeVariants(filter))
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
	return len(pi.entries)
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
	if pi == nil {
		return
	}
	if _, exists := pi.docIDSet[docID]; exists {
		return
	}

	var entry PathEntry
	entry.DocID = docID
	entry.Namespace, entry.Category, entry.ObjectName, entry.ModuleType = splitModuleKey(docID)

	pi.addEntryInternal(entry)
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

	pi.addEntryInternal(PathEntry{
		DocID:      docID,
		Namespace:  namespace,
		Category:   category,
		ObjectName: objectName,
		ModuleType: moduleType,
	})
}

func (pi *PathIndex) addEntryInternal(entry PathEntry) {
	idx := len(pi.entries)
	pi.entries = append(pi.entries, entry)
	pi.docIDSet[entry.DocID] = idx

	if entry.Namespace != "" {
		pi.byNamespace[entry.Namespace] = append(pi.byNamespace[entry.Namespace], idx)
	}
	if entry.Category != "" {
		pi.byCategory[entry.Category] = append(pi.byCategory[entry.Category], idx)
	}
	if entry.ModuleType != "" {
		pi.byModule[entry.ModuleType] = append(pi.byModule[entry.ModuleType], idx)
	}
	if entry.ObjectName != "" {
		pi.byObject[entry.ObjectName] = append(pi.byObject[entry.ObjectName], idx)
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

	// Remove from index maps.
	if entry.Namespace != "" {
		pi.byNamespace[entry.Namespace] = removeInt(pi.byNamespace[entry.Namespace], idx)
		if len(pi.byNamespace[entry.Namespace]) == 0 {
			delete(pi.byNamespace, entry.Namespace)
		}
	}
	if entry.Category != "" {
		pi.byCategory[entry.Category] = removeInt(pi.byCategory[entry.Category], idx)
		if len(pi.byCategory[entry.Category]) == 0 {
			delete(pi.byCategory, entry.Category)
		}
	}
	if entry.ModuleType != "" {
		pi.byModule[entry.ModuleType] = removeInt(pi.byModule[entry.ModuleType], idx)
		if len(pi.byModule[entry.ModuleType]) == 0 {
			delete(pi.byModule, entry.ModuleType)
		}
	}
	if entry.ObjectName != "" {
		pi.byObject[entry.ObjectName] = removeInt(pi.byObject[entry.ObjectName], idx)
		if len(pi.byObject[entry.ObjectName]) == 0 {
			delete(pi.byObject, entry.ObjectName)
		}
	}
}

// removeInt removes the first occurrence of v from a sorted int slice.
func removeInt(s []int, v int) []int {
	for i, x := range s {
		if x == v {
			return append(s[:i], s[i+1:]...)
		}
	}
	return s
}

// intersect returns the sorted intersection of two sorted int slices.
// Both inputs must be sorted in ascending order (which they are, since indices
// are appended in order during NewPathIndex).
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
