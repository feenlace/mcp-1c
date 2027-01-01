package dump

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSelectedMetadataReadObservation(t *testing.T) {
	for _, tc := range []struct {
		kind, name, folder, sidecar string
	}{
		{"ExchangePlan", "Shops", "ExchangePlans", "Content.xml"},
		{"ScheduledJob", "Schedule", "ScheduledJobs", "Schedule.xml"},
		{"Catalog", "Items", "Catalogs", "Predefined.xml"},
	} {
		t.Run(tc.sidecar, func(t *testing.T) {
			dir := summaryFixture(t)
			descriptor := filepath.Join(tc.folder, tc.name+".xml")
			writeSummarySelectionXML(t, dir, descriptor, summarySelectionObjectXML(tc.kind, tc.name))
			sidecar := filepath.Join(tc.folder, tc.name, "Ext", tc.sidecar)
			if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(sidecar)), 0700); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			sel := MetadataSelection{Kind: "object", ObjectType: tc.kind, Name: tc.name}
			read := func(witness *ReadObservation) {
				t.Helper()
				want, err := ReadMetadataSummary(t.Context(), dir, sel)
				if err != nil {
					t.Fatal(err)
				}
				got, err := ReadMetadataSummaryAtRoot(t.Context(), root, sel, witness)
				if err != nil || !reflect.DeepEqual(got, want) || !witness.Current(t.Context(), root) {
					t.Fatalf("borrowed read differs or is stale: got %+v, want %+v, err %v", got, want, err)
				}
			}
			var missing ReadObservation
			read(&missing)
			invalidXML := `<broken`
			if tc.kind == "ScheduledJob" {
				invalidXML = jobScheduleXML + "tail"
			}
			writeSummarySelectionXML(t, dir, sidecar, invalidXML)
			if missing.Current(t.Context(), root) {
				t.Fatal("late sidecar did not invalidate read")
			}
			var invalid ReadObservation
			read(&invalid)
			writeSummarySelectionXML(t, dir, sidecar, invalidXML+"x")
			if invalid.Current(t.Context(), root) {
				t.Fatal("changed sidecar did not invalidate read")
			}
		})
	}
}

func TestSelectedMetadataKeepsBorrowedRoot(t *testing.T) {
	base := t.TempDir()
	selected := filepath.Join(base, "selected")
	writeSummarySelectionXML(t, selected, "Configuration.xml", summarySelectionObjectXML("Configuration", "Selected"))
	root, err := os.OpenRoot(selected)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Rename(selected, filepath.Join(base, "moved")); err != nil {
		t.Fatal(err)
	}
	writeSummarySelectionXML(t, selected, "Configuration.xml", summarySelectionObjectXML("Configuration", "Replacement"))
	var witness ReadObservation
	got, err := ReadMetadataSummaryAtRoot(t.Context(), root, MetadataSelection{Kind: "configuration"}, &witness)
	if err != nil || got.Name != "Selected" || !witness.Current(t.Context(), root) {
		t.Fatalf("selected source lost: %+v %v", got, err)
	}
	replacement, err := os.OpenRoot(selected)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	if witness.Current(t.Context(), replacement) {
		t.Fatal("replacement root accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if witness.Current(ctx, root) {
		t.Fatal("cancelled read accepted")
	}
}
