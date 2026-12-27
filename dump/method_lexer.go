package dump

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BSL tokens retain byte positions in the original line. String literals are
// opaque to the boundary parser, but remain in the searchable body span.
type methodToken struct {
	start, end int
	word       string
	identifier bool
}

func identifierRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

func methodTokens(line string, inString *bool, tokens []methodToken) ([]methodToken, int, bool) {
	tokens = tokens[:0]
	i := 0
	if *inString {
		i = len(line) - len(strings.TrimLeftFunc(line, unicode.IsSpace))
		if i == len(line) || strings.HasPrefix(line[i:], "//") {
			return tokens, 0, true
		}
		if line[i] != '|' {
			return tokens, 0, false
		}
	}
	for i < len(line) {
		start := i
		if *inString || line[i] == '"' {
			i++
			*inString = true
			for i < len(line) {
				if line[i] != '"' {
					i++
					continue
				}
				i++
				if i < len(line) && line[i] == '"' {
					i++
					continue
				}
				*inString = false
				break
			}
			tokens = append(tokens, methodToken{start: start, end: i})
			continue
		}
		if strings.HasPrefix(line[i:], "//") {
			return tokens, i, true
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		i += size
		if unicode.IsSpace(r) {
			continue
		}
		if identifierRune(r) {
			for i < len(line) {
				r, size = utf8.DecodeRuneInString(line[i:])
				if !identifierRune(r) {
					break
				}
				i += size
			}
			tokens = append(tokens, methodToken{start: start, end: i, word: methodIdentifierWord(line[start:i]), identifier: true})
		} else {
			tokens = append(tokens, methodToken{start: start, end: i, word: line[start:i]})
		}
	}
	return tokens, len(line), true
}

// Only grammar keywords need folding. Other identifiers are examined by
// position or by their identifier bit, and can keep their original spelling.
func methodIdentifierWord(word string) string {
	first, _ := utf8.DecodeRuneInString(word)
	switch unicode.ToLower(first) {
	case 'p', 'f', 'e', 'п', 'ф', 'к', 'э':
		return strings.ToLower(word)
	default:
		return word
	}
}

type methodPhase uint8

const (
	methodOutside methodPhase = iota
	methodName
	methodOpenParams
	methodParams
	methodAfterParams
	methodBody
	annotationName
	annotationAfterName
	annotationParams
)

func methodKind(word string) (int, bool) {
	switch word {
	case "процедура", "procedure":
		return 1, false
	case "функция", "function":
		return 2, false
	case "конецпроцедуры", "endprocedure":
		return 1, true
	case "конецфункции", "endfunction":
		return 2, true
	default:
		return 0, false
	}
}

// scanMethods emits only independently closed declarations. A malformed
// boundary beyond the last reliable declaration ends the scan conservatively.
func scanMethods(ctx context.Context, content string, terms MethodTerms, emit func(MethodMatch)) bool {
	return scanMethodLines(ctx, content, terms, nil, emit)
}

func scanMethodLines(ctx context.Context, content string, terms MethodTerms, codeEnd func(line, end int), emit func(MethodMatch)) (malformed bool) {
	content = stripBOM(content)
	phase := methodOutside
	var m MethodMatch
	var kind, depth, methodBranchDepth int
	var branches []bool // each nested conditional records whether Else was seen
	var inString bool
	var tokens []methodToken
	var previous string
	for lineNo := 1; content != ""; lineNo++ {
		if ctx.Err() != nil {
			return false
		}
		var line string
		line, content, _ = strings.Cut(content, "\n")
		line = strings.TrimSuffix(line, "\r")
		if !utf8.ValidString(line) || strings.IndexByte(line, 0) >= 0 {
			return true
		}
		if !inString && strings.HasPrefix(strings.TrimSpace(line), "#") {
			directive := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "#"))
			end := strings.IndexFunc(directive, func(r rune) bool { return !identifierRune(r) })
			if end < 0 {
				end = len(directive)
			}
			if end == 0 {
				return true
			}
			word := strings.ToLower(directive[:end])
			switch word {
			case "if", "если":
				if phase == annotationAfterName {
					phase = methodOutside
				}
				if phase != methodOutside && phase != methodBody && phase != methodAfterParams {
					return true
				}
				// Export or body may follow on the next line, but conditional signatures
				// cannot share a body. Once a directive is encountered the header is over.
				if phase == methodAfterParams {
					phase = methodBody
				}
				branches = append(branches, false)
			case "elsif", "elseif", "иначеесли", "else", "иначе", "endif", "конецесли":
				if len(branches) == 0 {
					return true
				}
				if phase == annotationAfterName {
					phase = methodOutside
				}
				if phase != methodOutside && (kind == 0 || len(branches) <= methodBranchDepth) {
					return true
				}
				if phase != methodOutside && phase != methodBody && phase != methodAfterParams {
					return true
				}
				if word == "endif" || word == "конецесли" {
					branches = branches[:len(branches)-1]
				} else {
					if branches[len(branches)-1] {
						return true
					}
					branches[len(branches)-1] = word == "else" || word == "иначе"
				}
			}
			continue
		}
		var end int
		var ok bool
		tokens, end, ok = methodTokens(line, &inString, tokens)
		if !ok {
			return true
		}
		if codeEnd != nil {
			codeEnd(lineNo, end)
		}
		bodyStart := 0
		for i, tok := range tokens {
			word := tok.word
			qualified := previous == "." || i+1 < len(tokens) && tokens[i+1].word == "."
			previous = word
			tokenKind, closing := methodKind(word)
			if qualified {
				tokenKind = 0
			}
			// Two phases need to reprocess the current token after their optional part.
			if phase == annotationAfterName && word != "(" {
				phase = methodOutside
			}
			if phase == methodAfterParams {
				phase = methodBody
				if !qualified && (word == "экспорт" || word == "export") {
					bodyStart = tok.end
					continue
				}
				bodyStart = 0
				if m.StartLine == lineNo || i > 0 {
					bodyStart = tokens[i-1].end
				}
			}
			switch phase {
			case methodOutside:
				if tokenKind != 0 {
					if closing {
						// A stray end token outside any method is a reliable boundary.
						malformed = true
						continue
					}
					kind = tokenKind
					methodBranchDepth = len(branches)
					m = MethodMatch{StartLine: lineNo, offset: tok.start, kind: kind}
					phase = methodName
				} else if word == "&" {
					phase = annotationName
				}
			case annotationName:
				if !tok.identifier {
					return true
				}
				phase = annotationAfterName
			case annotationAfterName:
				phase = annotationParams
				depth = 1
			case annotationParams, methodParams:
				switch word {
				case "(":
					depth++
				case ")":
					depth--
					if depth == 0 {
						if phase == methodParams {
							phase = methodAfterParams
							bodyStart = tok.end
						} else {
							phase = methodOutside
						}
					}
				default:
					if tokenKind != 0 {
						return true
					}
				}
			case methodName:
				if !tok.identifier || tokenKind != 0 || !validMethodName(line[tok.start:tok.end]) {
					return true
				}
				m.Name = strings.Clone(line[tok.start:tok.end])
				m.nameLine, m.nameByte = lineNo, tok.start
				phase = methodOpenParams
			case methodOpenParams:
				if word != "(" {
					return true
				}
				phase = methodParams
				depth = 1
			case methodBody:
				if tokenKind == 0 {
					if !qualified && (word == "экспорт" || word == "export") {
						return true
					}
					continue
				}
				if !closing || tokenKind != kind || len(branches) != methodBranchDepth {
					return true
				}
				m.mask = terms.matchLine(line[bodyStart:tok.start], m.mask)
				m.EndLine = lineNo
				emit(m)
				phase = methodOutside
				kind = 0
			}
		}
		if phase == methodBody {
			m.mask = terms.matchLine(line[bodyStart:end], m.mask)
		}
	}
	return malformed || inString || len(branches) != 0 || phase != methodOutside && phase != annotationAfterName
}

func validMethodName(name string) bool {
	r, _ := utf8.DecodeRuneInString(name)
	return r == '_' || unicode.IsLetter(r)
}
