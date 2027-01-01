package dump

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/blevesearch/bleve/v2/analysis"
	"github.com/blevesearch/bleve/v2/analysis/token/lowercase"
	"github.com/blevesearch/bleve/v2/analysis/tokenizer/unicode"
)

// MaxContextLineLength is how many characters of one source line Match.Context
// shows. A module can hold a picture in base64 or an embedded XML on one line, and
// such a line next to a match would otherwise fill the answer whatever the limit.
const MaxContextLineLength = 500

// clipMark stands in place of the part of a line that is not shown, so the rest is
// not taken for the whole line.
const clipMark = "[... пропущено символов: %d ...]"

// clipLine returns line with at most MaxContextLineLength of its characters. The
// window is placed around the match, which starts at character first and is length
// characters long; for a line without a match both are 0 and its beginning is kept.
func clipLine(line string, first, length int) string {
	if !longLine(line) {
		return line
	}
	total := utf8.RuneCountInString(line)
	before := max(MaxContextLineLength-length, 0) / 2
	start := min(max(first-before, 0), total-MaxContextLineLength)
	after := total - start - MaxContextLineLength

	from := runeOffset(line, start)
	to := from + runeOffset(line[from:], MaxContextLineLength)
	var b strings.Builder
	if start > 0 {
		fmt.Fprintf(&b, clipMark, start)
	}
	b.WriteString(line[from:to])
	if after > 0 {
		fmt.Fprintf(&b, clipMark, after)
	}
	return b.String()
}

// longLine reports whether line has more than MaxContextLineLength characters.
func longLine(line string) bool {
	return len(line) > MaxContextLineLength && utf8.RuneCountInString(line) > MaxContextLineLength
}

// runeOffset returns the byte offset of character n of s, or len(s) past its end.
func runeOffset(s string, n int) int {
	for i := range s {
		if n == 0 {
			return i
		}
		n--
	}
	return len(s)
}

// runeSpan converts a byte range of s into the first character and the length.
func runeSpan(s string, from, to int) (first, length int) {
	return utf8.RuneCountInString(s[:from]), utf8.RuneCountInString(s[from:to])
}

// findRegex returns the line check of the regex mode for searchLines. A line that may
// have to be cut is matched together with the place of the match, so it is not
// searched twice. For the others the place is not needed and is not asked for.
func findRegex(re *regexp.Regexp) func(line string) (first, length int, ok bool) {
	return func(line string) (first, length int, ok bool) {
		if !longLine(line) {
			return 0, 0, re.MatchString(line)
		}
		at := re.FindStringIndex(line)
		if at == nil {
			return 0, 0, false
		}
		first, length = runeSpan(line, at[0], at[1])
		return first, length, true
	}
}

// locateSmart finds in a line that has to be cut what a smart query found: a word of
// the query or its synonym as the index splits and lowercases both, or, when the line
// holds none, the longest part of the query as a substring. It runs after searchSmart has
// loaded the synonyms. For a line that is not cut it returns 0, 0.
func locateSmart(query, line string) (first, length int) {
	if !longLine(line) {
		return 0, 0
	}
	words := make(map[string]bool)
	add := func(word string) {
		words[word] = true
		if synonym, ok := cachedSynonymMap[word]; ok {
			words[synonym] = true
		}
	}
	for _, token := range analyzeText(query) {
		add(string(token.Term))
		for _, synonym := range missingSynonyms[NFC(string(token.Term))] {
			add(synonym)
		}
	}
	for _, token := range analyzeText(line) {
		if words[string(token.Term)] {
			return runeSpan(line, token.Start, token.End)
		}
	}

	parts := strings.Fields(strings.ToLower(query))
	for _, part := range parts {
		if synonym, ok := cachedSynonymMap[part]; ok {
			parts = append(parts, synonym)
		}
	}
	lower := strings.ToLower(line)
	// The longest part tells most, so the place does not depend on the order of the query.
	for _, part := range parts {
		at, found := locateText(lower, part)
		if found > length || found == length && found > 0 && at < first {
			first, length = at, found
		}
	}
	return first, length
}

// analyzeText splits text into words and lowercases them the way the full-text index
// does. The filter spells a final sigma as the index does, unlike strings.ToLower.
func analyzeText(text string) analysis.TokenStream {
	return lowercase.NewLowerCaseFilter().Filter(unicode.NewUnicodeTokenizer().Tokenize([]byte(text)))
}

// findText returns the bytes text takes in a line, or a negative from.
func findText(line, text string) (from, to int) {
	from = strings.Index(line, text)
	return from, from + len(text)
}

// locateText finds text in a line. The answer is in characters, so it also holds for
// the line before it was lowercased: a lowercase letter can take another number of
// bytes.
func locateText(line, text string) (first, length int) {
	from, to := findText(line, text)
	if from < 0 {
		return 0, 0
	}
	return runeSpan(line, from, to)
}
