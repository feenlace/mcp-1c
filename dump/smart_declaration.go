package dump

import (
	"context"
	"slices"
	"strings"
)

// DeclarationQuery returns the action, link and criterion of a potential
// declaration pair, or three empty words. It does not attest the pair.
func DeclarationQuery(query string) (action, link, criterion string) {
	if len(strings.Fields(query)) == 3 {
		phrase, _ := smartPositionQueries(query)
		if l := declarationShape(phrase, smartExtraWords(query)); l != nil {
			return l.action.term, l.link, l.attribute.term
		}
	}
	return "", "", ""
}

// IndependentDeclaration checks two complete modules and their one-based
// method intervals. It returns the comment and declaration lines or two
// zeros. The caller separately verifies the index, sources and generation.
func IndependentDeclaration(ctx context.Context, query string, direct, declaration RankedMethod, directLines, declarationLines []string) (directLine, declarationLine int) {
	phrase, _ := smartPositionQueries(query)
	l := declarationShape(phrase, smartExtraWords(query))
	if l == nil || ctx.Err() != nil || direct.Module == "" || declaration.Module == "" || direct.Module == declaration.Module {
		return 0, 0
	}
	initSearchSynonyms()
	l.collectNames()
	l.unique = true // Check this specific pair. Index uniqueness is checked separately.
	parsed, _ := parseSmartMethods(ctx, strings.Join(directLines, "\n"), len(directLines))
	best := chooseLine(smartSourceLines(directLines, nil), newSmartQuery(query, true), true)
	if best.line == 0 || !l.comment(directLines, parsed, smartLineChoice{line: best.line, matches: best.matched}) ||
		direct.StartLine != l.directMethod.start || direct.EndLine != l.directMethod.end {
		return 0, 0
	}
	parsed, _ = parseSmartMethods(ctx, strings.Join(declarationLines, "\n"), len(declarationLines))
	if !l.declaration(parsed, 0) || declaration.StartLine != l.extraMethod.start || declaration.EndLine != l.extraMethod.end ||
		!l.unrelated(declarationLines) || ctx.Err() != nil {
		return 0, 0
	}
	return l.directMethod.anchor, l.extraMethod.anchor
}

// Called under mu. Vector evidence is restricted to the same file layer.
func (idx *Index) declarationBase(generation string) bool {
	return generation != "" && generation == idx.gensig && idx.overlay == nil && len(idx.overlayMeta) == 0 &&
		idx.pathIndex != nil && len(idx.pathIndex.byNamespace[extKeyNamespace]) == 0
}

// AllowsDeclarationPair checks the global veto for standalone vector search.
// It uses the two unsorted group leaders only when both full counts are one.
// No module is read. Hybrid search already has this evidence in its selection.
func (idx *Index) AllowsDeclarationPair(ctx context.Context, generation, query, directID, declarationID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	phrase, _ := smartPositionQueries(query)
	words := smartExtraWords(query)
	if declarationShape(phrase, words) == nil || directID == declarationID {
		return false, nil
	}
	mq, _ := originalSmartQuery(addComposedWords(query))
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if err := idx.ctx.Err(); err != nil {
		return false, err
	}
	if !idx.declarationBase(generation) || idx.pathByName[directID] == "" || idx.pathByName[declarationID] == "" {
		return false, nil
	}
	r, err := idx.smartRanks(SearchParams{Limit: 1}, mq, nil, words, query, smartOperation{})
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return r.leaders != nil && r.leaders.unique && r.groups[smartDirect].Hits[0].ID == directID &&
		r.groups[smartSupplemental].Hits[0].ID == declarationID, nil
}

// OriginalDeclarationWindow restores the original clipped lexical votes for
// fusion. The flag reports a new exclusion even at limit one, where the direct
// hit was already hidden. Verification always uses the untouched selection.
func (s SearchSelection) OriginalDeclarationWindow(matches []Match) ([]Match, SearchSelection, bool) {
	p := s.exchange
	if p == nil || !p.excluded {
		return matches, s, false
	}
	original := *p
	original.excluded = false
	if !p.probe {
		matches = append(slices.Clip(matches), *p.hidden)
		original.hidden = nil
	}
	s.exchange = &original
	return matches, s, true
}

// CheckDeclarationPair confirms both votes before hybrid fusion. Pass the
// original selection and the digests of all reads, even for discarded votes.
// A changed source is an error even when the vector evidence is incomplete.
func (idx *Index) CheckDeclarationPair(selection SearchSelection, generation string, direct, declaration RankedMethod) (bool, error) {
	p := selection.exchange
	if p == nil || !p.excluded || p.directID == "" {
		return false, nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if err := idx.ctx.Err(); err != nil {
		return false, err
	}
	idx.contentMu.RLock()
	changed := idx.contentByName[p.directID].revision != p.directRevision || idx.contentByName[p.extraID].revision != p.extraRevision
	idx.contentMu.RUnlock()
	if changed || selection.notice != idx.attachmentNotice ||
		direct.Module == p.directID && direct.Source != nil && *direct.Source != p.directSource ||
		declaration.Module == p.extraID && declaration.Source != nil && *declaration.Source != p.extraSource {
		return false, ErrDumpSourceChanged
	}
	return idx.declarationBase(generation) && direct.Source != nil && declaration.Source != nil &&
		direct.Module == p.directID && declaration.Module == p.extraID &&
		p.direct == (methodLines{direct.StartLine, direct.EndLine, direct.LexicalLine}) &&
		p.extra == (methodLines{declaration.StartLine, declaration.EndLine, declaration.LexicalLine}), nil
}
