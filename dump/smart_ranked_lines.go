package dump

import (
	"slices"
	"strings"
)

func (s smartLineSelector) classLine(lines []string, q smartQuery, expanded, compare bool, class smartClass, ranks smartRankedSearch, layout func() *smartMethodIndex) smartLineChoice {
	switch class {
	case smartDirect:
		return s.selectDirectLine(lines, q, expanded, compare, ranks, layout)
	case smartLiteral:
		for i, end := range layout().codeEnds {
			if end == 0 {
				continue
			}
			line := lines[i][:end]
			if first, last := findSmartPhrase(line, ranks.phrase); first >= 0 {
				count := s.directLineCount(lines, q, expanded, 0)
				first, length := runeSpan(line, first, last)
				return smartLineChoice{line: i + 1, matches: count, first: first, length: length}
			}
		}
	case smartEvent:
		method := layout().uniqueNamedMethod(ranks.eventName)
		if method.nameLine != 0 {
			matches := s.directLineCount(lines, q, expanded, method.nameLine)
			return (smartLineChoice{matches: matches}).atDeclaration(lines, method, true)
		}
	case smartDirectDeclaration, smartOtherDeclaration:
		for _, method := range layout().methods {
			key := smartNamePrefix + strings.ToLower(method.name)
			if ranks.declaration == key || len(q.parts) > 1 && NFC(ranks.declaration) == key || ranks.declaration == smartDeclarationParts(method.name) {
				chosen := method.nameLine
				include := 0
				// An explicit question can end in "Name?". Count the verified
				// declaration even if that spelling never occurs on its line.
				if len(q.parts) > 1 || strings.HasPrefix(ranks.declaration, smartPartsPrefix) {
					include = chosen
				}
				count := s.directLineCount(lines, q, expanded, include)
				text := lines[chosen-1]
				first, length := runeSpan(text, method.nameByte, method.nameByte+len(method.name))
				return smartLineChoice{line: chosen, matches: count, first: first, length: length}
			}
		}
	case smartSupplemental:
		return s.coverageLine(lines, q, layout(), ranks.alternative)
	}
	return smartLineChoice{}
}

func (s smartLineSelector) directLineCount(lines []string, q smartQuery, expanded bool, include int) int {
	rows := smartSourceLines(lines, s.memo)
	chosen := chooseLineCounting(rows, q, expanded, include)
	if include != 0 && !chosen.counted {
		return chosen.matched + 1
	}
	return chosen.matched
}

func (s smartLineSelector) coverageLine(lines []string, q smartQuery, layout *smartMethodIndex, alternative bool) smartLineChoice {
	var choice smartLineChoice
	covered := make([]bool, len(s.coverage))
	scratch := make([]bool, len(s.coverage))
	visitSmartRegions(len(lines), layout.methods, func(first, last int, method smartMethodRange) {
		clear(covered)
		var best smartLineChoice
		matches := 0
		for n := first; n <= last; n++ {
			row := lines[n-1]
			evidence := s.evidence(row, scratch)
			if evidence.end == 0 {
				continue
			}
			matches++
			for i, present := range evidence.words {
				covered[i] = covered[i] || present
			}
			candidate := smartEvidenceChoice(evidence, row, n, q, n == method.nameLine)
			if slices.Compare(candidate.quality[:], best.quality[:]) > 0 {
				best = candidate
			}
		}
		complete := !slices.Contains(covered, false)
		if alternative {
			complete = covered[0] && (covered[1] || covered[2])
		}
		if best.line == 0 || !complete {
			return
		}
		choice.matches += matches
		if choice.line == 0 || slices.Compare(best.quality[:], choice.quality[:]) > 0 {
			best.matches = choice.matches
			choice = best
		}
	})
	return choice
}

func smartContext(lines []string, chosen int, original string, layout *smartMethodIndex) (string, int) {
	first, last := max(1, chosen-2), min(len(lines), chosen+2)
	start, end := first, last
	for _, method := range layout.methods {
		if method.end < chosen {
			start = max(start, method.end+1)
			continue
		}
		if method.start > chosen {
			end = min(end, method.start-1)
			break
		}
		start, end = max(start, method.start), min(end, method.end)
		break
	}
	if start == first && end == last {
		return original, start
	}
	clipped := strings.Split(original, "\n")
	return strings.Join(clipped[start-first:end-first+1], "\n"), start
}

// If the old window contains no boundary words, no confirmed method can clip it.
func smartWindowMayCrossMethod(lines []string, chosen int) bool {
	for _, line := range lines[max(0, chosen-3):min(len(lines), chosen+2)] {
		lower := strings.ToLower(line)
		for _, keyword := range []string{"процедура", "конецпроцедуры", "функция", "конецфункции", "procedure", "endprocedure", "function", "endfunction"} {
			if strings.Contains(lower, keyword) {
				return true
			}
		}
	}
	return false
}
