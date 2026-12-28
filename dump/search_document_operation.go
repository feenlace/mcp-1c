package dump

import "strings"

const (
	documentPosting         = "ОбработкаПроведения"
	documentUndoPosting     = "ОбработкаУдаленияПроведения"
	documentPostingMode     = "Проведение"
	documentUndoPostingMode = "ОтменаПроведения"
)

var documentUndoPostingWords = SplitBSLIdentifier(documentUndoPostingMode)

// SearchDocumentOperation recognizes a complete document event name or an
// unqualified natural-language request for one operation. Scope is checked by
// the caller, which knows which filters apply.
func SearchDocumentOperation(written string) (handler, opposite string, natural bool) {
	written = strings.TrimSpace(written)
	switch {
	case strings.EqualFold(written, documentPosting):
		return documentPosting, documentUndoPosting, false
	case strings.EqualFold(written, documentUndoPosting):
		return documentUndoPosting, documentPosting, false
	}
	if strings.ContainsAny(written, ".()[]{}=&;#\"'") {
		return "", "", false
	}
	words := strings.Fields(written)
	if len(words) < 2 {
		return "", "", false
	}
	kind := 1
	switch {
	case len(words) > len(documentUndoPostingWords) &&
		strings.EqualFold(words[0], documentUndoPostingWords[0]) &&
		strings.EqualFold(words[1], documentUndoPostingWords[1]):
		kind = len(documentUndoPostingWords)
		handler, opposite = documentUndoPosting, documentPosting
	case strings.EqualFold(words[0], documentPostingMode):
		handler, opposite = documentPosting, documentUndoPosting
	default:
		return "", "", false
	}
	if !strings.EqualFold(words[kind], "документ") && !strings.EqualFold(words[kind], "документа") {
		return "", "", false
	}
	if tail := words[kind+1:]; len(tail) != 0 {
		if len(tail) < 2 || !strings.EqualFold(tail[0], "и") {
			return "", "", false
		}
		for _, raw := range tail[1:] {
			word := strings.ToLower(strings.Trim(raw, ",!?"))
			switch word {
			case "не", "без", "нет", "кроме", "или", "либо":
				return "", "", false
			}
			if strings.EqualFold(word, handler) || strings.EqualFold(word, opposite) ||
				strings.EqualFold(word, documentUndoPostingMode) ||
				strings.EqualFold(word, documentUndoPostingWords[0]) {
				return "", "", false
			}
			switch BSLWordStem(word) {
			case "документ", "проведен", "отмен":
				return "", "", false
			}
		}
	}
	return handler, opposite, true
}
