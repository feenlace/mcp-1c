package dump

import (
	"context"
	"encoding/binary"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	smartPhrasePrefix   = "f_"
	smartPairPrefix     = "b_"
	smartExactField     = "smart_exact"
	smartPositionsField = "smart_positions"
	smartNormPadding    = "#"
	smartNamePrefix     = "n_"
	smartPartsPrefix    = "d_"
	smartQualifiedTerm  = "qualified"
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

// A series is delivered only when it has a neighbor separated by whitespace.
// The same boundaries are used for each adjacent pair and the full sequence.
func visitSmartPhraseSeries(line string, scratch []string, visit func([]string)) []string {
	series := scratch[:0]
	previousStart, previousEnd := 0, 0
	smartPhraseRuns(line, func(start, end int) bool {
		if previousEnd != 0 && onlySmartSpace(line[previousEnd:start]) {
			if len(series) == 0 {
				series = append(series, strings.ToLower(line[previousStart:previousEnd]))
			}
			series = append(series, strings.ToLower(line[start:end]))
		} else if len(series) != 0 {
			visit(series)
			series = series[:0]
		}
		previousStart, previousEnd = start, end
		return true
	})
	if len(series) != 0 {
		visit(series)
	}
	return series[:0]
}

type smartIndexedFields struct {
	terms, exact, positions string
}

func appendSmartTerm(b *strings.Builder, term string) {
	b.WriteString(term)
	b.WriteByte(' ')
}

func smartQualifiedKey(word string) string {
	term := smartTermWord(word)
	if stem := BSLWordStem(term); stem != "" {
		term = stem
	}
	return "q_" + term
}

func appendSmartQualified(exact *strings.Builder, seen map[string]bool, raw string) {
	add := func(word string) {
		key := smartQualifiedTerm
		if validMethodName(word) && strings.IndexFunc(word, func(r rune) bool { return !identifierRune(r) }) < 0 {
			key = smartQualifiedKey(word)
		}
		if !seen[key] {
			seen[key] = true
			appendSmartTerm(exact, key)
		}
	}
	for link := range strings.SplitSeq(raw, ".") {
		add(link)
		if strings.ContainsRune(link, '_') {
			for part := range strings.SplitSeq(link, "_") {
				if part != "" {
					add(part)
				}
			}
		}
		for _, part := range SplitBSLIdentifier(link) {
			add(part)
		}
	}
}

// Both the ordinary builder and the live overlay supply these same values.
func (memo *smartTermMemo) indexedSmartFields(content string) smartIndexedFields {
	lines := splitLines(stripBOM(content))
	codeEnds := make([]int, len(lines))
	var methods []smartMethodRange
	scanMethodLines(context.Background(), content, MethodTerms{}, func(line, end int) {
		codeEnds[line-1] = end
	}, func(m MethodMatch) {
		methods = append(methods, smartRange(m))
	})

	var terms, exact strings.Builder
	qualified := make(map[string]bool)
	seen, words, names := make(map[string]bool), make(map[string]bool), make(map[string]bool)
	pairs := make(map[[2]string]bool)
	groups, phraseWords := make(map[string]bool), make(map[string]bool)
	var blocks []map[string]uint64
	var regions int
	seriesKeys := make(map[string]bool)
	var phrases [][]string
	var wordScratch [8]string
	var phraseScratch []string
	var lineBytes []byte
	visitSmartRegions(len(lines), methods, func(first, last int, method smartMethodRange) {
		clear(seen)
		clear(words)
		if method.name != "" {
			name := strings.ToLower(method.name)
			if !names[name] {
				names[name] = true
				exact.WriteString(smartNamePrefix)
				appendSmartTerm(&exact, name)
			}
			appendSmartTerm(&terms, smartNormPadding)
			if parts := smartDeclarationParts(method.name); parts != "" {
				appendSmartTerm(&terms, parts)
			}
		}
		hasPhrase := false
		for i := first - 1; i < last; i++ {
			line := lines[i]
			lineBytes = append(lineBytes[:0], line...)
			smartWordByteRanges(lineBytes, func(start, end int) bool {
				raw := line[start:end]
				if !words[raw] {
					words[raw] = true
					if strings.ContainsRune(raw, '.') {
						appendSmartQualified(&exact, qualified, raw)
					}
					for _, term := range memo.forWord(raw, wordScratch[:0]) {
						if !seen[term] {
							seen[term] = true
							appendSmartTerm(&terms, term)
						}
					}
				}
				return true
			})
			phraseScratch = visitSmartPhraseSeries(line[:codeEnds[i]], phraseScratch, func(series []string) {
				if hasPhrase {
					appendSmartTerm(&terms, smartNormPadding)
				}
				hasPhrase = true
				for j := 1; j < len(series); j++ {
					pair := [2]string{series[j-1], series[j]}
					if !pairs[pair] {
						pairs[pair] = true
						exact.WriteString(smartPairPrefix)
						exact.WriteString(pair[0])
						exact.WriteByte(':')
						appendSmartTerm(&exact, pair[1])
					}
				}
				if len(series) == 2 {
					appendSmartTerm(&terms, smartNormPadding)
					appendSmartTerm(&terms, smartNormPadding)
					return
				}
				for _, word := range series {
					terms.WriteString(smartPhrasePrefix)
					appendSmartTerm(&terms, word)
					phraseWords[word] = true
				}
				key := strings.Join(series, " ")
				if !seriesKeys[key] {
					seriesKeys[key] = true
					phrases = append(phrases, slices.Clone(series))
				}
			})
		}
		if len(seen) == 0 {
			return
		}
		if regions%64 == 0 {
			blocks = append(blocks, make(map[string]uint64))
		}
		block := blocks[len(blocks)-1]
		bit := uint64(1) << (regions % 64)
		for term := range seen {
			groups[term] = true
			block[term] |= bit
		}
		regions++
	})
	positions := encodeSmartPositions(groups, phraseWords, blocks, phrases)
	return smartIndexedFields{terms.String(), exact.String(), string(positions)}
}

func smartTermNumbers(sorted []string) map[string]uint64 {
	numbers := make(map[string]uint64, len(sorted))
	for i, word := range sorted {
		numbers[word] = uint64(i)
	}
	return numbers
}

func encodeSmartPositions(groups, phraseWords map[string]bool, blocks []map[string]uint64, phrases [][]string) []byte {
	groupTerms := slices.Sorted(maps.Keys(groups))
	groupNumbers := smartTermNumbers(groupTerms)
	// The identical prefix on all phrase terms leaves their byte order unchanged.
	phraseNumbers := smartTermNumbers(slices.Sorted(maps.Keys(phraseWords)))
	data := binary.AppendUvarint(nil, uint64(len(groups)))
	data = binary.AppendUvarint(data, uint64(len(phraseWords)))
	data = binary.AppendUvarint(data, uint64(len(blocks)))
	for _, block := range blocks {
		data = binary.AppendUvarint(data, uint64(len(block)))
		blockTerms := groupTerms
		// A block contains only vocabulary terms. If it contains all of them,
		// its ordered key list is the vocabulary's ordered key list.
		if len(block) != len(groupTerms) {
			blockTerms = slices.Sorted(maps.Keys(block))
		}
		for _, term := range blockTerms {
			data = binary.AppendUvarint(data, groupNumbers[term])
			data = binary.AppendUvarint(data, block[term])
		}
	}
	data = binary.AppendUvarint(data, uint64(len(phrases)))
	for _, phrase := range phrases {
		data = binary.AppendUvarint(data, uint64(len(phrase)))
		for _, term := range phrase {
			data = binary.AppendUvarint(data, phraseNumbers[term])
		}
	}
	return data
}

// declarationRequest recognizes an explicit declaration request with one
// unqualified identifier. Keep punctuation in the original text search.
func declarationRequest(parts []string) string {
	if len(parts) < 3 || len(parts) > 4 {
		return ""
	}
	action := strings.ToLower(parts[1])
	var kinds []string
	switch strings.ToLower(parts[0]) {
	case "где":
		if !slices.Contains([]string{"объявлен", "объявлена", "определён", "определен", "определена"}, action) {
			return ""
		}
		kinds = []string{"метод", "процедура", "функция"}
	case "покажи", "найди":
		if action != "объявление" && action != "определение" {
			return ""
		}
		kinds = []string{"метода", "процедуры", "функции"}
	default:
		return ""
	}
	name := parts[len(parts)-1]
	if strings.HasSuffix(name, "?") || strings.HasSuffix(name, ".") {
		name = name[:len(name)-1]
	}
	// Without an explicit method noun a lone word could itself be the
	// subject of a general question ("где объявлен метод?").
	if len(parts) == 3 && !compositeName(name) || len(parts) == 4 && !slices.Contains(kinds, strings.ToLower(parts[2])) {
		return ""
	}
	if !validMethodName(name) || strings.IndexFunc(name, func(r rune) bool { return !identifierRune(r) }) >= 0 {
		return ""
	}
	return name
}

// The original word order and repetitions are needed before smartExtraWords
// deduplicates and removes stop words.
func smartPositionQueries(written string) (phrase [][]string, declaration string) {
	return smartWordPositions(strings.Fields(written))
}

func smartWordPositions(words []string) (phrase [][]string, declaration string) {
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
		if len(phrase) > 1 {
			next, _ := utf8.DecodeRuneInString(line[wordEnd:])
			if !unicode.IsSpace(next) {
				return true
			}
		}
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
