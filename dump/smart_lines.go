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
//   - the words of the query the line holds, each counted once: as words of the index or
//     in a part that stands there as written, a dot before it being no obstacle;
//   - the parts that stand in the line as written, in the same way;
//   - the lone signs, which the index does not look for;
//   - the parts that stand in the line as written or inside a longer name;
//   - whether the query stands there as a whole, a dot being as good as a space;
//   - the words that stand in the line as words of the index alone.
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
	synonym string // of the part itself, looked for as a substring; "" when it has none
	words   analysis.TokenStream
	numbers []int      // for each word, its number among the different words of the query
	own     [][]string // for each word, the forms that count as the word itself
	all     [][]string // for each word, own and the synonyms
}

// smartQuery is a smart query split into parts.
type smartQuery struct {
	parts []queryPart
	words int    // how many different words it has
	whole string // the query as a whole, see spaced
}

// newSmartQuery splits a query. With equal set, a synonym counts as the word itself, the
// way searchSmart ranks a query it has expanded. A part that repeats another one adds
// nothing.
func newSmartQuery(query string, equal bool) smartQuery {
	var parts []queryPart
	numbers := make(map[string]int)
	for _, text := range strings.Fields(query) {
		p := queryPart{text: text, lower: strings.ToLower(text), words: indexWords(text)}
		for _, word := range p.words {
			number, ok := numbers[string(word.Term)]
			if !ok {
				number = len(numbers)
				numbers[string(word.Term)] = number
			}
			p.numbers = append(p.numbers, number)
		}
		if slices.ContainsFunc(parts, func(q queryPart) bool { return q.lower == p.lower && slices.Equal(q.numbers, p.numbers) }) {
			continue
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
	return smartQuery{parts: parts, words: len(numbers), whole: spaced(strings.ToLower(query))}
}

// spaced writes a text with single spaces in place of its dots and other spaces.
func spaced(text string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(text, ".", " ")), " ")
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

// holdsWord reports whether a word stands in the line as a word of the index, in any of
// the given forms.
func (l *sourceLine) holdsWord(forms []string) bool {
	return l.mayHold(forms) && slices.ContainsFunc(l.split(), func(word *analysis.Token) bool {
		return slices.Contains(forms, string(word.Term))
	})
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

// standsApart reports whether a line holds the text outside a longer name, both in lower
// case. Unlike holdsPart it lets a dot stand beside it: "Записать(Отказ)" is in
// "Объект.Записать(Отказ)", but not in "ПерезаписьЗаписать(Отказ)".
func standsApart(line, text string) bool {
	first, size := utf8.DecodeRuneInString(text)
	last, _ := utf8.DecodeLastRuneInString(text)
	for from := 0; ; from += size {
		at := strings.Index(line[from:], text)
		if at < 0 {
			return false
		}
		from += at
		before, _ := utf8.DecodeLastRuneInString(line[:from])
		after, _ := utf8.DecodeRuneInString(line[from+len(text):])
		if !(identifierRune(first) && identifierRune(before)) && !(identifierRune(last) && identifierRune(after)) {
			return true
		}
	}
}

// rank compares the line with a query by the given forms of its words. The index finds
// a module by whole words, so a line without one gets a zero rank: a longer name that
// only contains the text of the query does not stand for the module. The exception is a
// line that holds several words of the query as written, such as "Объект.Записать();"
// for "Объект Записать()": the index sees a single word there.
func (l *sourceLine) rank(query smartQuery, forms func(p queryPart) [][]string) lineRank {
	// A part stands in the line as written only beside a word of it, so this is enough.
	if !slices.ContainsFunc(query.parts, func(p queryPart) bool { return slices.ContainsFunc(forms(p), l.mayHold) }) {
		return lineRank{}
	}
	held, indexed := make([]bool, query.words), make([]bool, query.words)
	var rank lineRank
	for _, p := range query.parts {
		inside := strings.Contains(l.lower, p.lower)
		if len(p.words) == 0 {
			// The index does not look for lone signs, they only help to choose.
			if inside {
				rank[2]++
			}
			continue
		}
		written := l.holdsPart(p) || inside && standsApart(l.lower, p.lower)
		if written {
			rank[1]++
		}
		if written || inside {
			rank[3]++
		}
		for i, word := range forms(p) {
			number := p.numbers[i]
			indexed[number] = indexed[number] || l.holdsWord(word)
			held[number] = held[number] || written || indexed[number]
		}
	}
	for number := range held {
		if held[number] {
			rank[0]++
		}
		if indexed[number] {
			rank[5]++
		}
	}
	if rank[5] == 0 && rank[0] < 2 {
		return lineRank{}
	}
	if rank[0] == query.words && len(query.parts) > 1 && standsApart(spaced(l.lower), query.whole) {
		rank[4] = 1
	}
	return rank
}

// substrings ranks the line by the texts of the parts alone, wherever they stand.
func (l *sourceLine) substrings(query smartQuery, text func(p queryPart) string) lineRank {
	n, signs := 0, 0
	for _, p := range query.parts {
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
	return lineRank{n, 0, signs}
}

// chooseLine picks the line of a module to show for a smart query and counts the lines
// that carry it. Lines with a word of the query, or with several words of it as written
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
func chooseLine(lines []string, query smartQuery, equal bool) smartLines {
	source := make([]*sourceLine, len(lines))
	for i, text := range lines {
		source[i] = newSourceLine(text)
	}
	best := func(forms func(p queryPart) [][]string) smartLines {
		var found, written smartLines
		for i, line := range source {
			rank := line.rank(query, forms)
			found.add(i+1, rank)
			if rank[1] > 0 {
				written.add(i+1, rank)
			}
		}
		if found.rank[1] > 0 {
			// The best line is among those written, so it is the best of them too.
			return written
		}
		return found
	}
	own := best(func(p queryPart) [][]string { return p.own })
	if equal || own.rank[1] > 0 {
		return own
	}

	var substring, synonym smartLines
	for i, line := range source {
		substring.add(i+1, line.substrings(query, func(p queryPart) string { return p.lower }))
		synonym.add(i+1, line.substrings(query, func(p queryPart) string { return p.synonym }))
	}
	if substring.line == 0 && synonym.line == 0 {
		return smartLines{}
	}
	if own.line != 0 {
		return own
	}
	for _, found := range []smartLines{best(func(p queryPart) [][]string { return p.all }), substring} {
		if found.line != 0 {
			return found
		}
	}
	return synonym
}
