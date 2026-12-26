package dump

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/blevesearch/bleve/v2/analysis"
	"github.com/blevesearch/bleve/v2/analysis/lang/en"
	"github.com/blevesearch/bleve/v2/analysis/lang/ru"
)

const smartTermsField = "smart_terms"

var (
	bslRussianStemmer = ru.NewRussianStemmerFilter()
	bslEnglishStemmer = en.NewEnglishStemmerFilter()
	bslRussianStop    = bslStopWords(ru.RussianStopWords)
	bslEnglishStop    = bslStopWords(en.EnglishStopWords)
)

func bslStopWords(list []byte) analysis.TokenMap {
	words := analysis.NewTokenMap()
	_ = words.LoadBytes(list)
	return words
}

// SplitBSLIdentifier returns whole CamelCase, acronym and underscore-separated
// components in their original spelling. Simple and dotted names return nil.
func SplitBSLIdentifier(identifier string) []string {
	if strings.ContainsRune(identifier, '.') {
		return nil
	}
	var parts []string
	var start int
	var prev rune
	for i, r := range identifier {
		if r == '_' {
			if start < i {
				parts = append(parts, identifier[start:i])
			}
			start = i + 1
			prev = 0
			continue
		}
		if !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r) {
			return nil
		}
		if i > start && unicode.IsUpper(r) {
			next, _ := utf8.DecodeRuneInString(identifier[i+utf8.RuneLen(r):])
			if unicode.IsLower(prev) || unicode.IsUpper(prev) && unicode.IsLower(next) {
				parts = append(parts, identifier[start:i])
				start = i
			}
		}
		if !unicode.IsMark(r) {
			prev = r
		}
	}
	if len(parts) == 0 {
		return nil
	}
	if start < len(identifier) {
		parts = append(parts, identifier[start:])
	}
	return parts
}

func bslWordLanguage(word string) (russian, ok bool) {
	var latin bool
	for _, r := range word {
		switch {
		case r >= 'a' && r <= 'z':
			latin = true
		case r >= 'а' && r <= 'я' || r == 'ё':
			russian = true
		default:
			return false, false
		}
	}
	return russian, latin != russian
}

func bslStopWord(word string) bool {
	return bslRussianStop[word] || bslEnglishStop[word]
}

// BSLWordStem returns a stem of a lowercase, complete Russian or English
// word, or an empty string for tokens ineligible for morphological matching.
func BSLWordStem(word string) string {
	russian, ok := bslWordLanguage(word)
	if !ok || utf8.RuneCountInString(word) < 4 || bslStopWord(word) {
		return ""
	}
	token := analysis.Token{Term: []byte(word)}
	stream := analysis.TokenStream{&token}
	if russian {
		bslRussianStemmer.Filter(stream)
	} else {
		bslEnglishStemmer.Filter(stream)
	}
	stem := string(token.Term)
	if utf8.RuneCountInString(stem) < 3 || bslStopWord(stem) {
		return ""
	}
	return stem
}

// IsCompleteBSLWordForm requires an independent attestation for a bare stem
// or a query that can be a truncated inflection of the candidate.
func IsCompleteBSLWordForm(query, word, stem string, attested bool) bool {
	if query == word || attested {
		return true
	}
	return query != stem && !(query == stem+"и" && len(word) > len(query) && strings.HasPrefix(word, query))
}

func smartTermWord(text string) string {
	return NFC(strings.ToLower(text))
}

func smartComponent(word string) bool {
	_, ok := bslWordLanguage(word)
	return ok && utf8.RuneCountInString(word) >= 2 && !bslStopWord(word)
}

func smartIndexedTerms(content string) string {
	var result strings.Builder
	seen := make(map[string]bool)
	add := func(term string) {
		if !seen[term] {
			seen[term] = true
			result.WriteString(term)
			result.WriteByte(' ')
		}
	}
	words := make(map[string]bool)
	for _, token := range tokens(content) {
		raw := string(token.Term)
		if words[raw] {
			continue
		}
		words[raw] = true
		parts := SplitBSLIdentifier(raw)
		if len(parts) == 0 {
			if stem := BSLWordStem(strings.ToLower(raw)); stem != "" {
				add("s_" + stem)
			}
			continue
		}
		for _, part := range parts {
			word := strings.ToLower(part)
			if smartComponent(word) {
				add("p_" + word)
			}
			if stem := BSLWordStem(word); stem != "" {
				add("s_" + stem)
			}
		}
	}
	return result.String()
}

type smartExtraWord struct {
	term     string
	stem     string
	expanded bool
}

func smartExtraWords(text string) []smartExtraWord {
	var words []smartExtraWord
	for _, token := range tokens(text) {
		raw := string(token.Term)
		term := smartTermWord(raw)
		if bslStopWord(term) || slices.ContainsFunc(words, func(w smartExtraWord) bool { return w.term == term }) {
			continue
		}
		w := smartExtraWord{term: term}
		if smartComponent(term) && len(SplitBSLIdentifier(raw)) == 0 {
			w.expanded = true
			w.stem = BSLWordStem(term)
		}
		words = append(words, w)
	}
	return words
}
