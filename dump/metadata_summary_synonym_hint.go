package dump

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// names contains verified values for the name argument, including full subsystem paths.
func summarySynonymHint(cause error, names []string, incomplete bool, extensionWarning string) error {
	failure := summarySelectionFailure(cause, extensionWarning)
	if len(names) == 0 && !incomplete {
		return failure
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
	const compactWarning = "Выгрузки расширений не учтены. Список расширений не показан. Для проверки расширения укажите его каталог через --dump."
	limit := 1200 - utf8.RuneCountInString(hint)
	budget := limit - utf8.RuneCountInString(failure.Error())
	needed := 0
	for _, name := range names {
		needed += len("\nname=\"\"") + utf8.RuneCountInString(name)
		if needed > limit {
			break
		}
	}
	if needed > budget && utf8.RuneCountInString(extensionWarning) > utf8.RuneCountInString(compactWarning) {
		failure = summarySelectionFailure(cause, compactWarning)
		budget = limit - utf8.RuneCountInString(failure.Error())
	}
	if needed > budget {
		const omitted = "\nВ ответ поместились не все имена."
		hint += omitted
		budget -= utf8.RuneCountInString(omitted)
	}
	var values strings.Builder
	for _, name := range names {
		line := fmt.Sprintf("\nname=%q", name)
		size := utf8.RuneCountInString(line)
		if size <= budget {
			values.WriteString(line)
			budget -= size
		}
	}
	return fmt.Errorf("%w%s%s", failure, hint, values.String())
}
