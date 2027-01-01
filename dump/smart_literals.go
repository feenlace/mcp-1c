package dump

import (
	"strings"

	"github.com/blevesearch/bleve/v2/search"
	"github.com/blevesearch/bleve/v2/search/query"
)

// A comparison involving the label returns a boolean. Only a plain
// concatenation with values or simple conversions preserves the label.
func labelSuffix(t []methodToken) bool {
	for len(t) != 0 {
		if len(t) < 2 || t[0].word != "+" || !t[1].identifier && t[1].word != "" {
			return false
		}
		if len(t) >= 5 && t[1].identifier && t[2].word == "(" && t[3].identifier && t[4].word == ")" {
			t = t[5:]
		} else {
			t = t[2:]
		}
	}
	return true
}

// Match the label that the function actually returns. A log message,
// argument or unrelated assignment does not establish a competing value.
func returnedLabel(lines []string, m smartMethodRange) (line, start, end int) {
	var scratch []methodToken
	var inString bool
	var local string
	header, _, ok := methodTokens(lines[m.nameLine-1], &inString, nil)
	if !ok || inString || len(header) == 0 || header[0].word != "функция" && header[0].word != "function" {
		return 0, 0, 0
	}
	for n := m.nameLine + 1; n < m.end; n++ {
		tokens, _, ok := methodTokens(lines[n-1], &inString, scratch)
		if !ok || inString {
			return 0, 0, 0
		}
		scratch = tokens[:0]
		if len(tokens) == 0 {
			continue
		}
		if len(tokens) < 3 || tokens[len(tokens)-1].word != ";" {
			return 0, 0, 0
		}
		head := smartTermWord(tokens[0].word)
		if head == "возврат" || head == "return" {
			if !labelSuffix(tokens[2 : len(tokens)-1]) {
				return 0, 0, 0
			}
			if local != "" && strings.EqualFold(tokens[1].word, local) {
				return line, start, end
			}
			if local == "" && tokens[1].word == "" {
				return n, tokens[1].start, tokens[1].end
			}
			return 0, 0, 0
		}
		if local != "" || len(tokens) != 4 || !tokens[0].identifier || tokens[1].word != "=" || tokens[2].word != "" {
			return 0, 0, 0
		}
		local = head
		line, start, end = n, tokens[2].start, tokens[2].end
	}
	return 0, 0, 0
}

// Only the first word may differ. Require a complete, unambiguous label,
// and no further evidence anywhere in a module proposed for removal.
func (words methodConcepts) literalEvidence(lines []string, layout *smartMethodIndex, coverage []string) MethodEvidence {
	if layout.incomplete || len(words) != 2 || len(BSLSearchAliases(words[0].term)) != 0 || len(BSLSearchAliases(words[1].term)) != 0 {
		return MethodEvidence{}
	}
	for _, m := range layout.methods {
		n, start, end := returnedLabel(lines, m)
		if n == 0 {
			continue
		}
		row := lines[n-1]
		parts := strings.Fields(row[start+1 : end-1])
		if len(parts) != 2 || smartTermWord(parts[1]) != words[1].term || !smartComponent(smartTermWord(parts[0])) {
			continue
		}
		if layout.uniqueNamedMethod(m.name).nameLine == 0 {
			return MethodEvidence{}
		}
		e := MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Anchor: n, Concepts: 2, Strength: 2}
		if smartTermWord(parts[0]) == words[0].term {
			return e
		}
		// Remove only the shared word. Keep the original spelling for
		// component boundaries and the query's attested forms for inflections.
		primary := newSmartLineSelector(words, nil)
		forms := newSmartLineSelector(words, coverage)
		var scratch [8]int
		for i, s := range lines {
			if i+1 == n {
				s = row[:start] + " " + parts[0] + " " + row[end:]
			}
			// A qualified hint can protect a result without being a search hit.
			s = strings.ReplaceAll(s, ".", " ")
			var veto bool
			smartWordRanges(s, func(start, end int) bool {
				raw := s[start:end]
				veto = words.token(raw) != 0 || len(primary.wordPositions[smartTermWord(raw)]) != 0 ||
					len(coverage) != 0 && len(forms.matchToken(raw, scratch[:0])) != 0
				return !veto
			})
			if veto {
				return MethodEvidence{}
			}
		}
		e.Strength, e.Concepts, e.Weak = 0, 1, true
		return e
	}
	return MethodEvidence{}
}

// The index intentionally includes declarations in the reference probe.
// Exempt an external file only when the declaration is its sole occurrence.
func declarationOnly(c *methodCandidate, name string) bool {
	return soleDeclaration(c, name, false)
}

func declarationTerm(word string) string {
	if stem := BSLWordStem(word); stem != "" {
		if !strings.HasPrefix(word, stem) {
			return ""
		}
		return stem
	}
	return word
}

// AnalyzeMethods has already established a unique declaration. Its full
// name is an identifier token, so no other occurrence can overlap it.
// If the first occurrence is elsewhere, the suffix still contains the
// declaration. Keep comments, strings and the rest of the header intact.
func (body *MethodBody) declarationOnly(name string) bool {
	if len(BSLSearchAliases(name)) != 0 {
		return false
	}
	word := smartTermWord(name)
	term := declarationTerm(word)
	if term == "" {
		return false
	}
	before, after, found := strings.Cut(body.lower, word)
	return found && (term == word || !strings.Contains(before, term)) && !strings.Contains(after, term)
}

func soleDeclaration(c *methodCandidate, name string, checkAliases bool) bool {
	layout := c.read.entry.methods
	m := layout.uniqueNamedMethod(name)
	if layout.incomplete || m.nameLine == 0 {
		return false
	}
	for _, alias := range BSLSearchAliases(name) {
		if !checkAliases {
			return false
		}
		term := declarationTerm(smartTermWord(memberName(alias)))
		if term == "" || strings.Contains(smartTermWord(c.read.entry.content), term) {
			return false
		}
	}
	term := declarationTerm(smartTermWord(name))
	if term == "" {
		return false
	}
	for i, s := range c.lines {
		if i+1 == m.nameLine {
			s = s[:m.nameByte] + " " + s[m.nameByte+len(m.name):]
		}
		if strings.Contains(smartTermWord(s), term) {
			return false
		}
	}
	return true
}

func (idx *Index) checkedReferences(w *methodWindow, weak []*methodCandidate, sel *SearchSelection, owner string) error {
	tests := make([]*evidenceQuery, len(weak))
	var clauses []query.Query
	for i, c := range weak {
		if !c.drop {
			continue
		}
		excluded := []string{c.read.id}
		if owner != "" {
			excluded = append(excluded, owner)
		}
		tests[i] = referenceExcept(c.evidence.Name, excluded)
		clauses = append(clauses, tests[i])
	}
	if len(clauses) == 0 {
		return nil
	}
	// A malformed qualified reference cannot be disambiguated by a declaration.
	unknown := &evidenceQuery{Query: smartTerm(smartExactField, smartQualifiedTerm)}
	clauses = append(clauses, unknown)
	idx.mu.RLock()
	refs, err := idx.searchSmartRequest(smartAnyTerm(clauses), methodProbeLimit-len(w.checks), search.SortOrder{&search.SortDocID{}})
	idx.mu.RUnlock()
	if err != nil {
		return err
	}
	for i, c := range weak {
		if !c.drop || !tests[i].matched.Load() {
			continue
		}
		c.drop = false
		if unknown.matched.Load() || len(refs.Hits) == 0 || len(refs.Hits) != int(refs.Total) {
			continue
		}
		all := true
		for _, hit := range refs.Hits {
			other := w.checks[hit.ID]
			if other == nil {
				other = &methodCandidate{}
				w.checks[hit.ID] = other
				read, ok := idx.readContentAt(hit.ID, w.paths)
				if !ok {
					all = false
					break
				}
				if read.notice != sel.notice {
					return ErrDumpSourceChanged
				}
				if !read.entry.fromFile {
					all = false
					break
				}
				text := stripBOM(read.entry.content)
				lines := splitLines(text)
				read.entry.methods = idx.scanSmartMethods(text, len(lines), read)
				other.read, other.lines = read, lines
			}
			if other.read.id == "" || other.hit != nil || !soleDeclaration(other, c.evidence.Name, owner != "") {
				all = false
				break
			}
		}
		c.drop = all
	}
	return nil
}
