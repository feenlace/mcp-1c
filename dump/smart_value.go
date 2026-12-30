package dump

import (
	"slices"
	"strings"
)

// For a construction, owner supplies the value and parts names the input
// fields. For a write, parts names the requested destinations, if any.
type valueRequest struct {
	value, owner, qualifier string
	parts                   []string
}

func requestedValue(written string) *valueRequest {
	p := requestWords(strings.Fields(written), true)
	if len(p) < 3 {
		return nil
	}
	switch p[0] {
	case "где", "найди", "покажи":
		p = p[1:]
	case "какие":
		if p[1] != "методы" {
			return nil
		}
		p = p[2:]
	default:
		return nil
	}
	if len(p) > 2 && p[0] == "в" && p[1] == "коде" {
		p = p[2:]
	} else if len(p) > 1 && p[0] == "реализовано" {
		p = p[1:]
	}
	return valueOperation(p)
}

func valueOperation(p []string) *valueRequest {
	if len(p) < 2 {
		return nil
	}
	var r valueRequest
	switch p[0] {
	case "формирование", "формируют", "формируется", "сформировать":
		if len(p) != 3 && !(len(p) == 7 && p[3] == "из" && p[5] == "и") {
			return nil
		}
		r.value, r.owner = p[1], p[2]
		if len(p) > 3 {
			r.parts = []string{p[4], p[6]}
		}
	case "из":
		if len(p) != 7 || p[1] != "данных" || !slices.Equal(p[3:6], []string{"формируют", "и", "возвращают"}) {
			return nil
		}
		r.value, r.owner = p[6], p[2]
	case "сохраняют", "сохранение", "сохранить", "записывают", "запись":
		r.value = p[1]
		if len(p) != 2 {
			if len(p) < 4 || p[2] != "в" {
				return nil
			}
			switch {
			case len(p) == 4:
				r.parts = p[3:]
			case len(p) == 5 && strings.HasSuffix(p[3], "ную") && smartComponent(strings.TrimSuffix(p[3], "ную")):
				r.qualifier = strings.TrimSuffix(p[3], "ную")
				r.parts = p[4:]
			case len(p) == 6 && p[4] == "или":
				r.parts = []string{p[3], p[5]}
			default:
				return nil
			}
		}
	default:
		return nil
	}
	if !smartComponent(r.value) || r.owner != "" && !smartComponent(r.owner) || slices.ContainsFunc(r.parts, func(s string) bool { return !smartComponent(s) }) {
		return nil
	}
	return &r
}

func matchesPart(term, raw string) bool {
	parts := valueParts(raw)
	stem := BSLWordStem(term)
	for _, p := range parts {
		word := smartTermWord(p)
		if term == word || stem == word || stem != "" && stem == BSLWordStem(word) && IsCompleteBSLWordForm(term, word, stem, false) {
			return true
		}
	}
	return false
}

func valueParts(raw string) []string {
	if parts := SplitBSLIdentifier(raw); len(parts) > 0 {
		return parts
	}
	return []string{raw}
}

func (q valueRequest) destination(name, raw string, direct bool) bool {
	if len(q.parts) == 0 {
		return true
	}
	parts := valueParts(raw)
	head := smartTermWord(parts[0])
	// A named address passed to Write and a record saved in its own
	// right have distinct heads. The qualifier must also be attested
	// by the method, not just a trailing component of some other object.
	byName := func(term string) bool {
		return len(parts) == 2 && (direct && head == "имя" || !direct && head == "запись") &&
			smartTermWord(parts[1]) == term+"а" && matchesPart(term, name)
	}
	if q.qualifier != "" {
		return matchesPart(q.parts[0], head) && byName(q.qualifier)
	}
	return slices.ContainsFunc(q.parts, func(term string) bool { return matchesPart(term, head) || byName(term) })
}

func (q valueRequest) evidence(lines []string, m smartMethodRange, link *questionLink) MethodEvidence {
	if m.start != m.nameLine || m.end <= m.nameLine {
		return MethodEvidence{}
	}
	var rows []roleLine
	var at []int
	var result string
	for n := m.nameLine + 1; n < m.end; n++ {
		line := strings.TrimSpace(lines[n-1])
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if len(rows) == 0 && !strings.ContainsAny(line, "=(") {
			return MethodEvidence{}
		}
		if q.owner != "" && len(rows) == 2 {
			// Keep component boundaries of the assignment target before folding.
			result, _, _ = strings.Cut(line, "=")
		}
		row := roleTokens(line)
		if len(row) < 3 || row[len(row)-1] != ";" {
			return MethodEvidence{}
		}
		rows = append(rows, row)
		at = append(at, n)
		if len(rows) > 4 {
			return MethodEvidence{}
		}
	}
	header := lines[m.nameLine-1]
	var raw []string
	args := readParameters(header, m.name, &raw)
	var anchor int
	if q.owner != "" {
		if len(args) != 1 || !strings.EqualFold(strings.Fields(header)[0], "функция") || !matchesPart(q.owner, raw[0]) || !q.composes(args[0], rows, strings.TrimSpace(result)) {
			return MethodEvidence{}
		}
		anchor = at[len(rows)-2]
	} else {
		if len(args) != 2 || !strings.EqualFold(strings.Fields(header)[0], "процедура") || !matchesPart(q.value, valueParts(raw[0])[0]) || !writesValue(args[0], args[1], rows) {
			return MethodEvidence{}
		}
		anchor = at[len(rows)-1]
		direct := len(rows) == 1
		requested := q.destination(m.name, raw[1], direct)
		if requested && !direct {
			*link = q.writeLink(lines, m, args[0], direct)
		}
		if !requested {
			var alternative questionLink
			if direct {
				alternative = q.writeLink(lines, m, args[0], direct)
			}
			if q.otherDestination(lines, m, raw[1], direct, alternative) {
				*link = alternative
				return MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Weak: true, Anchor: anchor}
			}
			return MethodEvidence{}
		}
	}
	return MethodEvidence{StartLine: m.start, EndLine: m.end, Name: m.name, Anchor: anchor, Strength: 2, Concepts: 2, Confirmed: true}
}

// Check what actually reaches the write, including the receiving object.
func writesValue(value, dest string, rows []roleLine) bool {
	if len(rows) == 1 {
		return rows[0].is(value, ".", "записать", "(", dest, ")", ";")
	}
	if len(rows) != 2 || !rows[1].is(dest, ".", "записать", "(", ")", ";") {
		return false
	}
	a := rows[0]
	if len(a) < 6 || a[0] != dest || a[1] != "." || !validMethodName(a[2]) || a[3] != "=" {
		return false
	}
	return a[4:].is(value, ";") || a[4:].is("новый", "хранилищезначения", "(", value, ")", ";")
}

// The named value must be returned and both inputs must flow from
// distinct fields of the same parameter, not just occur in comments.
func (q valueRequest) composes(param string, rows []roleLine, result string) bool {
	if len(rows) != 4 {
		return false
	}
	a, b, r := rows[0], rows[1], rows[2]
	for _, f := range rows[:2] {
		if len(f) != 6 || !validMethodName(f[0]) || !validMethodName(f[4]) || f[0] == param || !f.is(f[0], "=", param, ".", f[4], ";") {
			return false
		}
	}
	if a[0] == b[0] || a[4] == b[4] || len(r) < 6 || r[0] == param || r[0] == a[0] || r[0] == b[0] || !matchesPart(q.value, valueParts(result)[0]) || !rows[3].is("возврат", r[0], ";") {
		return false
	}
	if len(q.parts) > 0 {
		fits := func(x, y string) bool { return matchesPart(q.parts[0], x) && matchesPart(q.parts[1], y) }
		if !fits(a[4], b[4]) && !fits(b[4], a[4]) {
			return false
		}
	}
	if r[1] != "=" || r[3] != "+" {
		return false
	}
	if r[2] == b[0] {
		a, b = b, a
	}
	if r[2] != a[0] {
		return false
	}
	tail := r[4:]
	if len(tail) > 2 && strings.HasPrefix(tail[0], "\"") && tail[1] == "+" {
		tail = tail[2:]
	}
	return tail.is(b[0], ";") || tail.is("строка", "(", b[0], ")", ";")
}
