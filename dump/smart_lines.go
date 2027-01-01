package dump

import (
	"regexp"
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
	counted bool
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

// writtenForms holds the spellings a query has for each of its lowercase words, by the
// composed (NFC) spelling of the word, which is always one of them. A name written twice,
// each time with another letter in two runes, is one word with three spellings.
type writtenForms map[string][]string

func (w writtenForms) add(words analysis.TokenStream) {
	for _, word := range words {
		term := string(word.Term)
		composed := NFC(term)
		for _, form := range []string{term, composed} {
			if !slices.Contains(w[composed], form) {
				w[composed] = append(w[composed], form)
			}
		}
	}
}

// spellings returns the forms of a lowercase word of the index: own are those the query
// has for it, see writtenForms. all adds the synonyms: the one the index knows and, for
// the pairs it lacks, those searchSmart adds to the query itself.
func spellings(term string, forms writtenForms) (own, all []string) {
	composed := NFC(term)
	own = forms[composed]
	all = slices.Clone(own)
	if indexed, ok := cachedSynonymMap[composed]; ok {
		all = append(all, indexed)
	}
	for _, synonym := range missingSynonyms[composed] {
		all = append(all, synonym)
		if indexed, ok := cachedSynonymMap[synonym]; ok {
			all = append(all, indexed)
		}
	}
	return own, all
}

// tokens splits a text into words and leaves their case alone.
func tokens(text string) analysis.TokenStream {
	return unicode.NewUnicodeTokenizer().Tokenize([]byte(text))
}

// spelled is a lowercase text looked for as a substring. A word of it stands for every
// spelling the query has for the word, see writtenForms. The index is not asked for a
// spelling the query does not have.
type spelled struct {
	text string
	any  *regexp.Regexp // nil when the text has a single spelling
}

func newSpelled(lower string, forms writtenForms) spelled {
	var b strings.Builder
	at := 0
	for _, word := range tokens(lower) {
		written := forms[NFC(string(word.Term))]
		if len(written) < 2 {
			continue
		}
		quoted := make([]string, len(written))
		for i, form := range written {
			quoted[i] = regexp.QuoteMeta(form)
		}
		b.WriteString(regexp.QuoteMeta(lower[at:word.Start]) + "(?:" + strings.Join(quoted, "|") + ")")
		at = word.End
	}
	if at == 0 {
		return spelled{text: lower}
	}
	// A text the package regexp does not take is looked for as it is written.
	every, _ := regexp.Compile(b.String() + regexp.QuoteMeta(lower[at:]))
	return spelled{text: lower, any: every}
}

// find returns the bounds of the first place of the text in a line, or -1.
func (s spelled) find(line string) (start, end int) {
	if s.any != nil {
		if at := s.any.FindStringIndex(line); at != nil {
			return at[0], at[1]
		}
		return -1, -1
	}
	at := strings.Index(line, s.text)
	return at, at + len(s.text)
}

// in reports whether the text stands anywhere in a line.
func (s spelled) in(line string) bool {
	at, _ := s.find(line)
	return at >= 0
}

// queryPart is a piece of a smart query between spaces. It is a word of the index,
// a word with punctuation beside it, such as "ПередЗаписью()", or a lone sign, such
// as "=", that has no words at all.
type queryPart struct {
	text    string // as it is written in the query
	lower   spelled
	synonym spelled // of the part itself; empty when it has none
	words   analysis.TokenStream
	numbers []int      // for each word, its number among the different words of the query
	own     [][]string // for each word, the forms that count as the word itself, see spellings
	all     [][]string // for each word, own and the synonyms
}

// smartQuery is a smart query split into parts.
type smartQuery struct {
	parts []queryPart
	words int     // how many different words it has
	whole spelled // the query as a whole, see spaced
}

func (q smartQuery) hasCodePunctuation() bool {
	return slices.ContainsFunc(q.parts, func(p queryPart) bool {
		return strings.ContainsAny(p.text, "()[]{}=&;#")
	})
}

// explicitEmptyCall is the literal empty argument list of one complete name.
func (q smartQuery) explicitEmptyCall() []string {
	if len(q.parts) != 1 {
		return nil
	}
	p := q.parts[0]
	if len(p.words) != 1 || p.words[0].Start != 0 || p.text[p.words[0].End:] != "()" {
		return nil
	}
	return p.all[0]
}

// newSmartQuery splits a query. With equal set, a synonym counts as the word itself, the
// way searchSmart ranks a query it has expanded. A part that repeats another one adds
// nothing.
func newSmartQuery(query string, equal bool) smartQuery {
	forms := make(writtenForms)
	for _, text := range strings.Fields(query) {
		// The two differ in the last sigma of a word, see indexWords.
		forms.add(indexWords(text))
		forms.add(tokens(strings.ToLower(text)))
	}
	var parts []queryPart
	numbers := make(map[string]int)
	for _, text := range strings.Fields(query) {
		lower := strings.ToLower(text)
		p := queryPart{text: text, lower: newSpelled(lower, forms), synonym: spelled{text: cachedSynonymMap[NFC(lower)]}, words: indexWords(text)}
		for _, word := range p.words {
			term := string(word.Term)
			number, ok := numbers[NFC(term)]
			if !ok {
				number = len(numbers)
				numbers[NFC(term)] = number
			}
			p.numbers = append(p.numbers, number)
			own, all := spellings(term, forms)
			if equal {
				own = all
			}
			p.own, p.all = append(p.own, own), append(p.all, all)
		}
		if !slices.ContainsFunc(parts, func(q queryPart) bool {
			return NFC(q.lower.text) == NFC(lower) && slices.Equal(q.numbers, p.numbers)
		}) {
			parts = append(parts, p)
		}
	}
	// Without its dots the query may have other words.
	whole := spaced(strings.ToLower(query))
	forms = make(writtenForms)
	forms.add(tokens(whole))
	return smartQuery{parts: parts, words: len(numbers), whole: newSpelled(whole, forms)}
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
	memo   *smartMemoRank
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
func standsApart(line string, text spelled) bool {
	for from := 0; ; {
		start, end := text.find(line[from:])
		if start < 0 {
			return false
		}
		start, end = from+start, from+end
		first, size := utf8.DecodeRuneInString(line[start:])
		last, _ := utf8.DecodeLastRuneInString(line[:end])
		before, _ := utf8.DecodeLastRuneInString(line[:start])
		after, _ := utf8.DecodeRuneInString(line[end:])
		if !(identifierRune(first) && identifierRune(before)) && !(identifierRune(last) && identifierRune(after)) {
			return true
		}
		from = start + size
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
		inside := p.lower.in(l.lower)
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
func (l *sourceLine) substrings(query smartQuery, text func(p queryPart) spelled) lineRank {
	n, signs := 0, 0
	for _, p := range query.parts {
		if len(p.words) == 0 {
			if p.lower.in(l.lower) {
				signs++
			}
		} else if t := text(p); t.text != "" && t.in(l.lower) {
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
func smartSourceLines(lines []string, memo *smartRowMemo) []sourceLine {
	source := make([]sourceLine, len(lines))
	for i, text := range lines {
		source[i] = memo.prepare(text)
	}
	return source
}

func chooseLine(source []sourceLine, query smartQuery, equal bool) smartLines {
	return chooseLineCounting(source, query, equal, 0)
}

func chooseLineCounting(source []sourceLine, query smartQuery, equal bool, row int) smartLines {
	best := func(forms func(p queryPart) [][]string, own bool) smartLines {
		var found, written smartLines
		for i := range source {
			line := &source[i]
			var rank lineRank
			if own && line.memo != nil {
				if !line.memo.haveOwn {
					line.memo.own = line.rank(query, forms)
					line.memo.haveOwn = true
				}
				rank = line.memo.own
			} else {
				rank = line.rank(query, forms)
			}
			found.add(i+1, rank)
			if i+1 == row {
				found.counted = rank != (lineRank{})
			}
			if rank[1] > 0 {
				written.add(i+1, rank)
				written.counted = written.counted || i+1 == row
			}
		}
		if found.rank[1] > 0 {
			// The best line is among those written, so it is the best of them too.
			return written
		}
		return found
	}
	own := best(func(p queryPart) [][]string { return p.own }, true)
	if equal || own.rank[1] > 0 {
		return own
	}

	var substring, synonym smartLines
	for i := range source {
		part := source[i].substrings(query, func(p queryPart) spelled { return p.lower })
		alias := source[i].substrings(query, func(p queryPart) spelled { return p.synonym })
		substring.add(i+1, part)
		synonym.add(i+1, alias)
		if i+1 == row {
			substring.counted = part != (lineRank{})
			synonym.counted = alias != (lineRank{})
		}
	}
	if substring.line == 0 && synonym.line == 0 {
		return smartLines{}
	}
	if own.line != 0 {
		return own
	}
	for _, found := range []smartLines{best(func(p queryPart) [][]string { return p.all }, false), substring} {
		if found.line != 0 {
			return found
		}
	}
	return synonym
}
