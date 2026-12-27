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
	words    []smartExtraWord
	names    map[string][]int
	memo     *smartRowMemo
	coverage []string
}

func newSmartLineSelector(words []smartExtraWord, coverage []string) smartLineSelector {
	s := smartLineSelector{words: words, coverage: coverage}
	if len(coverage) != 0 {
		return s
	}
	s.names = make(map[string][]int)
	for i, word := range words {
		_, spellings := spellings(word.term, writtenForms{word.term: []string{word.term}})
		for _, spelling := range spellings {
			key := smartTermWord(spelling)
			if !slices.Contains(s.names[key], i) {
				s.names[key] = append(s.names[key], i)
			}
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
	if len(s.coverage) != 0 && s.memo != nil {
		if known, ok := s.memo.evidence[line]; ok {
			return known
		}
	}
	clear(scratch)
	e := smartEvidence{words: scratch}
	var buffer [8]int
	smartWordRanges(line, func(start, end int) bool {
		raw := line[start:end]
		if len(s.coverage) == 0 {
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
	if len(s.coverage) != 0 && s.memo != nil && s.memo.reserve(len(line)+len(e.words)+64) {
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
	var scratch [8]string
	for _, term := range (*smartTermMemo)(nil).forWord(raw, scratch[:0]) {
		if i := slices.Index(s.coverage, term); i >= 0 {
			matches = append(matches, i)
		}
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

func (s smartLineSelector) selectDirectLine(lines []string, q smartQuery, expanded, compareModules bool, layout func() *smartMethodIndex) smartLineChoice {
	var best smartLineChoice
	source := smartSourceLines(lines, s.memo)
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
	scratch := make([]bool, len(s.words))
	code := smartCodeLine(lines[old.line-1])
	baseEvidence := s.evidence(code, scratch)
	best = smartEvidenceChoice(baseEvidence, code, old.line, q, false)
	best.line, best.matches = old.line, old.matched
	if !compareModules && best.matches == 1 || len(s.words) == 0 {
		return best
	}

	// Only closed declarations emitted by the existing BSL parser can
	// accumulate coverage across lines. Malformed regions use the old fallback.
	work := make([]bool, 2*len(s.words))
	covered, replayScratch := work[:len(s.words)], work[len(s.words):]
	parsed := layout()
	for _, method := range parsed.methods {
		bestInMethod := smartLineChoice{}
		clear(covered)
		for line := method.start; line <= method.end; line++ {
			i := line - 1
			if parsed.codeEnds[i] == 0 || !s.mayHoldPrimary(source[i].lower) {
				continue
			}
			text := lines[i][:parsed.codeEnds[i]]
			evidence := baseEvidence
			// Both views are prefixes of the same original row. A multiline
			// string can change the parser's effective end on that row.
			if line != old.line || len(text) != len(code) {
				evidence = s.evidence(text, replayScratch)
			}
			for j, present := range evidence.words {
				covered[j] = covered[j] || present
			}
			if evidence.end == 0 {
				continue
			}
			row := smartEvidenceChoice(evidence, text, line, q, line == method.start)
			if slices.Compare(row.quality[:], bestInMethod.quality[:]) > 0 {
				bestInMethod = row
			}
		}
		if bestInMethod.line == 0 {
			continue
		}
		if len(s.words) == 1 && len(s.names[smartTermWord(method.name)]) != 0 {
			bestInMethod.quality[0] = 2
		}
		bestInMethod.quality[1] = smartEvidence{words: covered}.count()
		bestInMethod.quality[3] = 1
		if slices.Compare(bestInMethod.quality[:], best.quality[:]) > 0 {
			bestInMethod.matches = best.matches
			best = bestInMethod
		}
	}
	return best
}
