package dump

import (
	"slices"
	"strings"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"
	"github.com/blevesearch/bleve/v2/search/query"
)

// Qualified accesses are indexed as complete tokens. The existing member
// postings narrow the joint probe without treating a log mention as code.
type comparisonGroup struct {
	original query.Query
	order    search.SortOrder
}

func (idx *Index) qualifiedGroup(r *smartRankedSearch, original query.Query, order search.SortOrder) (*bleve.SearchResult, error) {
	if r.total > 500 || r.total != r.direct || len(r.coverage) != 2 || len(r.phrase) != 2 || len(r.phrase[1]) != 1 || idx.overlay != nil || len(idx.overlayMeta) != 0 {
		return nil, nil
	}
	action := smartTerm(smartTermsField, r.coverage[0])
	member := smartTerm(smartExactField, smartQualifiedKey(r.phrase[1][0]))
	q := smartQueryWithPostings(original, smartPostingFilter{query: bleve.NewConjunctionQuery(action, member)}, nil, smartGroup{})
	joint, err := idx.searchSmartRequest(q, int(r.total), order)
	if err != nil || len(joint.Hits) == 0 || len(joint.Hits) != int(joint.Total) {
		return nil, err
	}
	r.comparison = &comparisonGroup{original, order}
	return joint, nil
}

// After finding a real comparison, complete only this action group.
// Never treat a partial page or a different index attachment as complete.
func (idx *Index) comparisonRest(r *smartRankedSearch, list []*methodCandidate, sel *SearchSelection) ([]*methodCandidate, error) {
	if len(list) == int(r.total) {
		return list, nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if idx.attachmentNotice != sel.notice {
		return nil, ErrDumpSourceChanged
	}
	ids := make([]string, 0, len(list))
	for _, c := range list {
		ids = append(ids, c.hit.ID)
	}
	q := smartQueryWithPostings(r.comparison.original, smartPostingFilter{query: smartTerm(smartTermsField, r.coverage[0])}, []smartPostingFilter{{query: bleve.NewDocIDQuery(ids)}}, smartGroup{})
	rest, err := idx.searchSmartRequest(q, int(r.total)-len(list), r.comparison.order)
	if err != nil || len(rest.Hits) != int(rest.Total) || len(rest.Hits)+len(list) != int(r.total) {
		return nil, err
	}
	start := len(list)
	for _, hit := range rest.Hits {
		list = append(list, &methodCandidate{hit: hit, class: smartDirect})
	}
	idx.methodRevisions(list[start:])
	return list, nil
}

// A conflicting comparison may still be useful elsewhere. Never discard a
// separate mention or an instruction naming the requested field.
func (words methodConcepts) comparisonEvidence(lines []string, layout *smartMethodIndex) MethodEvidence {
	if layout.incomplete {
		return MethodEvidence{}
	}
	var candidate MethodEvidence
	for i, m := range layout.methods {
		if !layout.separateMethod(i) || layout.uniqueNamedMethod(m.name).nameLine == 0 {
			continue
		}
		e := words.comparisonMethod(lines, m)
		if e.Anchor == 0 {
			continue
		}
		if e.Confirmed {
			return e
		}
		if e.Weak && words.otherHit(lines, e) {
			e.Weak = false
		}
		candidate = e
	}
	return candidate
}

func (words methodConcepts) otherHit(lines []string, m MethodEvidence) bool {
	for i, line := range lines {
		if (i+1 < m.StartLine || i+1 > m.EndLine) && words.text(line) != 0 {
			return true
		}
	}
	return false
}

// A vector decision concerns this interval. A lexical decision must also
// account for every occurrence outside it.
func (words methodConcepts) comparisonMethod(lines []string, m smartMethodRange) MethodEvidence {
	anchor, match := words.returnedComparison(lines, m)
	if anchor == 0 {
		return MethodEvidence{}
	}
	e := MethodEvidence{StartLine: m.start, EndLine: m.end, Anchor: anchor, Name: m.name, Confirmed: match, Concepts: 2, Strength: 2}
	if match {
		if anchor == m.nameLine {
			e.Strength = 3
		}
		return e
	}
	e.Strength, e.Concepts = 0, 1
	for _, line := range lines[m.start-1 : m.end] {
		if words.text(line)&2 != 0 && !words.fieldList(line, lines[m.nameLine-1], m.name, words[1].stem) {
			return e
		}
	}
	e.Weak = true
	return e
}

func (idx *Index) comparisonReferences(w *methodWindow, weak []*methodCandidate) error {
	known := make(map[string][]string)
	for _, c := range w.checks {
		if name := c.evidence.Name; name != "" && declarationOnly(c, name) {
			key := smartTermWord(name)
			known[key] = append(known[key], c.read.id)
		}
	}
	var clauses []query.Query
	probes := map[string]*evidenceQuery{}
	for _, c := range weak {
		key := smartTermWord(c.evidence.Name)
		if !c.drop || !slices.Contains(known[key], c.read.id) {
			c.drop = false
			continue
		}
		if probes[key] == nil {
			probes[key] = referenceExcept(c.evidence.Name, known[key])
			clauses = append(clauses, probes[key])
		}
	}
	if len(clauses) == 0 {
		return nil
	}
	idx.mu.RLock()
	_, err := idx.searchSmartRequest(smartAnyTerm(clauses), 0, nil)
	idx.mu.RUnlock()
	if err != nil {
		return err
	}
	for _, c := range weak {
		if c.drop && probes[smartTermWord(c.evidence.Name)].matched.Load() {
			c.drop = false
		}
	}
	return nil
}

// A list of two fields on the formal operands cannot by itself establish
// a second comparison. Extra action text or an unqualified hint is a veto.
func (words methodConcepts) fieldList(line, header, name, stem string) bool {
	note, ok := strings.CutPrefix(strings.TrimSpace(line), "//")
	if !ok || stem == "" || words.text(note)&1 != 0 || !strings.Contains(note, ",") {
		return false
	}
	params := simpleParameters(header, name)
	if len(params) != 2 {
		return false
	}
	// Require a bare list or an explicit passive log entry. A comparison,
	// instruction, extra field or unresolved expression is not a list.
	note = smartTermWord(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(note), ".")))
	left, right, ok := strings.Cut(note, ",")
	if !ok {
		return false
	}
	prefix, first := "", strings.TrimSpace(left)
	if i := strings.LastIndexByte(first, ' '); i >= 0 {
		prefix, first = first[:i], first[i+1:]
	}
	if prefix != "" {
		head := strings.Fields(prefix)
		if len(head) == 3 && head[0] == "в" && (head[1] == "журнал" || head[1] == "лог" || head[1] == "протокол") {
			head = head[2:]
		}
		if len(head) != 1 || !slices.Contains([]string{"записаны", "сохранены", "выведены", "попадают", "logged", "recorded"}, head[0]) {
			return false
		}
	}
	field := func(text string) int {
		owner, value, ok := strings.Cut(strings.TrimSpace(text), ".")
		if !ok || BSLWordStem(value) != stem {
			return -1
		}
		return slices.Index(params, owner)
	}
	a, b := field(first), field(right)
	return a >= 0 && b >= 0 && a != b
}

func (words methodConcepts) differentComparison(x, y *methodSide, part string) bool {
	a, b := x.comparison, y.comparison
	if !a.Confirmed || !b.Weak || a.Name != x.method.name || b.Name != y.method.name {
		return false
	}
	if part == "" {
		return a.DeclarationOnly && b.DeclarationOnly
	}
	source, lines, left, right, targetName := x.lines, y.lines, x.layout, y.layout, x.method.name
	m := left.uniqueNamedMethod(targetName)
	for n, line := range source {
		if !strings.Contains(smartTermWord(line), part) {
			continue
		}
		if n+1 >= m.start && n+1 <= m.end {
			if !words.fieldList(line, source[m.nameLine-1], targetName, part) {
				return false
			}
		} else if !sharedAccessor(source, left, lines, right, n+1) {
			return false
		}
	}
	return true
}

// A separate identical getter in both sources cannot be a call or hint
// about either comparison. Only accept an unadorned property read.
func sharedAccessor(a []string, left *smartMethodIndex, b []string, right *smartMethodIndex, n int) bool {
	for i, m := range left.methods {
		if m.start > n || m.end < n || m.nameLine != m.start || m.end != m.start+2 || !left.separateMethod(i) {
			continue
		}
		other := right.uniqueNamedMethod(m.name)
		if other.nameLine == 0 || !slices.Equal(a[m.start-1:m.end], b[other.start-1:other.end]) {
			return false
		}
		for _, row := range a[m.start-1 : m.end] {
			if strings.Contains(row, "//") {
				return false
			}
		}
		params := simpleParameters(a[m.nameLine-1], m.name)
		var quote bool
		ts, _, ok := methodTokens(a[m.start], &quote, nil)
		return len(params) == 1 && ok && !quote && len(ts) == 5 && (strings.EqualFold(ts[0].word, "возврат") || strings.EqualFold(ts[0].word, "return")) &&
			smartTermWord(ts[1].word) == params[0] && ts[2].word == "." && ts[3].identifier && ts[4].word == ";"
	}
	return false
}
