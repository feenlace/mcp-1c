package dump

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// names contains verified values for the name argument, including full subsystem paths.
func summarySynonymHint(cause error, names []string, incomplete bool) error {
	if len(names) == 0 && !incomplete {
		return cause
	}
	hint := "\nДля повторного запроса укажите в name техническое имя объекта."
	if len(names) == 1 {
		hint += "\nЕсть совпадение по синониму."
	} else if len(names) > 1 {
		hint += "\nСиноним совпал у нескольких объектов."
	}
	if incomplete {
		hint += "\nПроверены не все объекты."
	}

	// Keep the original cause and whole names within tools.maxDetailRunes.
	const omitted = "\nВ ответ поместились не все имена."
	budget := 1200 - utf8.RuneCountInString(cause.Error()) - utf8.RuneCountInString(hint+omitted)
	if budget < 0 {
		return cause
	}
	var values strings.Builder
	skipped := false
	for _, name := range names {
		line := fmt.Sprintf("\nname=%q", name)
		size := utf8.RuneCountInString(line)
		if size > budget {
			skipped = true
			continue
		}
		values.WriteString(line)
		budget -= size
	}
	if skipped {
		hint += omitted
	}
	return fmt.Errorf("%w%s%s", cause, hint, values.String())
}
