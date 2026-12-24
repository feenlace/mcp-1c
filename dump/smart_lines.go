package dump

import (
	"slices"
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
	synonym string // of the part itself, looked for as a substring; "" when it has none
	words   analysis.TokenStream
	own     [][]string // for each word, the forms that count as the word itself
	all     [][]string // for each word, own and the synonyms
}

// newQueryParts splits a smart query. With equal set, a synonym counts as the word
// itself, the way searchSmart ranks a query it has expanded.
func newQueryParts(query string, equal bool) []queryPart {
	var parts []queryPart
	for _, text := range strings.Fields(query) {
		p := queryPart{text: text, lower: strings.ToLower(text), words: indexWords(text)}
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

// mayHold reports whether the line holds one of the forms at least as a substring.
// Most lines do not, and need not be split.
func (l *sourceLine) mayHold(forms []string) bool {
	return slices.ContainsFunc(forms, func(form string) bool { return strings.Contains(l.folded, foldSigma(form)) })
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

// score sums count over the parts that have words. The index does not look for lone
// signs, so they are added only to a line that scored without them.
func (l *sourceLine) score(parts []queryPart, count func(p queryPart) int) int {
	n, signs := 0, 0
	for _, p := range parts {
		if len(p.words) > 0 {
			n += count(p)
		} else if strings.Contains(l.lower, p.lower) {
			signs++
		}
	}
	if n == 0 {
		return 0
	}
	return n + signs
}

// one is the score of a part that is either in a line or not.
func one(found bool) int {
	if found {
		return 1
	}
	return 0
}

// chooseLine picks the line of a module to show for a smart query. Each next way of
// comparing is used only when the ones before it found no line, and the lines are
// counted by the way that chose one:
//
//  1. a part of the query as it is written, on the boundaries of words;
//  2. a word of a part that has punctuation beside it;
//  3. a synonym of a word;
//  4. a part as a substring, then its synonym as a substring.
//
// The index finds a module by whole words, so one of the first three holds for the
// text it was built from, and a longer name does not stand for the module.
//
// When no part is anywhere in the module, not even inside a longer name, no line is
// claimed: "ПередЗаписью()" is not shown as "ПередЗаписью(Отказ)". With equal set, a
// query expanded by searchSmart, there are only the first two ways and no such limit.
func chooseLine(lines []string, parts []queryPart, equal bool) smartLines {
	var written smartLines
	source := make([]*sourceLine, len(lines))
	for i, text := range lines {
		line := newSourceLine(text)
		source[i] = line
		written.add(i+1, line.score(parts, func(p queryPart) int { return one(line.holdsPart(p)) }))
	}
	if written.line != 0 {
		return written
	}

	var own, all, substring, synonym smartLines
	for i, line := range source {
		own.add(i+1, line.score(parts, func(p queryPart) int { return line.countWords(p.own) }))
		if equal {
			continue
		}
		all.add(i+1, line.score(parts, func(p queryPart) int { return line.countWords(p.all) }))
		substring.add(i+1, line.score(parts, func(p queryPart) int { return one(strings.Contains(line.lower, p.lower)) }))
		synonym.add(i+1, line.score(parts, func(p queryPart) int {
			return one(p.synonym != "" && strings.Contains(line.lower, p.synonym))
		}))
	}
	if !equal && substring.line == 0 && synonym.line == 0 {
		return smartLines{}
	}
	for _, found := range []smartLines{own, all, substring} {
		if found.line != 0 {
			return found
		}
	}
	return synonym
}
