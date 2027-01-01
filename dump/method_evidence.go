package dump

import (
	"context"
	"math/bits"
	"slices"
	"strings"
)

// MethodEvidence describes one complete source interval. Weak requests a
// separate index and source check. It never authorizes removal by itself.
type MethodEvidence struct {
	StartLine, EndLine, Anchor int
	Name                       string
	Strength, Concepts         int
	Weak                       bool
	Confirmed, DeclarationOnly bool
	generic                    *MethodEvidence // Flat assessment of the same interval before role selection.

}

// QuestionProof distinguishes an operation proved on the source from
// the generic evidence that can also have Confirmed or Weak set.
func (e MethodEvidence) QuestionProof() bool {
	return e.generic != nil && (e.Confirmed || e.Weak)
}

// GenericEvidence returns the original assessment for ordinary ranking.
// A zero value means the question had no ordinary method assessment.
func (e MethodEvidence) GenericEvidence() MethodEvidence {
	if e.generic != nil {
		return *e.generic
	}
	return e
}

// AssessMethods checks the physical module, not a quoted context or a title.
// Strength orders a joint method (1), statement (2) and supported name (3).
func AssessMethods(ctx context.Context, query string, lines []string) []MethodEvidence {
	list, _ := AnalyzeMethods(ctx, query, lines)
	return list
}

// MethodConcepts returns normalized independent terms for a natural query.
// An empty slice keeps the caller's existing search path.
func MethodConcepts(query string) []string {
	words := smartExtraWords(query)
	if !naturalMethods(query, words) {
		return nil
	}
	terms := make([]string, 0, len(words))
	for _, part := range strings.Fields(query) {
		if len(terms) < len(words) && smartTermWord(part) == words[len(terms)].term {
			terms = append(terms, NFC(part))
		}
	}
	if len(terms) != len(words) {
		return nil
	}
	return terms
}

func naturalMethods(written string, words []smartExtraWord) bool {
	if len(words) < 2 || len(words) > 64 || searchOperation(SearchParams{}, written).name != "" {
		return false
	}
	for _, part := range strings.Fields(written) {
		switch smartTermWord(part) {
		case "не", "без", "нет", "и", "или", "но", "ни", "либо", "кроме", "not", "without", "and", "or", "except":
			return false
		}
		if !validMethodName(part) {
			return false
		}
	}
	for i, w := range words {
		if !w.expanded {
			return false
		}
		for _, earlier := range words[:i] {
			if w.stem != "" && earlier.stem == w.stem || slices.ContainsFunc(BSLSearchAliases(w.term), func(a string) bool { return strings.EqualFold(a, earlier.term) }) {
				return false
			}
		}
	}
	return true
}

type methodConcepts []smartExtraWord

func (words methodConcepts) token(raw string) uint64 {
	parts := SplitBSLIdentifier(raw)
	if len(parts) == 0 {
		parts = []string{raw}
	}
	var mask uint64
	for _, part := range parts {
		word := smartTermWord(part)
		stem := BSLWordStem(word)
		for i, w := range words {
			if word == w.term || stem != "" && w.stem == stem && IsCompleteBSLWordForm(w.term, word, stem, false) {
				mask |= 1 << i
				break
			}
		}
	}
	return mask
}

func (words methodConcepts) text(raw string) uint64 {
	var mask uint64
	smartWordRanges(raw, func(start, end int) bool {
		for part := range strings.SplitSeq(raw[start:end], ".") {
			mask |= words.token(part)
		}
		return true
	})
	return mask
}

// Keep the normalized spelling check and also reject names that are
// equal under simple case folding but have distinct lowercase forms.
func methodNameKey(name string) string {
	return eventSourceNameKey(smartTermWord(name))
}

func (layout *smartMethodIndex) nameCounts() map[string]int {
	counts := make(map[string]int, len(layout.methods))
	for _, m := range layout.methods {
		counts[methodNameKey(m.name)]++
	}
	return counts
}

func assessMethods(words methodConcepts, lines []string, layout *smartMethodIndex, partial []string) []MethodEvidence {
	if layout.incomplete {
		return nil
	}
	all := uint64(1)<<len(words) - 1
	var methods []MethodEvidence
	counts := layout.nameCounts()
	// Reuse a mask only for the exact spelling within this question.
	// An identifier always consumes at least one rune.
	var masks [256]struct {
		raw  string
		mask uint64
	}
	var scratch []methodToken
	for i, m := range layout.methods {
		if !layout.separateMethod(i) || counts[methodNameKey(m.name)] != 1 {
			continue
		}
		name := words.token(m.name)
		e := MethodEvidence{StartLine: m.start, EndLine: m.end, Anchor: m.nameLine, Name: m.name}
		var body, comment, params, best, data uint64
		inString, header, access := false, true, false
		for n := m.nameLine; n <= m.end; n++ {
			line := lines[n-1]
			tokens, end, ok := methodTokens(line, &inString, scratch)
			if !ok {
				return nil
			}
			scratch = tokens[:0]
			if end < len(line) {
				comment |= words.text(line[end:])
			}
			var row uint64
			for j, tok := range tokens {
				if tok.word == ";" {
					if bits.OnesCount64(row) > bits.OnesCount64(best) {
						best = row
						e.Anchor = n
					}
					body |= row
					row = 0
					continue
				}
				if header {
					if tok.word == ")" {
						header = false
					}
					if n == m.nameLine && tok.start <= m.nameByte {
						continue
					}
					if tok.identifier {
						params |= words.token(line[tok.start:tok.end])
					}
					continue
				}
				if tok.word == "." {
					access = true
				}
				if !tok.identifier || n == m.nameLine && (tok.word == "экспорт" || tok.word == "export") {
					continue
				}
				raw := line[tok.start:tok.end]
				slot := &masks[raw[len(raw)-1]^byte(len(raw))]
				if slot.raw != raw {
					slot.raw, slot.mask = raw, words.token(raw)
				}
				mask := slot.mask
				// A callee name alone does not identify the data operated on.
				if j+1 == len(tokens) || tokens[j+1].word != "(" {
					data |= mask
				}
				row |= mask
			}
			if bits.OnesCount64(row) > bits.OnesCount64(best) {
				best = row
				e.Anchor = n
			}
			body |= row
		}
		code := name | body | params
		e.Concepts = bits.OnesCount64(code)
		switch {
		case body != 0 && bits.OnesCount64(name) >= 2 && (code == all || code|comment == all && name&body != 0):
			e.Strength = 3
			e.Anchor = m.nameLine
		case best == all && data != 0:
			e.Strength = 2
		case code == all && data != 0:
			e.Strength = 1
		case partial != nil && words.comparedParameter(lines, m, partial, name):
			e.Strength = 3
			e.Anchor = m.nameLine
			e.Concepts = len(words)
		case (bits.OnesCount64(name|params|comment) == 1 || bits.OnesCount64(name) == 1 && comment&name != 0 && body == 0) && comment != 0 && access && data == 0 && code|comment != all:
			e.Weak = true
		case bits.OnesCount64(code|comment) == 1 && name != 0:
			e.Weak = otherParameterUse(lines, m, true)
		}
		methods = append(methods, e)
	}
	return methods
}

// A returned mapping over a different named parameter or a plain conversion
// of the requested parameter provides evidence about the actual operation.
// A mapping on the requested subject could implement the original operation.
func otherParameterUse(lines []string, m smartMethodRange, allowMapping bool) bool {
	args := simpleParameters(lines[m.nameLine-1], m.name)
	if len(args) == 0 {
		return false
	}
	parts := SplitBSLIdentifier(m.name)
	if len(parts) < 2 {
		return false
	}
	last := BSLWordStem(smartTermWord(parts[len(parts)-1]))
	if last == "" {
		return false
	}
	var expression []methodToken
	var source string
	var inString bool
	for _, line := range lines[m.nameLine : m.end-1] {
		tokens, _, ok := methodTokens(line, &inString, nil)
		if !ok || inString {
			return false
		}
		if len(tokens) == 0 {
			continue
		}
		head := smartTermWord(tokens[0].word)
		if len(expression) != 0 || head != "возврат" && head != "return" {
			return false
		}
		expression, source = tokens, line
	}
	for j, t := range expression {
		if !t.identifier || !slices.Contains(args, smartTermWord(t.word)) || BSLWordStem(smartTermWord(t.word)) != last {
			continue
		}
		if j == 3 && len(expression) == 6 && expression[2].word == "(" && expression[4].word == ")" && expression[5].word == ";" && len(BSLSearchAliases(expression[1].word)) != 0 {
			return true
		}
		if allowMapping && j >= 2 && expression[j-1].word == "," && strings.EqualFold(source[expression[j-2].start:expression[j-2].end], "\""+t.word+"\"") {
			return true
		}
	}
	return false
}
