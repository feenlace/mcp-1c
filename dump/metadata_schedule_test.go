package dump

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const jobScheduleXML = `<JobSchedule xmlns="http://v8.1c.ru/8.3/xcf/extrnprops" xmlns:ent="http://v8.1c.ru/8.1/data/enterprise" version="2.20"><Schedule BeginDate="0001-01-01" BeginTime="04:35:00" RepeatPeriodInDay="0" DaysRepeatPeriod="1"><ent:WeekDays>1 3 5</ent:WeekDays><ent:Months>2 4</ent:Months></Schedule></JobSchedule>`

var jobScheduleProperties = []MetadataProperty{{"BeginDate", "0001-01-01"}, {"BeginTime", "04:35:00"}, {"RepeatPeriodInDay", "0"}, {"DaysRepeatPeriod", "1"}, {"WeekDays", "1 3 5"}, {"Months", "2 4"}}

func jobScheduleFixture(t *testing.T, name string) (root, sidecar string, sel MetadataSelection) {
	t.Helper()
	root = summaryFixture(t)
	writeSummarySelectionXML(t, root, "ScheduledJobs/"+name+".xml", eventObjectXML("ScheduledJob", name, `<Use>true</Use>`))
	return root, "ScheduledJobs/" + name + "/Ext/Schedule.xml", MetadataSelection{Kind: "object", ObjectType: "ScheduledJob", Name: name}
}

func readJobSchedule(t *testing.T, root string, sel MetadataSelection, status string) MetadataSummary {
	t.Helper()
	got, err := ReadMetadataSummary(t.Context(), root, sel)
	if err != nil {
		t.Fatal(err)
	}
	if got.Schedule == nil || got.Schedule.Status != status {
		t.Fatalf("schedule = %+v, want status %s; warnings %v", got.Schedule, status, got.Warnings)
	}
	if !reflect.DeepEqual(got.Properties, []MetadataProperty{{"Use", "true"}}) {
		t.Errorf("job properties changed: %v", got.Properties)
	}
	return got
}

// TestMetadataSummarySchedule pins that the schedule is returned with its source for
// every accepted spelling of the kind and any case of the name.
func TestMetadataSummarySchedule(t *testing.T) {
	root, sidecar, sel := jobScheduleFixture(t, "Сверка")
	writeSummarySelectionXML(t, root, sidecar, "\ufeff"+jobScheduleXML)
	for _, objectType := range []string{"ScheduledJob", "scheduledjobs", "РегламентноеЗадание", "регламентныезадания"} {
		for _, name := range []string{"Сверка", "СВЕРКА"} {
			sel.ObjectType, sel.Name = objectType, name
			got := readJobSchedule(t, root, sel, "ok")
			if !reflect.DeepEqual(got.Schedule.Properties, jobScheduleProperties) || len(got.Warnings) != 0 {
				t.Errorf("%s %s: schedule %v, warnings %v", objectType, name, got.Schedule.Properties, got.Warnings)
			}
			if len(got.Sources) != 2 || got.Sources[1].Path != sidecar || got.Sources[1].SHA256 == "" {
				t.Errorf("%s %s: sources %+v", objectType, name, got.Sources)
			}
		}
	}
	sel.Name = "Absent"
	if _, err := ReadMetadataSummary(t.Context(), root, sel); !errors.Is(err, errMetadataMatch) {
		t.Errorf("missing object error = %v", err)
	}
	other, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: "Catalog", Name: "Items"})
	if err != nil || other.Schedule != nil {
		t.Errorf("another kind: schedule %+v, error %v", other.Schedule, err)
	}
}

func TestMetadataSummaryScheduleInExtension(t *testing.T) {
	root := t.TempDir()
	writeSummarySelectionXML(t, root, "Configuration.xml", strings.Replace(eventConfigXML(`<ScheduledJob>Cleanup</ScheduledJob>`),
		"<Properties>", "<Properties><ObjectBelonging>Adopted</ObjectBelonging>", 1))
	writeSummarySelectionXML(t, root, "ScheduledJobs/Cleanup.xml", eventObjectXML("ScheduledJob", "Cleanup", `<Use>true</Use>`))
	sel := MetadataSelection{Kind: "object", ObjectType: "ScheduledJob", Name: "Cleanup"}
	if got := readJobSchedule(t, root, sel, "missing"); len(got.Warnings) != 0 || len(got.Sources) != 1 {
		t.Errorf("without a file: warnings %v, sources %+v", got.Warnings, got.Sources)
	}
	writeSummarySelectionXML(t, root, "ScheduledJobs/Cleanup/Ext/Schedule.xml", jobScheduleXML)
	if got := readJobSchedule(t, root, sel, "ok"); !reflect.DeepEqual(got.Schedule.Properties, jobScheduleProperties) {
		t.Errorf("schedule %v", got.Schedule.Properties)
	}
}

func TestMetadataSummaryScheduleStatuses(t *testing.T) {
	root, sidecar, sel := jobScheduleFixture(t, "Cleanup")
	for _, tc := range []struct{ label, xml, status string }{
		{"broken", `<JobSchedule`, "invalid"},
		{"empty file", ``, "invalid"},
		{"text outside root", jobScheduleXML + `text`, "invalid"},
		{"no schedule", strings.Replace(jobScheduleXML, jobScheduleXML[strings.Index(jobScheduleXML, "<Schedule "):strings.Index(jobScheduleXML, "</JobSchedule>")], "", 1), "invalid"},
		{"second schedule", strings.Replace(jobScheduleXML, `</Schedule>`, `</Schedule><Schedule BeginTime="05:00:00"/>`, 1), "invalid"},
		{"duplicate attribute", strings.Replace(jobScheduleXML, `DaysRepeatPeriod="1"`, `BeginTime="05:00:00"`, 1), "invalid"},
		{"duplicate field", strings.Replace(jobScheduleXML, `<ent:Months>2 4</ent:Months>`, `<ent:WeekDays>2</ent:WeekDays>`, 1), "invalid"},
		{"text in schedule", strings.Replace(jobScheduleXML, `</Schedule>`, `text</Schedule>`, 1), "invalid"},
		{"other root", strings.ReplaceAll(jobScheduleXML, "JobSchedule", "OtherSchedule"), "unsupported"},
		{"other namespace", strings.Replace(jobScheduleXML, "xcf/extrnprops", "xcf/other", 1), "unsupported"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			writeSummarySelectionXML(t, root, sidecar, tc.xml)
			got := readJobSchedule(t, root, sel, tc.status)
			if len(got.Schedule.Properties) != 0 || len(got.Warnings) != 1 || !strings.HasPrefix(got.Warnings[0], "schedule: ") || len(got.Sources) != 1 {
				t.Errorf("schedule %+v, warnings %v, sources %+v", got.Schedule, got.Warnings, got.Sources)
			}
		})
	}
	t.Run("unknown field", func(t *testing.T) {
		writeSummarySelectionXML(t, root, sidecar, strings.Replace(jobScheduleXML, `</Schedule>`, `<ent:Future BeginTime="01:00:00"/><ent:Future/></Schedule>`, 1))
		got := readJobSchedule(t, root, sel, "partial")
		if !reflect.DeepEqual(got.Schedule.Properties, jobScheduleProperties) || !reflect.DeepEqual(got.Warnings, []string{"schedule: unsupported Schedule.xml field: Future"}) || len(got.Sources) != 2 {
			t.Errorf("schedule %+v, warnings %v, sources %+v", got.Schedule, got.Warnings, got.Sources)
		}
	})
	t.Run("field in another namespace", func(t *testing.T) {
		writeSummarySelectionXML(t, root, sidecar, strings.Replace(jobScheduleXML, `<ent:Months>2 4</ent:Months>`, `<Months>2 4</Months>`, 1))
		got := readJobSchedule(t, root, sel, "partial")
		if !reflect.DeepEqual(got.Schedule.Properties, jobScheduleProperties[:len(jobScheduleProperties)-1]) || !reflect.DeepEqual(got.Warnings, []string{"schedule: unsupported Schedule.xml field: Months"}) {
			t.Errorf("schedule %+v, warnings %v", got.Schedule, got.Warnings)
		}
	})
	t.Run("empty values", func(t *testing.T) {
		writeSummarySelectionXML(t, root, sidecar, `<JobSchedule xmlns="http://v8.1c.ru/8.3/xcf/extrnprops" xmlns:ent="http://v8.1c.ru/8.1/data/enterprise"><Schedule BeginTime=""><ent:WeekDays/></Schedule></JobSchedule>`)
		got := readJobSchedule(t, root, sel, "ok")
		if !reflect.DeepEqual(got.Schedule.Properties, []MetadataProperty{{"BeginTime", ""}, {"WeekDays", ""}}) || len(got.Warnings) != 0 {
			t.Errorf("schedule %+v, warnings %v", got.Schedule, got.Warnings)
		}
	})
	t.Run("symlink", func(t *testing.T) {
		root, sidecar, sel := jobScheduleFixture(t, "Cleanup")
		path := filepath.Join(root, sidecar)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside.xml")
		if err := os.WriteFile(outside, []byte(jobScheduleXML), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, path); err != nil {
			t.Skip(err)
		}
		if got := readJobSchedule(t, root, sel, "unavailable"); len(got.Warnings) != 1 {
			t.Errorf("warnings %v", got.Warnings)
		}
	})
}

// TestMetadataSummaryScheduleDaily pins that nested daily schedules are returned in the
// order of the XML beside the outer schedule, and that anything unread inside them,
// including a deeper schedule, is reported.
func TestMetadataSummaryScheduleDaily(t *testing.T) {
	const (
		morning = `<ent:DetailedDailySchedules BeginTime="09:15:00" EndTime="11:00:00" RepeatPeriodInDay="600"><ent:WeekDays/><ent:Months/></ent:DetailedDailySchedules>`
		evening = `<ent:DetailedDailySchedules BeginTime="18:40:00" EndTime="00:00:00" RepeatPeriodInDay="0"><ent:WeekDays>6</ent:WeekDays><ent:Months/></ent:DetailedDailySchedules>`
	)
	first := MetadataDailySchedule{Properties: []MetadataProperty{{"BeginTime", "09:15:00"}, {"EndTime", "11:00:00"}, {"RepeatPeriodInDay", "600"}, {"WeekDays", ""}, {"Months", ""}}}
	second := MetadataDailySchedule{Properties: []MetadataProperty{{"BeginTime", "18:40:00"}, {"EndTime", "00:00:00"}, {"RepeatPeriodInDay", "0"}, {"WeekDays", "6"}, {"Months", ""}}}
	inside := func(node string) string {
		return strings.Replace(evening, `</ent:DetailedDailySchedules>`, node+`</ent:DetailedDailySchedules>`, 1)
	}
	root, sidecar, sel := jobScheduleFixture(t, "Cleanup")
	for _, tc := range []struct {
		label, xml, status string
		daily              []MetadataDailySchedule
		warnings           []string
	}{
		{"two", evening + morning, "ok", []MetadataDailySchedule{second, first}, nil},
		{"unknown node", inside(`<ent:Future/>`) + morning, "partial", []MetadataDailySchedule{second, first},
			[]string{"schedule: unsupported Schedule.xml field: DetailedDailySchedules.Future"}},
		{"deeper schedule", inside(morning), "partial", []MetadataDailySchedule{second},
			[]string{"schedule: unsupported Schedule.xml field: DetailedDailySchedules.DetailedDailySchedules"}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			writeSummarySelectionXML(t, root, sidecar, strings.Replace(jobScheduleXML, `</Schedule>`, tc.xml+`</Schedule>`, 1))
			got := readJobSchedule(t, root, sel, tc.status)
			if !reflect.DeepEqual(got.Schedule.Properties, jobScheduleProperties) || !reflect.DeepEqual(got.Schedule.DetailedDailySchedules, tc.daily) || !reflect.DeepEqual(got.Warnings, tc.warnings) {
				t.Errorf("schedule %+v, warnings %v", got.Schedule, got.Warnings)
			}
		})
	}
}

// TestScheduledJobNamedSchedule pins that the sidecar of a job named Schedule is not
// taken for a second descriptor of the same job.
func TestScheduledJobNamedSchedule(t *testing.T) {
	root, sidecar, sel := jobScheduleFixture(t, "Schedule")
	writeSummarySelectionXML(t, root, sidecar, jobScheduleXML)
	got := readJobSchedule(t, root, sel, "ok")
	if got.Name != "Schedule" || len(got.Sources) != 2 || !reflect.DeepEqual(got.Schedule.Properties, jobScheduleProperties) {
		t.Fatalf("got %+v", got)
	}
	for _, tc := range []struct{ label, xml, status string }{
		{"other namespace", strings.Replace(jobScheduleXML, scheduleNamespace, "urn:future", 1), "unsupported"},
		{"text outside root", jobScheduleXML + "tail", "invalid"},
		{"malformed nesting", strings.Replace(jobScheduleXML, "</Schedule>", "<Bad></Schedule>", 1), "invalid"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			writeSummarySelectionXML(t, root, sidecar, tc.xml)
			summary := readJobSchedule(t, root, sel, tc.status)
			if summary.Name != "Schedule" || len(summary.Schedule.Properties) != 0 ||
				len(summary.Warnings) != 1 || !strings.HasPrefix(summary.Warnings[0], "schedule: ") ||
				!reflect.DeepEqual(summary.Sources, got.Sources[:1]) {
				t.Errorf("got %+v", summary)
			}
		})
	}
	writeSummarySelectionXML(t, root, sidecar, summarySelectionObjectXML("ScheduledJob", "Schedule"))
	if _, err := ReadMetadataSummary(t.Context(), root, sel); err == nil {
		t.Error("duplicate descriptor accepted")
	}
}
