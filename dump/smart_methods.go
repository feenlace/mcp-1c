package dump

import (
	"slices"
	"strings"
)

type smartEvidence struct {
	words      []bool
	first, end int
}

func (e *smartEvidence) add(i, start, end int) {
	e.words[i] = true
	if e.end == 0 {
		e.first, e.end = start, end
	}
}

func (e smartEvidence) count() int {
	n := 0
	for _, found := range e.words {
		if found {
			n++
		}
	}
	return n
}

type smartLineSelector struct {
	words []smartExtraWord
	names map[string][]int
	stems map[string][]int
	extra bool
	memo  *smartRowMemo
}

func newSmartLineSelector(words []smartExtraWord, extra bool) smartLineSelector {
	s := smartLineSelector{words: words, names: make(map[string][]int), extra: extra}
	if extra {
		s.stems = make(map[string][]int)
	}
	for i, word := range words {
		_, spellings := spellings(word.term, writtenForms{word.term: []string{word.term}})
		for _, spelling := range spellings {
			key := smartTermWord(spelling)
			if !slices.Contains(s.names[key], i) {
				s.names[key] = append(s.names[key], i)
			}
		}
		if extra && word.stem != "" {
			s.stems[word.stem] = append(s.stems[word.stem], i)
		}
	}
	return s
}

func (s smartLineSelector) mayHoldPrimary(lower string) bool {
	// Case folding is rune-local. Only skip the expensive tokenization if
	// the whole lowercased line is already NFC, so a decomposed spelling
	// can never be rejected by this substring check.
	if NFC(lower) != lower {
		return true
	}
	for name := range s.names {
		if strings.Contains(lower, name) {
			return true
		}
	}
	return false
}

func (s smartLineSelector) evidence(line string, scratch []bool) smartEvidence {
	if s.extra && s.memo != nil {
		if known, ok := s.memo.evidence[line]; ok {
			return known
		}
	}
	clear(scratch)
	e := smartEvidence{words: scratch}
	var buffer [8]int
	smartWordRanges(line, func(start, end int) bool {
		raw := line[start:end]
		if !s.extra {
			for _, i := range s.names[smartTermWord(raw)] {
				e.add(i, start, end)
			}
			return true
		}
		var matches []int
		var known bool
		if s.memo != nil {
			matches, known = s.memo.tokens[raw]
		}
		if !known {
			matches = s.matchToken(raw, buffer[:0])
			if s.memo != nil {
				s.memo.rememberToken(raw, matches)
			}
		}
		for _, i := range matches {
			e.add(i, start, end)
		}
		return true
	})
	if s.extra && s.memo != nil && s.memo.reserve(len(line)+len(e.words)+64) {
		if s.memo.evidence == nil {
			s.memo.evidence = make(map[string]smartEvidence)
		}
		known := e
		known.words = slices.Clone(e.words)
		s.memo.evidence[strings.Clone(line)] = known
	}
	return e
}

// The matches depend only on this query and the exact original spelling.
// Evidence still takes its offsets from the current occurrence.
func (s smartLineSelector) matchToken(raw string, matches []int) []int {
	key := smartTermWord(raw)
	matches = append(matches, s.names[key]...)
	if parts := SplitBSLIdentifier(raw); len(parts) != 0 {
		for _, part := range parts {
			word := smartTermWord(part)
			for _, i := range s.names[word] {
				if s.words[i].expanded && s.words[i].term == word {
					matches = append(matches, i)
				}
			}
			matches = append(matches, s.stems[BSLWordStem(word)]...)
		}
	} else {
		matches = append(matches, s.stems[BSLWordStem(key)]...)
	}
	return matches
}

// smartQuality compares a complete name or written phrase first, then
// coverage, declaration and whether the evidence is in a confirmed method.
type smartQuality [4]int

type smartLineChoice struct {
	line          int
	matches       int
	quality       smartQuality
	first, length int
}

func smartCodeLine(line string) string {
	str := false
	_, end, ok := methodTokens(line, &str, nil)
	if !ok {
		return line
	}
	return line[:end]
}

func smartEvidenceChoice(evidence smartEvidence, line string, n int, q smartQuery, declaration bool) smartLineChoice {
	support := evidence.count()
	if support == 0 {
		return smartLineChoice{}
	}
	quality := smartQuality{0, support}
	if q.words > 1 && standsApart(spaced(strings.ToLower(line)), q.whole) {
		quality[0] = 1
	}
	if declaration {
		quality[2] = 1
	}
	first, length := runeSpan(line, evidence.first, evidence.end)
	return smartLineChoice{line: n, quality: quality, first: first, length: length}
}

func (s smartLineSelector) selectLine(idx *Index, content string, lines []string, q smartQuery, expanded, compareModules bool, read smartContentRead) smartLineChoice {
	var best smartLineChoice
	var source []sourceLine
	var rows map[int]smartEvidence
	scratch := make([]bool, len(s.words))
	if !s.extra {
		source = smartSourceLines(lines, s.memo)
		old := chooseLine(source, q, expanded)
		if forms := q.explicitEmptyCall(); old.line != 0 && len(forms) > 0 {
			for i, line := range lines {
				lower := strings.ToLower(line)
				for _, form := range forms {
					if standsApart(lower, spelled{text: form + "()"}) {
						if best.line == 0 {
							best.line = i + 1
						}
						best.matches++
						break
					}
				}
			}
			if best.line != 0 {
				return best
			}
			// A different argument list in an actual call still shows usage of
			// the name. A declaration with a different signature does not.
			inString := false
			parts, _, _ := methodTokens(lines[old.line-1], &inString, nil)
			if len(parts) != 0 {
				if kind, closing := methodKind(parts[0].word); kind != 0 && !closing {
					return best
				}
			}
		}
		if old.line == 0 || q.hasCodePunctuation() {
			return smartLineChoice{line: old.line, matches: old.matched}
		}
		code := smartCodeLine(lines[old.line-1])
		best = smartEvidenceChoice(s.evidence(code, scratch), code, old.line, q, false)
		best.line, best.matches = old.line, old.matched
	} else {
		rows = make(map[int]smartEvidence)
		for i, text := range lines {
			evidence := s.evidence(text, scratch)
			row := smartEvidenceChoice(evidence, text, i+1, q, false)
			if row.line != 0 {
				evidence.words = slices.Clone(evidence.words)
				rows[i] = evidence
				best.matches++
				if slices.Compare(row.quality[:], best.quality[:]) > 0 {
					row.matches = best.matches
					best = row
				}
			}
		}
	}
	if best.line == 0 || !compareModules && best.matches == 1 || len(s.words) == 0 {
		return best
	}

	// Only closed declarations emitted by the existing BSL parser can
	// accumulate coverage across lines. Malformed regions use the old fallback.
	covered := make([]bool, len(s.words))
	idx.scanSmartMethods(content, len(lines), read, func(codeEnds []int, m smartMethodRange) {
		bestInMethod := smartLineChoice{}
		clear(covered)
		for line := m.start; line <= m.end; line++ {
			i := line - 1
			if i >= len(lines) || codeEnds[i] == 0 || !s.extra && !s.mayHoldPrimary(source[i].lower) {
				continue
			}
			text := lines[i]
			code := text[:min(len(text), codeEnds[i])]
			var rowEvidence smartEvidence
			if s.extra && len(code) == len(text) {
				rowEvidence = rows[i]
			} else {
				rowEvidence = s.evidence(code, scratch)
			}
			for i, present := range rowEvidence.words {
				covered[i] = covered[i] || present
			}
			if rowEvidence.end == 0 {
				continue
			}
			row := smartEvidenceChoice(rowEvidence, code, line, q, line == m.start)
			if slices.Compare(row.quality[:], bestInMethod.quality[:]) > 0 {
				bestInMethod = row
			}
		}
		if bestInMethod.line == 0 {
			return
		}
		if len(s.words) == 1 && len(s.names[smartTermWord(m.name)]) != 0 {
			bestInMethod.quality[0] = 2
		}
		bestInMethod.quality[1] = smartEvidence{words: covered}.count()
		bestInMethod.quality[3] = 1
		if slices.Compare(bestInMethod.quality[:], best.quality[:]) > 0 {
			bestInMethod.matches = best.matches
			best = bestInMethod
		}
	})
	return best
}
