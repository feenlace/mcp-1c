package dump

import (
	"slices"
	"strings"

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

// indexWords splits text into lowercase words the way the full-text index does.
func indexWords(text string) []string {
	tokens := lowercase.NewLowerCaseFilter().Filter(unicode.NewUnicodeTokenizer().Tokenize([]byte(text)))
	words := make([]string, len(tokens))
	for i, token := range tokens {
		words[i] = string(token.Term)
	}
	return words
}

// wholeWords returns those of the lowercase query tokens that are one word of the
// index. The rest carry punctuation, such as "передзаписью()", so no word of a
// line can equal them.
func wholeWords(tokens []string) map[string]bool {
	words := make(map[string]bool, len(tokens))
	for _, token := range tokens {
		if split := indexWords(token); len(split) == 1 && split[0] == token {
			words[token] = true
		}
	}
	return words
}

// lineScores counts the query tokens a line holds: whole, where a token from
// words must be a word of the line, and part, where a substring is enough. A
// token that is not one word is compared as a substring in both. The line is
// split only when it holds such a substring, which most lines do not.
func lineScores(line string, tokens []string, words map[string]bool) (whole, part int) {
	lower := strings.ToLower(line)
	var split []string
	for _, token := range tokens {
		if !strings.Contains(lower, token) {
			continue
		}
		part++
		if words[token] {
			if split == nil {
				split = indexWords(line)
			}
			if !slices.Contains(split, token) {
				continue
			}
		}
		whole++
	}
	return whole, part
}
