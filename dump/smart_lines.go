package dump

import (
	"slices"
	"strings"
	"unicode/utf8"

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

// classifyTokens returns the lowercase query tokens that are one word of the index,
// and the lone signs, such as "=", that hold no word of it at all. The rest carry
// punctuation beside a word, such as "передзаписью()", so no word of a line can
// equal them.
func classifyTokens(tokens []string) (words, signs map[string]bool) {
	words, signs = make(map[string]bool, len(tokens)), make(map[string]bool)
	for _, token := range tokens {
		switch split := indexWords(token); {
		case len(split) == 0:
			signs[token] = true
		case len(split) == 1 && split[0] == token:
			words[token] = true
		}
	}
	return words, signs
}

// standsApart reports whether the line holds the token outside a longer name:
// "&насервере" is not in "&насерверебезконтекста".
func standsApart(line, token string) bool {
	first, size := utf8.DecodeRuneInString(token)
	last, _ := utf8.DecodeLastRuneInString(token)
	for from := 0; ; from += size {
		at := strings.Index(line[from:], token)
		if at < 0 {
			return false
		}
		from += at
		before, _ := utf8.DecodeLastRuneInString(line[:from])
		after, _ := utf8.DecodeRuneInString(line[from+len(token):])
		if !(identifierRune(first) && identifierRune(before)) && !(identifierRune(last) && identifierRune(after)) {
			return true
		}
	}
}

// lineScores counts the query tokens a line holds: whole, where a token from
// words must be a word of the line, and part, where a substring is enough. A
// token that is not one word is whole where it does not continue a longer name.
// The index does not look for signs, so they count only on a line that holds
// another token. The line is split only when it holds such a substring, which
// most lines do not.
func lineScores(line string, tokens []string, words, signs map[string]bool) (whole, part int) {
	lower := strings.ToLower(line)
	var split []string
	extra := 0
	for _, token := range tokens {
		if !strings.Contains(lower, token) {
			continue
		}
		if signs[token] {
			extra++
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
		} else if !standsApart(lower, token) {
			continue
		}
		whole++
	}
	if whole > 0 {
		whole += extra
	}
	if part > 0 {
		part += extra
	}
	return whole, part
}
