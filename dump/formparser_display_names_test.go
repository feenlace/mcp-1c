package dump

import (
	"sort"
	"testing"
)

// TestEveryFormElementTagHasADisplayName: every tag the parser records as a form
// element is displayed under the Russian name of its kind, so an answer does not
// name some elements in Russian and others by their XML tag.
func TestEveryFormElementTagHasADisplayName(t *testing.T) {
	tags := make([]string, 0, len(formElementTags))
	for tag := range formElementTags {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	if len(tags) == 0 {
		t.Fatal("formElementTags is empty, so no tag is checked")
	}
	for _, tag := range tags {
		// Addition is left as it is: the vocabulary of
		// TestElementTypeDisplayNamesResolveToPlatformVocabulary names the three
		// kinds of an addition, which serviceElementTags hides, and has no name
		// for the tag itself.
		if tag == "Addition" {
			continue
		}
		if DisplayType(tag) == tag {
			t.Errorf("the element tag %s is displayed as it is written in XML", tag)
		}
	}

	// The names the table used to miss: a tag is the English name of a member
	// of ВидГруппыФормы or ВидПоляФормы, the value is its Russian name.
	for tag, want := range map[string]string{
		"Popup":                  "Подменю",
		"ColumnGroup":            "ГруппаКолонок",
		"FormattedDocumentField": "ПолеФорматированногоДокумента",
		"PlannerField":           "ПолеПланировщика",
		"DendrogramField":        "ПолеДендрограммы",
		"ChartField":             "ПолеДиаграммы",
		"GanttChartField":        "ПолеДиаграммыГанта",
		"PeriodField":            "ПолеПериода",
		"ProgressBarField":       "ПолеИндикатора",
		"TrackBarField":          "ПолеПолосыРегулирования",
		"CalendarField":          "ПолеКалендаря",
		"HTMLDocumentField":      "ПолеHTMLДокумента",
	} {
		if got := DisplayType(tag); got != want {
			t.Errorf("DisplayType(%q) = %q, want %q", tag, got, want)
		}
	}
}
