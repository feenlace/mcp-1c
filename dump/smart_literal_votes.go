package dump

import (
	"context"
	"crypto/sha256"
	"strings"
)

// LiteralScope attests one vector inventory against one read-only attachment.
// The caller keeps it with that inventory and discards it on replacement.
type LiteralScope struct {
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
	return &LiteralScope{idx, idx.pathIndex, idx.attachmentNotice, idx.gensig}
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
func (idx *Index) CheckScopedMethodVotes(ctx context.Context, s SearchSelection, scope *LiteralScope, generation, written string, sources []RankedMethod, keys map[string][sha256.Size]byte, checks []MethodCheck, evidence map[string][]MethodEvidence) (bool, []MethodVerdict, error) {
	if err := ctx.Err(); err != nil {
		return false, nil, err
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if err := idx.checkMethodSourcesLocked(s, sources); err != nil {
		return false, nil, err
	}
	if !idx.validScopeLocked(scope, generation) || len(sources) == 0 || s != (SearchSelection{}) && s.notice != scope.notice {
		return false, nil, nil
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
	exact := func(m RankedMethod, name string, wantTarget bool) bool {
		if !seen[m.Module] || m.Source == nil || *m.Source != keys[m.Module] || m.StartLine < 1 || m.EndLine < m.StartLine || m.LexicalLine != 0 && (m.LexicalLine < m.StartLine || m.LexicalLine > m.EndLine) {
			return false
		}
		for _, e := range evidence[m.Module] {
			if e.StartLine == m.StartLine && e.EndLine == m.EndLine && strings.EqualFold(name, e.Name) {
				return wantTarget && e.Confirmed || !wantTarget && e.Weak && !e.Confirmed
			}
		}
		return false
	}
	for _, check := range checks {
		if !exact(check.Target, check.TargetName, true) || !exact(check.Candidate, check.CandidateName, false) {
			return false, nil, nil
		}
	}
	// No inferred absence for syntax outside the supported query families.
	if len(checks) > 0 && MethodConcepts(written) == nil && !compositeName(written) {
		return false, nil, nil
	}
	votes, err := idx.methodVerdictsLocked(ctx, s, written, checks, evidence)
	return err == nil, votes, err
}

func (idx *Index) validScopeLocked(scope *LiteralScope, generation string) bool {
	return scope != nil && scope.index == idx && idx.literalLayerLocked() && scope.paths == idx.pathIndex && scope.notice == idx.attachmentNotice && generation == scope.generation && generation == idx.gensig
}
