package dump

import (
	"context"
	"slices"
	"strings"
)

// DirectMethodCallArgument returns the original spelling of the single
// identifier passed to an unqualified call of neighbor in target, or "" if
// the query, declarations or call do not establish that relationship.
// The argument must name the neighbor's parameter and a noninitial component
// of targetName. Callers supply complete function ranges from the same
// module and verify that both names are unique in that module.
func DirectMethodCallArgument(query, targetName string, target []string, neighborName string, neighbor []string) string {
	key := smartDeclarationParts(targetName)
	if key == "" || strings.EqualFold(targetName, neighborName) {
		return ""
	}
	callee, ok := confirmedFunction(neighborName, neighbor)
	if !ok {
		return ""
	}
	arg := simpleSmartParameter(stripBOM(neighbor[0]), callee)
	if arg == "" || !slices.ContainsFunc(SplitBSLIdentifier(targetName)[1:], func(part string) bool { return strings.EqualFold(part, arg) }) {
		return ""
	}
	caller, ok := confirmedFunction(targetName, target)
	if !ok {
		return ""
	}
	if !strings.EqualFold(strings.TrimSpace(query), targetName) {
		words := smartExtraWords(query)
		phrase, decl := smartPositionQueries(query)
		if len(words) < 3 || len(words) != len(phrase) || decl != key+":"+words[len(words)-1].term ||
			!completeSmartParameter(words, simpleSmartParameter(stripBOM(target[0]), caller)) {
			return ""
		}
	}
	var inString bool
	var tokens []methodToken
	var previous string
	for _, line := range target[1 : len(target)-1] {
		tokens, _, ok = methodTokens(line, &inString, tokens)
		if !ok {
			return ""
		}
		for i, tok := range tokens {
			if tok.identifier && strings.EqualFold(tok.word, neighborName) && previous != "." && !strings.EqualFold(previous, "Новый") && !strings.EqualFold(previous, "new") &&
				i+3 < len(tokens) && tokens[i+1].word == "(" && tokens[i+2].identifier && strings.EqualFold(tokens[i+2].word, arg) && tokens[i+3].word == ")" {
				return line[tokens[i+2].start:tokens[i+2].end]
			}
			previous = tok.word
		}
	}
	return ""
}

func confirmedFunction(name string, lines []string) (smartMethodRange, bool) {
	if len(lines) < 2 {
		return smartMethodRange{}, false
	}
	var method MethodMatch
	count := 0
	malformed := scanMethods(context.Background(), strings.Join(lines, "\n"), MethodTerms{}, func(m MethodMatch) { count++; method = m })
	if malformed || count != 1 || method.kind != 2 || !strings.EqualFold(method.Name, name) || method.StartLine != 1 || method.nameLine != 1 || method.EndLine != len(lines) {
		return smartMethodRange{}, false
	}
	// A complete single-line signature keeps defaults and calls in the
	// declaration out of the body scan.
	var inString bool
	tokens, _, ok := methodTokens(stripBOM(lines[0]), &inString, nil)
	if !ok || inString || len(tokens) < 4 {
		return smartMethodRange{}, false
	}
	if last := tokens[len(tokens)-1].word; last == "экспорт" || last == "export" {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) < 4 || tokens[2].word != "(" || tokens[len(tokens)-1].word != ")" {
		return smartMethodRange{}, false
	}
	for _, tok := range tokens[3 : len(tokens)-1] {
		if tok.word == "(" || tok.word == ")" {
			return smartMethodRange{}, false
		}
	}
	return smartRange(method), true
}
