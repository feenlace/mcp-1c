package dump

import (
	"slices"
	"strings"
)

// SemanticConcepts supplies words for probing an implementation, not
// evidence of one. Only the subject of an upper bound may stand alone.
func SemanticConcepts(written string) (terms []string, limited bool) {
	q := proseWords(written, smartQuery{})
	if q == nil {
		return nil, false
	}
	return q.semanticTerms()
}

func (q *proseQuery) semanticTerms() ([]string, bool) {
	if q.condition != nil {
		var terms []string
		switch {
		case q.unchanged:
			for _, term := range q.main {
				if smartComponent(term) {
					terms = append(terms, term)
				}
			}
		case q.destination != "" && q.detail == nil:
			p := q.main
			if len(p) > 0 && p[0] == "решают" {
				p = p[1:]
			}
			if len(p) < 4 || !transferAction(p[0]) && p[0] != "отправить" && p[0] != "переводят" && p[0] != "перевести" {
				return nil, false
			}
			terms = []string{q.destination}
		default:
			return nil, false
		}
		for _, w := range q.condition {
			terms = append(terms, w.term)
		}
		return terms, false
	}
	if terms := q.operationTerms(); len(terms) > 0 && lookupAction(terms[0], true) {
		return terms, false
	}
	p := q.main
	if i := slices.IndexFunc(p, limitAction); i >= 0 && (i == 0 || p[0] == "при") {
		subject, _ := limitedSubject(p[i+1:])
		return subject, len(subject) > 0
	}
	// A shared object, released at its old location and taken at a new one.
	i := slices.Index(p, "и")
	if i < 4 || i+4 >= len(p) || slices.Contains(p[i+1:], "и") || slices.Contains(p, "или") {
		return nil, false
	}
	old, next := p[:i], p[i+1:]
	if old[0] != "освобождают" && old[0] != "освободить" || next[0] != "занимают" && next[0] != "занять" {
		return nil, false
	}
	if old[2] != "в" || next[2] != "в" || !matchesPart("старый", old[3]) || !matchesPart("новый", next[3]) {
		return nil, false
	}
	switch next[1] {
	case "его", "её", "ее", "их", old[1]:
		terms := append([]string{old[1]}, old[3:]...)
		return append(terms, next[3:]...), false
	}
	return nil, false
}

// SemanticOperation requires a complete implementation in this exact
// interval. Ordinary lexical votes and hybrid ties keep their own rules.
func (b *MethodBody) SemanticOperation(start, end int) int {
	a, _, _ := b.operation(start, end, nil, true)
	return a
}

// Prove both counter changes and the assignment to the transferred item.
// Neither the name nor the order of the parameters determines direction.
func (b *MethodBody) transfer(m smartMethodRange, subject string) int {
	args := simpleParameters(b.lines[m.nameLine-1], m.name)
	if len(args) < 3 {
		return 0
	}
	r := b.operationTokens(m)
	j := slices.Index(r, "тогда")
	if j < 2 || r[0] != "если" || len(r) < j+6 || !r[j:j+6].is("тогда", "возврат", "ложь", ";", "конецесли", ";") {
		return 0
	}
	guard := r[1:j]
	r = r[j+6:]
	var old, next, counter string
	for range 2 {
		if len(r) < 10 || !r[:10].is(r[0], ".", r[2], "=", r[0], ".", r[2], r[7], "1", ";") || !slices.Contains(args, r[0]) || counter != "" && counter != r[2] {
			return 0
		}
		counter = r[2]
		switch r[7] {
		case "+":
			old = r[0]
		case "-":
			next = r[0]
		default:
			return 0
		}
		r = r[10:]
	}
	if old == "" || next == "" || old == next || len(r) != 11 || !r.is(r[0], ".", r[2], "=", next, ".", r[6], ";", "возврат", "истина", ";") {
		return 0
	}
	item, field, key := r[0], r[2], r[6]
	if !slices.Contains(args, item) || item == old || item == next || key == counter {
		return 0
	}
	var from, to, free bool
	for len(guard) > 0 {
		i := slices.Index(guard, "или")
		if i < 0 {
			i = len(guard)
		}
		g := guard[:i]
		switch {
		case g.is(item, ".", field, "<", ">", old, ".", key):
			from = true
		case g.is(item, ".", field, "=", next, ".", key):
			to = true
		case g.is(next, ".", counter, "<", "=", "0"):
			free = true
		case len(g) == 6 && g.is(item, ".", g[2], "<", ">", g[5]) && g[2] != field && scalarLabel(g[5]):
		case len(g) == 8 && g.is(item, ".", g[2], "<", ">", g[5], ".", g[2]) && g[2] != field && (g[5] == old || g[5] == next):
		default:
			return 0
		}
		guard = guard[min(i+1, len(guard)):]
	}
	if !from || !to || !free {
		return 0
	}
	for n := m.nameLine + 1; n < m.end; n++ {
		line := b.lines[n-1]
		if !strings.Contains(line, "-") {
			continue
		}
		row, spans := roleSpans(line)
		if row.is(next, ".", counter, "=", next, ".", counter, "-", "1", ";") {
			parts := valueParts(line[spans[2].start:spans[2].end])
			if len(parts) == 2 && matchesPart("свободный", parts[0]) && matchesPart(subject, parts[1]) {
				return n
			}
		}
	}
	return 0
}
