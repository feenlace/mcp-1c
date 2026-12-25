package dump

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// MetadataSchedule is the schedule of a scheduled job as the dump stores it.
// Properties keep the names and the order of the XML.
type MetadataSchedule struct {
	Status                 string                  `json:"status"`
	Properties             []MetadataProperty      `json:"properties,omitempty"`
	DetailedDailySchedules []MetadataDailySchedule `json:"detailed_daily_schedules,omitempty"`
}

// MetadataDailySchedule is one detailed daily schedule nested in the schedule of a job.
type MetadataDailySchedule struct {
	Properties []MetadataProperty `json:"properties,omitempty"`
}

const (
	scheduleNamespace      = "http://v8.1c.ru/8.3/xcf/extrnprops"
	scheduleFieldNamespace = "http://v8.1c.ru/8.1/data/enterprise"
	scheduleDailyElement   = "DetailedDailySchedules"
)

func scheduleRootMatches(doc *summaryXML) bool {
	return doc.name == "JobSchedule" && doc.space == scheduleNamespace
}

func readSummarySchedule(ctx context.Context, root *os.Root, descriptor MetadataSource, cached *summarySidecarSource, result *MetadataSummary) error {
	finish := func(status, detail string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		result.Schedule = &MetadataSchedule{Status: status}
		if detail != "" {
			result.Warnings = append(result.Warnings, "schedule: "+detail+"; check and re-export the object's XML in hierarchical format")
		}
		return nil
	}
	if !SameName(filepath.Base(filepath.Dir(descriptor.Path)), "ScheduledJobs") {
		return finish("unsupported", "unsupported descriptor layout")
	}
	path, status := summarySidecarPath(root, descriptor.Path, "Schedule.xml")
	if status == "missing" && cached == nil {
		// A job without its own schedule, such as an adopted one, has no file.
		return finish(status, "")
	}
	if status != "" {
		return finish("unavailable", "Schedule.xml path is unavailable or ambiguous")
	}
	var doc *summaryXML
	var source MetadataSource
	if cached != nil {
		if cached.source.Path != filepath.ToSlash(path) {
			return finish("unavailable", "Schedule.xml path changed during selection")
		}
		doc, source = cached.doc, cached.source
		if doc == nil {
			// Selection recognized the opening tag before the XML decoder failed.
			return finish("invalid", "malformed or excessive Schedule.xml")
		}
	} else {
		var err error
		doc, source, err = summaryRead(ctx, root, path)
		if err != nil {
			if source.SHA256 != "" {
				return finish("invalid", "malformed or excessive Schedule.xml")
			}
			return finish("unavailable", "Schedule.xml cannot be safely read")
		}
	}
	if doc.outsideText {
		return finish("invalid", "text outside Schedule.xml root")
	}
	if !scheduleRootMatches(doc) {
		return finish("unsupported", "unsupported Schedule.xml root")
	}
	if strings.TrimSpace(doc.text) != "" || len(doc.children) != 1 {
		return finish("invalid", "Schedule.xml must contain one Schedule element")
	}
	schedule := doc.children[0]
	if schedule.name != "Schedule" || schedule.space != scheduleNamespace {
		return finish("unsupported", "unsupported Schedule.xml element")
	}
	const ambiguous = "unexpected text or duplicate field in Schedule.xml"
	properties, nested, unknown, valid := scheduleProperties(schedule)
	if !valid {
		return finish("invalid", ambiguous)
	}
	var daily []MetadataDailySchedule
	for _, node := range nested {
		fields, deeper, unread, valid := scheduleProperties(node)
		if !valid {
			return finish("invalid", ambiguous)
		}
		// Only one level is read.
		for _, extra := range deeper {
			unread = append(unread, extra.name)
		}
		for _, name := range unread {
			unknown = append(unknown, scheduleDailyElement+"."+name)
		}
		daily = append(daily, MetadataDailySchedule{Properties: fields})
	}
	result.Schedule = &MetadataSchedule{Status: "ok", Properties: properties, DetailedDailySchedules: daily}
	for _, name := range unknown {
		result.Schedule.Status = "partial"
		result.Warnings = append(result.Warnings, "schedule: unsupported Schedule.xml field: "+name)
	}
	result.Sources = append(result.Sources, source)
	return nil
}

// scheduleProperties reads the attributes of a schedule and its lists of week days
// and months. It returns the nested daily schedules unread, names the fields it could
// not read and reports false when the values are ambiguous.
func scheduleProperties(schedule *summaryXML) (properties []MetadataProperty, nested []*summaryXML, unknown []string, valid bool) {
	if strings.TrimSpace(schedule.text) != "" {
		return nil, nil, nil, false
	}
	seen := map[string]bool{}
	for _, attr := range schedule.attrs {
		if attr.Name.Space == "xmlns" || attr.Name.Space == "" && attr.Name.Local == "xmlns" {
			continue
		}
		if attr.Name.Space != "" {
			unknown = append(unknown, attr.Name.Local)
			continue
		}
		if seen[attr.Name.Local] {
			return nil, nil, nil, false
		}
		seen[attr.Name.Local] = true
		properties = append(properties, MetadataProperty{attr.Name.Local, attr.Value})
	}
	for _, field := range schedule.children {
		if field.space == scheduleFieldNamespace && field.name == scheduleDailyElement {
			nested = append(nested, field)
			continue
		}
		if field.space != scheduleFieldNamespace || field.name != "WeekDays" && field.name != "Months" || len(field.children) != 0 {
			unknown = append(unknown, field.name)
			continue
		}
		if seen[field.name] {
			return nil, nil, nil, false
		}
		seen[field.name] = true
		properties = append(properties, MetadataProperty{field.name, strings.TrimSpace(field.text)})
	}
	return properties, nested, unknown, true
}
