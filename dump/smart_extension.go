package dump

import (
	"slices"
	"strings"
)

// A relative upper limit supplies probes, not a calendar type or a
// synonym for the object in the story.
func holdingLimit(parts []string) bool {
	i := slices.Index(parts, "не")
	if i < 2 || len(parts)-i < 4 || len(parts)-i > 5 || strings.TrimSuffix(parts[len(parts)-3], ",") != "дольше" || parts[len(parts)-2] != "чем" {
		return false
	}
	switch parts[len(parts)-1] {
	case "можно", "допустимо", "разрешено":
	default:
		return false
	}
	where, action := false, false
	holding, longer := false, false
	for j, w := range parts[:i] {
		switch smartTermWord(strings.TrimRight(w, ".,")) {
		case "подержать", "держать", "хранить", "удерживать":
			holding = true
			action = where
		case "где":
			where = true
		case "делают", "сделать", "реализовано", "реализуют":
			action = where && (j > 0 && parts[j-1] == "это" || j+1 < i && strings.TrimSuffix(parts[j+1], ",") == "это")
		case "учитывают":
			action = where && j+1 < i && strings.TrimSuffix(parts[j+1], ",") == "просьбу"
		case "подольше", "дольше":
			longer = true
		case "и", "или", "не":
			return false
		}
	}
	return holding && longer && action
}

func extensionAction(w string) bool {
	return w == "продлить" || w == "продлевают" || w == "продлевается"
}
func extensionTerms(p []string) []string {
	n := len(p) - 2
	if n < 3 || !extensionAction(p[0]) || p[1] != "срок" || !smartComponent(p[2]) || !matchesPart("предельный", p[n]) || !matchesPart(p[n+1], "срок") {
		return nil
	}
	attrs := p[3:n]
	if len(attrs) >= 2 && attrs[len(attrs)-2] == "с" && (attrs[len(attrs)-1] == "учётом" || attrs[len(attrs)-1] == "учетом") {
		attrs = attrs[:len(attrs)-2]
	}
	terms := []string{"срок", "мин", p[2]}
	if len(attrs) == 0 {
		return terms
	}
	if len(attrs) != 3 {
		return nil
	}
	switch {
	case strings.HasPrefix(attrs[0], "ожидающ"):
		terms = append(terms, attrs[1], attrs[2])
	case strings.HasPrefix(attrs[1], "ожидающ"):
		terms = append(terms, attrs[2], attrs[0])
	default:
		return nil
	}
	return terms
}

// Check the same receiver, upper bound and direction as an explicit limit.
// For implied retention require both the field's role and a waiting state.
func (b *MethodBody) extension(m smartMethodRange, terms []string) int {
	var raw []string
	args := readParameters(b.lines[m.nameLine-1], m.name, &raw)
	if len(args) != 3 {
		return 0
	}
	r := b.operationTokens(m)
	if !r.boundedUpdate(args) {
		return 0
	}
	if len(terms) != 3 {
		if r[0] != "если" || r[3] != "состояние" && r[3] != "статус" {
			return 0
		}
		var waiting bool
		for _, line := range b.lines[m.nameLine : m.end-1] {
			if !strings.Contains(line, "\"") {
				continue
			}
			guard, spans := roleSpans(line)
			if len(guard) != 8 || guard[6] != r[6] {
				return 0
			}
			parts := valueParts(strings.Trim(line[spans[6].start:spans[6].end], "\""))
			if len(parts) != 2 || !strings.EqualFold(parts[0], "ожидает") {
				return 0
			}
			waiting = len(terms) == 2 || matchesPart(terms[3], parts[1]) && matchesPart(terms[4], raw[0])
			break
		}
		if !waiting {
			return 0
		}
	}
	for n := m.end - 1; n > m.nameLine; n-- {
		line := b.lines[n-1]
		if !strings.Contains(line, "=") {
			continue
		}
		t, spans := roleSpans(line)
		if len(t) != 6 || !t.is(args[0], ".", t[2], "=", t[4], ";") {
			return 0
		}
		field := line[spans[2].start:spans[2].end]
		parts := valueParts(field)
		if len(parts) != 2 || !matchesPart("срок", parts[0]) {
			return 0
		}
		if len(terms) > 2 {
			if !matchesPart(terms[2], parts[1]) {
				return 0
			}
		} else if !matchesPart("хранение", parts[1]) && !matchesPart("удержание", parts[1]) {
			return 0
		}
		a, d := deadlineRole(raw[1], field), deadlineRole(raw[2], field)
		if a != "" && d != "" && a != d {
			return n
		}
		return 0
	}
	return 0
}

// OperationProbes exposes additional independent coordinates only for
// operations that require live verification of the full implementation.
func OperationProbes(written string) []string {
	if q := proseWords(written, smartQuery{}); q != nil {
		if q.reject != "" {
			terms, _ := q.semanticTerms()
			return terms
		}
		return q.probes
	}
	return nil
}
