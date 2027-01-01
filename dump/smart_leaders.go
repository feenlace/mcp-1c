package dump

import (
	"crypto/sha256"
	"strings"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search/query"
)

// The two leaders are the first hits in the original scored groups, before
// any unavailable modules are removed. A missing leader has no substitute.
type smartLeaders struct {
	action, attribute             smartExtraWord
	link                          string
	unique, independent           bool
	other                         []string
	matchingNames                 []declarationName
	directRevision, extraRevision uint64
	direct, extra                 smartContentRead
	directMethod, extraMethod     methodLines
}

func (r *smartRankedSearch) leadersFor(words []smartExtraWord) *smartLeaders {
	if r.filtered || r.eventName != "" || r.anchor.id != "" || len(words) != 2 || len(r.coverage) != 2 ||
		r.coverage[1] != "s_"+words[1].stem ||
		r.total == 0 || r.groups[smartDirect].Total != r.total {
		return nil
	}
	return declarationShape(r.phrase, words)
}

func declarationShape(phrase [][]string, words []smartExtraWord) *smartLeaders {
	if len(phrase) != 3 || len(words) != 2 || words[0].stem == "" || words[1].stem == "" || words[0].stem == words[1].stem {
		return nil
	}
	link := phrase[1][0]
	if !bslRussianStop[link] || phrase[0][0] != words[0].term || phrase[2][0] != words[1].term {
		return nil
	}
	switch link {
	case "не", "без", "нет", "и", "или", "но", "ни", "либо", "кроме":
		return nil
	}
	return &smartLeaders{action: words[0], link: link, attribute: words[1]}
}

// Return the whole last component only for the complete ordered name.
func (l *smartLeaders) last(name string) string {
	parts := SplitBSLIdentifier(name)
	if len(parts) == 3 && strings.EqualFold(parts[0], l.action.term) && strings.EqualFold(parts[1], l.link) {
		return smartTermWord(parts[2])
	}
	return ""
}

func (l *smartLeaders) sameAttribute(last string) bool {
	x := l.attribute
	return last == x.term || BSLWordStem(last) == x.stem && IsCompleteBSLWordForm(x.term, last, x.stem, false)
}

// One unscored intersection protects every direct hit, including those past
// the limit. Lookup uses full names because aliases can depend on the owner.
func (l *smartLeaders) veto(original query.Query) query.Query {
	names := []string{l.attribute.term, l.attribute.stem}
	l.collectNames()
	for _, name := range l.matchingNames {
		if l.sameAttribute(name.last) {
			names = append(names, name.spelling)
		}
	}
	return bleve.NewConjunctionQuery(original, smartAnyTerm(append(referenceTerms(names...), smartTerm(smartExactField, smartQualifiedTerm))))
}

func referenceTerms(names ...string) []query.Query {
	var terms []query.Query
	seen := make(map[[2]string]bool)
	add := func(field, value string) {
		key := [2]string{field, value}
		if !seen[key] {
			seen[key] = true
			terms = append(terms, smartTerm(field, value))
		}
	}
	protect := func(spelling string) {
		spelling = smartTermWord(spelling)
		add("content", spelling)
		member := memberName(spelling)
		add("content", member)
		add(smartTermsField, "p_"+member)
		add(smartExactField, smartNamePrefix+member)
		add(smartExactField, smartQualifiedKey(member))
		if stem := BSLWordStem(member); stem != "" {
			add(smartTermsField, "s_"+stem)
		}
	}
	pair := func(spelling string) {
		protect(spelling)
		for _, alias := range BSLSearchAliases(spelling) {
			protect(alias)
		}
	}
	for _, name := range names {
		pair(name)
	}
	return terms
}

type declarationName struct{ spelling, last string }

func memberName(spelling string) string {
	return spelling[strings.LastIndexByte(spelling, '.')+1:]
}

// Keep just the matching names while the ranked pair is being examined.
// The text check can reuse the veto's dictionary walk.
func (l *smartLeaders) collectNames() {
	for lower, spelling := range aliasSpellings {
		// Reject unrelated members on the existing folded keys before splitting.
		tail, ok := strings.CutPrefix(strings.TrimLeft(memberName(lower), "_"), l.action.term)
		if !ok || !strings.HasPrefix(strings.TrimLeft(tail, "_"), l.link) {
			continue
		}
		if last := l.last(memberName(spelling)); last != "" {
			l.matchingNames = append(l.matchingNames, declarationName{spelling, last})
		}
	}
}

// A hint in a comment or literal also counts. Use the complete name to
// resolve owner-specific aliases, then protect even unqualified uses.
func (l *smartLeaders) linkTerms(y string) (reverse []string) {
	l.other = []string{y, BSLWordStem(y)}
	for _, name := range l.matchingNames {
		last, spelling := name.last, name.spelling
		if last != y && !l.sameAttribute(last) {
			continue
		}
		for _, alias := range BSLSearchAliases(spelling) {
			member := smartTermWord(memberName(alias))
			if last == y {
				l.other = append(l.other, member)
			} else {
				reverse = append(reverse, member)
			}
		}
	}
	return reverse
}

func mentionsAny(line string, terms []string) bool {
	for _, term := range terms {
		if strings.Contains(line, term) {
			return true
		}
	}
	return false
}

func (l *smartLeaders) unrelated(lines []string) bool {
	if len(l.other) == 0 {
		return false
	}
	for _, line := range lines[l.extraMethod.start-1 : l.extraMethod.end] {
		if mentionsAny(smartTermWord(line), l.other) {
			return false
		}
	}
	return true
}

func (l *smartLeaders) declaration(layout *smartMethodIndex, line int) bool {
	if layout.incomplete {
		return false
	}
	found := false
	for _, m := range layout.methods {
		if last := l.last(m.name); last != "" && l.sameAttribute(last) {
			if found || line != 0 && m.nameLine != line || last == l.attribute.term || layout.uniqueNamedMethod(m.name).nameLine == 0 {
				return false
			}
			l.extraMethod = methodLines{m.start, m.end, m.nameLine}
			found = true
		}
	}
	return found
}

// The only written hit must be a standalone comment describing this
// method's different attribute. A substring may veto, never establish it.
func (l *smartLeaders) comment(lines []string, layout *smartMethodIndex, best smartLineChoice) bool {
	if layout.incomplete || best.matches != 1 {
		return false
	}
	row := best.line - 1
	end := layout.codeEnds[row]
	if strings.TrimSpace(lines[row][:end]) != "" || !strings.HasPrefix(lines[row][end:], "//") {
		return false
	}
	for i, m := range layout.methods {
		if best.line <= m.nameLine || best.line >= m.end || !layout.separateMethod(i) {
			continue
		}
		y := l.last(m.name)
		if stem := BSLWordStem(y); stem == "" || stem == l.attribute.stem {
			return false
		}
		actions, other := 0, false
		smartWordRanges(lines[row][end:], func(start, stop int) bool {
			word := smartTermWord(lines[row][end+start : end+stop])
			if actions > 0 && word == y {
				other = true
			}
			if word == l.action.term {
				actions++
			}
			return true
		})
		if !other {
			return false
		}
		// Ambiguity prevents removal, but does not undo the old exchange.
		var reverse []string
		if l.unique && actions == 1 && layout.uniqueNamedMethod(m.name).nameLine != 0 {
			reverse = l.linkTerms(y)
		}
		for j, line := range lines {
			if j+1 == m.nameLine {
				line = line[:m.nameByte] + " " + line[m.nameByte+len(m.name):]
				if strings.Contains(smartTermWord(m.name), l.attribute.stem) {
					return false
				}
			}
			normalized := smartTermWord(line)
			if mentionsAny(normalized, reverse) {
				l.other = nil
			}
			if strings.Contains(normalized, l.attribute.stem) {
				return false
			}
			if j != row && strings.Contains(normalized, l.action.stem) {
				return false
			}
		}
		l.directMethod = methodLines{m.start, m.end, best.line}
		return true
	}
	return false
}

// Called with idx.mu held. A first read may populate the file cache after
// ranking. A replacement in memory must have the revision selected earlier.
func (l *smartLeaders) current(idx *Index) bool {
	same := func(read smartContentRead, revision uint64) bool {
		return (read.entry.revision == revision || revision == 0 && read.entry.fromFile) && idx.smartAnchorCurrentLocked(read)
	}
	return same(l.direct, l.directRevision) && same(l.extra, l.extraRevision)
}

// RankedMethod describes the actual votes for a method in a merged result.
// A missing vector vote has zero bounds. Source is the SHA-256 of the entire
// module read by vector search, even if the vote was discarded. Only an
// unread module has a nil Source. A missing lexical vote has a zero line.
type RankedMethod struct {
	Module                          string
	StartLine, EndLine, LexicalLine int
	Source                          *[sha256.Size]byte
}

type methodLines struct{ start, end, anchor int }

type declarationExchange struct {
	hidden                        *Match
	excluded, probe               bool
	directRevision, extraRevision uint64
	directID, extraID             string
	direct, extra                 methodLines
	directSource, extraSource     [sha256.Size]byte
}

// Keep only coordinates and fixed-size digests, never the source or layout.
// The original verification window still applies to every hidden direct hit.
func (l *smartLeaders) exchange() *declarationExchange {
	pair := &declarationExchange{}
	if !l.direct.entry.fromFile || !l.extra.entry.fromFile ||
		strings.HasPrefix(l.direct.id, extKeyPrefix) || strings.HasPrefix(l.extra.id, extKeyPrefix) {
		return pair
	}
	pair.directRevision, pair.extraRevision = l.direct.entry.revision, l.extra.entry.revision
	pair.direct, pair.extra = l.directMethod, l.extraMethod
	pair.directID, pair.extraID = l.direct.id, l.extra.id
	pair.directSource = rankedSourceDigest(l.direct.entry.content)
	pair.extraSource = rankedSourceDigest(l.extra.entry.content)
	return pair
}

// Hash exactly the GetContent bytes with bounded scratch space.
func rankedSourceDigest(content string) [sha256.Size]byte {
	h := sha256.New()
	var buf [4096]byte
	for len(content) > 0 {
		n := copy(buf[:], content)
		h.Write(buf[:n])
		content = content[n:]
	}
	var result [sha256.Size]byte
	h.Sum(result[:0])
	return result
}

// ConfirmsDeclarationPair checks the two votes against this search's actual
// exchange. The caller supplies votes and source keys from the same query
// and base. A hidden direct hit never contributes a lexical vote.
func (s SearchSelection) ConfirmsDeclarationPair(direct, declaration RankedMethod) bool {
	p := s.exchange
	if p == nil || p.directID == "" || direct.Source == nil {
		return false
	}
	d := p.direct
	if p.hidden != nil {
		d.anchor = 0
	}
	if direct.Module != p.directID || direct.LexicalLine != d.anchor ||
		direct.StartLine != d.start || direct.EndLine != d.end || *direct.Source != p.directSource {
		return false
	}
	if declaration.Module != p.extraID || declaration.LexicalLine != p.extra.anchor ||
		declaration.Source != nil && *declaration.Source != p.extraSource {
		return false
	}
	return declaration.StartLine == 0 && declaration.EndLine == 0 ||
		declaration.Source != nil && declaration.StartLine == p.extra.start && declaration.EndLine == p.extra.end
}

// An explicit instruction outside a method can explain an existing hit.
// It changes only the displayed smart line, never the rank or a call vote.
func (idx *Index) adviceAnchor(c *methodCandidate, phrase [][]string, written string, words methodConcepts) error {
	layout := c.read.entry.methods
	if layout.incomplete || !strings.HasPrefix(c.read.id, "ОбщийМодуль.") {
		return nil
	}
	for i, line := range c.lines {
		note, ok := strings.CutPrefix(strings.TrimSpace(line), "//")
		if !ok {
			continue
		}
		note = smartTermWord(strings.TrimSpace(note))
		_, end := findSmartPhrase(note, phrase)
		comma := strings.LastIndexByte(note, ',')
		if end == 0 || comma < end || strings.ContainsAny(note, "?!;") {
			continue
		}
		action := strings.Fields(strings.TrimSuffix(note[comma+1:], "."))
		if len(action) > 3 && action[0] == "при" && action[len(action)-3] == "обязательно" {
			action = action[len(action)-3:]
		}
		if len(action) == 3 && action[0] == "обязательно" {
			action = action[1:]
		}
		if len(action) != 2 || action[0] != "вызовите" && action[0] != "используйте" && action[0] != "call" && action[0] != "use" {
			continue
		}
		module, name, ok := strings.Cut(action[1], ".")
		if !ok || !strings.EqualFold(c.read.id, "ОбщийМодуль."+module+".Модуль") {
			continue
		}
		allowed := true
		smartWordRanges(note, func(a, b int) bool {
			switch note[a:b] {
			case "не", "без", "нет", "либо", "или", "кроме", "not", "except", "or":
				allowed = false
			}
			return allowed
		})
		for _, m := range layout.methods {
			if m.start <= i+1 && i+1 <= m.end {
				allowed = false
			}
		}
		m := layout.uniqueNamedMethod(name)
		if !allowed || m.nameLine == 0 || m.nameLine >= m.end-1 {
			continue
		}
		hit := chooseLine(smartSourceLines(c.lines[m.nameLine:m.end-1], nil), newSmartQuery(written, false), false)
		if hit.line == 0 || hit.rank[0] == 0 || hit.rank[1] == 0 || words.text(c.lines[m.nameLine+hit.line-1]) == 0 {
			continue
		}
		idx.mu.RLock()
		id, err := idx.uniqueSmartID(idx.smartFilter(SearchParams{Category: "ОбщийМодуль"})(smartTerm(smartExactField, smartNamePrefix+name)))
		idx.mu.RUnlock()
		if err != nil {
			return err
		}
		if id == c.read.id {
			c.adviceLine, c.adviceAnchor = i+1, m.nameLine+hit.line
		}
		break
	}
	return nil
}
