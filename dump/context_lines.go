package dump

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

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

// locateQuery finds the first match of a regex or exact query in a line.
func locateQuery(params SearchParams, line string) (first, length int) {
	if params.Mode != SearchModeRegex {
		return locateText(line, strings.ToLower(params.Query))
	}
	re, err := regexp.Compile(params.Query)
	if err != nil {
		return 0, 0
	}
	at := re.FindStringIndex(line)
	if at == nil {
		return 0, 0
	}
	return runeSpan(line, at[0], at[1])
}

// locateWords finds in a line the first of the lowercase words of a smart query: a
// whole word as the index splits the line or, without one, a substring.
func locateWords(line string, words []string) (first, length int) {
	for _, token := range unicode.NewUnicodeTokenizer().Tokenize([]byte(line)) {
		if slices.Contains(words, strings.ToLower(string(token.Term))) {
			return runeSpan(line, token.Start, token.End)
		}
	}
	for _, word := range words {
		if first, length = locateText(line, word); length > 0 {
			return first, length
		}
	}
	return 0, 0
}

// locateText finds lowercase text in a line. The answer is in characters, because
// a lowercase letter can take another number of bytes.
func locateText(line, text string) (first, length int) {
	lower := strings.ToLower(line)
	at := strings.Index(lower, text)
	if at < 0 {
		return 0, 0
	}
	return runeSpan(lower, at, at+len(text))
}
