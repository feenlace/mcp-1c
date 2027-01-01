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
	if q.probes != nil {
		return q.probes, false
	}
	if q.condition != nil {
		var terms []string
		switch {
		case q.unchanged:
			for _, term := range q.main {
				if smartComponent(term) {
					terms = append(terms, term)
				}
			}
		case q.reject != "":
			terms = []string{q.destination, q.main[0], q.main[3]}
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
func (b *MethodBody) transfer(m smartMethodRange, subject string, q *proseQuery) int {
	var raw []string
	args := readParameters(b.lines[m.nameLine-1], m.name, &raw)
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
	var common, firstOwner string
	var both bool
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
			if common == "" {
				common = g[2]
				firstOwner = g[5]
			} else if common == g[2] && firstOwner != g[5] {
				both = true
			}
		default:
			return 0
		}
		guard = guard[min(i+1, len(guard)):]
	}
	if !from || !to || !free {
		return 0
	}
	if len(q.probes) > 0 || len(q.retained) > 0 {
		if q.reschedule {
			// A visit changes the start of the assigned interval, not just
			// an arbitrary address. The owner is not the assigned record.
			unit, ok := strings.CutPrefix(field, key)
			if len(q.retained) == 0 || key != "начало" || !ok || unit == "" || !matchesPart(unit, raw[slices.Index(args, old)]) || !matchesPart(unit, raw[slices.Index(args, next)]) {
				return 0
			}
		}
		if len(q.probes) == 3 && !(q.reschedule && q.moveItem == "запись") && !matchesPart(q.moveItem, raw[slices.Index(args, item)]) {
			return 0
		}
		var held string
		object := q.moveItem
		if len(q.probes) == 4 {
			if !matchesPart(q.probes[0], raw[slices.Index(args, item)]) || !matchesPart(q.probes[1], raw[slices.Index(args, old)]) || !matchesPart(q.probes[1], raw[slices.Index(args, next)]) {
				return 0
			}
			object, held = q.probes[0], q.probes[3]
		}
		// In a request to keep X at the same Y, X can be the item
		// itself. Distinct properties still need a common proof.
		for i, property := range q.retained {
			if property.owner != "" && !matchesPart(property.owner, raw[slices.Index(args, item)]) {
				return 0
			}
			term := property.name
			if i == 0 && len(q.retained) > 1 && object != "" && matchesPart(term, object) {
				continue
			}
			if !smartComponent(term) || held != "" && !matchesPart(term, held) && !matchesPart(held, term) {
				return 0
			}
			held = term
		}
		// The guarded write necessarily changes the item's reference.
		// A possible conflict there vetoes even a matching shared name.
		if held != "" && (!both || common == key || !disjointQuestion(smartExtraWords(held), []string{field, key})) {
			return 0
		}
		if held != "" && !q.reschedule {
			// Outside a proven rescheduling, the shared field must name
			// the retained property itself, not just a related qualifier.
			matched := false
			for _, line := range b.lines[m.nameLine : m.end-1] {
				if !strings.Contains(line, "<>") {
					continue
				}
				words, ts := roleSpans(line)
				for i := 2; i < len(words); i++ {
					if words[i-2:i+1].is(item, ".", common) {
						matched = matchesPart(held, valueParts(line[ts[i].start:ts[i].end])[0])
						break
					}
				}
				if matched {
					break
				}
			}
			if !matched {
				return 0
			}
		}
	}
	for n := m.nameLine + 1; n < m.end; n++ {
		line := b.lines[n-1]
		if !strings.Contains(line, "-") {
			continue
		}
		row, spans := roleSpans(line)
		if row.is(next, ".", counter, "=", next, ".", counter, "-", "1", ";") {
			parts := valueParts(line[spans[2].start:spans[2].end])
			if len(parts) == 2 && matchesPart("свободный", parts[0]) && (len(q.probes) == 4 || matchesPart(subject, parts[1])) {
				return n
			}
		}
	}
	return 0
}

// Retain the object, both ends of a move and their common constraint.
func moveTerms(p []string) []string {
	if len(p) < 10 || p[1] != "переносится" || p[2] != "из" || !matchesPart(p[3], "текущий") {
		return nil
	}
	j := slices.Index(p, "в")
	if j < 5 || j+7 != len(p) || p[j+1] != "другой" && p[j+1] != "другое" && p[j+1] != "другую" || !matchesPart(p[j+2], "свободный") || !matchesPart(p[4], p[j+3]) || p[j+4] != "того" || p[j+5] != "же" || BSLWordStem(p[j+6]) == "" {
		return nil
	}
	return []string{p[0], p[j+3], p[j+2], p[j+6]}
}

func (q *proseQuery) releaseTerms(parts []string, where, link int) []string {
	p := parts[link+1:]
	j := slices.Index(p, "а")
	if j < 3 || j+4 >= len(p) || !matchesPart(p[0], "прежний") || !smartComponent(p[1]) || !matchesPart(p[j+1], "новый") || slices.Contains(p, "или") {
		return nil
	}
	release := strings.TrimSuffix(p[j-1], ",")
	if !slices.Contains([]string{"освободилось", "освободилась", "освободился"}, release) || !slices.Contains([]string{"занял", "заняла", "заняло"}, p[j+2]) {
		return nil
	}
	// Either the same named object, or a reference to the participant
	// introduced before the question. Do not lose a change of recipient.
	actor := p[len(p)-1]
	obj := strings.TrimSuffix(parts[where+2], ",")
	if obj == "его" {
		if where == 0 || !strings.EqualFold(parts[0], actor) || len(p) != j+5 || p[j+3] != "этот" {
			return nil
		}
		switch link - where {
		case 3: // The pronoun itself denotes the moved item.
			obj = actor
		case 4: // Possessive pronoun followed by the actual object.
			obj = strings.TrimSuffix(parts[where+3], ",")
		default:
			return nil
		}
	} else if link != where+3 || len(p) != j+6 || p[j+4] != "же" || !matchesPart(obj, actor) {
		return nil
	}
	// The guarded transfer can change the time, but the two destinations
	// must share the stated constraint. Do not ignore a different location.
	for i, word := range parts[:where] {
		switch word {
		case "и", "или":
			return nil
		case "в", "на":
			if word == "в" && i+2 < where && parts[i+1] == "другое" && parts[i+2] == "время" {
				q.reschedule = true
			} else if i+4 != where || parts[i+2] != "же" {
				return nil
			}
		}
	}
	q.moveItem = smartTermWord(obj)
	if !smartComponent(q.moveItem) {
		return nil
	}
	return []string{p[1], "свободный", "новый"}
}

// An overlap can be resolved by two opposite writes. Only a stated
// endpoint and an ordered pair identify which side is allowed to move.
func boundaryTerms(text, suffix string) []string {
	if !strings.Contains(text, "наложени") && !strings.Contains(text, "появлен") {
		return nil
	}
	clean := func(s string) []string {
		parts := strings.Fields(s)
		for i, w := range parts {
			w = strings.TrimSuffix(strings.TrimSuffix(w, ","), ".")
			if len(SplitBSLIdentifier(w)) != 0 {
				return nil
			}
			parts[i] = w
		}
		return plainWords(parts)
	}
	p := clean(text)
	if len(p) < 5 || !slices.Contains(p, "где") && !slices.Contains(p, "какие") {
		return nil
	}
	extra := clean(suffix)
	if suffix != "" && len(extra) == 0 {
		return nil
	}
	var subject string
	first, last := "начало", "конец"
	if j := slices.Index(p, "появление"); j >= 2 && j+2 == len(p)-1 && p[j+1] == "второй" && p[j-1] == "только" && p[j-2] == "сдвигают" {
		// The qualification can precede the question or follow it.
		context := append(slices.Clone(p[:j-2]), extra...)
		subject = p[j+2]
		overlap := slices.Index(context, "пересеклись")
		if overlap < 1 || context[overlap-1] != subject {
			return nil
		}
		k := slices.Index(context, "окончания")
		if k < 2 || context[k-2] != "оставить" || k+2 >= len(context) || context[k-1] != "время" || context[k+1] != "второй" || context[k+2] != subject {
			return nil
		}
	} else {
		if len(extra) != 0 && (len(extra) != 2 || extra[0] != "достаточно" || extra[1] != "одного") {
			return nil
		}
		i := slices.IndexFunc(p, func(w string) bool { return w == "устанавливая" || w == "устанавливают" })
		if i < 1 || i+6 >= len(p) || p[i+4] != "по" {
			return nil
		}
		if p[i+1] == "конец" && p[i+2] == "предыдущей" && p[i+5] == "началу" && p[i+6] == "следующей" {
			first, last = last, first
		} else if p[i+1] != "начало" || p[i+2] != "следующей" || p[i+5] != "концу" || p[i+6] != "предыдущей" {
			return nil
		}
		subject = p[i+3]
		tail := p[i+7:]
		if len(tail) != 0 && (len(tail) != 3 || tail[0] != "сохраняя" || tail[1] != last || tail[2] != p[i+2]) {
			return nil
		}
	}
	return []string{first, last, "предыдущая", "следующая", subject}
}

func (b *MethodBody) boundary(m smartMethodRange, terms []string) int {
	var raw []string
	args := readParameters(b.lines[m.nameLine-1], m.name, &raw)
	if len(args) != 2 {
		return 0
	}
	prev, next := valueParts(raw[0]), valueParts(raw[1])
	if len(prev) != 2 || len(next) != 2 || !strings.EqualFold(prev[1], next[1]) || !matchesPart("предыдущая", prev[0]) || !matchesPart("следующая", next[0]) {
		return 0
	}
	if !matchesPart(terms[4], prev[1]) {
		return 0
	}
	field := terms[0]
	target, source := args[1], args[0]
	key, lo, hi := "конец", "начало", "конец"
	if field == "конец" {
		target, source = source, target
		key = "начало"
	}
	op := b.operationTokens(m)
	if !op.is("если", source, ".", key, "<", "=", target, ".", lo, "или", source, ".", key, ">", "=", target, ".", hi, "тогда", "возврат", "ложь", ";", "конецесли", ";", target, ".", field, "=", source, ".", key, ";", "возврат", "истина", ";") {
		return 0
	}
	for n := m.end - 1; n > m.nameLine; n-- {
		if roleTokens(b.lines[n-1]).is(target, ".", field, "=", source, ".", key, ";") {
			return n
		}
	}
	return 0
}
