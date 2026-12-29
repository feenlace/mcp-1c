package dump

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/blevesearch/bleve/v2/analysis"
	"github.com/blevesearch/bleve/v2/analysis/lang/en"
	"github.com/blevesearch/bleve/v2/analysis/lang/ru"
	"github.com/blevesearch/segment"
)

const (
	smartTermsField  = "smart_terms"
	smartMemoEntries = 4096
	smartMemoBytes   = 256 * 1024
)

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

// smartWordRanges uses the same segments as Bleve's Unicode tokenizer.
// Supplementary terms only need offsets, so they skip allocating its tokens.
func smartWordRanges(text string, yield func(start, end int) bool) {
	smartWordByteRanges([]byte(text), yield)
}

func smartWordByteRanges(text []byte, yield func(start, end int) bool) {
	segments := segment.NewWordSegmenterDirect(text)
	start := 0
	for segments.Segment() {
		end := start + len(segments.Bytes())
		if segments.Type() != segment.None && !yield(start, end) {
			return
		}
		start = end
	}
}

// A cold shard build reuses translations of repeated spellings. Limit both
// key/term bytes and map entries so a build cannot keep the source modules.
type smartTermMemo struct {
	terms map[string][]string
	bytes int
}

func (memo *smartTermMemo) forWord(raw string, terms []string) []string {
	if memo != nil {
		if known, ok := memo.terms[raw]; ok {
			return known
		}
	}
	terms = terms[:0]
	if parts := SplitBSLIdentifier(raw); len(parts) != 0 {
		for _, part := range parts {
			word := strings.ToLower(part)
			if smartComponent(word) {
				terms = append(terms, "p_"+word)
			}
			if stem := BSLWordStem(word); stem != "" {
				terms = append(terms, "s_"+stem)
			}
		}
	} else if stem := BSLWordStem(strings.ToLower(raw)); stem != "" {
		terms = append(terms, "s_"+stem)
	}
	if memo != nil && len(memo.terms) < smartMemoEntries {
		size := len(raw)
		for _, term := range terms {
			size += len(term)
		}
		if size <= smartMemoBytes-memo.bytes {
			if memo.terms == nil {
				memo.terms = make(map[string][]string)
			}
			memo.terms[strings.Clone(raw)] = slices.Clone(terms)
			memo.bytes += size
		}
	}
	return terms
}

type smartExtraWord struct {
	term     string
	stem     string
	expanded bool
}

// Recognize A по X или по Y before stop word removal loses the branch.
func smartAlternative(written string, words []smartExtraWord) bool {
	if len(words) != 3 {
		return false
	}
	parts := strings.Fields(strings.ToLower(written))
	if len(parts) != 6 || parts[3] != "или" || parts[1] != parts[4] || !bslRussianStop[parts[1]] {
		return false
	}
	switch parts[1] {
	case "не", "без", "нет", "и", "или", "но", "ни", "либо", "кроме":
		return false
	}
	operands := [3]string{parts[0], parts[2], parts[5]}
	var stems [3]string
	for i, w := range words {
		if !w.expanded || w.term != NFC(operands[i]) {
			return false
		}
		stems[i] = w.stem
		if stems[i] == "" {
			stems[i] = w.term
		}
	}
	return stems[0] != stems[1] && stems[0] != stems[2] && stems[1] != stems[2]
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
