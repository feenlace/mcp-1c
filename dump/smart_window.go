package dump

import (
	"context"
	"math/bits"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search"
	"github.com/blevesearch/bleve/v2/search/query"
	index "github.com/blevesearch/bleve_index_api"
)

const methodProbeLimit = 4

type methodCandidate struct {
	implementation           bool
	statementLines           int
	questionLink             questionLink
	adviceLine, adviceAnchor int
	hit                      *search.DocumentMatch
	class                    smartClass
	joint                    bool
	tentative                bool
	plural                   bool
	revision                 uint64
	read                     smartContentRead
	lines                    []string
	evidence                 MethodEvidence
	fieldProof               *fieldProof
	drop                     bool
	call                     methodCall
	visible                  bool
	linked                   bool
	referenced               bool
}

type methodWindow struct {
	paths  *literalPaths
	checks map[string]*methodCandidate
	order  []*methodCandidate
}

// A capped original prefix supplies both fallbacks and replacements. The
// direct intersection carries the original scores even past that prefix.
func (idx *Index) methodCandidates(r *smartRankedSearch, original query.Query, order search.SortOrder) ([]*methodCandidate, error) {
	if len(r.coverage) < 2 || r.total < 2 && len(r.coverage) < 3 || r.groups[smartDirect].Total == 0 {
		return nil, nil
	}
	if literal := r.groups[smartLiteral]; literal != nil && literal.Total != 0 {
		// Literal conflicts need neither a joint query nor promotion.
		direct := r.groups[smartDirect]
		if len(r.phrase) != 2 || literal.Total != 1 || r.total != literal.Total+direct.Total || r.total > methodProbeLimit || idx.overlay != nil || len(idx.overlayMeta) != 0 {
			return nil, nil
		}
		list := []*methodCandidate{{hit: literal.Hits[0], class: smartLiteral, joint: true}}
		for _, hit := range direct.Hits {
			list = append(list, &methodCandidate{hit: hit, class: smartDirect})
		}
		idx.methodRevisions(list)
		return list, nil
	}
	var terms []query.Query
	for _, term := range r.coverage {
		terms = append(terms, smartTerm(smartTermsField, term))
	}
	var excludes []smartPostingFilter
	if g := r.groups[smartDirectDeclaration]; g != nil && g.Total != 0 {
		excludes = []smartPostingFilter{{query: smartTerm(smartTermsField, r.declaration)}}
	}
	joint, err := idx.searchSmartRequest(smartQueryWithPostings(idx.smartFilter(SearchParams{})(original), smartPostingFilter{query: bleve.NewConjunctionQuery(terms...)}, excludes, smartGroup{terms: r.coverage}), len(r.groups[smartDirect].Hits)+methodProbeLimit, order)
	if err != nil {
		return nil, err
	}
	var list []*methodCandidate
	seen := map[string]bool{}
	add := func(class smartClass, g *bleve.SearchResult, strong bool) {
		if g == nil {
			return
		}
		for _, hit := range g.Hits {
			if !seen[hit.ID] {
				list = append(list, &methodCandidate{hit: hit, class: class, joint: strong})
				seen[hit.ID] = true
			}
		}
	}
	add(smartDirectDeclaration, r.groups[smartDirectDeclaration], true)
	if len(terms) == 2 && joint.Total == 0 && r.direct == r.total && len(list) == int(r.total-r.groups[smartDirect].Total) {
		group, err := idx.qualifiedGroup(r, original, order)
		if err != nil {
			return nil, err
		}
		if group != nil {
			add(smartDirect, group, true)
		}
	}
	add(smartOtherDeclaration, r.groups[smartOtherDeclaration], true)
	add(smartDirect, joint, true)
	add(smartSupplemental, &bleve.SearchResult{Hits: r.jointSupplement}, true)
	if len(list) == 0 && len(terms) >= 3 {
		// One bounded query. These hits count only after checking the absent
		// concept in the very same method on the actual source.
		near := bleve.NewDisjunctionQuery(terms...)
		near.SetMin(float64(len(terms) - 1))
		candidates, err := idx.searchSmartRequest(smartQueryWithPostings(idx.smartFilter(SearchParams{})(near), smartPostingFilter{}, []smartPostingFilter{{query: original}}, smartGroup{terms: r.coverage, oneMissing: true}), 2, order)
		if err != nil {
			return nil, err
		}
		add(smartSupplemental, candidates, true)
		for _, c := range list {
			c.tentative = true
		}
	}
	if len(list) == 0 && len(terms) >= 3 && r.total == r.groups[smartDirect].Total && r.total <= methodProbeLimit {
		if r.lookup != nil {
			more, err := idx.lookupGroup(r.lookup, original, order)
			if err != nil {
				return nil, err
			}
			list = more
		} else {
			r.calculation = true
		}
		add(smartDirect, r.groups[smartDirect], false)
	} else {
		r.lookup = nil
	}
	if len(list) == 0 {
		return nil, nil
	}
	if r.comparison == nil {
		add(smartDirect, r.groups[smartDirect], false)
	}
	idx.methodRevisions(list)
	return list, nil
}

// The exact field has no frequency or norm for scoring. Keep the two
// qualified components as a filter and score the usual joint stem postings.
func (idx *Index) lookupGroup(q *lookupRequest, original query.Query, order search.SortOrder) ([]*methodCandidate, error) {
	keys := []string{"s_" + BSLWordStem(q.owner), "s_" + BSLWordStem(q.field)}
	pair := bleve.NewConjunctionQuery(smartTerm(smartTermsField, keys[0]), smartTerm(smartTermsField, keys[1]))
	qualified := bleve.NewConjunctionQuery(smartTerm(smartExactField, smartQualifiedKey(q.owner)), smartTerm(smartExactField, smartQualifiedKey(q.field)))
	var exclude []smartPostingFilter
	if original != nil {
		exclude = []smartPostingFilter{{query: original}}
	}
	probe := smartQueryWithPostings(idx.smartFilter(SearchParams{})(pair), smartPostingFilter{query: qualified}, exclude, smartGroup{terms: keys})
	hits, err := idx.searchSmartRequest(probe, 2, order)
	if err != nil {
		return nil, err
	}
	var list []*methodCandidate
	for _, hit := range hits.Hits {
		list = append(list, &methodCandidate{hit: hit, class: smartSupplemental, joint: true, tentative: true})
	}
	return list, nil
}

func (idx *Index) methodRevisions(list []*methodCandidate) {
	idx.contentMu.RLock()
	for _, c := range list {
		c.revision = idx.contentByName[c.hit.ID].revision
	}
	idx.contentMu.RUnlock()
}

func (idx *Index) readMethodCandidate(c *methodCandidate, w *methodWindow, sel *SearchSelection) error {
	w.checks[c.hit.ID] = c
	read, ok := idx.readContentAt(c.hit.ID, w.paths)
	if !ok {
		return nil
	}
	if read.notice != sel.notice || read.entry.revision != c.revision && (c.revision != 0 || !read.entry.fromFile) {
		return ErrDumpSourceChanged
	}
	text := stripBOM(read.entry.content)
	lines := splitLines(text)
	layout := idx.scanSmartMethods(text, len(lines), read)
	read.entry.methods = layout
	c.read, c.lines = read, lines
	return nil
}

func (p *proseQuery) promoted(id string) bool {
	return p.rare != nil && p.rare.statementLines > 0 && p.rare.read.id == id
}

// Keep every inspected source in w.checks, including suppressed loop hits.
// One index probe vetoes references to any of the candidate's methods.
func (idx *Index) loopHits(list []*methodCandidate, r *smartRankedSearch, words methodConcepts) error {
	tests := make(map[*methodCandidate]*evidenceQuery)
	var clauses []query.Query
	for _, c := range list {
		// Circumstances omitted from the operation are still grounds
		// to retain a hit. For a veto even an unattested stem matters.
		if c.evidence.Anchor != 0 || !disjointQuestion(words, []string{c.read.id, c.read.entry.content}) || !r.prose.syntaxHit(c, true) {
			continue
		}
		var methods []query.Query
		body := MethodBody{lower: smartTermWord(c.read.entry.content), layout: c.read.entry.methods}
		var counts map[string]int
		for i, m := range body.layout.methods {
			if !body.layout.uniqueQuestionMethod(i, &counts) || !body.declarationOnly(m.name) {
				methods = nil
				break
			}
			methods = append(methods, referenceVeto(smartTermWord(m.name), c.read.id))
		}
		if len(methods) > 0 {
			test := &evidenceQuery{Query: smartAnyTerm(methods)}
			clauses = append(clauses, test)
			tests[c] = test
		}
	}
	if len(clauses) == 0 {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if _, err := idx.searchSmartRequest(smartAnyTerm(clauses), 0, nil); err != nil {
		return err
	}
	for c, test := range tests {
		if !test.matched.Load() {
			c.hit = nil
			r.total--
		}
	}
	return nil
}

// The first two joint positions and first weak alternatives are fixed before
// reading. A missing optional body is not replaced by a look farther down.
func (idx *Index) resolveMethods(list []*methodCandidate, r *smartRankedSearch, words methodConcepts, written string, limit int, sel *SearchSelection, paths *literalPaths) (*methodWindow, error) {
	if len(list) == 0 && (r.prose == nil || r.prose.rare == nil) {
		return nil, nil
	}
	w := &methodWindow{paths: paths, checks: make(map[string]*methodCandidate)}
	literal := len(list) > 0 && list[0].class == smartLiteral
	if literal && sel.methods != nil && sel.methods.hybrid {
		if r.total != 2 {
			return nil, nil
		}
		sel.methods.literal = &literalVotePair{written: written}
	}
	probeLimit := methodProbeLimit
	if r.prose != nil && (r.prose.condition != nil || r.prose.moving) {
		probeLimit = len(list)
	}
	var strong, weak []*methodCandidate
	var core uint64
	for i := 0; i < len(list); i++ {
		c := list[i]
		if r.comparison == nil && len(w.checks) == probeLimit {
			break
		}
		if r.comparison == nil && r.prose == nil && c.joint && i >= 2 {
			continue
		}
		if c.call.method == "" && len(w.checks) == methodProbeLimit-1 && list[len(list)-1].call.method != "" {
			continue
		}
		if err := idx.readMethodCandidate(c, w, sel); err != nil {
			return nil, err
		}
		if c.read.id == "" {
			if r.comparison != nil {
				return w, nil
			}
			continue
		}
		lines, layout := c.lines, c.read.entry.methods
		if literal {
			c.evidence = words.literalEvidence(lines, layout, r.coverage)
			if c.joint && c.evidence.Strength != 0 {
				strong = append(strong, c)
			}
			if !c.joint && c.evidence.Weak {
				weak = append(weak, c)
			}
			continue
		}
		if c.call.method != "" {
			called := layout.uniqueNamedMethod(c.call.method)
			if !layout.incomplete && called.start > 0 && c.call.accepts(lines[called.start-1:called.end]) {
				c.linked = true
				c.evidence = MethodEvidence{Name: called.name, StartLine: called.start, EndLine: called.end, Anchor: called.nameLine}
			}
			continue
		}
		if r.comparison != nil {
			c.evidence = words.comparisonEvidence(lines, layout)
			if c.evidence.Confirmed {
				strong = append(strong, c)
			} else if c.evidence.Weak && c.class == smartDirect {
				weak = append(weak, c)
			}
			if i+1 == len(list) && len(strong) > 0 && len(list) < int(r.total) {
				completed, err := idx.comparisonRest(r, list, sel)
				if err != nil || completed == nil {
					return w, err
				}
				list = completed
			}
			continue
		}
		if r.lookup != nil || r.value != nil || r.requested != "" {
			if !layout.incomplete {
				var counts map[string]int
				for j, m := range layout.methods {
					e, key := questionRole(lines, m, r.lookup, r.value, r.requested)
					if len(layout.methods) == 1 {
						c.questionLink = key
						if !e.Confirmed && !e.Weak && c.class == smartDirect {
							e = incidentalQuestion(written, words, lines, m)
						}
						if e.Weak && c.class == smartDirect {
							c.evidence = e
							weak = append(weak, c)
						}
					}
					if e.Confirmed && layout.uniqueQuestionMethod(j, &counts) {
						c.evidence = e
						strong = append(strong, c)
						break
					}
				}
			}
			continue
		}
		if r.calculation && r.fieldRequest != nil {
			c.fieldProof = r.fieldRequest.assess(lines, layout)
			if c.fieldProof == nil && !layout.incomplete && len(layout.methods) == 1 {
				if e := incidentalQuestion(written, words, lines, layout.methods[0]); e.Weak {
					c.evidence = e
					weak = append(weak, c)
				}
			}
			if c.fieldProof != nil {
				c.evidence = c.fieldProof.MethodEvidence
				if c.evidence.Confirmed {
					strong = append(strong, c)
				} else if c.evidence.Weak {
					weak = append(weak, c)
				}
			}
			continue
		}
		if r.calculation && c.class == smartDirect || c.plural {
			if !layout.incomplete {
				for j, m := range layout.methods {
					if !layout.separateMethod(j) || layout.uniqueNamedMethod(m.name).nameLine == 0 {
						continue
					}
					var anchor, count int
					if c.plural {
						if words.pluralSupport(lines, m) {
							anchor, count = m.nameLine, 2
						}
					} else {
						var mask uint64
						anchor, mask = words.calculation(lines, m)
						if anchor != 0 {
							core, count = mask, bits.OnesCount64(mask)
						}
					}
					if anchor != 0 {
						c.evidence = MethodEvidence{StartLine: m.start, EndLine: m.end, Anchor: anchor, Name: m.name, Strength: 2, Concepts: count, Confirmed: true}
						strong = append(strong, c)
						break
					}
				}
			}
			if r.prose == nil {
				continue
			}
		}
		if p := r.prose; p != nil {
			if p.condition != nil || p.moving && c.class == smartDirect {
				continue
			}
			if p.declaration != "" {
				if !layout.incomplete {
					if m := layout.uniqueNamedMethod(p.declaration); m.nameLine != 0 {
						c.evidence = MethodEvidence{StartLine: m.start, EndLine: m.end, Anchor: m.nameLine, Name: m.name}
						if c.class == smartSupplemental {
							c.tentative, c.visible = false, true
							w.order = append(w.order, c)
						}
					}
				}
				continue
			}
			if p.probes != nil && !layout.incomplete {
				b := MethodBody{lines: lines, layout: layout}
				for _, m := range layout.methods {
					if a := p.probeAnchor(&b, m); a != 0 && layout.uniqueNamedMethod(m.name).nameLine == m.nameLine {
						c.evidence = MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Anchor: a, Concepts: len(p.probes)}
						c.implementation = true
						break
					}
				}
			}
			if c.class == smartSupplemental {
				if c.implementation {
					c.statementLines = 1
				} else if len(p.probes) != 2 && !p.moving && !p.boundary {
					c.evidence, c.statementLines = p.words.statement(lines, layout, 0)
				}
				if c.statementLines > 0 {
					c.tentative, c.visible = false, true
					w.order = append(w.order, c)
				}
				continue
			}
			if p.probes != nil {
				continue
			}
			if len(strong) != 0 || i+1 < min(len(list), methodProbeLimit) {
				continue
			}
			// Check the first window only after ruling out stronger evidence.
			// Each member of a fixed continuation stands on its own.
			batch := list
			if i >= methodProbeLimit {
				batch = list[i : i+1]
			}
			for _, d := range batch {
				if d.read.id != "" && p.onlySyntax(d) {
					d.hit = nil // Keep the source for verification, without a vote.
					r.total--
				}
			}
			if i >= methodProbeLimit || len(w.checks) != len(list) {
				continue
			}
			g := r.groups[smartDirect]
			allSyntax := len(list) == methodProbeLimit && r.total+methodProbeLimit == g.Total
			smallTail := allSyntax && p.direct["новый"] && g.Total <= 2*methodProbeLimit && uint64(len(g.Hits)) == g.Total
			if r.total == 0 || smallTail {
				idx.mu.RLock()
				if idx.attachmentNotice != sel.notice {
					idx.mu.RUnlock()
					return nil, ErrDumpSourceChanged
				}
				var more []*methodCandidate
				var err error
				if r.total == 0 {
					more, err = idx.proseCandidates(p, max(1, min(2, methodProbeLimit-len(w.checks))))
				} else {
					for _, h := range g.Hits[methodProbeLimit:] {
						more = append(more, &methodCandidate{hit: h, class: smartDirect})
					}
					idx.methodRevisions(more)
				}
				idx.mu.RUnlock()
				if err != nil {
					return nil, err
				}
				list = append(list, more...)
				probeLimit = len(list)
			}
			continue
		}
		var partial []string
		if c.tentative {
			partial = r.coverage
		}
		methods := assessMethods(words, lines, layout, partial)
		for _, m := range methods {
			if m.Strength > c.evidence.Strength || m.Strength == c.evidence.Strength && m.Concepts > c.evidence.Concepts {
				c.evidence = m
			}
		}
		if c.class == smartDirect && c.evidence.Strength == 0 && c.joint && (sel.methods == nil || !sel.methods.hybrid) && len(r.phrase) > 1 {
			if err := idx.adviceAnchor(c, r.phrase, written, words); err != nil {
				return nil, err
			}
		}
		if c.evidence.Strength != 0 && c.joint {
			strong = append(strong, c)
			if len(strong) == 1 {
				link, err := idx.linkedCandidate(written, c, list, r)
				if err != nil {
					return nil, err
				}
				if link != nil {
					list = append(list, link)
				}
			}
		} else if !c.joint && len(methods) == len(layout.methods) {
			for _, m := range methods {
				if !m.Weak {
					continue
				}
				// A module is one lexical vote. A second occurrence, even
				// outside a method, may carry a separate useful answer.
				if !words.otherHit(lines, m) {
					c.evidence = m
					weak = append(weak, c)
				}
				break
			}
		}
	}
	if r.prose != nil && len(strong) == 0 {
		g := r.groups[smartDirect]
		if (r.prose.condition != nil || r.prose.moving) && len(list) == len(g.Hits) && len(list) == len(w.checks) && !slices.ContainsFunc(list, func(c *methodCandidate) bool { return c.read.id == "" || c.read.entry.methods.incomplete }) {
			found := false
			for _, d := range list {
				layout := d.read.entry.methods
				var counts map[string]int
				for i, m := range layout.methods {
					n, other := r.prose.operation(d.lines, m)
					if n == 0 && !other || !layout.uniqueQuestionMethod(i, &counts) || other && r.prose.unchanged && (!declarationOnly(d, m.name) || !r.prose.soleHit(d.lines, m)) {
						continue
					}
					d.evidence = MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Anchor: n}
					d.implementation = n != 0
					d.drop = other
					if n != 0 {
						found = true
						break
					}
				}
			}
			if p := r.prose; p.moving && len(p.probes) == 4 && p.direct["из"] {
				if err := idx.loopHits(list, r, words); err != nil {
					return nil, err
				}
			}
			if found || r.prose.adjunct {
				// A move never marks a rival for removal. A syntax-only hit
				// requires at least one operator in the direct query.
				review := list
				if r.prose.moving && !slices.ContainsFunc([]string{"если", "if", "не", "not", "и", "или", "and", "or", "новый", "new"}, func(word string) bool { return r.prose.direct[word] }) {
					review = nil
				}
				// A caller may supply the meaning that the callee lacks.
				mentions := make(map[string]bool)
				var syntax []*methodCandidate
				for _, d := range review {
					if d.evidence.Anchor == 0 {
						if d.drop || r.prose.unchanged {
							continue
						}
						if r.prose.onlySyntax(d) {
							syntax = append(syntax, d)
							continue
						}
					}
					for _, line := range d.lines {
						smartWordRanges(line, func(start, end int) bool {
							for name := range strings.SplitSeq(line[start:end], ".") {
								mentions[methodNameKey(name)] = true
							}
							return true
						})
					}
				}
				for _, d := range review {
					if d.evidence.Anchor != 0 {
						continue
					}
					if d.drop {
						rivals, err := idx.proseRivals(r.prose, list, d, mentions)
						if err != nil {
							return nil, err
						}
						for _, o := range rivals {
							if sel.methods != nil && sel.methods.hybrid {
								sel.methods.roleProposals = append(sel.methods.roleProposals, o.read.id)
							} else {
								o.hit = nil
								r.total--
							}
						}
					} else if slices.Contains(syntax, d) && !slices.ContainsFunc(d.read.entry.methods.methods, func(m smartMethodRange) bool { return mentions[methodNameKey(m.name)] }) {
						d.hit = nil
						r.total--
					}
				}
				slices.SortStableFunc(g.Hits, func(a, b *search.DocumentMatch) int {
					return min(1, w.checks[b.ID].evidence.Anchor) - min(1, w.checks[a.ID].evidence.Anchor)
				})
			}
		}
		g.Hits = slices.DeleteFunc(g.Hits, func(h *search.DocumentMatch) bool {
			c := w.checks[h.ID]
			return c != nil && c.hit == nil
		})
		p := r.prose
		if c := p.rare; c != nil {
			id := c.hit.ID
			if checked := w.checks[id]; checked != nil {
				c = checked
				p.rare = checked
			} else if err := idx.readMethodCandidate(c, w, sel); err != nil {
				return nil, err
			}
			if c.read.id != "" && c.hit != nil {
				e, n := p.words.statement(c.lines, c.read.entry.methods, p.required)
				if n > 0 {
					// A rare component may point at a different method in the same module.
					c.implementation = c.implementation && c.evidence.Anchor == e.Anchor
					c.evidence, c.statementLines = e, n
					g.Hits = slices.DeleteFunc(g.Hits, func(h *search.DocumentMatch) bool { return h.ID == id })
					g.Hits = slices.Insert(g.Hits, 0, c.hit)
				}
			}
		}
		if p.probes == nil || len(w.order) == 0 {
			g.Hits = g.Hits[:min(limit, len(g.Hits))]
		}
		slices.SortStableFunc(w.order, func(a, b *methodCandidate) int {
			if a.implementation != b.implementation {
				if a.implementation {
					return -1
				}
				return 1
			}
			return b.evidence.Concepts - a.evidence.Concepts
		})
		for _, c := range w.order {
			g := r.groups[smartSupplemental]
			g.Hits = append(g.Hits, c.hit)
			r.total++
		}
		return w, nil
	}
	if r.fieldRequest != nil && r.calculation && (len(w.checks) != len(list) || slices.ContainsFunc(list, func(c *methodCandidate) bool { return c.read.id == "" })) {
		return w, nil
	}
	if len(weak) > 0 && (r.lookup != nil || r.value != nil || r.requested != "") {
		var direct uint64
		for _, c := range list {
			if c.read.id == "" {
				weak = nil
				break
			}
			if !c.tentative {
				direct++
			}
		}
		if direct != r.total {
			weak = nil
		}
	}
	if len(strong) == 0 {
		return w, nil
	}
	if list[len(list)-1].call.method == "" && r.leaders != nil && r.leaders.unique && len(weak) == 1 && weak[0].read.id != "" {
		l := *r.leaders
		lines := weak[0].lines
		hit := chooseLine(smartSourceLines(lines, nil), newSmartQuery(l.action.term+" "+l.link+" "+l.attribute.term, true), true)
		if hit.line > 0 && l.comment(lines, weak[0].read.entry.methods, smartLineChoice{line: hit.line, matches: hit.matched}) && l.declaration(strong[0].read.entry.methods, 0) {
			return w, nil
		}
	}
	// The role proof applies to a complete, unfiltered lexical group
	// only. Fusion keeps its original candidates and independent vetoes.
	if len(strong) == 1 && len(weak) == 0 && len(list) == int(r.total) && len(w.checks) == len(list) &&
		!r.filtered && !slices.ContainsFunc(list, func(c *methodCandidate) bool { return c.read.id == "" }) {
		partial := core != 0 && bits.OnesCount64(core) < len(words)
		catalog := core == 0 && len(words) == 3 && len(list) == 2 && strings.HasPrefix(strong[0].read.id, "Справочник.")
		if partial || catalog {
			idx.mu.RLock()
			plain := idx.overlay == nil && len(idx.overlayMeta) == 0
			idx.mu.RUnlock()
			for _, c := range list {
				if !plain || c == strong[0] || c.class != smartDirect || c.joint {
					continue
				}
				if sel.methods != nil && sel.methods.hybrid {
					// The hypothesis must not alter any rank, flag, interval or
					// the ordinary fusion decision if the second proof fails.
					proposal := *c
					c = &proposal
				}
				if partial && words.unrelatedAccessor(c, strong[0], core) {
					weak = append(weak, c)
				}
				if catalog {
					if err := idx.catalogRoles(w, words, written, strong[0], c, sel); err != nil {
						return nil, err
					}
				}
				if catalog && c.drop && sel.methods != nil && sel.methods.hybrid {
					sel.methods.roleProposals = append(sel.methods.roleProposals, c.read.id)
				}
			}
			if partial && len(weak) > 0 && sel.methods != nil && sel.methods.hybrid {
				if err := idx.checkWeakMethods(words, strong, weak, false); err != nil {
					return nil, err
				}
				for _, c := range weak {
					if c.drop {
						sel.methods.roleProposals = append(sel.methods.roleProposals, c.read.id)
					}
				}
				weak = nil
			}
		}
	}
	if err := idx.checkWeakMethods(words, strong, weak, literal || r.comparison != nil || sel.methods != nil && sel.methods.hybrid); err != nil {
		return nil, err
	}
	if r.comparison != nil {
		if err := idx.comparisonReferences(w, weak); err != nil {
			return nil, err
		}
	}
	if literal {
		if err := idx.checkedReferences(w, weak, sel, ""); err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(weak, func(c *methodCandidate) bool { return c.drop }) {
			return w, nil
		}
	}
	// A checked instruction can support an existing method. Its own
	// joint posting is not a second implementation or an executable call.
	for _, c := range weak {
		for _, other := range w.checks {
			if r.comparison != nil || !other.joint || other.read.id == "" || other.evidence.Strength != 0 {
				continue
			}
			text := other.read.entry.content
			smartWordRanges(text, func(start, end int) bool {
				if strings.EqualFold(memberName(text[start:end]), c.evidence.Name) {
					c.referenced, c.drop = true, false
					return false
				}
				return true
			})
		}
	}
	// Once strength is confirmed, preserve each remaining group's engine order.
	slices.SortStableFunc(list, func(a, b *methodCandidate) int {
		if a.class < smartEvent || b.class < smartEvent {
			return int(a.class) - int(b.class)
		}
		if a.linked != b.linked {
			if a.linked && b.evidence.Strength == 0 || b.linked && a.evidence.Strength > 0 {
				return -1
			}
			return 1
		}
		if a.evidence.Strength != b.evidence.Strength {
			return b.evidence.Strength - a.evidence.Strength
		}
		if a.evidence.Strength != 0 {
			return b.evidence.Concepts - a.evidence.Concepts
		}
		if a.referenced != b.referenced {
			if a.referenced {
				return -1
			}
			return 1
		}
		if r.comparison != nil {
			if a.hit.Score > b.hit.Score {
				return -1
			}
			if a.hit.Score < b.hit.Score {
				return 1
			}
			return strings.Compare(a.hit.ID, b.hit.ID)
		}
		if a.joint != b.joint {
			if a.joint {
				return -1
			}
			return 1
		}
		return 0
	})
	r.leaders = nil
	for _, g := range r.groups {
		if g != nil {
			g.Hits = nil
		}
	}
	remaining := limit
	for _, c := range list {
		if c.call.method != "" && !c.linked {
			continue
		}
		if c.linked {
			r.total++
		}
		if c.tentative {
			if c.evidence.Strength == 0 {
				continue
			}
			r.total++
		}
		if c.drop {
			if sel.methods == nil || !sel.methods.hybrid {
				r.total--
			}
		} else if remaining > 0 {
			remaining--
			c.visible = true
		} else if c.read.id == "" {
			continue
		}
		w.order = append(w.order, c)
		r.groups[c.class].Hits = append(r.groups[c.class].Hits, c.hit)
	}
	if literal && sel.methods != nil && sel.methods.literal != nil && len(w.order) == 2 {
		sel.methods.literal.target = w.order[0].evidence
		sel.methods.literal.candidate = w.order[1].evidence
	}
	return w, nil
}

func (w *methodWindow) current(idx *Index) bool {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, c := range w.checks {
		if c.read.id != "" && !idx.smartAnchorAtLocked(c.read, w.paths) {
			return false
		}
	}
	return true
}

// Observe the clauses that actually match on each shard. A reference to one
// candidate does not protect an unrelated candidate with the same action.
type evidenceQuery struct {
	query.Query
	matched atomic.Bool
}
type evidenceSearcher struct {
	search.Searcher
	q *evidenceQuery
}

func (q *evidenceQuery) Searcher(ctx context.Context, r index.IndexReader, m mapping.IndexMapping, o search.SearcherOptions) (search.Searcher, error) {
	s, err := q.Query.Searcher(ctx, r, m, o)
	if err != nil {
		return nil, err
	}
	return &evidenceSearcher{s, q}, nil
}
func (s *evidenceSearcher) Next(ctx *search.SearchContext) (*search.DocumentMatch, error) {
	h, err := s.Searcher.Next(ctx)
	if h != nil {
		s.q.matched.Store(true)
	}
	return h, err
}
func (s *evidenceSearcher) Advance(ctx *search.SearchContext, id index.IndexInternalID) (*search.DocumentMatch, error) {
	h, err := s.Searcher.Advance(ctx, id)
	if h != nil {
		s.q.matched.Store(true)
	}
	return h, err
}

func (idx *Index) checkWeakMethods(words methodConcepts, strong, weak []*methodCandidate, deferVeto bool) error {
	if len(weak) == 0 {
		return nil
	}
	var clauses []query.Query
	var tests []*evidenceQuery
	targets := make([]*methodSide, len(strong))
	for i, c := range strong {
		targets[i] = words.candidateSide(c)
	}
	for _, c := range weak {
		name := smartTermWord(c.evidence.Name)
		if !deferVeto {
			test := referenceVeto(name, c.read.id)
			tests = append(tests, test)
			clauses = append(clauses, test)
		}
		c.drop = true
		candidate := words.candidateSide(c)
		for _, target := range targets {
			if words.methodRemovalVeto(target, candidate) {
				c.drop = false
				break
			}
		}
	}
	if deferVeto {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if _, err := idx.searchSmartRequest(idx.smartFilter(SearchParams{})(smartAnyTerm(clauses)), 0, nil); err != nil {
		return err
	}
	for i, t := range tests {
		if t.matched.Load() {
			weak[i].drop = false
		}
	}
	return nil
}

// MethodRemovalVeto checks the two complete source modules already verified
// by the caller. Missing or ambiguous declarations prevent removal. External
// references still require CheckMethodVotes.
func MethodRemovalVeto(ctx context.Context, query, targetName string, target []string, candidateName string, candidate []string) bool {
	if ctx.Err() != nil {
		return true
	}
	words := methodConcepts(smartExtraWords(query))
	if !naturalMethods(query, words) {
		words = nil
	}
	a, _ := parseMethodBody(ctx, query, target)
	b, _ := parseMethodBody(ctx, query, candidate)
	left, right := words.methodSide(a, targetName), words.methodSide(b, candidateName)
	return words.methodRemovalVeto(left, right) || ctx.Err() != nil
}

// MethodBody retains live input for the current batch only.
type MethodBody struct {
	rowTarget    string // Only for a complete selection/update pair in this body.
	questionLink questionLink
	written      string
	lines        []string
	layout       *smartMethodIndex
	lower        string
	fieldProof   *fieldProof
}

func parseMethodBody(ctx context.Context, written string, lines []string) (*MethodBody, MethodEvidence) {
	text := strings.Join(lines, "\n")
	if raw := stripBOM(text); text != raw {
		text = raw
		lines = splitLines(raw)
	}
	layout, _ := parseSmartMethods(ctx, text, len(lines))
	if layout == nil || layout.incomplete {
		return nil, MethodEvidence{}
	}
	body := &MethodBody{written: written, lines: lines, layout: layout, lower: smartTermWord(text)}
	fields := strings.Fields(written)
	decl := declarationRequest(fields)
	value := requestedValue(written)
	parts := questionWords(fields)
	field, lookup := requestedField(parts), requestedLookup(parts)
	if field != nil {
		body.fieldProof = field.assess(lines, layout)
	}
	var question MethodEvidence
	if len(layout.methods) == 1 && body.fieldProof == nil && (field != nil || lookup != nil || value != nil || decl != "") {
		m := layout.methods[0]
		if field == nil {
			question, body.questionLink = questionRole(lines, m, lookup, value, decl)
		}
		if !question.Confirmed && !question.Weak {
			question = incidentalQuestion(written, smartExtraWords(written), lines, m)
		}
	}
	return body, question
}

type methodSide struct {
	*MethodBody
	method     smartMethodRange
	name       string
	owned      string // Independently resolved local method of a different owner.
	self       bool
	addressed  bool
	comparison MethodEvidence
}

func (words methodConcepts) candidateSide(c *methodCandidate) *methodSide {
	body := &MethodBody{lines: c.lines, layout: c.read.entry.methods, lower: smartTermWord(c.read.entry.content), fieldProof: c.fieldProof, questionLink: c.questionLink}
	return words.methodSide(body, c.evidence.Name).atModule(c.read.id)
}

func (s *methodSide) atModule(id string) *methodSide {
	if s != nil && s.questionLink.adviceModule != "" && strings.EqualFold(id, s.questionLink.adviceModule) {
		s.addressed = !selfReference(s.method, s.lines[:s.method.end])
	}
	return s
}

func (words methodConcepts) methodSide(body *MethodBody, name string) *methodSide {
	if body == nil || body.layout == nil || body.layout.incomplete {
		return nil
	}
	m := body.layout.uniqueNamedMethod(name)
	if m.nameLine == 0 {
		return nil
	}
	s := &methodSide{MethodBody: body, method: m, name: smartTermWord(name), self: selfReference(m, body.lines)}
	if len(words) == 2 {
		s.comparison = words.comparisonEvidence(body.lines, body.layout)
		if s.comparison.Name == m.name {
			c := &methodCandidate{lines: body.lines}
			c.read.entry.methods = body.layout
			s.comparison.DeclarationOnly = declarationOnly(c, m.name)
		}
	}
	return s
}

// Only this exact pair accounts for the two declarations in a single
// body. Carry no source text into the subsequent scoped index check.
func (b *MethodBody) rowPair(c MethodCheck) bool {
	t, d := c.Target, c.Candidate
	if b.rowTarget == "" || t.Module == "" || t.Module != d.Module || t.Source == nil || d.Source == nil || *t.Source != *d.Source ||
		!strings.EqualFold(b.rowTarget, c.TargetName) || strings.EqualFold(c.TargetName, c.CandidateName) || d.LexicalLine != 0 ||
		t.LexicalLine != 0 && (t.LexicalLine < t.StartLine || t.LexicalLine > t.EndLine) {
		return false
	}
	x, y := b.layout.uniqueNamedMethod(c.TargetName), b.layout.uniqueNamedMethod(c.CandidateName)
	return x.nameLine != 0 && y.nameLine != 0 && x.start == t.StartLine && x.end == t.EndLine && y.start == d.StartLine && y.end == d.EndLine
}

// MethodRemovalVetoes applies the same checks to every pair, while
// preparing each named method once. Missing or unrelated bodies veto.
func MethodRemovalVetoes(ctx context.Context, written string, checks []MethodCheck, bodies map[string]*MethodBody) []bool {
	words := methodConcepts(smartExtraWords(written))
	if !naturalMethods(written, words) {
		words = nil
	}
	known := map[[2]string]*methodSide{}
	side := func(id, name string) *methodSide {
		body := bodies[id]
		if body == nil || body.written != written {
			return nil
		}
		key := [2]string{id, name}
		if s, ok := known[key]; ok {
			return s
		}
		known[key] = words.methodSide(body, name).atModule(id)
		return known[key]
	}
	result := make([]bool, len(checks))
	for i, c := range checks {
		if b := bodies[c.Candidate.Module]; b != nil && b.rowTarget != "" {
			result[i] = ctx.Err() != nil || b.written != written || !b.rowPair(c)
			continue
		}
		result[i] = ctx.Err() != nil || words.methodRemovalVeto(side(c.Target.Module, c.TargetName), side(c.Candidate.Module, c.CandidateName))
	}
	return result
}

func (words methodConcepts) methodRemovalVeto(x, y *methodSide) bool {
	if x == nil || y == nil || y.comparison.Anchor != 0 && !y.comparison.Weak {
		return true
	}
	if (y.self || y.questionLink.adviceModule != "") && (!y.addressed || x.questionLink.adviceModule != "" || x.questionLink.writeValue == "" || y.questionLink.writeValue != x.questionLink.writeValue) {
		return true
	}
	targetName, candidateName := x.method.name, y.method.name
	// Only the common owner can explain an apparent link. A second
	// occurrence, a hint or an incomplete proof keeps the veto.
	pairedFields := y.fieldProof != nil && y.fieldProof.Weak
	if pairedFields {
		a, b := x.fieldProof, y.fieldProof
		if len(words) == 0 || a == nil || !a.Confirmed || a.Name != targetName || b.Name != candidateName || a.owner == "" || b.owner != a.owner || a.limit != b.limit || a.field == b.field {
			return true
		}
	}
	a, b, name, m, lines := x.lower, y.lower, y.name, y.method, y.lines
	if x.owned != name && strings.Contains(a, name) || strings.Contains(b, x.name) {
		if !strings.EqualFold(targetName, candidateName) || !words.differentComparison(x, y, "") {
			return true
		}
	}
	for _, alias := range BSLSearchAliases(name) {
		term := smartTermWord(memberName(alias))
		if strings.Contains(a, term) || strings.Contains(b, term) {
			return true
		}
	}
	parts := SplitBSLIdentifier(m.name)
	if x.owned != name && len(parts) > 1 {
		part := BSLWordStem(smartTermWord(parts[len(parts)-1]))
		if part != "" && strings.Contains(a, part) && !words.differentComparison(x, y, part) {
			if y.questionLink.other && !x.questionLink.other && x.questionLink.tail == part && y.questionLink.tail == part {
				return false
			}
			if pairedFields && BSLWordStem(x.fieldProof.owner) == part {
				return false
			}
			// A hint about a different subject protects the candidate.
			// A shared query subject alone cannot link its plain conversion
			// to a method implementing the requested operation.
			subject := words.token(parts[len(parts)-1])
			targetTerms := words.token(targetName)
			if subject == 0 || words.token(m.name) != subject || targetTerms&subject == 0 || targetTerms == subject || !otherParameterUse(lines, m, false) {
				return true
			}
			for _, line := range lines[m.start-1 : m.end] {
				if words.text(line)&^subject != 0 {
					return true
				}
			}
		}
	}
	return false
}

// A qualified value read from a parameter is not a call to the enclosing
// function. Keep comments, literals, invocations and unresolved references.
func selfReference(m smartMethodRange, lines []string) bool {
	name := m.name
	parameter := simpleSmartParameter(lines[m.nameLine-1], m)
	var inString bool
	var scratch []methodToken
	for i, line := range lines {
		tokens, _, ok := methodTokens(line, &inString, scratch)
		if !ok {
			return true
		}
		scratch = tokens[:0]
		if !strings.Contains(smartTermWord(line), smartTermWord(name)) {
			continue
		}
		remaining := strings.Count(smartTermWord(line), smartTermWord(name))
		for j, t := range tokens {
			if !t.identifier || !strings.EqualFold(t.word, name) {
				continue
			}
			if i+1 == m.nameLine && t.start == m.nameByte {
				remaining--
				continue
			}
			if i+1 > m.nameLine && i+1 < m.end && parameter != "" && j >= 2 && tokens[j-1].word == "." && strings.EqualFold(tokens[j-2].word, parameter) && j+1 < len(tokens) && tokens[j+1].word == ";" {
				remaining--
			}
		}
		if remaining != 0 {
			return true
		}
	}
	return false
}

// Resolve the name against the permitted index. It must not be used as a path.
func (idx *Index) linkedCandidate(written string, s *methodCandidate, list []*methodCandidate, r *smartRankedSearch) (*methodCandidate, error) {
	if int(r.total) != len(list) {
		return nil, nil
	}
	m := s.evidence
	caller := s.lines[m.StartLine-1 : m.EndLine]
	call := methodCallEvidence(written, m.Name, caller)
	module, name := call.module, call.method
	if module == "" || name == "" {
		return nil, nil
	}
	for _, candidate := range list {
		if strings.EqualFold(candidate.hit.ID, "ОбщийМодуль."+module+".Модуль") {
			return nil, nil
		}
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	q := smartTerm(smartExactField, smartNamePrefix+smartTermWord(name))
	id, err := idx.uniqueSmartID(idx.smartFilter(SearchParams{Category: "ОбщийМодуль"})(q))
	if err != nil || !strings.EqualFold(id, "ОбщийМодуль."+module+".Модуль") {
		return nil, err
	}
	idx.contentMu.RLock()
	rev := idx.contentByName[id].revision
	idx.contentMu.RUnlock()
	return &methodCandidate{hit: &search.DocumentMatch{ID: id}, class: smartSupplemental, revision: rev, call: call}, nil
}

const ambiguousStem = "_ambiguous_stem"

// The full-text or component match carries the score. Qualified names
// contribute only to the unscored test for two different concepts.
func (idx *Index) proseCandidates(p *proseQuery, limit int) ([]*methodCandidate, error) {
	var score, groups, qualified []query.Query
	var keys []string
	var constructor query.Query
	words := p.words
	if p.probes != nil {
		words = smartExtraWords(strings.Join(p.probes, " "))
	}
	for _, w := range words {
		key := "p_" + w.term
		primary := []query.Query{smartTerm(smartTermsField, key), smartTerm("content", w.term)}
		if p.probes != nil {
			for _, a := range BSLSearchAliases(w.term) {
				primary = append(primary, smartTerm("content", smartTermWord(a)))
			}
		}
		if w.stem != "" {
			key = "s_" + w.stem
			primary = append(primary, smartTerm(smartTermsField, key))
			if w.stem == BSLWordStem("новый") && w.term != "новый" {
				primary = append(primary, smartTerm(smartTermsField, "p_новый"))
				constructor = bleve.NewConjunctionQuery(smartTerm(smartTermsField, key), smartTerm("content", "новый"))
			}
		}
		keys = append(keys, key)
		name := smartTerm(smartExactField, smartQualifiedKey(w.term))
		qualified = append(qualified, name)
		score = append(score, primary...)
		groups = append(groups, smartAnyTerm(append(primary, name)))
	}
	joint := bleve.NewDisjunctionQuery(groups...)
	joint.SetMin(2)
	exclude := []smartPostingFilter{{query: p.original}}
	if constructor != nil {
		// A constructor can share the adjective's stem. Only exclude a
		// proven split across methods. Qualified names have no region masks.
		plain := smartQueryWithPostings(constructor, smartPostingFilter{}, []smartPostingFilter{{query: smartAnyTerm(qualified)}}, smartGroup{})
		exclude = append(exclude, smartPostingFilter{query: plain, separate: keys})
		if limit == 1 {
			exclude = append(exclude, smartPostingFilter{query: constructor, ambiguous: true})
		}
	}
	q := smartQueryWithPostings(idx.smartFilter(SearchParams{})(smartAnyTerm(score)), smartPostingFilter{query: joint}, exclude, smartGroup{})
	hits, err := idx.searchSmartRequest(q, 2, p.order)
	if err != nil {
		return nil, err
	}
	// If one physical probe remains, prefer independent support in
	// the same pair. Keep the actual score and the order of equal evidence.
	if limit == 1 && len(hits.Hits) == 2 && hits.Hits[0].Fields[ambiguousStem] == true && hits.Hits[1].Fields[ambiguousStem] != true {
		hits.Hits = hits.Hits[1:]
	}
	var list []*methodCandidate
	for _, hit := range hits.Hits[:min(limit, len(hits.Hits))] {
		list = append(list, &methodCandidate{hit: hit, class: smartSupplemental, joint: true, tentative: true})
	}
	idx.methodRevisions(list)
	return list, nil
}

func (idx *Index) proseRivals(q *proseQuery, list []*methodCandidate, d *methodCandidate, mentions map[string]bool) ([]*methodCandidate, error) {
	ids := []string{d.read.id}
	rivals := []*methodCandidate{d}
	if q.unchanged {
		for _, caller := range list {
			if caller == d || caller.drop || caller.evidence.Anchor != 0 {
				continue
			}
			m, ok := q.forwards(caller, d)
			if !ok {
				continue
			}
			if len(ids) > 1 {
				return nil, nil
			}
			ids = append(ids, caller.read.id)
			caller.evidence = MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end}
			rivals = append(rivals, caller)
		}
	}
	for _, other := range rivals {
		if slices.ContainsFunc(other.read.entry.methods.methods, func(m smartMethodRange) bool { return mentions[methodNameKey(m.name)] }) {
			return nil, nil
		}
		excluded := ids
		if other != d {
			excluded = ids[1:]
		}
		idx.mu.RLock()
		refs, err := idx.searchSmartRequest(referenceExcept(other.evidence.Name, excluded), 0, nil)
		idx.mu.RUnlock()
		if err != nil || refs.Total != 0 {
			return nil, err
		}
	}
	return rivals, nil
}

// AnalyzeOperation is the targeted fallback when AnalyzeMethods did not
// need a body. It does not change ordinary method strengths or admissions.
func AnalyzeOperation(ctx context.Context, written string, lines []string) *MethodBody {
	if ctx.Err() != nil {
		return nil
	}
	body, _ := parseMethodBody(ctx, written, lines)
	return body
}

// A statement witness can be only partial. Require a real assignment
// between separate operands, rather than a heading, guard or self-copy.
func (e MethodEvidence) operandWrite(b *MethodBody, main []string) bool {
	lines := b.lines
	if len(main) > 0 && extensionAction(main[0]) || e.Concepts < 2 || e.Anchor < 1 || e.Anchor > len(lines) {
		return false
	}
	line := lines[e.Anchor-1]
	r, spans := roleSpans(line)
	if len(r) < 6 || r[1] != "." || r[3] != "=" || r[len(r)-1] != ";" {
		return false
	}
	if i := slices.IndexFunc(main, limitAction); i >= 0 {
		if len(r) != 6 || i > 0 && main[0] != "при" {
			return false
		}
		m := b.layout.uniqueNamedMethod(e.Name)
		if m.nameLine == 0 || m.start != e.StartLine || m.end != e.EndLine {
			return false
		}
		var raw []string
		args := readParameters(lines[m.nameLine-1], m.name, &raw)
		return len(args) >= 3 && b.operationTokens(m).boundedUpdate(args) && limitedField(main[i+1:], line[spans[2].start:spans[2].end], raw)
	}
	right := r[4 : len(r)-1]
	if len(right) == 1 {
		return validMethodName(right[0]) && right[0] != r[0]
	}
	return len(right) == 5 && right[:3].is(r[0], ".", r[2]) && (right[3] == "+" || right[3] == "-") && right[4] == "1"
}

// Operation reports a locally proved answer or a distinct operation.
// An unknown result is (0,false). Neither outcome authorizes removal.
func (b *MethodBody) Operation(start, end int) (int, bool) {
	anchor, other, _ := b.operation(start, end, nil, false)
	return anchor, other
}

// TieOperation checks a live vector interval against this hybrid query.
// A resolved interval with no proof is distinct from an unresolved tie.
func (s SearchSelection) TieOperation(written string, b *MethodBody, start, end int) (anchor int, resolved bool) {
	if s.methods == nil || !s.methods.hybrid || s.methods.operationQuery != written || b == nil || b.written != written {
		return 0, false
	}
	anchor, _, resolved = b.operation(start, end, s.methods.rareQuery, false)
	return anchor, resolved
}

func (b *MethodBody) operation(start, end int, q *proseQuery, semantic bool) (anchor int, other, resolved bool) {
	if b == nil || b.layout == nil || b.layout.incomplete {
		return 0, false, false
	}
	for _, m := range b.layout.methods {
		if m.start != start || m.end != end || b.layout.uniqueNamedMethod(m.name).nameLine != m.nameLine {
			continue
		}
		if q == nil {
			q = proseWords(b.written, smartQuery{})
			if q == nil {
				return 0, false, true
			}
			if q.probes != nil {
				return q.probeAnchor(b, m), false, true
			}
			if semantic {
				terms, limited := q.semanticTerms()
				if len(terms) == 0 {
					return 0, false, true
				}
				if !limited && q.condition == nil && !lookupAction(terms[0], true) {
					return b.transfer(m, terms[0], nil), false, true
				}
			}
			if terms := q.operationTerms(); len(terms) > 0 || q.condition != nil {
				if len(terms) > 0 {
					anchor, other = b.distinctOperation(q, terms, m)
				} else {
					anchor, other = q.operation(b.lines, m)
				}
				return anchor, other && !b.leadingComment(m), true
			}
		}
		one := *b.layout
		one.methods = []smartMethodRange{m}
		e, _ := q.words.statement(b.lines, &one, q.required)
		if q.probes != nil {
			if e.Concepts < 2 {
				return 0, false, true
			}
			return q.probeAnchor(b, m), false, true
		}
		if e.operandWrite(&MethodBody{lines: b.lines, layout: &one}, q.main) {
			return e.Anchor, false, true
		}
		return 0, false, true
	}
	return 0, false, false
}

func (p *proseQuery) probeAnchor(b *MethodBody, m smartMethodRange) int {
	if p.boundary {
		return b.boundary(m, p.probes)
	}
	if p.moving {
		return b.transfer(m, p.probes[0], p)
	}
	return b.extension(m, p.probes)
}
