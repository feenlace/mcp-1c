package dump

import (
	"math/bits"
	"slices"
	"strings"
)

// Only a complete formal parameter and an observed comparison can restore
// a missing modifier. The ordinary stemmer also treats noun-final сь as a
// reflexive suffix. Never infer the relationship from a common prefix.
func (words methodConcepts) comparedParameter(lines []string, m smartMethodRange, terms []string, name uint64) bool {
	if bits.OnesCount64(name) != len(words)-1 {
		return false
	}
	i := bits.TrailingZeros64(^name)
	w := words[i]
	x, ok := strings.CutSuffix(w.term, "си")
	if i == 0 || !ok || w.stem != x+"с" || terms[i] != "s_"+w.stem {
		return false
	}
	args := simpleParameters(lines[m.nameLine-1], m.name)
	if len(args) < 2 {
		return false
	}
	p := x + "сь"
	stem := BSLWordStem(p)
	if !slices.Contains(args, p) || stem == "" || !strings.HasPrefix(x, stem) || !IsCompleteBSLWordForm(w.term, p, w.stem, false) {
		return false
	}
	return words.comparedField(lines[m.nameLine:m.end-1], args, p, name)
}

func simpleParameters(line, name string) []string { return readParameters(line, name, nil) }

func readParameters(line, name string, raw *[]string) []string {
	var inString bool
	tokens, _, ok := methodTokens(line, &inString, nil)
	if !ok || inString || len(tokens) < 5 || !strings.EqualFold(tokens[1].word, name) || tokens[2].word != "(" {
		return nil
	}
	var result []string
	for i := 3; i+1 < len(tokens); i += 2 {
		t := tokens[i]
		arg := smartTermWord(line[t.start:t.end])
		if !t.identifier || !validMethodName(arg) || slices.Contains(result, arg) {
			return nil
		}
		if raw != nil {
			*raw = append(*raw, line[t.start:t.end])
		}
		result = append(result, arg)
		switch tokens[i+1].word {
		case ")":
			if i+2 == len(tokens) || i+3 == len(tokens) && (tokens[i+2].word == "экспорт" || tokens[i+2].word == "export") {
				return result
			}
			return nil
		case ",":
		default:
			return nil
		}
	}
	return nil
}

func (words methodConcepts) comparedField(lines, args []string, p string, name uint64) bool {
	var local, owner, field string
	var tokens []methodToken
	var inString bool
	seen := map[string]bool{}
	for _, line := range lines {
		var ok bool
		tokens, _, ok = methodTokens(line, &inString, tokens)
		if !ok || inString {
			return false
		}
		if len(tokens) == 0 {
			continue
		}
		for i, t := range tokens {
			if t.identifier {
				tokens[i].word = smartTermWord(line[t.start:t.end])
			}
		}
		if tokens[0].word == "#" || tokens[0].word == "&" {
			return false
		}
		// A property assignment has no leading return or local assignment.
		expr := tokens
		if tokens[len(tokens)-1].word == ";" {
			expr = tokens[:len(tokens)-1]
			if tokens[0].word == "возврат" || tokens[0].word == "return" {
				expr = expr[1:]
			} else if len(expr) >= 3 && expr[0].identifier && expr[1].word == "=" && !slices.Contains(args, expr[0].word) {
				expr = expr[2:]
			} else {
				expr = nil
			}
		} else {
			expr = nil
		}
		use := func(v []methodToken) (string, string) {
			if len(v) == 1 && local != "" && v[0].word == local {
				return owner, field
			}
			if len(v) == 3 && v[1].word == "." && v[2].identifier && !seen[v[0].word] && slices.Contains(args, v[0].word) && len(SplitBSLIdentifier(line[v[2].start:v[2].end])) == 0 {
				return v[0].word, v[2].word
			}
			return "", ""
		}
		if len(expr) == 7 || len(expr) == 5 {
			for _, split := range []int{1, 3} {
				if expr[split].word != "=" {
					continue
				}
				a, f := use(expr[:split])
				b, g := use(expr[split+1:])
				if a != "" && b != "" && a != b && (a == p || b == p) && f == g && words.token(f)&name != 0 {
					return true
				}
			}
		}
		if local != "" {
			// A check of the captured value does not replace it.
			if len(tokens) == 7 && tokens[0].word == "если" && tokens[1].word == "не" && tokens[2].word == "значениезаполнено" && tokens[3].word == "(" && tokens[4].word == local && tokens[5].word == ")" && tokens[6].word == "тогда" {
				continue
			}
			for _, t := range tokens {
				if t.word == local {
					return false
				}
			}
		}
		if len(expr) == 3 && len(tokens) == 6 && local == "" && !seen[tokens[0].word] {
			owner, field = use(expr)
			if owner != "" {
				local = tokens[0].word
			}
		}
		for i, t := range tokens {
			if t.identifier && (i == 0 || tokens[i-1].word != ".") {
				seen[t.word] = true
			}
		}
	}
	return false
}
