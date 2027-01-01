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
	words         []smartExtraWord
	wordPositions map[string][]int
	memo          *smartRowMemo
	coverage      []string
	eventDirect   bool
}

func newSmartLineSelector(words []smartExtraWord, coverage []string) smartLineSelector {
	s := smartLineSelector{words: words, coverage: coverage}
	if len(coverage) != 0 {
		return s
	}
	s.wordPositions = make(map[string][]int)
	for i, word := range words {
		_, spellings := spellings(word.term, writtenForms{word.term: []string{word.term}})
		for _, spelling := range spellings {
			key := smartTermWord(spelling)
			if !slices.Contains(s.wordPositions[key], i) {
				s.wordPositions[key] = append(s.wordPositions[key], i)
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
	for name := range s.wordPositions {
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
			for _, i := range s.wordPositions[smartTermWord(raw)] {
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
	anchorName    bool
}

func smartCodeLine(line string) string {
	if !strings.Contains(line, "//") {
		return line
	}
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

func (s smartLineSelector) selectDirectLine(lines []string, q smartQuery, expanded, compareModules bool, ranks smartRankedSearch, layout func() *smartMethodIndex) smartLineChoice {
	var best smartLineChoice
	source := smartSourceLines(lines, s.memo)
	var target, opposite smartMethodRange
	if s.eventDirect {
		parsed := layout()
		target = parsed.uniqueNamedMethod(ranks.eventName)
		opposite = parsed.uniqueNamedMethod(ranks.eventOpposite)
	}
	old := chooseLineCounting(source, q, expanded, target.nameLine)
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
	// A trailing question mark on a single complete word is prose.
	// Keep a literal hit, and never relax call or argument punctuation.
	if old.line == 0 && (len(q.parts) == 1 || ranks.tail != "") {
		word := ranks.tail
		if len(q.parts) == 1 && len(q.parts[0].words) == 1 && strings.HasSuffix(q.parts[0].text, "?") {
			word = strings.TrimSuffix(q.parts[0].text, "?")
		}
		if smartComponent(smartTermWord(word)) {
			for i, raw := range lines {
				if standsApart(smartTermWord(raw), spelled{text: smartTermWord(word)}) {
					if best.line == 0 {
						best.line, best.anchorName = i+1, true
						best.first, best.length = locateSmart(word, raw)
					}
					best.matches++
				}
			}
			return best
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
	var declaration, inflected smartMethodRange
	var named int
	var ambiguous bool
	var nameKey, parameter string
	if old.rank[0] == 1 && old.rank[1] > 0 && old.matched > 1 {
		nameKey, parameter = s.directDeclarationQuery(q, ranks)
	}
	for i, method := range parsed.methods {
		if !ambiguous && nameKey != "" && smartDeclarationParts(method.name) == nameKey {
			named++
			if parsed.separateMethod(i) {
				raw := simpleSmartParameter(lines[method.nameLine-1][:parsed.codeEnds[method.nameLine-1]], method)
				last := ranks.coverage[len(ranks.coverage)-1]
				stem, expanded := strings.CutPrefix(last, "s_")
				if raw != "" && (strings.EqualFold(raw, parameter) || expanded && BSLWordStem(smartTermWord(raw)) == stem) {
					ambiguous = declaration.nameLine != 0
					declaration = method
				} else if !ranks.filtered && !parsed.incomplete && last == "p_"+parameter && completeSmartParameter(s.words, raw) {
					inflected = method
				}
			}
		}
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
		if len(s.words) == 1 && len(s.wordPositions[smartTermWord(method.name)]) != 0 {
			bestInMethod.quality[0] = 2
		}
		bestInMethod.quality[1] = smartEvidence{words: covered}.count()
		bestInMethod.quality[3] = 1
		if slices.Compare(bestInMethod.quality[:], best.quality[:]) > 0 {
			bestInMethod.matches = best.matches
			best = bestInMethod
		}
	}
	if target.nameLine != 0 && opposite.nameLine != 0 && old.matched > 1 && old.rank[4] == 0 &&
		best.quality[0] == 0 && best.line >= opposite.start && best.line <= opposite.end &&
		!hasSmartNamedCall(lines[best.line-1][:parsed.codeEnds[best.line-1]], target.name) {
		return best.atDeclaration(lines, target, old.counted)
	}
	// Only fill a missing declaration. A second matching name, even
	// with different parameters, cannot establish a unique local form.
	if declaration.nameLine == 0 && named == 1 && inflected.nameLine != 0 && parsed.uniqueNamedMethod(inflected.name).nameLine != 0 {
		declaration = inflected
	}
	if !ambiguous && declaration.nameLine != 0 && best.quality[0] == 0 && best.quality[1] == 1 {
		row := &source[declaration.nameLine-1]
		counted := row.rank(q, func(p queryPart) [][]string { return p.own })[1] > 0
		return best.atDeclaration(lines, declaration, counted)
	}
	return best
}

func (s smartLineSelector) directDeclarationQuery(q smartQuery, ranks smartRankedSearch) (nameKey, parameter string) {
	n := len(ranks.phrase)
	if n < 3 || n != q.words || n != len(s.words) || n != len(ranks.coverage) ||
		!strings.HasPrefix(ranks.declaration, smartPartsPrefix) {
		return "", ""
	}
	i := strings.LastIndexByte(ranks.declaration, ':')
	return ranks.declaration[:i], ranks.declaration[i+1:]
}

func simpleSmartParameter(code string, method smartMethodRange) string {
	suffix := code[method.nameByte+len(method.name):]
	close := strings.IndexByte(suffix, ')')
	if close < 0 {
		return ""
	}
	var buffer [3]methodToken
	inString := false
	header := suffix[:close+1]
	parts, _, _ := methodTokens(header, &inString, buffer[:0])
	if len(parts) != 3 || parts[0].word != "(" || !parts[1].identifier || parts[2].word != ")" {
		return ""
	}
	raw := header[parts[1].start:parts[1].end]
	if !validMethodName(raw) {
		return ""
	}
	return raw
}

// Only the actual parameter can support this inflection. Another occurrence
// elsewhere in the index does not prove that the question is a complete form.
func completeSmartParameter(words []smartExtraWord, raw string) bool {
	last := words[len(words)-1]
	word := smartTermWord(raw)
	if last.term == word {
		return true
	}
	if last.stem == "" || BSLWordStem(word) != last.stem || !IsCompleteBSLWordForm(last.term, word, last.stem, false) {
		return false
	}
	for _, earlier := range words[:len(words)-1] {
		if earlier.stem == last.stem {
			return false
		}
	}
	return true
}

func (p *smartMethodIndex) separateMethod(i int) bool {
	method := p.methods[i]
	return (i == 0 || p.methods[i-1].end < method.start) &&
		(i+1 == len(p.methods) || p.methods[i+1].start > method.end)
}

func (p *smartMethodIndex) uniqueNamedMethod(name string) smartMethodRange {
	var found smartMethodRange
	for i, method := range p.methods {
		if strings.EqualFold(name, method.name) {
			if found.nameLine != 0 || !p.separateMethod(i) {
				return smartMethodRange{}
			}
			found = method
		}
	}
	return found
}

func (best smartLineChoice) atDeclaration(lines []string, method smartMethodRange, counted bool) smartLineChoice {
	best.line = method.nameLine
	best.first, best.length = runeSpan(lines[best.line-1], method.nameByte, method.nameByte+len(method.name))
	best.anchorName = true
	if !counted {
		best.matches++
	}
	return best
}

func hasSmartNamedCall(code, name string) bool {
	if !strings.Contains(strings.ToLower(code), strings.ToLower(name)) {
		return false
	}
	inString := false
	parts, _, _ := methodTokens(code, &inString, nil)
	for i, part := range parts[:max(0, len(parts)-1)] {
		if part.identifier && strings.EqualFold(code[part.start:part.end], name) && parts[i+1].word == "(" {
			return true
		}
	}
	return false
}
