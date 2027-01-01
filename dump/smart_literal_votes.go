package dump

import (
	"context"
	"crypto/sha256"
	"slices"
	"strings"
)

// LiteralScope attests one vector inventory against one read-only attachment.
// The caller keeps it with that inventory and discards it on replacement.
type LiteralScope struct {
	literalBinding
	reads *methodSelection
}

type literalBinding struct {
	index      *Index
	paths      *PathIndex
	notice     *attachmentNotice
	generation string
}

func (idx *Index) literalLayerLocked() bool {
	return idx.ready.Load() && idx.readOnly && idx.gensig != "" && idx.attachmentNotice != nil && idx.pathIndex != nil && idx.overlay == nil && len(idx.overlayMeta) == 0
}

// BindLiteralScope checks sorted full vector IDs once, not the subset for
// which a chunk survived vector indexing. A nil scope keeps ordinary fusion.
func (idx *Index) BindLiteralScope(names []string) *LiteralScope {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.literalLayerLocked() || len(names) != len(idx.pathIndex.docIDSet) || len(names) != len(idx.pathByName) {
		return nil
	}
	for i, id := range names {
		if _, ok := idx.pathIndex.docIDSet[id]; !ok || id == "" || id != NFC(id) || i > 0 && names[i-1] >= id || idx.pathByName[id] == "" {
			return nil
		}
	}
	return &LiteralScope{literalBinding: literalBinding{idx, idx.pathIndex, idx.attachmentNotice, idx.gensig}}
}

// WithMethodSources returns a request-local scope for the reads actually
// used in ranking, even when no proposal survived. The inventory stays shared.
func (scope *LiteralScope) WithMethodSources(generation string, sources []RankedMethod, roles ...*MethodRole) *LiteralScope {
	if scope == nil || scope.index == nil || len(sources) == 0 {
		return scope
	}
	idx := scope.index
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.validScopeLocked(scope, generation) {
		// A role may have confirmed this very attachment before it
		// was retired. Only a matching read ties it to this request.
		if generation == scope.generation && scope.notice != idx.attachmentNotice {
			for _, role := range roles {
				if role == nil || role.scope != scope.literalBinding {
					continue
				}
				for _, x := range sources {
					if r, ok := role.operation[x.Module]; ok && x.Source != nil && r.digest == *x.Source {
						return &LiteralScope{literalBinding: scope.literalBinding, reads: &methodSelection{sources: role.operation}}
					}
				}
			}
		}
		return scope
	}
	known := make(map[string]methodSource, len(sources))
	for _, x := range sources {
		if x.Source == nil || idx.pathByName[x.Module] == "" {
			continue
		}
		source := methodSource{digest: *x.Source}
		for _, role := range roles {
			if role != nil && role.scope == scope.literalBinding {
				// Equal bytes can have different revisions. Keep the
				// earliest observation regardless of proposal order.
				r := role.operation[x.Module]
				if r.revision != 0 && r.digest == source.digest && (source.revision == 0 || r.revision < source.revision) {
					source = r
				}
			}
		}
		if source.revision == 0 {
			source.revision = idx.matchingRevision(x.Module, source.digest)
		}
		if source.revision != 0 {
			known[x.Module] = source
		}
	}
	return &LiteralScope{literalBinding: scope.literalBinding, reads: &methodSelection{sources: known}}
}

type literalVotePair struct {
	written           string
	target, candidate MethodEvidence
}

// LiteralPair reports a complete pre-limit conflict, including the actual
// lexical anchors. Vector coverage and source agreement are checked separately.
func (s SearchSelection) LiteralPair() (MethodCheck, bool) {
	if s.methods == nil || s.methods.literal == nil || len(s.methods.votes) != 2 {
		return MethodCheck{}, false
	}
	p := s.methods.literal
	a, b := s.methods.votes[0], s.methods.votes[1]
	matches := func(m RankedMethod, e MethodEvidence) bool {
		return m.Source != nil && m.StartLine == e.StartLine && m.EndLine == e.EndLine && m.LexicalLine == e.Anchor && e.Anchor > 0
	}
	if !a.Protected || b.Protected || b.Linked || !b.ProposedRemoval || !matches(a.Method, p.target) || !matches(b.Method, p.candidate) {
		return MethodCheck{}, false
	}
	return MethodCheck{a.Method, b.Method, p.target.Name, p.candidate.Name}, true
}

// CheckLiteralPair confirms only the lexical side of a pair independently
// covered by vector search. Historical keys cannot prove a concurrent change.
func (idx *Index) CheckLiteralPair(ctx context.Context, s SearchSelection, scope *LiteralScope, generation, written string, sources []RankedMethod, keys map[string][sha256.Size]byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if err := idx.checkMethodSourcesLocked(s, sources); err != nil {
		return false, err
	}
	if !idx.validScopeLocked(scope, generation) || s.notice != scope.notice {
		return false, nil
	}
	if _, ok := s.LiteralPair(); !ok || s.methods.literal.written != written {
		return false, nil
	}
	for id, source := range s.methods.sources {
		if key, ok := keys[id]; !ok || key != source.digest || idx.pathByName[id] == "" {
			return false, nil
		}
	}
	return true, nil
}

// CheckScopedMethodVotes verifies every consulted source against an already
// bound inventory. Standalone semantic search supplies a zero selection.
// The caller has evaluated the complete modules before releasing their text.
func (idx *Index) CheckScopedMethodVotes(ctx context.Context, s SearchSelection, scope *LiteralScope, generation, written string, sources []RankedMethod, keys map[string][sha256.Size]byte, checks []MethodCheck, evidence map[string][]MethodEvidence, roles ...*MethodRole) (bool, []MethodVerdict, error) {
	if err := ctx.Err(); err != nil {
		return false, nil, err
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if err := idx.checkMethodSourcesLocked(s, sources); err != nil {
		return false, nil, err
	}
	// Only a request-local capture proves the attachment was current
	// at selection when standalone semantic search had no lexical notice.
	if scope != nil && scope.reads != nil && scope.index == idx && scope.notice != idx.attachmentNotice {
		return false, nil, ErrDumpSourceChanged
	}
	if !idx.validScopeLocked(scope, generation) || len(sources) == 0 || s != (SearchSelection{}) && s.notice != scope.notice {
		return false, nil, nil
	}
	// A historical key mismatch must not mask a confirmed change to
	// another source during this search.
	if scope.reads != nil {
		if err := idx.checkMethodSourcesLocked(SearchSelection{methods: scope.reads}, sources); err != nil {
			return false, nil, err
		}
	}
	if s.methods != nil {
		for id, source := range s.methods.sources {
			if key, ok := keys[id]; !ok || key != source.digest || idx.pathByName[id] == "" {
				return false, nil, nil
			}
		}
	}
	seen := make(map[string]bool, len(sources))
	for _, read := range sources {
		if key, ok := keys[read.Module]; !ok || read.Source == nil || *read.Source != key || idx.pathByName[read.Module] == "" {
			return false, nil, nil
		}
		seen[read.Module] = true
	}
	for id := range evidence {
		if !seen[id] {
			return false, nil, nil
		}
	}
	question, joint := false, false
	if len(checks) > 0 {
		terms, selection := questionOperands(written)
		question, joint = len(terms) > 0, selection
	}
	exact := func(m RankedMethod, name string, wantTarget, role bool) bool {
		if !seen[m.Module] || m.Source == nil || *m.Source != keys[m.Module] || m.StartLine < 1 || m.EndLine < m.StartLine || m.LexicalLine != 0 && (m.LexicalLine < m.StartLine || m.LexicalLine > m.EndLine) {
			return false
		}
		for _, e := range evidence[m.Module] {
			if e.StartLine == m.StartLine && e.EndLine == m.EndLine && strings.EqualFold(name, e.Name) {
				if question && !e.QuestionProof() {
					return false
				}
				return role && !joint || wantTarget && e.Confirmed || !wantTarget && e.Weak && !e.Confirmed
			}
		}
		return false
	}
	// The role-specific checks are a suffix. Missing proof invalidates
	// only that proposal and never enters the ordinary confirmation path.
	requested := checks
	base := len(checks) - len(roles)
	if base < 0 {
		return false, nil, nil
	}
	if len(roles) != 0 || joint {
		checks = slices.Clone(checks)
	}
	ordinary := len(checks)
	for i, check := range checks {
		role := i >= base
		if role && roles[i-base] != nil && roles[i-base].operation != nil {
			checks[i] = MethodCheck{}
			ordinary--
			continue
		}
		if role && !roles[i-base].matches(scope, s, written, check) || !exact(check.Target, check.TargetName, true, role) || !exact(check.Candidate, check.CandidateName, false, role) {
			if !role {
				return false, nil, nil
			}
			checks[i] = MethodCheck{}
		} else if joint && !role {
			// A missing pair proof cannot discard the already bound
			// target or grant removal through ordinary approval.
			checks[i] = MethodCheck{}
		}
	}
	// No inferred absence for syntax outside the supported query families.
	if ordinary > 0 && MethodConcepts(written) == nil && !compositeName(written) && !question {
		return false, nil, nil
	}
	votes, err := idx.methodVerdictsLocked(ctx, s, written, checks, evidence, roles...)
	if err != nil {
		return false, nil, err
	}
	for i, role := range roles {
		j := base + i
		if role != nil && role.operation != nil {
			if role.operationAllowed(scope, s, written, requested[j], seen, keys) {
				idx.contentMu.RLock()
				for id, source := range role.operation {
					if source.revision != 0 && idx.contentByName[id].revision != source.revision {
						idx.contentMu.RUnlock()
						return false, nil, ErrDumpSourceChanged
					}
				}
				idx.contentMu.RUnlock()
				votes[j].Allowed = true
				if requested[j].Candidate.LexicalLine != 0 {
					present := true
					votes[j].LexicalVote = &present
				}
			}
			continue
		}
		if checks[j].Target.Source == nil {
			continue
		}
		if role.selection != nil && votes[j].Allowed {
			// The sole declaration has no original method vote. Its
			// quoted bytes were bound separately by roleLine.
			if source := role.selection.single; source != nil {
				idx.contentMu.RLock()
				changed := idx.contentByName[role.pair.Target.Module].revision != source.revision
				idx.contentMu.RUnlock()
				if changed {
					return false, nil, ErrDumpSourceChanged
				}
			}
			present := role.pair.Candidate.LexicalLine != 0
			votes[j].LexicalVote = &present
		}
	}
	return true, votes, nil
}

func (idx *Index) validScopeLocked(scope *LiteralScope, generation string) bool {
	return scope != nil && scope.index == idx && idx.literalLayerLocked() && scope.paths == idx.pathIndex && scope.notice == idx.attachmentNotice && generation == scope.generation && generation == idx.gensig
}

// An operation receipt has already checked the complete method bodies.
// Bind the same IDs and keys at the late scoped check, including the
// hidden side of a one-hop call. Never infer absence of a lexical vote.
func (r *MethodRole) operationAllowed(scope *LiteralScope, s SearchSelection, written string, c MethodCheck, seen map[string]bool, keys map[string][32]byte) bool {
	if r.scope != scope.literalBinding || r.selection != s.methods || written != r.written {
		return false
	}
	if r.pair.Candidate == (RankedMethod{}) {
		if c.Candidate != (RankedMethod{}) || s != (SearchSelection{}) {
			return false
		}
	} else if c.Candidate.Source == nil || *c.Candidate.Source != r.operation[c.Candidate.Module].digest {
		return false
	}
	if c.Target.Module != "" && (c.Target.Source == nil || *c.Target.Source != r.operation[c.Target.Module].digest) {
		return false
	}
	c.Target.Source, c.Candidate.Source = r.pair.Target.Source, r.pair.Candidate.Source
	if c != r.pair {
		return false
	}
	for id, source := range r.operation {
		if !seen[id] || keys[id] != source.digest {
			return false
		}
	}
	return true
}
