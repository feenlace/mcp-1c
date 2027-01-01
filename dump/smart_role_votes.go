package dump

import (
	"context"
	"slices"
	"strconv"
	"strings"
)

// MethodRole binds one additional, independently tested decision. It
// contains no module body, proposed replacement or ranking information.
type MethodRole struct {
	operation         map[string]methodSource
	scope             literalBinding
	selection         *methodSelection
	written           string
	pair              MethodCheck
	catalogReferences bool
}

// ProposesRoleRemoval never changes what ordinary fusion sees. The complete
// original vote must still agree with its own separate vector proof.
func (s SearchSelection) ProposesRoleRemoval(v LexicalVote) bool {
	return s.methods != nil && !v.Linked && !v.Protected && slices.Contains(s.methods.roleProposals, v.Match.Module) && slices.Contains(s.methods.roleVotes, v)
}

func (r *MethodRole) matches(scope *LiteralScope, s SearchSelection, written string, c MethodCheck) bool {
	if r == nil || r.scope != scope.literalBinding || r.selection != s.methods || written != r.written || c.Target.Source == nil || c.Candidate.Source == nil ||
		*c.Target.Source != *r.pair.Target.Source || *c.Candidate.Source != *r.pair.Candidate.Source {
		return false
	}
	c.Target.Source, c.Candidate.Source = r.pair.Target.Source, r.pair.Candidate.Source
	return c == r.pair
}

// Check the physical line against the complete live interval and the bytes
// actually quoted by C. A declaration-only lexical hit need not have method
// metadata. In that case the source and unique containing interval still must.
func (s SearchSelection) roleLine(v LexicalVote, m RankedMethod, b *MethodBody) bool {
	return s.boundRoleLine(v, m, b, b.rowTarget != "")
}
func (s SearchSelection) boundRoleLine(v LexicalVote, m RankedMethod, b *MethodBody, group bool) bool {
	line := v.Match.Line
	if line < m.StartLine || line > m.EndLine || line != m.LexicalLine || v.Method.Module != m.Module || v.Method.LexicalLine != line {
		return false
	}
	source, ok := s.methods.sources[m.Module]
	if v.Method.Source == nil {
		if v.Method.StartLine != 0 || v.Method.EndLine != 0 {
			return false
		}
		if group {
			// A direct line in a complete group has no method vote. Its
			// source was retained by the actual method window, not single.
			if !ok || v.Protected || v.Linked || v.ProposedRemoval || v.Supplemental {
				return false
			}
		} else {
			if len(s.methods.roleVotes) != 1 || s.methods.single == nil {
				return false
			}
			source = *s.methods.single
		}
	} else if !ok || *v.Method.Source != source.digest || v.Method.StartLine != m.StartLine || v.Method.EndLine != m.EndLine {
		return false
	}
	if source.digest != *m.Source {
		return false
	}
	// A live reader may retain CR. Match the same five lines as
	// splitLines before clipping, without changing body or digest.
	first := max(0, line-3)
	window := b.lines[first:min(len(b.lines), line+2)]
	if group && b.rowTarget == "" && slices.ContainsFunc(window, func(s string) bool { return strings.HasSuffix(s, "\r") }) {
		window = slices.Clone(window)
		for j := range window {
			window[j] = strings.TrimSuffix(window[j], "\r")
		}
	}
	text := extractContext(window, line-1-first, 2, 0, 0)
	shown, _ := smartContext(b.lines, line, text, b.layout)
	return v.Match.Context == shown && shown != ""
}

func (b *MethodBody) roleCandidate(written, name string, m RankedMethod) *methodCandidate {
	if b == nil || b.written != written || m.Source == nil || m.StartLine < 1 || m.EndLine > len(b.lines) {
		return nil
	}
	orig := b.layout.uniqueNamedMethod(name)
	if orig.start != m.StartLine || orig.end != m.EndLine {
		return nil
	}
	for i, other := range b.layout.methods {
		if other.nameLine == orig.nameLine && !b.layout.separateMethod(i) {
			return nil
		}
	}
	c := &methodCandidate{lines: b.lines, evidence: MethodEvidence{Name: orig.name}}
	c.read.id = m.Module
	c.read.entry.content = b.lower
	c.read.entry.methods = b.layout
	return c
}

// ConfirmMethodRole checks one nominated pair while both live bodies are
// available. It cannot admit a method or change a score. The caller must pass
// the result through CheckScopedMethodVotes with the same pair and inventory.
func (scope *LiteralScope) ConfirmMethodRole(ctx context.Context, s SearchSelection, generation, written string, check MethodCheck, bodies map[string]*MethodBody, votes ...LexicalVote) (*MethodRole, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if scope == nil || scope.index == nil {
		return nil, nil
	}
	t, d := check.Target, check.Candidate
	a, b := bodies[t.Module], bodies[d.Module]
	target, other := a.roleCandidate(written, check.TargetName, t), b.roleCandidate(written, check.CandidateName, d)
	if target == nil || other == nil {
		return nil, nil
	}
	rowPair := b.rowPair(check)
	if (a.rowTarget != "" || b.rowTarget != "") && !rowPair {
		return nil, nil
	}
	hybrid := s != (SearchSelection{})
	var proposed, ordinary bool
	if hybrid {
		if s.notice != scope.notice || s.methods == nil || s.methods.roleQuery != written || len(votes) == 0 || !slices.Equal(s.methods.roleVotes, votes) {
			return nil, nil
		}
		seen := false
		for _, v := range votes {
			switch v.Match.Module {
			case t.Module:
				if seen || !s.roleLine(v, t, a) {
					return nil, nil
				}
				seen = true
			case d.Module:
				if !s.roleLine(v, d, b) || v.Linked || v.Protected {
					return nil, nil
				}
				proposed = s.ProposesRoleRemoval(v)
				ordinary = v.ProposedRemoval
			}
		}
		if !seen || (d.LexicalLine != 0) != (ordinary || proposed) {
			return nil, nil
		}
	} else if len(votes) != 0 || t.LexicalLine != 0 || d.LexicalLine != 0 {
		return nil, nil
	}
	idx := scope.index
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.validScopeLocked(scope, generation) {
		return nil, nil
	}
	if err := idx.checkMethodSourcesLocked(s, []RankedMethod{t, d}); err != nil {
		return nil, err
	}
	words := methodConcepts(smartExtraWords(written))
	if compositeName(written) {
		if t.Module != d.Module || !strings.EqualFold(check.TargetName, written) {
			return nil, nil
		}
		words = smartExtraWords(strings.Join(SplitBSLIdentifier(written), " "))
		if len(words) < 2 {
			return nil, nil
		}
	} else if !rowPair && !naturalMethods(written, words) {
		return nil, nil
	}
	x, y := words.methodSide(a, check.TargetName), words.methodSide(b, check.CandidateName)
	if x == nil || y == nil {
		return nil, nil
	}
	approved := false
	switch {
	case rowPair:
		approved = true
	case t.Module == d.Module:
		approved = words.keyRoles(written, target, x.method.name, y.method.name)
	case proposed && len(words) == 3:
		approved = len(words.independentCatalog(written, target, other)) == 2
	case proposed:
		anchor, mask := words.calculation(target.lines, x.method)
		approved = anchor != 0 && words.unrelatedAccessor(other, target, mask) && !words.methodRemovalVeto(x, y)
	case ordinary && len(words) == 3:
		terms, err := idx.smartCoverage(words, true, idx.smartFilter(SearchParams{}))
		if err != nil {
			return nil, err
		}
		line, same := methodConcepts{words[0], words[2]}.returnedComparison(b.lines, y.method)
		approved = len(terms) == 3 && words.comparedParameter(a.lines, x.method, terms, words.token(x.method.name)) && line != 0 && !same && !words.methodRemovalVeto(x, y)
	case d.LexicalLine == 0 && len(words) == 3:
		approved = words.titleSource(written, target) != nil && words.keyRoles(written, other, y.method.name, "") &&
			!strings.Contains(a.lower, y.name) && !strings.Contains(b.lower, x.name)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !approved {
		return nil, nil
	}
	ta, db := *t.Source, *d.Source
	check.Target.Source, check.Candidate.Source = &ta, &db
	return &MethodRole{scope: scope.literalBinding, selection: s.methods, written: written, pair: check, catalogReferences: proposed && len(words) == 3}, nil
}

// A formatted property is a value operand, not a call argument or a
// separate code lookup. Keep the receiver and the complete expression.
func (r roleLine) formats(param string) bool {
	return len(r) == 9 && validMethodName(r[4]) && strings.HasPrefix(r[6], "\"") &&
		r.is("формат", "(", param, ".", r[4], ",", r[6], ")", ";")
}

// Follow the prefix and the distinct formatted property through the return.
func (m catalogRole) prefixedKey(field string) string {
	if m.kind != "функция" || len(m.rows) != 2 {
		return ""
	}
	a, b := m.rows[0], m.rows[1]
	if len(a) != 11 || !validMethodName(a[0]) || a[0] == m.param || a[0] == field || !validMethodName(a[6]) || a[6] == field ||
		!a.is(a[0], "=", "лев", "(", m.param, ".", a[6], ",", a[8], ")", ";") {
		return ""
	}
	if n, err := strconv.ParseUint(a[8], 10, 32); err != nil || n == 0 {
		return ""
	}
	if len(b) < 6 || !strings.HasPrefix(b[3], "\"") || !b[:5].is("возврат", a[0], "+", b[3], "+") || !b[5:].formats(m.param) || b[9] != field {
		return ""
	}
	return a[6]
}

func (words methodConcepts) keyRoles(written string, c *methodCandidate, keyName, searchName string) bool {
	parts := SplitBSLIdentifier(keyName)
	if len(parts) != 2 {
		return false
	}
	field := smartTermWord(parts[1])
	document := strings.HasPrefix(c.read.id, "Документ.")
	kind := "Справочник"
	if document {
		kind = "Документ"
	}
	owner, roles := words.objectRoles(c, kind)
	if owner == "" {
		return false
	}
	title := searchName == ""
	key, lookup, caller := smartTermWord(keyName), smartTermWord(searchName), false
	generated, searched := false, false
	for _, m := range roles {
		name := smartTermWord(m.method.name)
		rows := m.rows
		if title {
			// Even a temporary in an object module can write the
			// requested attribute. Check every assignment, not just
			// the result of the key generator.
			for _, r := range rows {
				if len(r) >= 2 && r[0] == words[1].term && r[1] == "=" {
					return false
				}
			}
		}
		switch {
		case name == key:
			if !strings.EqualFold(written, key) && (len(words) != 3 || !completeSmartParameter(words, m.param) || !title && words.token(m.method.name) != 3) {
				return false
			}
			if document {
				ok, called := m.composition(lookup, field)
				if !ok || called || m.kind != "функция" {
					return false
				}
			} else {
				input := m.prefixedKey(field)
				if input == "" || title && (input != words[1].term || words.token(m.method.name)&2 != 0) {
					return false
				}
			}
			generated = true
		case (name == lookup || title) && m.param == field && m.kind == "функция":
			if searched {
				return false
			}
			if document {
				// An arbitrary manager member could mutate the object or
				// compute another value. Require a known key lookup.
				known := slices.ContainsFunc(BSLSearchAliases("Документы."+name), func(alias string) bool {
					return strings.HasPrefix(smartTermWord(alias), "documents.findby")
				})
				parts := SplitBSLIdentifier(m.method.name)
				stem := BSLWordStem(field)
				if !known || len(parts) < 2 || stem == "" || BSLWordStem(smartTermWord(parts[len(parts)-1])) != stem {
					return false
				}
				if len(rows) != 1 || !rows[0].is("возврат", "документы", ".", owner, ".", name, "(", field, ")", ";") {
					return false
				}
			} else if !m.lookup(owner, field, true) {
				return false
			}
			lookup, searched = name, true
		case !document && m.kind == "процедура" && len(rows) == 3:
			if caller || !rows[0].is("если", "пустаястрока", "(", field, ")", "тогда") ||
				!rows[1].is(field, "=", key, "(", "этотобъект", ")", ";") || !rows[2].is("конецесли", ";") {
				return false
			}
			caller = true
		case !document && m.kind == "процедура" && len(rows) == 1 && validMethodName(rows[0][0]) && rows[0][0] != field && rows[0].is(rows[0][0], "=", m.param, ";"):
		case document && m.kind == "функция" && len(rows) == 1 && m.param == field && len(rows[0]) == 10 && strings.HasPrefix(rows[0][5], "\"") &&
			rows[0].is("возврат", "стрнайти", "(", field, ",", rows[0][5], ")", ">", "1", ";"):
		default:
			return false
		}
	}
	if !generated || !searched || title && !caller {
		return false
	}
	text := smartTermWord(c.read.entry.content)
	nk, ns := 1, 1
	if caller {
		nk++
	}
	if document {
		ns++
	}
	for _, name := range []string{key, lookup} {
		for _, alias := range BSLSearchAliases(name) {
			if strings.Contains(text, smartTermWord(memberName(alias))) {
				return false
			}
		}
	}
	return strings.Count(text, key) == nk && strings.Count(text, lookup) == ns
}

// The vector caller checks both projections independently. Here the
// preposition must actually be part of a name in a complete method with
// no outgoing calls, advice, standalone use or local references.
func (b *MethodBody) serviceCandidate(c MethodCheck, preps []string) bool {
	name, d := c.CandidateName, c.Candidate
	if len(preps) == 0 || b.roleCandidate(b.written, name, d) == nil || !b.declarationOnly(name) {
		return false
	}
	m := b.layout.uniqueNamedMethod(name)
	if m.start != m.nameLine || b.leadingVeto(m, true) || simpleParameters(b.lines[m.start-1], name) == nil {
		return false
	}
	found := false
	for i, line := range b.lines[m.start-1 : m.end] {
		words, tokens := roleSpans(line)
		if len(words) == 0 && strings.TrimSpace(line) != "" {
			return false
		}
		for j, w := range words {
			// A handler can name its callback after a comma without a call.
			if i > 0 && (w == "(" || w == ",") || w == "[" || w == "выполнить" || w == "execute" || w == "новый" || w == "new" ||
				tokens[j].word == "" && !scalarLabel(w) || slices.Contains(preps, strings.Trim(w, "\"")) {
				return false
			}
			if !found && tokens[j].identifier {
				for _, part := range SplitBSLIdentifier(line[tokens[j].start:tokens[j].end]) {
					found = found || slices.Contains(preps, smartTermWord(part))
				}
			}
		}
	}
	if !found {
		return false
	}
	anchor, _, resolved := b.operation(m.start, m.end, nil, true)
	return resolved && anchor == 0
}

// ConfirmOperation binds a proposed operation to the actual live bodies.
// A standalone semantic promotion has only a target. An independent
// vector exclusion has only a candidate. Neither consumes a lexical vote.
func (scope *LiteralScope) ConfirmOperation(ctx context.Context, s SearchSelection, generation, written string, c MethodCheck, bodies map[string]*MethodBody, sources []RankedMethod, votes ...LexicalVote) (*MethodRole, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if scope == nil || scope.index == nil {
		return nil, nil
	}
	t, d := c.Target, c.Candidate
	a, b := bodies[t.Module], bodies[d.Module]
	promote := d == (RankedMethod{})
	if promote {
		if t.Module == "" || c.CandidateName != "" || t.LexicalLine != 0 || s != (SearchSelection{}) || len(votes) != 0 {
			return nil, nil
		}
		if a.roleCandidate(written, c.TargetName, t) == nil || a.SemanticOperation(t.StartLine, t.EndLine) == 0 {
			return nil, nil
		}
	} else if b == nil || b.written != written || d.Source == nil {
		return nil, nil
	}
	service := false
	if t.Module == "" {
		if t != (RankedMethod{}) || c.TargetName != "" || d.LexicalLine != 0 {
			return nil, nil
		}
		if terms, pair := OperationConcepts(written); len(terms) == 0 {
			_, preps := QuestionFrame(written)
			if pair || !b.serviceCandidate(c, preps) {
				return nil, nil
			}
			service = true
		}
	} else if !promote {
		_, pair := OperationConcepts(written)
		if !pair {
			return nil, nil
		}
		if t.Module == d.Module || a.roleCandidate(written, c.TargetName, t) == nil {
			return nil, nil
		}
		anchor, _ := a.Operation(t.StartLine, t.EndLine)
		if anchor == 0 || t.LexicalLine != 0 && t.LexicalLine != anchor {
			return nil, nil
		}
		if s != (SearchSelection{}) {
			if s.methods == nil || s.methods.operationQuery != written || len(votes) == 0 || !slices.Equal(votes, s.methods.roleVotes) {
				return nil, nil
			}
			var target, candidate bool
			for _, v := range votes {
				if v.Match.Module == t.Module {
					target = s.ProvesOperation(written, v) && s.boundRoleLine(v, t, a, true)
				}
				if v.Match.Module == d.Module {
					candidate = s.ProposesRoleRemoval(v) && s.boundRoleLine(v, d, b, true)
				}
			}
			if !target || !candidate {
				return nil, nil
			}
		} else if len(votes) > 0 || t.LexicalLine != 0 || d.LexicalLine != 0 {
			return nil, nil
		}
	}
	idx := scope.index
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.validScopeLocked(scope, generation) || s != (SearchSelection{}) && s.notice != scope.notice {
		return nil, nil
	}
	if err := idx.checkMethodSourcesLocked(s, sources); err != nil {
		return nil, err
	}
	var id string
	if service {
		if idx.pathByName[d.Module] == "" {
			return nil, nil
		}
		refs, err := idx.searchSmartRequest(referenceVeto(c.CandidateName, d.Module), 0, nil)
		if err != nil || refs.Total != 0 {
			return nil, err
		}
	} else if !promote {
		var ok bool
		var err error
		id, ok, err = idx.operationDependency(c, b)
		if !ok || err != nil {
			return nil, err
		}
	}
	if id != "" {
		dep := bodies[id]
		if dep == nil || dep.written != written || id == t.Module {
			return nil, nil
		}
		if yes, err := idx.linkedOperation(c, b, dep, id); !yes || err != nil {
			return nil, err
		}
	}
	keys := make(map[string]methodSource)
	for _, x := range sources {
		if promote && (x.Source == nil || idx.pathByName[x.Module] == "") {
			return nil, nil
		}
		if x.Source != nil && (promote || x.Module == d.Module || x.Module == t.Module || x.Module == id) {
			source := methodSource{digest: *x.Source}
			if s.methods != nil {
				source.revision = s.methods.sources[x.Module].revision
			}
			if source.revision == 0 {
				source.revision = idx.matchingRevision(x.Module, source.digest)
			}
			keys[x.Module] = source
		}
	}
	if key, ok := keys[d.Module]; !promote && (!ok || key.digest != *d.Source) {
		return nil, nil
	}
	if key, ok := keys[t.Module]; t.Module != "" && (!ok || key.digest != *t.Source) {
		return nil, nil
	}
	if _, ok := keys[id]; id != "" && !ok {
		return nil, nil
	}
	return &MethodRole{scope: scope.literalBinding, selection: s.methods, written: written, pair: c, operation: keys}, nil
}

// A vector-only reader may bypass the lexical cache. Bind a local
// revision only when it represents this exact read.
func (idx *Index) matchingRevision(id string, digest [32]byte) uint64 {
	idx.contentMu.RLock()
	entry := idx.contentByName[id]
	idx.contentMu.RUnlock()
	if entry.revision != 0 && rankedSourceDigest(entry.content) == digest {
		return entry.revision
	}
	return 0
}
