package dump

import (
	"strings"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search/query"
)

// The two leaders are the first hits in the original scored groups, before
// any unavailable modules are removed. A missing leader has no substitute.
type smartLeaders struct {
	action, attribute             smartExtraWord
	link                          string
	directRevision, extraRevision uint64
	direct, extra                 smartContentRead
}

func (r *smartRankedSearch) leadersFor(words []smartExtraWord) *smartLeaders {
	if r.filtered || r.eventName != "" || r.anchor.id != "" || len(r.phrase) != 3 || len(words) != 2 || len(r.coverage) != 2 ||
		r.coverage[1] != "s_"+words[1].stem || words[0].stem == "" || words[0].stem == words[1].stem ||
		r.total == 0 || r.groups[smartDirect].Total != r.total {
		return nil
	}
	link := r.phrase[1][0]
	if !bslRussianStop[link] || r.phrase[0][0] != words[0].term || r.phrase[2][0] != words[1].term {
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
		member := spelling[strings.LastIndexByte(spelling, '.')+1:]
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
	add(smartExactField, smartQualifiedTerm)
	pair(l.attribute.term)
	pair(l.attribute.stem)
	for lower, spelling := range aliasSpellings {
		// Reject unrelated members on the existing folded keys before splitting.
		tail, ok := strings.CutPrefix(strings.TrimLeft(lower[strings.LastIndexByte(lower, '.')+1:], "_"), l.action.term)
		if !ok || !strings.HasPrefix(strings.TrimLeft(tail, "_"), l.link) {
			continue
		}
		member := spelling[strings.LastIndexByte(spelling, '.')+1:]
		if last := l.last(member); last != "" && l.sameAttribute(last) {
			pair(spelling)
		}
	}
	return bleve.NewConjunctionQuery(original, smartAnyTerm(terms))
}

func (l *smartLeaders) declaration(layout *smartMethodIndex, line int) bool {
	if layout.incomplete {
		return false
	}
	found := false
	for _, m := range layout.methods {
		if last := l.last(m.name); last != "" && l.sameAttribute(last) {
			if found || m.nameLine != line || last == l.attribute.term || layout.uniqueNamedMethod(m.name).nameLine == 0 {
				return false
			}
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
		action, other := false, false
		smartWordRanges(lines[row][end:], func(start, stop int) bool {
			word := smartTermWord(lines[row][end+start : end+stop])
			if action && word == y {
				other = true
			}
			if word == l.action.term {
				action = true
			}
			return true
		})
		if !other {
			return false
		}
		for j, line := range lines {
			if j+1 == m.nameLine {
				line = line[:m.nameByte] + " " + line[m.nameByte+len(m.name):]
				if strings.Contains(smartTermWord(m.name), l.attribute.stem) {
					return false
				}
			}
			normalized := smartTermWord(line)
			if strings.Contains(normalized, l.attribute.stem) {
				return false
			}
			if j != row && strings.Contains(normalized, l.action.stem) {
				return false
			}
		}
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
