package dump

import (
	"bytes"
	"strings"

	"github.com/blevesearch/bleve/v2/analysis"
	"github.com/blevesearch/bleve/v2/analysis/token/lowercase"
	"github.com/blevesearch/bleve/v2/analysis/tokenizer/unicode"
)

// smartLines is what one way of comparing lines with a smart query found in a
// module: the line to show and how many lines matched.
type smartLines struct {
	line    int // 1-based, the first line with the highest score; 0 when none matched
	score   int
	matched int
}

// add takes the score of the next line. A score of 0 is a line that did not match.
func (s *smartLines) add(line, score int) {
	if score > 0 {
		s.matched++
	}
	if score > s.score {
		s.score, s.line = score, line
	}
}

// indexWords splits text into lowercase words the way the full-text index does. The
// positions of the words are those of text itself. The filter spells the last sigma
// of a word as the index does, unlike strings.ToLower.
func indexWords(text string) analysis.TokenStream {
	return lowercase.NewLowerCaseFilter().Filter(unicode.NewUnicodeTokenizer().Tokenize([]byte(text)))
}

// queryPart is a piece of a smart query between spaces. It is a word of the index,
// a word with punctuation beside it, such as "ПередЗаписью()", or a lone sign, such
// as "=", that has no words at all.
type queryPart struct {
	text  string // as it is written in the query
	lower string // looked for as a substring
	words analysis.TokenStream
}

func newQueryPart(text string) queryPart {
	return queryPart{text: text, lower: strings.ToLower(text), words: indexWords(text)}
}

// foldSigma makes the two lowercase spellings of sigma one.
func foldSigma(lower string) string { return strings.ReplaceAll(lower, "ς", "σ") }

// wholeIn reports whether the line holds the part with every word of it standing as
// a word of the line, and the punctuation as it is written: "Печать(" is not in
// "НоваяПечать(1)" and not in "Объект.Печать(1)", which is one word of the index.
func (p queryPart) wholeIn(line string, words analysis.TokenStream) bool {
	last := len(p.words) - 1
	for i := 0; i+last < len(words); i++ {
		found := strings.HasSuffix(line[:words[i].Start], p.text[:p.words[0].Start]) &&
			strings.HasPrefix(line[words[i+last].End:], p.text[p.words[last].End:])
		for j := 0; found && j <= last; j++ {
			found = bytes.Equal(words[i+j].Term, p.words[j].Term) &&
				(j == 0 || line[words[i+j-1].End:words[i+j].Start] == p.text[p.words[j-1].End:p.words[j].Start])
		}
		if found {
			return true
		}
	}
	return false
}

// countSigns counts the lone signs of the query a lowercase line holds.
func countSigns(lower string, parts []queryPart) int {
	n := 0
	for _, part := range parts {
		if len(part.words) == 0 && strings.Contains(lower, part.lower) {
			n++
		}
	}
	return n
}

// lineScores counts the parts of a query a line holds: whole, where the words of a
// part must be words of the line, and part, where a substring is enough. The index
// does not look for signs, so they count only on a line that holds another part. The
// line is split only when it can hold a part whole, which most lines can not.
func lineScores(line string, parts []queryPart) (whole, part int) {
	lower := strings.ToLower(line)
	folded := foldSigma(lower)
	var words analysis.TokenStream
	for _, p := range parts {
		if len(p.words) == 0 {
			continue
		}
		if strings.Contains(lower, p.lower) {
			part++
		}
		if !strings.Contains(folded, foldSigma(p.lower)) {
			continue
		}
		if words == nil {
			words = indexWords(line)
		}
		if p.wholeIn(line, words) {
			whole++
		}
	}
	if whole > 0 || part > 0 {
		signs := countSigns(lower, parts)
		if whole > 0 {
			whole += signs
		}
		if part > 0 {
			part += signs
		}
	}
	return whole, part
}
