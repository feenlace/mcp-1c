package dump

import (
	"context"
	"crypto/sha256"
	"slices"
	"strings"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search/query"
)

// LexicalVote is a real ranked hit, including a proposed removal or its
// reserve. Rank is one-based, after promotion and before any removals.
type LexicalVote struct {
	Match                                            Match
	Method                                           RankedMethod
	Rank, Strength                                   int
	Protected, Supplemental, ProposedRemoval, Linked bool
}

type methodSource struct {
	revision uint64
	digest   [sha256.Size]byte
}

type methodSelection struct {
	operations       map[LexicalVote]MethodEvidence
	operationQuery   string
	rareQuery        *proseQuery
	hybrid           bool
	votes            []LexicalVote
	sources          map[string]methodSource
	verificationOnly []string
	literal          *literalVotePair
	roleVotes        []LexicalVote
	roleProposals    []string
	roleQuery        string
	single           *methodSource
}

func (idx *Index) SearchHybridWithSelection(params SearchParams, includeAllowed bool) ([]Match, SearchStats, SearchSelection, []string, error) {
	sel := SearchSelection{methods: &methodSelection{hybrid: true, operationQuery: params.Query}}
	var ids []string
	var allowed *[]string
	if includeAllowed {
		allowed = &ids
	}
	matches, stats, err := idx.searchWithSelection(params, "", 0, &sel, allowed)
	// Retain the original complete group, never an inferred absence past k.
	if err == nil && sel.methods != nil && !sel.empty && params.Namespace == "" && params.Category == "" && params.Module == "" && stats.Unreadable == 0 && stats.Unscanned == 0 && stats.Total > 0 && (stats.Total <= methodProbeLimit || len(sel.methods.operations) > 0 && len(sel.methods.roleProposals) > 0 && stats.Total <= 2*methodProbeLimit) {
		if votes := sel.LexicalVotes(matches); len(votes) == stats.Total {
			sel.methods.roleVotes = votes
			sel.methods.roleQuery = strings.TrimSpace(params.Query)
		}
	}
	return matches, stats, sel, ids, err
}

// Literal proposals require their own positive agreement. Ordinary fusion
// must see exactly its old window even when a proposal is rejected.
func (s SearchSelection) genericVotes() []LexicalVote {
	if s.methods == nil || s.methods.literal != nil {
		return nil
	}
	return s.methods.votes
}

func (s SearchSelection) LexicalVotes(matches []Match) []LexicalVote {
	if votes := s.genericVotes(); len(votes) != 0 {
		return slices.Clone(votes)
	}
	old, _, removed := s.OriginalDeclarationWindow(matches)
	votes := make([]LexicalVote, len(old))
	for i, m := range old {
		votes[i] = LexicalVote{Match: m, Rank: i + 1, Method: RankedMethod{Module: m.Module, LexicalLine: m.Line}, Protected: i < s.protectedMatches, Supplemental: i >= len(old)-s.supplementalMatches, ProposedRemoval: removed && s.exchange.directID == m.Module}
		if removed && s.exchange.extraID == m.Module {
			votes[i].Strength = 3
		}
	}
	return votes
}

func (w *methodWindow) finish(s *SearchSelection, matches []Match, limit int, ranked *smartRankedSearch) []Match {
	if s.methods == nil {
		s.methods = &methodSelection{}
	}
	// Even a rejected tentative candidate or callee informed the decision.
	s.methods.sources = make(map[string]methodSource, len(w.checks))
	for _, c := range w.checks {
		if read := c.read; read.id != "" {
			if c.hit == nil || c.tentative && c.evidence.Strength == 0 || len(w.order) == 0 && !slices.ContainsFunc(matches, func(m Match) bool { return m.Module == read.id }) {
				s.methods.verificationOnly = append(s.methods.verificationOnly, read.id)
			}
			s.methods.sources[read.id] = methodSource{read.entry.revision, rankedSourceDigest(read.entry.content)}
		}
	}
	slices.Sort(s.methods.verificationOnly)
	if len(w.order) == 0 {
		return matches
	}
	// Keep the rendered direct prefix in its original order, including
	// uncertain votes. Only an independently witnessed extension can
	// precede a complete prefix of grammatical operators.
	if p := ranked.prose; p != nil && p.probes != nil && ranked.groups[smartDirect].Total != 0 {
		var direct []*methodCandidate
		promote := w.order[0].implementation
		for _, m := range matches {
			c := w.checks[m.Module]
			if c.class == smartDirect {
				c.visible = true
				direct = append(direct, c)
				promote = promote && !c.implementation && c.read.id != "" && p.onlySyntax(c)
			}
		}
		if promote && uint64(len(direct)) == ranked.groups[smartDirect].Total {
			w.order = append(w.order, direct...)
		} else {
			w.order = append(direct, w.order...)
		}
	}
	byID := make(map[string]Match, len(matches))
	for _, m := range matches {
		byID[m.Module] = m
	}
	matches = matches[:0]
	s.supplementalMatches, s.protectedMatches = 0, 0
	for i, c := range w.order {
		m, ok := byID[c.hit.ID]
		if !ok {
			continue
		}
		// Only the write itself can lose to a different destination.
		// Its separately selected instruction remains a real hit.
		if c.drop && c.questionLink.adviceModule != "" && (m.Line < c.evidence.StartLine || m.Line > c.evidence.EndLine) {
			c.drop = false
			if !s.methods.hybrid {
				ranked.total++
				c.visible = true
			}
		}
		v := LexicalVote{Match: m, Rank: i + 1, Method: RankedMethod{Module: m.Module, LexicalLine: m.Line}, Protected: c.class < smartEvent && m.Line > 0, Supplemental: c.class == smartSupplemental, Strength: c.evidence.Strength, Linked: c.linked, ProposedRemoval: c.drop}
		if c.read.id != "" {
			digest := s.methods.sources[m.Module].digest
			v.Method.Source = &digest
			for _, method := range c.read.entry.methods.methods {
				if method.start <= m.Line && method.end >= m.Line {
					v.Method.StartLine, v.Method.EndLine = method.start, method.end
					break
				}
			}
		}
		s.methods.votes = append(s.methods.votes, v)
		if len(matches) >= limit || !c.visible && !s.methods.hybrid || i >= limit && s.methods.hybrid {
			continue
		}
		if v.Protected && s.protectedMatches == len(matches) {
			s.protectedMatches++
		}
		if v.Supplemental {
			s.supplementalMatches++
		} else {
			s.supplementalMatches = 0
		}
		matches = append(matches, m)
	}
	return matches
}

// MethodCheck carries two independently checked physical method intervals.
type MethodCheck struct {
	Target, Candidate         RankedMethod
	TargetName, CandidateName string
}

// A nil LexicalVote means that the lexical interval is unknown. That is
// different from a proved absence and cannot justify suppression in fusion.
type MethodVerdict struct {
	Allowed     bool
	LexicalVote *bool
}

func referenceVeto(name, id string) *evidenceQuery {
	return referenceExcept(name, []string{id})
}
func referenceExcept(name string, ids []string) *evidenceQuery {
	return &evidenceQuery{Query: smartAnyTerm([]query.Query{namedReference(name, ids), smartTerm(smartExactField, smartQualifiedTerm)})}
}
func namedReference(name string, ids []string) query.Query {
	veto := bleve.NewBooleanQuery()
	veto.AddMust(smartAnyTerm(referenceTerms(name)))
	veto.AddMustNot(bleve.NewDocIDQuery(ids))
	return veto
}

func (idx *Index) checkMethodSourcesLocked(s SearchSelection, sources []RankedMethod) error {
	if err := idx.ctx.Err(); err != nil {
		return err
	}
	if s.notice != nil && s.notice != idx.attachmentNotice {
		return ErrDumpSourceChanged
	}
	if s.methods != nil {
		// A sole declaration outside a method window still supplied the
		// citation, even when no role survived to the final checks.
		var singleID string
		idx.contentMu.RLock()
		if single := s.methods.single; single != nil && len(s.methods.roleVotes) == 1 {
			singleID = s.methods.roleVotes[0].Match.Module
			if idx.contentByName[singleID].revision != single.revision {
				idx.contentMu.RUnlock()
				return ErrDumpSourceChanged
			}
		}
		for id, source := range s.methods.sources {
			if idx.contentByName[id].revision != source.revision {
				idx.contentMu.RUnlock()
				return ErrDumpSourceChanged
			}
		}
		idx.contentMu.RUnlock()
		for _, read := range sources {
			if read.Source == nil {
				continue
			}
			if singleID != "" && read.Module == singleID && *read.Source != s.methods.single.digest {
				return ErrDumpSourceChanged
			}
			if source, ok := s.methods.sources[read.Module]; ok && *read.Source != source.digest {
				return ErrDumpSourceChanged
			}
		}
	}
	return nil
}

// CheckMethodVotes checks source agreement even without pending removals.
// The caller checks method bodies. All external references and missing
// lexical votes are resolved together, without loading another body.
func (idx *Index) CheckMethodVotes(ctx context.Context, s SearchSelection, generation, written string, sources []RankedMethod, checks []MethodCheck) ([]MethodVerdict, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if err := idx.checkMethodSourcesLocked(s, sources); err != nil {
		return nil, err
	}

	if len(checks) == 0 || !idx.declarationBase(generation) || MethodConcepts(written) == nil {
		return make([]MethodVerdict, len(checks)), nil
	}
	return idx.methodVerdictsLocked(ctx, s, written, checks, nil)
}

func (idx *Index) methodVerdictsLocked(ctx context.Context, s SearchSelection, written string, checks []MethodCheck, evidence map[string][]MethodEvidence, roles ...*MethodRole) ([]MethodVerdict, error) {
	result := make([]MethodVerdict, len(checks))
	lines := make(map[string]int)
	for _, v := range s.genericVotes() {
		if v.Match.Line != 0 {
			lines[v.Match.Module] = v.Match.Line
		}
	}
	declarations := map[string][]string{}
	for id, methods := range evidence {
		for _, e := range methods {
			if e.DeclarationOnly {
				name := smartTermWord(e.Name)
				declarations[name] = append(declarations[name], id)
			}
		}
	}
	probes := map[[2]string]*evidenceQuery{}
	var clauses []query.Query
	veto := make([]*evidenceQuery, len(checks))
	missing := map[string]bool{}
	for i, c := range checks {
		d := c.Candidate
		if idx.pathByName[d.Module] == "" || idx.pathByName[c.Target.Module] == "" || c.CandidateName == "" || c.TargetName == "" || d.Source == nil || c.Target.Source == nil {
			continue
		}
		if line := lines[d.Module]; line != 0 {
			present := line >= d.StartLine && line <= d.EndLine
			result[i].LexicalVote = &present
		} else {
			missing[d.Module] = true
		}
		// A catalog proposal has independently resolved all occurrences
		// in both objects and all hidden declarations on those same bytes.
		// Every other ID and the malformed-reference sentinel still veto.
		if j := i - len(checks) + len(roles); j >= 0 && roles[j] != nil && roles[j].catalogReferences {
			ids := append([]string{d.Module, c.Target.Module}, s.methods.verificationOnly...)
			veto[i] = referenceExcept(c.CandidateName, ids)
			clauses = append(clauses, veto[i])
			continue
		}
		// All declarations known to be the sole occurrence can share a probe.
		// Otherwise the candidate itself remains the sole extra exemption.
		name := smartTermWord(c.CandidateName)
		excluded := declarations[name]
		key := [2]string{name, d.Module}
		if slices.Contains(excluded, d.Module) {
			key[1] = ""
		}
		if probes[key] == nil {
			if key[1] != "" {
				excluded = append(slices.Clone(excluded), d.Module)
			}
			probes[key] = referenceExcept(c.CandidateName, excluded)
			clauses = append(clauses, probes[key])
		}
		veto[i] = probes[key]
	}
	if len(clauses) == 0 {
		return result, nil
	}
	absent := map[string]*evidenceQuery{}
	if len(missing) > 0 {
		original, _ := originalSmartQuery(addComposedWords(written))
		probes := []query.Query{original}
		_, decl := smartPositionQueries(written)
		if strings.HasPrefix(decl, smartNamePrefix) {
			probes = append(probes, smartTerm(smartExactField, decl))
		} else if strings.HasPrefix(decl, smartPartsPrefix) {
			probes = append(probes, smartTerm(smartTermsField, decl))
		}
		words := smartExtraWords(written)
		terms, err := idx.smartCoverage(words, true, idx.smartFilter(SearchParams{}))
		if err != nil {
			return nil, err
		}
		if len(terms) > 1 {
			var q []query.Query
			for _, term := range terms {
				q = append(q, smartTerm(smartTermsField, term))
			}
			// A possible n-1 candidate is not proof of absence. Do not
			// attempt to confirm the missing term without the source.
			if len(q) >= 3 {
				near := bleve.NewDisjunctionQuery(q...)
				near.SetMin(float64(len(q) - 1))
				probes = append(probes, near)
			} else {
				probes = append(probes, smartQueryWithPostings(bleve.NewConjunctionQuery(q...), smartPostingFilter{}, nil, smartGroup{terms: terms}))
			}
		}
		for id := range missing {
			test := &evidenceQuery{Query: bleve.NewConjunctionQuery(bleve.NewDocIDQuery([]string{id}), smartAnyTerm(probes))}
			absent[id] = test
			clauses = append(clauses, test)
		}
	}
	if _, err := idx.searchSmartRequest(smartAnyTerm(clauses), 0, nil); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for i, probe := range veto {
		if probe == nil {
			continue
		}
		result[i].Allowed = !probe.matched.Load()
		if q := absent[checks[i].Candidate.Module]; q != nil && !q.matched.Load() && !probe.matched.Load() {
			result[i].LexicalVote = new(bool)
		}
	}
	return result, nil
}

// Preserve only the evidence for an actual vote on the same quoted line.
// The rank, score and interval in the vote remain exactly as emitted.
func (s SearchSelection) bindOperations(written string, w *methodWindow, p *proseQuery, matches []Match) {
	if s.methods == nil || !s.methods.hybrid || s.methods.operationQuery != written || p == nil {
		return
	}
	var votes []LexicalVote
	for i, m := range matches {
		c := w.checks[m.Module]
		if c == nil || c.drop || m.Line == 0 || m.Context == "" || c.evidence.Anchor != m.Line || c.evidence.Confirmed {
			continue
		}
		// Only a promoted hit binds the exact components. A failed
		// posting probe can leave a partial mask behind.
		if p.promoted(m.Module) {
			s.methods.rareQuery = &proseQuery{words: p.words, main: p.main, required: p.required, probes: p.probes, moveConstraint: p.moveConstraint}
		}
		e := c.evidence
		if e.StartLine <= 0 || e.StartLine > m.Line || e.EndLine < m.Line || e.Name == "" {
			continue
		}
		if p.probes != nil && !c.implementation || p.probes == nil && p.condition == nil && !e.operandWrite(&MethodBody{lines: c.lines, layout: c.read.entry.methods}, p.main) {
			continue
		}
		if s.methods.operations == nil {
			s.methods.operations = make(map[LexicalVote]MethodEvidence)
		}
		if votes == nil {
			votes = s.LexicalVotes(matches)
		}
		if i < len(votes) && votes[i].Match == m {
			s.methods.operations[votes[i]] = e
		}
	}
}

// ProvesOperation is local to this bound lexical decision. It cannot
// establish absence or authorize a different method's removal.
func (s SearchSelection) ProvesOperation(written string, v LexicalVote) bool {
	if s.methods == nil || written != s.methods.operationQuery {
		return false
	}
	if _, ok := s.methods.operations[v]; !ok {
		return false
	}
	src, ok := s.methods.sources[v.Match.Module]
	return ok && (v.Method.Source == nil || *v.Method.Source == src.digest)
}

// OperationDependency resolves just one referenced module through the
// bound index. It does not read it, rank it or authorize a removal.
func (scope *LiteralScope) OperationDependency(ctx context.Context, generation string, c MethodCheck, b *MethodBody) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if scope == nil || scope.index == nil || b == nil {
		return "", nil
	}
	idx := scope.index
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.validScopeLocked(scope, generation) {
		return "", nil
	}
	id, _, err := idx.operationDependency(c, b)
	return id, err
}

func (idx *Index) operationDependency(c MethodCheck, b *MethodBody) (string, bool, error) {
	d := c.Candidate
	if idx.pathByName[d.Module] == "" || b.roleCandidate(b.written, c.CandidateName, d) == nil || !b.declarationOnly(c.CandidateName) {
		return "", false, nil
	}
	m := b.layout.uniqueNamedMethod(c.CandidateName)
	args := simpleParameters(b.lines[m.nameLine-1], m.name)
	if r := b.operationTokens(m); r.forward(args) && !b.leadingComment(m) {
		q := smartTerm(smartExactField, smartNamePrefix+r[3])
		id, err := idx.uniqueSmartID(idx.smartFilter(SearchParams{Category: "ОбщийМодуль"})(q))
		if err != nil || !strings.EqualFold(id, "ОбщийМодуль."+r[1]+".Модуль") || id == d.Module {
			return "", false, err
		}
		return id, true, nil
	}
	if _, other := b.Operation(m.start, m.end); !other {
		return "", false, nil
	}
	// An unresolved qualified token is a veto, never an address.
	unknown := &evidenceQuery{Query: smartTerm(smartExactField, smartQualifiedTerm)}
	refs, err := idx.searchSmartRequest(smartAnyTerm([]query.Query{namedReference(m.name, []string{d.Module}), unknown}), 1, nil)
	if err != nil || unknown.matched.Load() || refs.Total > 1 {
		return "", false, err
	}
	if refs.Total == 0 {
		return "", true, nil
	}
	return refs.Hits[0].ID, true, nil
}

// Verify a single, fully resolved return, in either direction. A name
// match is not a link and cannot exempt an arbitrary file from the veto.
func (idx *Index) linkedOperation(c MethodCheck, b, dep *MethodBody, id string) (bool, error) {
	caller, callee := b, dep
	from, to := c.Candidate.Module, id
	m := b.layout.uniqueNamedMethod(c.CandidateName)
	r := b.operationTokens(m)
	if !r.forward(simpleParameters(b.lines[m.nameLine-1], m.name)) {
		caller, callee = dep, b
		from, to = id, c.Candidate.Module
	}
	for _, call := range caller.layout.methods {
		code := caller.operationTokens(call)
		args := simpleParameters(caller.lines[call.nameLine-1], call.name)
		if !code.forward(args) || caller.leadingComment(call) || !strings.EqualFold(to, "ОбщийМодуль."+code[1]+".Модуль") {
			continue
		}
		target := callee.layout.uniqueNamedMethod(code[3])
		if target.nameLine == 0 || (caller == b && call.nameLine != m.nameLine) || (callee == b && target.nameLine != m.nameLine) {
			continue
		}
		params := simpleParameters(callee.lines[target.nameLine-1], target.name)
		arity := 2
		if code[8] == "." {
			arity = 3
		}
		if len(params) != arity || !strings.HasSuffix(smartTermWord(strings.TrimSpace(callee.lines[target.nameLine-1])), "экспорт") || !callee.declarationOnly(target.name) || !caller.declarationOnly(call.name) {
			continue
		}
		if _, ok := callee.Operation(target.start, target.end); !ok {
			continue
		}
		if !unreferencedOutside(caller.lines, call, target.name) {
			return false, nil
		}
		if c.Target.Module != "" {
			q := proseWords(b.written, newSmartQuery(b.written, false))
			if q == nil || !q.unchanged || len(code) != 10 || q.condition.token(args[0]) == 0 || !q.soleHit(caller.lines, call) || !q.soleHit(callee.lines, target) {
				return false, nil
			}
		}
		refs, err := idx.searchSmartRequest(smartAnyTerm([]query.Query{referenceVeto(call.name, from), referenceExcept(target.name, []string{from, to})}), 0, nil)
		return err == nil && refs.Total == 0, err
	}
	return false, nil
}
