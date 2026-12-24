package dump

import (
	"slices"
	"strings"
	stdunicode "unicode"
	"unicode/utf8"

	"github.com/blevesearch/bleve/v2/analysis"
	"github.com/blevesearch/bleve/v2/analysis/token/lowercase"
	"github.com/blevesearch/bleve/v2/analysis/tokenizer/unicode"
)

// smartLines is what a smart query found in a module: the line to show and how many
// lines matched.
type smartLines struct {
	line    int // 1-based, the first line with the highest rank; 0 when none matched
	rank    lineRank
	matched int
}

// lineRank says how well a line fits a smart query. An earlier number decides, a later
// one only between lines that are equal so far:
//
//   - the parts of the query the line holds in any way;
//   - the words of these parts that stand in the line as words of the index or, when
//     several parts stand there as written, inside a dotted name;
//   - the parts that stand in the line as written, a dot before them being no obstacle;
//   - the parts that stand in the line as written or inside a longer name;
//   - the words that stand in the line as words of the index alone;
//   - the lone signs, which the index does not look for.
type lineRank [6]int

// add takes the rank of the next line. A zero rank is a line that did not match.
func (s *smartLines) add(line int, rank lineRank) {
	if rank == (lineRank{}) {
		return
	}
	s.matched++
	if slices.Compare(rank[:], s.rank[:]) > 0 {
		s.rank, s.line = rank, line
	}
}

// indexWords splits text into lowercase words the way the full-text index does. The
// positions of the words are those of text itself. The filter spells the last sigma
// of a word as the index does, unlike strings.ToLower.
func indexWords(text string) analysis.TokenStream {
	return lowercase.NewLowerCaseFilter().Filter(unicode.NewUnicodeTokenizer().Tokenize([]byte(text)))
}

// spellings returns a lowercase word of the index with its synonyms: the one the index
// knows and, for the pairs it lacks, those searchSmart adds to the query itself.
func spellings(term string) []string {
	forms := []string{term}
	if indexed, ok := cachedSynonymMap[term]; ok {
		forms = append(forms, indexed)
	}
	for _, synonym := range missingSynonyms[term] {
		forms = append(forms, synonym)
		if indexed, ok := cachedSynonymMap[synonym]; ok {
			forms = append(forms, indexed)
		}
	}
	return forms
}

// queryPart is a piece of a smart query between spaces. It is a word of the index,
// a word with punctuation beside it, such as "ПередЗаписью()", or a lone sign, such
// as "=", that has no words at all.
type queryPart struct {
	text    string // as it is written in the query
	lower   string // looked for as a substring
	lead    int    // where the first word begins in lower
	synonym string // of the part itself, looked for as a substring; "" when it has none
	words   analysis.TokenStream
	own     [][]string // for each word, the forms that count as the word itself
	all     [][]string // for each word, own and the synonyms
}

// newQueryParts splits a smart query. With equal set, a synonym counts as the word
// itself, the way searchSmart ranks a query it has expanded. A part that repeats another
// one adds nothing.
func newQueryParts(query string, equal bool) []queryPart {
	var parts []queryPart
	for _, text := range strings.Fields(query) {
		p := queryPart{text: text, lower: strings.ToLower(text), words: indexWords(text)}
		if slices.ContainsFunc(parts, func(q queryPart) bool { return foldSigma(q.lower) == foldSigma(p.lower) }) {
			continue
		}
		if len(p.words) > 0 {
			p.lead = len(strings.ToLower(text[:p.words[0].Start]))
		}
		p.synonym = cachedSynonymMap[p.lower]
		for _, word := range p.words {
			forms := spellings(string(word.Term))
			p.all = append(p.all, forms)
			if !equal {
				forms = forms[:1]
			}
			p.own = append(p.own, forms)
		}
		parts = append(parts, p)
	}
	return parts
}

// foldSigma makes the two lowercase spellings of sigma one.
func foldSigma(lower string) string { return strings.ReplaceAll(lower, "ς", "σ") }

// sourceLine is a line of a module, split into words only when that is needed.
type sourceLine struct {
	text   string
	lower  string
	folded string
	words  analysis.TokenStream
}

func newSourceLine(text string) *sourceLine {
	lower := strings.ToLower(text)
	return &sourceLine{text: text, lower: lower, folded: foldSigma(lower)}
}

// mayHold reports whether one of the forms stands in the line outside a longer name, as
// every word of the index does. Most lines hold none, and need not be split.
func (l *sourceLine) mayHold(forms []string) bool {
	return slices.ContainsFunc(forms, func(form string) bool {
		form = foldSigma(form)
		first, size := utf8.DecodeRuneInString(form)
		last, _ := utf8.DecodeLastRuneInString(form)
		for from := 0; ; from += size {
			at := strings.Index(l.folded[from:], form)
			if at < 0 {
				return false
			}
			from += at
			before, _ := utf8.DecodeLastRuneInString(l.folded[:from])
			after, _ := utf8.DecodeRuneInString(l.folded[from+len(form):])
			if !(joinsWord(before) && joinsWord(first)) && !(joinsWord(last) && joinsWord(after)) {
				return true
			}
		}
	})
}

// joinsWord reports whether r is a character the tokenizer does not divide from
// another such one: a digit, an underscore or a letter of the scripts the code of 1C is
// written in.
func joinsWord(r rune) bool {
	return r == '_' || r >= '0' && r <= '9' ||
		stdunicode.IsLetter(r) && stdunicode.In(r, stdunicode.Latin, stdunicode.Cyrillic, stdunicode.Greek)
}

func (l *sourceLine) split() analysis.TokenStream {
	if l.words == nil {
		l.words = indexWords(l.text)
	}
	return l.words
}

// countWords counts the words that stand in the line as words of the index, each in
// any of its forms.
func (l *sourceLine) countWords(words [][]string) int {
	n := 0
	for _, forms := range words {
		if l.mayHold(forms) && slices.ContainsFunc(l.split(), func(word *analysis.Token) bool {
			return slices.Contains(forms, string(word.Term))
		}) {
			n++
		}
	}
	return n
}

// holdsPart reports whether every word of the part stands in the line as a word of
// the index, with the punctuation as it is written: "Печать(" is not in
// "НоваяПечать(1)" and not in "Объект.Печать(1)", which is one word of the index.
func (l *sourceLine) holdsPart(p queryPart) bool {
	last := len(p.words) - 1
	if last < 0 || !l.mayHold(p.own[0]) {
		return false
	}
	words := l.split()
	for i := 0; i+last < len(words); i++ {
		found := strings.HasSuffix(l.text[:words[i].Start], p.text[:p.words[0].Start]) &&
			strings.HasPrefix(l.text[words[i+last].End:], p.text[p.words[last].End:])
		for j := 0; found && j <= last; j++ {
			found = slices.Contains(p.own[j], string(words[i+j].Term)) &&
				(j == 0 || l.text[words[i+j-1].End:words[i+j].Start] == p.text[p.words[j-1].End:p.words[j].Start])
		}
		if found {
			return true
		}
	}
	return false
}

// standsApart reports whether the line holds the part outside a longer name. Unlike
// holdsPart it lets a dot stand beside it: "Записать(Отказ)" is in
// "Объект.Записать(Отказ)", but not in "ПерезаписьЗаписать(Отказ)".
func (l *sourceLine) standsApart(p queryPart) bool { return l.apartFrom(p, 0) >= 0 }

// apartFrom returns the first place at or after from where the part stands that way, or
// -1. from is the start of a character of the lowercase line.
func (l *sourceLine) apartFrom(p queryPart, from int) int {
	first, size := utf8.DecodeRuneInString(p.lower)
	last, _ := utf8.DecodeLastRuneInString(p.lower)
	for ; ; from += size {
		at := strings.Index(l.lower[from:], p.lower)
		if at < 0 {
			return -1
		}
		from += at
		before, _ := utf8.DecodeLastRuneInString(l.lower[:from])
		after, _ := utf8.DecodeRuneInString(l.lower[from+len(p.lower):])
		if !(identifierRune(first) && identifierRune(before)) && !(identifierRune(last) && identifierRune(after)) {
			return from
		}
	}
}

// severalPlaces reports whether the parts that stand apart begin in more than one place
// of the line: "Записать(" and "Записать()" are both in "Объект.Записать()", but they
// are one word of it.
func (l *sourceLine) severalPlaces(parts []queryPart, apart []bool) bool {
	place := -1
	for i, p := range parts {
		if !apart[i] {
			continue
		}
		_, size := utf8.DecodeRuneInString(p.lower)
		for at := l.apartFrom(p, 0); at >= 0; at = l.apartFrom(p, at+size) {
			if place < 0 {
				place = at + p.lead
			} else if at+p.lead != place {
				return true
			}
		}
	}
	return false
}

// rank compares the line with a query by the given forms of its words. The index finds
// a module by whole words, so a line without one gets a zero rank: a longer name that
// only contains the text of the query does not stand for the module. The exception is a
// line with several parts of the query as written, such as "Объект.Записать();" for
// "Объект Записать()", which is a single word of the index.
func (l *sourceLine) rank(parts []queryPart, forms func(p queryPart) [][]string) lineRank {
	// A part stands in the line as written only beside a word of it, so this is enough.
	if !slices.ContainsFunc(parts, func(p queryPart) bool { return slices.ContainsFunc(forms(p), l.mayHold) }) {
		return lineRank{}
	}
	words := make([]int, len(parts))
	total := 0
	for i, p := range parts {
		words[i] = l.countWords(forms(p))
		total += words[i]
	}
	apart := make([]bool, len(parts))
	written := 0
	for i, p := range parts {
		if len(p.words) > 0 && (l.holdsPart(p) || l.standsApart(p)) {
			apart[i] = true
			written++
		}
	}
	if total == 0 && (written < 2 || !l.severalPlaces(parts, apart)) {
		return lineRank{}
	}
	rank := lineRank{0, total, written, 0, total, 0}
	if written > 1 {
		for i, p := range parts {
			if apart[i] {
				rank[1] += len(p.words) - words[i]
			}
		}
	}
	for i, p := range parts {
		inside := strings.Contains(l.lower, p.lower)
		if len(p.words) == 0 {
			// The index does not look for lone signs, they only help to choose.
			if inside {
				rank[5]++
			}
			continue
		}
		if words[i] > 0 || apart[i] {
			rank[0]++
		}
		if apart[i] || inside {
			rank[3]++
		}
	}
	return rank
}

// substrings ranks the line by the texts of the parts alone, wherever they stand.
func (l *sourceLine) substrings(parts []queryPart, text func(p queryPart) string) lineRank {
	n, signs := 0, 0
	for _, p := range parts {
		if len(p.words) == 0 {
			if strings.Contains(l.lower, p.lower) {
				signs++
			}
		} else if t := text(p); t != "" && strings.Contains(l.lower, t) {
			n++
		}
	}
	if n == 0 {
		return lineRank{}
	}
	return lineRank{n, 0, 0, 0, 0, signs}
}

// chooseLine picks the line of a module to show for a smart query and counts the lines
// that carry it. Lines with a word of the query, or with several parts of it as written
// inside a dotted name, are compared first, see rank. When there are none,
// lines with a synonym are, then lines that only hold a part of the query as a
// substring, then its synonym as a substring. Substrings are left for a text that
// differs from the one the index was built from, which always has a word or a synonym.
//
// When the line shown holds a part of the query as written, only such lines are counted.
//
// When no part is anywhere in the module, not even inside a longer name, no line is
// claimed: "ПередЗаписью()" is not shown as "ПередЗаписью(Отказ)". With equal set, a
// query expanded by searchSmart, a synonym is the word itself and there is no such limit.
func chooseLine(lines []string, parts []queryPart, equal bool) smartLines {
	var own, written smartLines
	source := make([]*sourceLine, len(lines))
	for i, text := range lines {
		source[i] = newSourceLine(text)
		rank := source[i].rank(parts, func(p queryPart) [][]string { return p.own })
		own.add(i+1, rank)
		if rank[2] > 0 {
			written.add(i+1, rank)
		}
	}
	if own.rank[2] > 0 {
		// The best line is among those written, so it is the best of them too.
		return written
	}
	if equal {
		return own
	}

	var all, substring, synonym smartLines
	for i, line := range source {
		if own.line == 0 {
			all.add(i+1, line.rank(parts, func(p queryPart) [][]string { return p.all }))
		}
		substring.add(i+1, line.substrings(parts, func(p queryPart) string { return p.lower }))
		synonym.add(i+1, line.substrings(parts, func(p queryPart) string { return p.synonym }))
	}
	if substring.line == 0 && synonym.line == 0 {
		return smartLines{}
	}
	for _, found := range []smartLines{own, all, substring} {
		if found.line != 0 {
			return found
		}
	}
	return synonym
}
