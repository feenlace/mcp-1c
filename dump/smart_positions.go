package dump

import (
	"context"
	"slices"
	"strings"
	"unicode"
)

const (
	smartPhrasePrefix = "f_"
	smartPhraseBreak  = "f:"
	smartNamePrefix   = "n_"
	smartPartsPrefix  = "d_"
)

// A region is a closed BSL method or a physical row outside a closed method.
// A shared boundary row cannot supply combined evidence to either method.
func visitSmartRegions(lines int, methods []smartMethodRange, visit func(first, last int, method smartMethodRange)) {
	next := 1
	for i, method := range methods {
		for ; next < method.start; next++ {
			visit(next, next, smartMethodRange{})
		}
		last := method.end
		if i+1 < len(methods) && methods[i+1].start == last {
			last--
		}
		visit(next, last, method)
		if last == method.end {
			next = last + 1
		} else if next <= method.end {
			visit(method.end, method.end, smartMethodRange{})
			next = method.end + 1
		}
	}
	for ; next <= lines; next++ {
		visit(next, next, smartMethodRange{})
	}
}

func smartRange(m MethodMatch) smartMethodRange {
	return smartMethodRange{start: m.StartLine, end: m.EndLine, name: m.Name, nameLine: m.nameLine, nameByte: m.nameByte}
}

func smartDeclarationParts(name string) string {
	parts := SplitBSLIdentifier(name)
	if len(parts) < 2 {
		return ""
	}
	for i, part := range parts {
		parts[i] = strings.ToLower(part)
		if !smartComponent(parts[i]) {
			return ""
		}
	}
	return smartPartsPrefix + strings.Join(parts, ":")
}

// Words separated by punctuation belong to different runs. Byte coordinates
// both validate the index evidence and center long quotes on the phrase.
func smartPhraseRuns(line string, visit func(start, end int) bool) {
	start := -1
	for end, r := range line {
		if identifierRune(r) {
			if start < 0 {
				start = end
			}
		} else if start >= 0 {
			if !visit(start, end) {
				return
			}
			start = -1
		}
	}
	if start >= 0 {
		visit(start, len(line))
	}
}

func onlySmartSpace(text string) bool {
	return strings.IndexFunc(text, func(r rune) bool { return !unicode.IsSpace(r) }) < 0
}

func writeSmartPhraseTerms(out *strings.Builder, line string, started *bool) {
	previousStart, previousEnd := 0, 0
	continued := false
	smartPhraseRuns(line, func(start, end int) bool {
		connected := previousEnd != 0 && onlySmartSpace(line[previousEnd:start])
		if connected {
			if !continued {
				if *started {
					out.WriteString(smartPhraseBreak)
					out.WriteByte(' ')
				}
				*started = true
				out.WriteString(smartPhrasePrefix)
				out.WriteString(strings.ToLower(line[previousStart:previousEnd]))
				out.WriteByte(' ')
			}
			out.WriteString(smartPhrasePrefix)
			out.WriteString(strings.ToLower(line[start:end]))
			out.WriteByte(' ')
		}
		previousStart, previousEnd = start, end
		continued = connected
		return true
	})
}

// Both the ordinary builder and the live overlay supply these same values.
func (memo *smartTermMemo) indexedTerms(content string) []string {
	lines := splitLines(stripBOM(content))
	codeEnds := make([]int, len(lines))
	var methods []smartMethodRange
	scanMethodLines(context.Background(), content, MethodTerms{}, func(line, end int) {
		codeEnds[line-1] = end
	}, func(m MethodMatch) {
		methods = append(methods, smartRange(m))
	})
	var result []string
	seen := make(map[string]bool)
	words := make(map[string]bool)
	var scratch [8]string
	visitSmartRegions(len(lines), methods, func(first, last int, method smartMethodRange) {
		clear(seen)
		clear(words)
		var group strings.Builder
		var hasPhrase bool
		if method.name != "" {
			group.WriteString(smartNamePrefix + strings.ToLower(method.name))
			group.WriteByte(' ')
			if parts := smartDeclarationParts(method.name); parts != "" {
				group.WriteString(parts)
				group.WriteByte(' ')
			}
		}
		for i := first - 1; i < last; i++ {
			line := lines[i]
			smartWordRanges(line, func(start, end int) bool {
				raw := line[start:end]
				if !words[raw] {
					words[raw] = true
					for _, term := range memo.forWord(raw, scratch[:0]) {
						if !seen[term] {
							seen[term] = true
							group.WriteString(term)
							group.WriteByte(' ')
						}
					}
				}
				return true
			})
			writeSmartPhraseTerms(&group, line[:codeEnds[i]], &hasPhrase)
		}
		if group.Len() != 0 {
			result = append(result, group.String())
		}
	})
	return result
}

// The original word order and repetitions are needed before smartExtraWords
// deduplicates and removes stop words.
func smartPositionQueries(written string) (phrase [][]string, declaration string) {
	words := strings.Fields(written)
	if len(words) == 0 {
		return nil, ""
	}
	for _, word := range words {
		if !validMethodName(word) || strings.IndexFunc(word, func(r rune) bool { return !identifierRune(r) }) >= 0 {
			return nil, ""
		}
	}
	if len(words) == 1 {
		return nil, smartNamePrefix + strings.ToLower(words[0])
	}
	forms := make(writtenForms)
	for i, word := range words {
		forms.add(indexWords(word))
		forms.add(tokens(strings.ToLower(word)))
		words[i] = strings.ToLower(word)
	}
	for _, word := range words {
		spellings := forms[NFC(word)]
		if len(spellings) == 0 {
			spellings = []string{word}
		}
		phrase = append(phrase, spellings)
	}
	for _, word := range words {
		if !smartComponent(word) {
			return phrase, ""
		}
	}
	return phrase, smartPartsPrefix + strings.Join(words, ":")
}

func findSmartPhrase(line string, phrase [][]string) (start, end int) {
	start = -1
	matched, lastEnd := 0, 0
	// Walk possible starts so overlapping repeated words do not hide a match.
	smartPhraseRuns(line, func(first, wordEnd int) bool {
		if !slices.Contains(phrase[0], strings.ToLower(line[first:wordEnd])) {
			return true
		}
		matched, lastEnd = 0, 0
		smartPhraseRuns(line[first:], func(a, b int) bool {
			if !onlySmartSpace(line[first+lastEnd:first+a]) ||
				!slices.Contains(phrase[matched], strings.ToLower(line[first+a:first+b])) {
				return false
			}
			matched++
			lastEnd = b
			return matched < len(phrase)
		})
		if matched == len(phrase) {
			start, end = first, first+lastEnd
			return false
		}
		return true
	})
	return start, end
}
