package dump

import (
	"context"
	"math/bits"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"
	"github.com/blevesearch/bleve/v2/search/query"
)

// A possible fleeting vowel in the genitive plural is only a way to find
// candidates. It never establishes an inflection of a free-standing word.
func shortPlural(word string) string {
	stem, ok := strings.CutSuffix(word, "ок")
	last, _ := utf8.DecodeLastRuneInString(stem)
	if !ok || utf8.RuneCountInString(stem) < 3 || !strings.ContainsRune("бвгджзклмнпрстфхцчшщ", last) {
		return ""
	}
	return stem + "к"
}

func (idx *Index) pluralCandidates(words methodConcepts, r *smartRankedSearch, order search.SortOrder) ([]*methodCandidate, error) {
	if len(words) < 2 || len(r.coverage) != len(words) || r.alternative {
		return nil, nil
	}
	var probes []query.Query
	for i, w := range words {
		base := shortPlural(w.term)
		if base == "" {
			continue
		}
		var other []query.Query
		for j, term := range r.coverage {
			if i != j {
				other = append(other, smartTerm(smartTermsField, term))
				// The Russian stemmer also treats the ending -ала as a verb.
				if stem, ok := strings.CutSuffix(words[j].term, "ала"); ok && stem != "" {
					other = append(other, smartTerm(smartTermsField, "p_"+stem+"алу"))
				}
			}
		}
		probes = append(probes, bleve.NewConjunctionQuery(smartTerm(smartTermsField, "s_"+base), smartAnyTerm(other)))
	}
	if len(probes) == 0 {
		return nil, nil
	}
	hits, err := idx.searchSmartRequest(idx.smartFilter(SearchParams{})(smartAnyTerm(probes)), 2, order)
	if err != nil || hits.Total > 2 {
		return nil, err
	}
	var list []*methodCandidate
	for _, hit := range hits.Hits {
		list = append(list, &methodCandidate{hit: hit, class: smartSupplemental, joint: true, tentative: true, plural: true})
	}
	idx.methodRevisions(list)
	return list, nil
}

// Require both inputs in a single returned value, without replacement,
// arbitrary wrappers, or an inferred use from the parameter list alone.
func returnedParameters(lines []string, m smartMethodRange) []string {
	args := simpleParameters(lines[m.nameLine-1], m.name)
	if len(args) == 0 || len(args) > 2 {
		return nil
	}
	local := ""
	var quoted bool
	var scratch []methodToken
	var used []string
	for _, line := range lines[m.nameLine : m.end-1] {
		ts, _, ok := methodTokens(line, &quoted, scratch)
		if !ok || quoted {
			return nil
		}
		scratch = ts[:0]
		if len(ts) == 0 {
			continue
		}
		if len(used) != 0 || len(ts) < 3 || ts[len(ts)-1].word != ";" {
			return nil
		}
		head := smartTermWord(ts[0].word)
		if head != "возврат" && head != "return" {
			if local != "" || len(ts) != 4 || !ts[0].identifier || ts[1].word != "=" || ts[2].word != "" || slices.Contains(args, head) {
				return nil
			}
			local = head
			continue
		}
		for rest := ts[1 : len(ts)-1]; len(rest) > 0; {
			arg := smartTermWord(rest[0].word)
			switch {
			case len(rest) >= 4 && (arg == "строка" || arg == "string") && rest[1].word == "(" && rest[2].identifier && rest[3].word == ")":
				arg = smartTermWord(rest[2].word)
				rest = rest[4:]
			case arg == "" || local != "" && arg == local:
				rest = rest[1:]
			case rest[0].identifier:
				rest = rest[1:]
			default:
				return nil
			}
			if arg != "" && arg != local {
				if !slices.Contains(args, arg) || slices.Contains(used, arg) {
					return nil
				}
				used = append(used, arg)
			}
			if len(rest) > 0 {
				if len(rest) < 2 || rest[0].word != "+" {
					return nil
				}
				rest = rest[1:]
			}
		}
	}
	if len(used) != len(args) {
		return nil
	}
	return used
}

func (words methodConcepts) pluralSupport(lines []string, m smartMethodRange) bool {
	parts := SplitBSLIdentifier(m.name)
	if len(parts) < 2 {
		return false
	}
	for i, w := range words {
		base := shortPlural(w.term)
		if base == "" {
			continue
		}
		for j, part := range parts {
			suffix, ok := strings.CutPrefix(smartTermWord(part), base)
			if !ok || !slices.Contains([]string{"а", "у", "и", "е", "ой", "ою"}, suffix) {
				continue
			}
			for k, other := range parts {
				if k == j {
					continue
				}
				found := words.token(other)&^(uint64(1)<<i) != 0
				if stem, ok := strings.CutSuffix(smartTermWord(other), "алу"); ok && stem != "" {
					found = found || slices.ContainsFunc(words, func(w smartExtraWord) bool { return w.term == stem+"ала" })
				}
				if found {
					return len(returnedParameters(lines, m)) == 2
				}
			}
		}
	}
	return false
}

func alternateName(written string, lines []string, m smartMethodRange) bool {
	a, b := SplitBSLIdentifier(written), SplitBSLIdentifier(m.name)
	if len(a) < 3 || len(a) != len(b) || !slices.EqualFunc(a[:len(a)-1], b[:len(b)-1], strings.EqualFold) {
		return false
	}
	last := smartTermWord(a[len(a)-1])
	wanted := methodConcepts{{term: last, stem: BSLWordStem(last)}}
	if wanted.text(strings.Join(lines, "\n")) != 0 {
		return false
	}
	args := returnedParameters(lines, m)
	// A pair of arbitrary arguments does not identify a different role.
	// Only conventional opposing bounds, actually joined in this order,
	// support a range. A short requested stem may have no stem of its own.
	if wanted[0].stem != "" && slices.Contains(args, wanted[0].stem) {
		return false
	}
	if len(args) == 2 {
		switch [2]string{args[0], args[1]} {
		case [2]string{"от", "до"}, [2]string{"начало", "конец"}, [2]string{"минимум", "максимум"}, [2]string{"from", "to"}, [2]string{"start", "end"}, [2]string{"min", "max"}:
			return true
		}
	}
	part := smartTermWord(b[len(b)-1])
	return len(args) == 1 && (args[0] == part || BSLWordStem(part) != "" && BSLWordStem(args[0]) == BSLWordStem(part))
}

func compositeName(s string) bool {
	return validMethodName(s) && strings.IndexFunc(s, func(r rune) bool { return !identifierRune(r) }) < 0 && len(SplitBSLIdentifier(s)) >= 2
}

// AnalyzeMethods shares the parsed module with a batch of removal checks.
// Keep only the evidence after releasing the caller's live source window.
func AnalyzeMethods(ctx context.Context, written string, lines []string) ([]MethodEvidence, *MethodBody) {
	words := methodConcepts(smartExtraWords(written))
	fullName := compositeName(written)
	natural := naturalMethods(written, words)
	literal := ""
	if len(written) > 2 && (written[0] == '"' || written[0] == '`') && written[len(written)-1] == written[0] {
		term := written[1 : len(written)-1]
		if smartComponent(smartTermWord(term)) {
			literal = smartTermWord(term)
			if written[0] == '`' {
				literal = smartTermWord(written)
			}
		}
	}
	value := requestedValue(written)
	decl := declarationRequest(strings.Fields(written))
	if ctx.Err() != nil {
		return nil, nil
	}
	if !fullName && !natural && literal == "" && value == nil && decl == "" {
		_, criteria := selectionCriteria(written)
		if criteria == nil {
			return nil, nil
		}
		body, _ := parseMethodBody(ctx, written, lines)
		if body == nil {
			return nil, nil
		}
		var evidence []MethodEvidence
		var counts map[string]int
		for i, m := range body.layout.methods {
			if anchor, complete := criteria.selectedRow(body.lines, m); anchor > 0 && body.layout.uniqueQuestionMethod(i, &counts) {
				evidence = append(evidence, MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Anchor: anchor, Strength: 2, Concepts: len(criteria), Confirmed: true, generic: &MethodEvidence{}})
				if complete && len(body.layout.methods) == 2 {
					other := body.layout.methods[1-i]
					if criteria.independentUpdate(body, m, other) {
						body.rowTarget = m.name
						evidence = append(evidence, MethodEvidence{Name: other.name, StartLine: other.start, EndLine: other.end, Weak: true, generic: &MethodEvidence{}})
					}
				}
			}
		}
		if len(evidence) == 0 {
			return nil, nil
		}
		return evidence, body
	}
	body, single := parseMethodBody(ctx, written, lines)
	if body == nil {
		return nil, nil
	}
	layout, lines := body.layout, body.lines
	list := assessMethods(words, lines, layout, nil)
	phrase, _ := smartPositionQueries(written)
	var lookup *lookupRequest
	if natural && !layout.incomplete {
		lookup = requestedLookup(questionWords(strings.Fields(written)))
	}
	// assessMethods emits only separate, unique methods in source order.
	next := 0
	for _, m := range layout.methods {
		if next == len(list) {
			break
		}
		e := &list[next]
		if m.start != e.StartLine || m.end != e.EndLine || m.name != e.Name {
			continue
		}
		next++
		if literal != "" {
			*e = MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end}
			var quoted bool
			for n := m.nameLine + 1; n < m.end; n++ {
				tokens, _, ok := methodTokens(lines[n-1], &quoted, nil)
				if !ok || quoted {
					break
				}
				for _, tok := range tokens {
					if tok.word == "" && standsApart(smartTermWord(lines[n-1][tok.start:tok.end]), spelled{text: literal}) {
						e.Anchor, e.Confirmed, e.Concepts, e.Strength = n, true, 1, 2
						break
					}
				}
				if e.Confirmed {
					break
				}
			}
		} else if fullName {
			e.Strength, e.Weak = 0, false
			if strings.EqualFold(written, e.Name) {
				e.Strength, e.Anchor, e.Confirmed = 3, m.nameLine, true
			} else {
				e.Weak = alternateName(written, lines, m)
			}
		} else if comparison := words.comparisonMethod(lines, m); comparison.Anchor != 0 {
			*e = comparison
		} else if words.pluralSupport(lines, m) {
			e.Confirmed, e.Strength, e.Anchor, e.Concepts = true, 2, m.nameLine, 2
		} else if anchor, core := words.calculation(lines, m); anchor != 0 {
			e.Confirmed, e.Strength, e.Anchor, e.Concepts = true, 2, anchor, bits.OnesCount64(core)
		} else if e.Strength > 0 && e.Concepts == len(words) && (bits.OnesCount64(words.token(m.name)) >= 2 || words.returnedSubject(lines, m)) {
			e.Confirmed = true
		} else if len(phrase) >= 2 {
			for n := m.nameLine + 1; n < m.end; n++ {
				if start, _ := findSmartPhrase(smartCodeLine(lines[n-1]), phrase); start >= 0 {
					e.Confirmed, e.Weak, e.Anchor, e.Concepts = true, false, n, len(words)
					break
				}
			}
		}
		if e.Weak || e.Confirmed {
			e.DeclarationOnly = body.declarationOnly(e.Name)
		}
		// The ordinary pass and the explicit request share the same body.
		// Keep the entire prior assessment until both channels agree.
		role := single
		if body.fieldProof != nil && m.name == body.fieldProof.Name {
			role = body.fieldProof.MethodEvidence
		}
		if len(layout.methods) > 1 && (value != nil || lookup != nil || decl != "") {
			role, _ = questionRole(lines, m, lookup, value, decl)
		}
		if !natural && (value != nil || decl != "") {
			*e = MethodEvidence{}
			if role.Name == "" {
				role = MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end}
			}
		}
		if role.Name != "" {
			prior := *e
			role.generic = &prior
			*e = role
		}
	}
	return list, body
}

// An equality must be the value returned, not a condition, a log entry
// or a discarded assignment. Only one straight-line temporary is proven.
func (words methodConcepts) returnedComparison(lines []string, m smartMethodRange) (int, bool) {
	if len(words) != 2 {
		return 0, false
	}
	args := simpleParameters(lines[m.nameLine-1], m.name)
	if len(args) != 2 {
		return 0, false
	}
	action := 0
	var local string
	var value, ret []methodToken
	var str bool
	for n := m.nameLine + 1; n < m.end; n++ {
		line := lines[n-1]
		ts, end, ok := methodTokens(line, &str, nil)
		if !ok || str {
			return 0, false
		}
		if end < len(line) && words.text(line[end:])&1 != 0 && action == 0 {
			action = n
		}
		if len(ts) == 0 {
			continue
		}
		if ret != nil || len(ts) < 3 || ts[len(ts)-1].word != ";" {
			return 0, false
		}
		for i, t := range ts {
			if t.identifier {
				if i > 0 && ts[i-1].word == "." {
					// Field components require the spelling before keyword folding.
					ts[i].word = line[t.start:t.end]
				} else {
					ts[i].word = smartTermWord(t.word)
				}
			}
		}
		if strings.EqualFold(ts[0].word, "возврат") || strings.EqualFold(ts[0].word, "return") {
			ret = ts[1 : len(ts)-1]
		} else if local == "" && ts[0].identifier && ts[1].word == "=" && !slices.Contains(args, ts[0].word) {
			local, value = ts[0].word, ts[2:len(ts)-1]
		} else {
			return 0, false
		}
	}
	if action == 0 && words.token(m.name)&1 != 0 {
		action = m.nameLine
	}
	if action == 0 || len(ret) == 0 {
		return 0, false
	}
	if local != "" {
		used := -1
		for i, t := range ret {
			if t.word == local {
				if used >= 0 || i > 0 && ret[i-1].word == "." {
					return 0, false
				}
				used = i
			}
		}
		if used < 0 || len(ret) != 1 && len(value) != 3 {
			return 0, false
		}
		ret = slices.Replace(ret, used, used+1, value...)
	}
	if len(ret) != 7 || ret[1].word != "." || !ret[2].identifier || ret[3].word != "=" || ret[5].word != "." || !strings.EqualFold(ret[2].word, ret[6].word) ||
		ret[0].word == ret[4].word || !slices.Contains(args, ret[0].word) || !slices.Contains(args, ret[4].word) {
		return 0, false
	}
	if words.token(m.name) == 3 {
		action = m.nameLine
	}
	return action, (words.token(ret[2].word)|words.token(ret[6].word))&2 != 0
}

// A returned argument can attest a bare stem of the final name component.
// A formal argument without a use in the result cannot.
func (words methodConcepts) returnedSubject(lines []string, m smartMethodRange) bool {
	if len(words) != 2 || words.token(m.name)&1 == 0 {
		return false
	}
	parts := SplitBSLIdentifier(m.name)
	if len(parts) < 2 || words[1].stem == "" || BSLWordStem(smartTermWord(parts[len(parts)-1])) != words[1].stem {
		return false
	}
	args := returnedParameters(lines, m)
	return len(args) == 1 && args[0] == words[1].term
}

// Prove a two-statement calculation, including a partial question. The
// named intermediate must be consumed with a field of the same input.
func (words methodConcepts) calculation(lines []string, m smartMethodRange) (int, uint64) {
	if len(words) < 3 {
		return 0, 0
	}
	params := simpleParameters(lines[m.nameLine-1], m.name)
	if len(params) != 1 {
		return 0, 0
	}
	var local string
	var mask uint64
	var result int
	var str bool
	var scratch []methodToken
	for n := m.nameLine + 1; n < m.end; n++ {
		ts, _, ok := methodTokens(lines[n-1], &str, scratch)
		if !ok || str {
			return 0, 0
		}
		scratch = ts[:0]
		if len(ts) == 0 {
			continue
		}
		if result != 0 || len(ts) < 7 || ts[len(ts)-1].word != ";" {
			return 0, 0
		}
		expr := ts[1 : len(ts)-1]
		if local == "" {
			if !ts[0].identifier || ts[1].word != "=" || smartTermWord(ts[0].word) == params[0] {
				return 0, 0
			}
			local = smartTermWord(ts[0].word)
			mask = words.token(lines[n-1][ts[0].start:ts[0].end])
			if bits.OnesCount64(mask) < 2 {
				return 0, 0
			}
			expr = expr[1:]
		} else {
			if !strings.EqualFold(ts[0].word, "возврат") && !strings.EqualFold(ts[0].word, "return") {
				return 0, 0
			}
			result = n
		}
		// Strip one standard numeric conversion or bound.
		if len(expr) > 3 && expr[1].word == "(" && expr[len(expr)-1].word == ")" {
			switch smartTermWord(expr[0].word) {
			case "цел", "int":
				expr = expr[2 : len(expr)-1]
			case "макс", "мин", "max", "min":
				if len(expr) < 6 || expr[2].word != "0" || expr[3].word != "," {
					return 0, 0
				}
				expr = expr[4 : len(expr)-1]
			default:
				return 0, 0
			}
		}
		if result == 0 {
			if len(expr) != 7 || smartTermWord(expr[0].word) != params[0] || expr[1].word != "." || !expr[2].identifier {
				return 0, 0
			}
			expr = expr[3:]
		} else {
			if len(expr) != 5 || smartTermWord(expr[0].word) != local {
				return 0, 0
			}
			expr = expr[1:]
		}
		if !slices.Contains([]string{"+", "-", "*", "/"}, expr[0].word) || smartTermWord(expr[1].word) != params[0] || expr[2].word != "." || !expr[3].identifier {
			return 0, 0
		}
		if result != 0 {
			data := words.token(lines[n-1][expr[3].start:expr[3].end])
			if data&^mask == 0 {
				return 0, 0
			}
			mask |= data
		}
	}
	return result, mask
}
