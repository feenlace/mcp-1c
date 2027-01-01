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
	return releasedTerms(p), false
}

func releasedTerms(p []string) []string {
	// A shared object, released at its old location and taken at a new one.
	i := slices.Index(p, "и")
	if i < 4 || i+4 >= len(p) || slices.Contains(p[i+1:], "и") || slices.Contains(p, "или") {
		return nil
	}
	old, next := p[:i], p[i+1:]
	if old[0] != "освобождают" && old[0] != "освободить" || next[0] != "занимают" && next[0] != "занять" {
		return nil
	}
	if old[2] != "в" || next[2] != "в" || !matchesPart("старый", old[3]) || !matchesPart("новый", next[3]) {
		return nil
	}
	switch next[1] {
	case "его", "её", "ее", "их", old[1]:
		terms := append([]string{old[1]}, old[3:]...)
		return append(terms, next[3:]...)
	}
	return nil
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
	var source []string
	r := b.operationSource(m, &source)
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
	conditions := guard
	pickup := q.pickup
	var waiting bool
	common := make(map[string]uint8)
	for len(guard) > 0 {
		i := slices.Index(guard, "или")
		if i < 0 {
			i = len(guard)
		}
		g := guard[:i]
		offset := j - len(guard)
		switch {
		case g.is(item, ".", field, "<", ">", old, ".", key):
			from = true
		case g.is(item, ".", field, "=", next, ".", key):
			to = true
		case g.is(next, ".", counter, "<", "=", "0"):
			free = true
		case len(g) == 6 && g.is(item, ".", g[2], "<", ">", g[5]) && g[2] != field && scalarLabel(g[5]):
			if pickup && (g[2] == "состояние" || g[2] == "статус") {
				parts := valueParts(strings.Trim(source[offset+5], "\""))
				pickup = len(parts) == 2 && strings.EqualFold(parts[0], "ожидает") && strings.EqualFold(parts[1], "выдачи")
				waiting = pickup
			}
		case len(g) == 8 && g.is(item, ".", g[2], "<", ">", g[5], ".", g[2]) && g[2] != field && (g[5] == old || g[5] == next):
			if g[5] == old {
				common[g[2]] |= 1
			} else {
				common[g[2]] |= 2
			}
		default:
			return 0
		}
		guard = guard[min(i+1, len(guard)):]
	}
	if !from || !to || !free {
		return 0
	}
	if q.reschedule {
		// A visit changes the start of the assigned interval. Its owner
		// is not the assigned record.
		unit, ok := strings.CutPrefix(field, key)
		if key != "начало" || !ok || unit == "" || !matchesPart(unit, raw[slices.Index(args, old)]) || !matchesPart(unit, raw[slices.Index(args, next)]) {
			return 0
		}
	}
	if q.item != "" && !(q.reschedule && q.actor != "" && q.actor != q.item && q.item == "запись") && !matchesPart(q.item, raw[slices.Index(args, item)]) {
		return 0
	}
	if len(q.probes) == 4 && (!matchesPart(q.probes[1], raw[slices.Index(args, old)]) || !matchesPart(q.probes[1], raw[slices.Index(args, next)])) {
		return 0
	}
	for _, held := range q.retained {
		// A guarded write changes the reference even if a different
		// shared field happens to have a similar name.
		if !smartComponent(held) || !disjointQuestion(smartExtraWords(held), []string{field, key}) {
			return 0
		}
		// A one-sided field cannot be completed by a different compound
		// with the same head. An exact shared name stands on its own.
		var exact, matched, partial bool
		for i := 2; i < len(conditions); i++ {
			f := conditions[i]
			if conditions[i-2] != item || conditions[i-1] != "." || f == key || f == counter || common[f] == 0 {
				continue
			}
			parts := valueParts(source[i+1])
			direct := matchesPart(held, parts[0])
			if common[f] != 3 {
				partial = partial || direct
				continue
			}
			if direct && len(parts) == 1 {
				exact = true
				break
			}
			// A pickup location must serve the very operation awaited by
			// this record. An unrelated equality says nothing about place.
			matched = matched || direct || waiting && len(parts) == 2 &&
				strings.EqualFold(parts[0], "пункт") && strings.EqualFold(parts[1], "выдачи")
		}
		if !exact && (!matched || partial) {
			return 0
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
		if where == 0 || len(p) != j+5 || p[j+3] != "этот" {
			return nil
		}
		q.actor = smartTermWord(actor)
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
	q.item = smartTermWord(obj)
	if !smartComponent(q.item) {
		return nil
	}
	return []string{p[1], "свободный", "новый"}
}

// Keep the owner and each requested property together before stop words
// and sentence boundaries are lost. A background mention imposes no guard.
func (q *moveConstraint) moveIntro(intro []string) bool {
	for i, word := range intro {
		intro[i] = smartTermWord(strings.TrimSuffix(word, "."))
	}
	if slices.Contains(intro, "и") || slices.Contains(intro, "или") {
		return false
	}
	owner := intro[0]
	prop := func(w string) bool { return w == "в" || w == "на" || w == "у" }
	i := slices.IndexFunc(intro, func(w string) bool {
		return w == "остаться" || w == "останется" || w == "остаётся" || w == "остается" || w == "сохранить" || w == "оставить"
	})
	previous := len(q.retained)
	if i < 0 {
		// The same place can precede or follow the change of time.
		at := slices.Index(intro, "другое")
		if at < 1 || at+1 >= len(intro) || intro[at-1] != "в" || intro[at+1] != "время" {
			return q.actor == "" || q.actor == owner
		}
		start := slices.IndexFunc(intro, prop)
		switch {
		case start == at-1:
			i = at + 1
		case start > 0 && at+2 == len(intro):
			intro = intro[:at-1]
			i = start - 1
		default:
			return false
		}
		q.reschedule = true
		// A bare pronoun denotes the item itself, not the visitor.
		if q.actor != "" && q.actor != q.item && (start == 4 || start == 5) && (intro[1] == "придёт" || intro[1] == "придет") {
			q.pickup = intro[2] == "за" && (start == 4 || intro[3] == "своей") && intro[start-1] == "покупкой" ||
				intro[2] == "забрать" && (start == 4 || intro[3] == "свою") && intro[start-1] == "покупку"
		}
	}
	tail := intro[i+1:]
	if len(tail) == 0 {
		return false
	}
	// In an impersonal request the explicit object of 'leave' is
	// the item being moved, not another property of that item.
	if i == 0 || i == 1 && owner == "нужно" {
		if intro[i] != "оставить" || len(tail) < 3 || !prop(tail[1]) {
			return false
		}
		owner, tail = tail[0], tail[1:]
	}
	if q.actor != "" && q.actor != owner {
		return false
	}
	if !q.reschedule || q.actor == "" {
		if !smartComponent(owner) || q.item != "" && !matchesPart(q.item, owner) {
			return false
		}
		if q.item == "" {
			q.item = owner
		}
	}
	for len(tail) > 0 {
		prep := prop(tail[0])
		if prep {
			tail = tail[1:]
		}
		n := slices.IndexFunc(tail, prop)
		if n < 0 {
			n = len(tail)
		}
		group := tail[:n]
		tail = tail[n:]
		if len(group) < 1 {
			return false
		}
		switch group[0] {
		case "свой", "свою", "своё", "свое", "свои", "своём", "своем", "своей", "своего", "своих":
			group = group[1:]
			if len(group) > 0 && group[0] == "же" {
				group = group[1:]
			}
		case "том", "этом", "тот", "этот", "то", "это", "того", "этого", "той", "этой", "ту", "эту":
			if len(group) < 2 || group[1] != "же" {
				return false
			}
			group = group[2:]
		default:
			if prep && !matchesPart(group[0], "прежний") {
				return false
			}
		}
		if len(group) > 1 && matchesPart(group[0], "прежний") {
			group = group[1:]
		}
		if len(group) != 1 || !smartComponent(group[0]) {
			return false
		}
		q.pickup = q.pickup && prep && matchesPart(group[0], "магазин")
		q.retained = append(q.retained, group[0])
	}
	// A directed move already carries the property from the question.
	return !q.reschedule || len(q.retained) == previous+1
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
