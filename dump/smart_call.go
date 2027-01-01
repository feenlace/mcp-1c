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

// DirectMethodTarget identifies one call that consumes a value derived from
// the caller's input. An empty module denotes a local call.
func DirectMethodTarget(query, targetName string, target []string) (module, method string) {
	call := methodCallEvidence(query, targetName, target)
	return call.module, call.method
}

// ConfirmsMethodCall checks two complete method ranges. The caller must also
// verify unique ownership, the permitted scope and the source revisions.
func ConfirmsMethodCall(query, targetName string, target []string, module, method string, neighbor []string) bool {
	call := methodCallEvidence(query, targetName, target)
	if call.method == "" || !strings.EqualFold(call.method, method) || !strings.EqualFold(call.module, module) {
		return false
	}
	return call.accepts(neighbor)
}

func (call methodCall) accepts(neighbor []string) bool {
	method := call.method
	if _, ok := confirmedFunction(method, neighbor); !ok {
		return false
	}
	params := simpleParameters(stripBOM(neighbor[0]), method)
	if len(params) != call.arity {
		return false
	}
	var inString bool
	var scratch []methodToken
	for _, line := range neighbor[1 : len(neighbor)-1] {
		tokens, _, ok := methodTokens(line, &inString, scratch)
		if !ok {
			return false
		}
		scratch = tokens[:0]
		for i, t := range tokens {
			if !t.identifier || !strings.EqualFold(t.word, params[0]) || i > 0 && tokens[i-1].word == "." {
				continue
			}
			head := smartTermWord(tokens[0].word)
			return i > 0 && (head == "возврат" || head == "return" || head == "если" || head == "if")
		}
	}
	return false
}

type methodCall struct {
	module, method string
	arity          int
}

func methodCallEvidence(query, targetName string, target []string) methodCall {
	if _, ok := confirmedFunction(targetName, target); !ok {
		return methodCall{}
	}
	inputs := simpleParameters(stripBOM(target[0]), targetName)
	if len(inputs) == 0 {
		return methodCall{}
	}
	words := methodConcepts(smartExtraWords(query))
	if strings.EqualFold(query, targetName) {
		words = smartExtraWords(strings.Join(SplitBSLIdentifier(targetName), " "))
	}
	if len(words) < 2 || words.token(targetName) == 0 {
		return methodCall{}
	}
	var found methodCall
	var inString bool
	var scratch []methodToken
	locals := map[string]bool{}
	derived := map[string]string{}
	depth := 0
	for _, line := range target[1 : len(target)-1] {
		ts, _, ok := methodTokens(line, &inString, scratch)
		if !ok {
			return methodCall{}
		}
		scratch = ts[:0]
		if len(ts) == 0 {
			continue
		}
		for i, t := range ts {
			if t.identifier {
				ts[i].word = smartTermWord(line[t.start:t.end])
			}
			if t.word == ";" && i < len(ts)-1 {
				return methodCall{}
			}
		}
		switch ts[0].word {
		case "#", "&", "для", "for", "пока", "while", "попытка", "try":
			return methodCall{}
		case "перем", "var":
			for _, token := range ts[1:] {
				if token.identifier {
					locals[token.word] = false
				}
			}
			continue
		case "если", "if":
			depth++
		case "конецесли", "endif":
			depth--
			if depth < 0 {
				return methodCall{}
			}
		}
		if len(ts) > 2 && ts[0].identifier && ts[1].word == "=" {
			local := ts[0].word
			_, previous := locals[local]
			locals[local] = false
			delete(derived, local)
			if previous || depth != 0 || slices.Contains(inputs, local) {
				continue
			}
			for j := 2; j+2 < len(ts); j++ {
				if !slices.Contains(inputs, ts[j].word) || ts[j+1].word != "." || !ts[j+2].identifier {
					continue
				}
				// A composed local must join values from the same input.
				// An arbitrary addition to an unrelated property proves nothing.
				if words.token(line[ts[j+2].start:ts[j+2].end]) != 0 || j > 3 && ts[3].word == "+" && derived[ts[2].word] == ts[j].word {
					locals[local] = true
				}
				derived[local] = ts[j].word
			}
			continue
		}
		if ts[0].word != "если" && ts[0].word != "if" && ts[0].word != "возврат" && ts[0].word != "return" {
			continue
		}
		for i := 1; i+3 < len(ts); i++ {
			if !ts[i].identifier || ts[i+1].word != "(" || !ts[i+2].identifier || !locals[ts[i+2].word] {
				continue
			}
			call := methodCall{method: line[ts[i].start:ts[i].end], arity: 1}
			if ts[i+3].word == "," && i+7 < len(ts) && slices.Contains(inputs, ts[i+4].word) && ts[i+5].word == "." && ts[i+6].identifier && ts[i+7].word == ")" {
				call.arity = 2
			} else if ts[i+3].word != ")" {
				continue
			}
			if ts[i-1].word == "." {
				if i < 3 || !ts[i-2].identifier || ts[i-3].word == "." || slices.Contains(inputs, ts[i-2].word) {
					return methodCall{}
				}
				if _, shadow := locals[ts[i-2].word]; shadow {
					return methodCall{}
				}
				call.module = line[ts[i-2].start:ts[i-2].end]
			} else if ts[i-1].word == "новый" || ts[i-1].word == "new" || len(BSLSearchAliases(call.method)) != 0 {
				continue
			}
			if found.method != "" || strings.EqualFold(targetName, call.method) {
				return methodCall{}
			}
			found = call
		}
	}
	if depth != 0 {
		return methodCall{}
	}
	return found
}
