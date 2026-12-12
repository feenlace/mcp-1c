package profile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func serviceLogTestPaths(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	profileDir := filepath.Join(base, "profile")
	if err := createDirectory(profileDir); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(base, "cache"), profileDir
}

func openTestServiceLog(t *testing.T, cache, profileDir string) *ServiceLog {
	t.Helper()
	l, err := OpenServiceLog(cache, profileDir, []string{"form_patterns", "bsl_syntax_help", "environment_passport"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func appendTestServiceEvent(t *testing.T, l *ServiceLog, kind ServiceLogKind, operation string) {
	t.Helper()
	if err := l.Append(ServiceLogEvent{Kind: kind, Outcome: ServiceOK, Operation: operation}, true); err != nil {
		t.Fatal(err)
	}
}

func TestServiceLogRedactsAndAppendsAcrossReopen(t *testing.T) {
	cache, profileDir := serviceLogTestPaths(t)
	l := openTestServiceLog(t, cache, profileDir)
	appendTestServiceEvent(t, l, ServiceStarted, "")
	normal := ServiceLogEvent{Kind: ServiceRequest, Client: "codex", Transport: "streamable-http", Outcome: ServiceOK, Operation: "form_patterns", Millis: 3}
	if err := l.Append(normal, false); err != nil {
		t.Fatal(err)
	}
	if normal.Visible(ServiceQuiet) || normal.Visible(ServiceDefault) || !normal.Visible(ServiceVerbose) {
		t.Fatal("request visibility does not follow editor verbosity")
	}
	failure := ServiceLogEvent{Kind: ServiceRequest, Outcome: ServiceToolError, Operation: "bsl_syntax_help"}
	if !failure.Visible(ServiceQuiet) {
		t.Fatal("quiet hid a failure")
	}
	if err := l.Append(failure, false); err != nil {
		t.Fatal(err)
	}
	if err := l.Append(normal, true); err != nil {
		t.Fatal(err)
	}
	const secret = `synthetic-private="sample"`
	if err := l.Append(ServiceLogEvent{Kind: ServiceRequest, Outcome: ServiceProtocolError, Client: secret, Operation: secret, Transport: secret}, true); err != nil {
		t.Fatal(err)
	}
	path := l.Path(false)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l = openTestServiceLog(t, cache, profileDir)
	if l.Path(false) != path {
		t.Fatal("reopen changed the log path")
	}
	appendTestServiceEvent(t, l, ServiceRequest, "environment_passport")
	content, err := l.Read(false)
	if err != nil {
		t.Fatal(err)
	}
	old, new := strings.Index(content, `"operation":"form_patterns"`), strings.Index(content, `"operation":"environment_passport"`)
	if old < 0 || new <= old || strings.Count(content, `"operation":"form_patterns"`) != 1 ||
		!strings.Contains(content, `"event":"service_started"`) || !strings.Contains(content, `"outcome":"tool_error"`) ||
		!strings.Contains(content, `"outcome":"protocol_error"`) || !strings.Contains(content, `"operation":"unknown"`) ||
		strings.Contains(content, "bsl_syntax_help") {
		t.Fatalf("unexpected projected events: %s", content)
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("synthetic-private")) {
		t.Fatalf("credential-shaped test input reached the file or read failed: %v", err)
	}
	if _, err := l.file.WriteString(`{"time":"2026-12-09T12:00:00Z","level":"synthetic-private","event":"request","outcome":"ok","operation":"synthetic-private","unexpected":"<script>"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	content, err = l.Read(false)
	if err != nil || strings.Contains(content, "synthetic-private") || strings.Contains(content, "<script>") {
		t.Fatalf("reader exposed unrecognized file contents: %v", err)
	}
}

func fillServiceLogTo(t *testing.T, l *ServiceLog, size int64) {
	t.Helper()
	info, err := l.file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.file.Write(bytes.Repeat([]byte{'\n'}, int(size-info.Size()))); err != nil {
		t.Fatal(err)
	}
}

func TestServiceLogRotatesTwoGenerations(t *testing.T) {
	cache, profileDir := serviceLogTestPaths(t)
	l := openTestServiceLog(t, cache, profileDir)
	appendTestServiceEvent(t, l, ServiceRequest, "form_patterns")
	fillServiceLogTo(t, l, serviceLogLimit)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l = openTestServiceLog(t, cache, profileDir)
	current, err := l.Read(false)
	if err != nil || !strings.Contains(current, `"operation":"form_patterns"`) {
		t.Fatalf("opening a full file lost its record: %v", err)
	}
	appendTestServiceEvent(t, l, ServiceRequest, "bsl_syntax_help")
	assertLog := func(previous bool, want, absent string) {
		t.Helper()
		read, err := l.Read(previous)
		if err != nil || !strings.Contains(read, want) || strings.Contains(read, absent) {
			t.Fatalf("generation previous=%v want %s and exclude %s: %v", previous, want, absent, err)
		}
		stat, err := os.Stat(l.Path(previous))
		if err != nil || stat.Size() > serviceLogLimit {
			t.Fatalf("generation previous=%v timing or size: %v", previous, err)
		}
	}
	assertLog(true, "form_patterns", "bsl_syntax_help")
	assertLog(false, "bsl_syntax_help", "form_patterns")

	fillServiceLogTo(t, l, serviceLogLimit-1)
	appendTestServiceEvent(t, l, ServiceRequest, "environment_passport")
	assertLog(true, "bsl_syntax_help", "form_patterns")
	assertLog(false, "environment_passport", "bsl_syntax_help")
	files, err := os.ReadDir(filepath.Dir(l.Path(false)))
	if err != nil || len(files) != 2 {
		t.Fatalf("expected just two retained generations: %v", err)
	}
}

func TestServiceLogRefusesReplacementAndKeepsHistory(t *testing.T) {
	cache, profileDir := serviceLogTestPaths(t)
	l := openTestServiceLog(t, cache, profileDir)
	appendTestServiceEvent(t, l, ServiceRequest, "form_patterns")
	fillServiceLogTo(t, l, serviceLogLimit)
	writeServiceLogFixture(t, l.root, serviceLogPrevious, []byte("unrelated private file"))
	event := ServiceLogEvent{Kind: ServiceRequest, Outcome: ServiceOK, Operation: "bsl_syntax_help"}
	if err := l.Append(event, true); !errors.Is(err, errServiceLogFormat) {
		t.Fatalf("expected refusal to overwrite an unrelated file: %v", err)
	}
	history, err := l.Read(false)
	if err != nil || !strings.Contains(history, "form_patterns") {
		t.Fatalf("failed rotation erased existing history: %v", err)
	}
	unrelated, err := os.ReadFile(l.Path(true))
	if err != nil || string(unrelated) != "unrelated private file" {
		t.Fatalf("failed rotation altered unrelated file: %v", err)
	}
	if err := os.Remove(l.Path(true)); err != nil {
		t.Fatal(err)
	}
	if err := l.Append(event, true); err != nil {
		t.Fatal(err)
	}
	history, err = l.Read(true)
	if err != nil || !strings.Contains(history, "form_patterns") {
		t.Fatalf("retry lost the previous generation: %v", err)
	}
}

func TestServiceLogRejectsLinksAndSeparatesProfiles(t *testing.T) {
	cache, profileDir := serviceLogTestPaths(t)
	l := openTestServiceLog(t, cache, profileDir)
	otherProfile := filepath.Join(filepath.Dir(profileDir), "second-profile")
	if err := createDirectory(otherProfile); err != nil {
		t.Fatal(err)
	}
	other := openTestServiceLog(t, cache, otherProfile)
	if l.Path(false) == other.Path(false) {
		t.Fatal("same cache mixed two profiles")
	}
	if _, err := other.file.WriteString("outside record\n"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return // Symlink creation on Windows depends on the test account's privileges.
	}
	if err := os.Symlink(other.Path(false), l.Path(true)); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Read(true); !errors.Is(err, errServiceLogOwner) {
		t.Fatalf("reader accepted a symbolic link: %v", err)
	}
	if err := os.Link(l.Path(false), filepath.Join(cache, "hard-link")); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Read(false); !errors.Is(err, errServiceLogOwner) {
		t.Fatalf("reader accepted a shared inode: %v", err)
	}
}

func TestServiceLogRecoversInterruptedPublication(t *testing.T) {
	for _, state := range []string{"empty", "partial", "linked"} {
		t.Run(state, func(t *testing.T) {
			cache, profileDir := serviceLogTestPaths(t)
			l := openTestServiceLog(t, cache, profileDir)
			appendTestServiceEvent(t, l, ServiceRequest, "form_patterns")
			path := filepath.Dir(l.Path(false))
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(path)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := root.Rename(serviceLogName, serviceLogPrevious); err != nil {
				t.Fatal(err)
			}
			var written string
			switch state {
			case "partial":
				written = l.header[:len(l.header)/2]
			case "linked":
				written = l.header
			}
			writeServiceLogFixture(t, root, serviceLogPending, []byte(written))
			if state == "linked" {
				if err := root.Link(serviceLogPending, serviceLogName); err != nil {
					t.Fatal(err)
				}
			}
			l = openTestServiceLog(t, cache, profileDir)
			previous, err := l.Read(true)
			if err != nil || !strings.Contains(previous, "form_patterns") {
				t.Fatalf("interrupted publication lost archived history: %v", err)
			}
			appendTestServiceEvent(t, l, ServiceRequest, "bsl_syntax_help")
			current, err := l.Read(false)
			if err != nil || !strings.Contains(current, "bsl_syntax_help") {
				t.Fatalf("new record missing after recovery: %v", err)
			}
			if _, err := root.Lstat(serviceLogPending); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("staging entry remained after recovery: %v", err)
			}
		})
	}
}

func TestServiceLogPublicationLeavesConflictingFiles(t *testing.T) {
	cache, profileDir := serviceLogTestPaths(t)
	l := openTestServiceLog(t, cache, profileDir)
	appendTestServiceEvent(t, l, ServiceRequest, "form_patterns")
	before, err := l.root.ReadFile(serviceLogName)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.publishCurrent(); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected occupied current filename to prevent publication: %v", err)
	}
	after, err := l.root.ReadFile(serviceLogName)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("publication modified an occupied path: %v", err)
	}
	if err := l.root.WriteFile(serviceLogPending, []byte("unrelated private file"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.publishCurrent(); !errors.Is(err, errServiceLogFormat) {
		t.Fatalf("expected wrong staging prefix to prevent publication: %v", err)
	}
	pending, err := l.root.ReadFile(serviceLogPending)
	if err != nil || string(pending) != "unrelated private file" {
		t.Fatalf("publication modified a conflicting staging file: %v", err)
	}
}

func TestServiceLogReadRefusesReplacementOfCurrentWriter(t *testing.T) {
	cache, profileDir := serviceLogTestPaths(t)
	l := openTestServiceLog(t, cache, profileDir)
	appendTestServiceEvent(t, l, ServiceRequest, "form_patterns")
	if err := l.rotate(); err != nil {
		t.Fatal(err)
	}
	appendTestServiceEvent(t, l, ServiceRequest, "bsl_syntax_help")
	copyOfPrevious, err := l.root.ReadFile(serviceLogPrevious)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := l.file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if err := l.root.Rename(serviceLogName, "displaced.log"); err != nil {
		t.Fatal(err)
	}
	writeServiceLogFixture(t, l.root, serviceLogName, copyOfPrevious)
	replacement, err := l.root.Lstat(serviceLogName)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(writer, replacement) {
		t.Fatal("fixture did not replace the writer with a distinct file")
	}
	if current, err := l.Read(false); !errors.Is(err, errServiceLogOwner) || current != "" {
		t.Fatalf("reader accepted a different inode as the writer's file: %v", err)
	}
	if err := l.Append(ServiceLogEvent{Kind: ServiceStopped, Outcome: ServiceOK}, true); !errors.Is(err, errServiceLogOwner) {
		t.Fatalf("writer accepted a replacement inode: %v", err)
	}
	previous, err := l.Read(true)
	if err != nil || !strings.Contains(previous, "form_patterns") {
		t.Fatalf("current replacement prevented reading the previous generation: %v", err)
	}
}

func TestServiceLogReopensArchiveWhenCurrentPublicationIsBlocked(t *testing.T) {
	cache, profileDir := serviceLogTestPaths(t)
	first := openTestServiceLog(t, cache, profileDir)
	appendTestServiceEvent(t, first, ServiceRequest, "form_patterns")
	if err := first.root.Rename(serviceLogName, serviceLogPrevious); err != nil {
		t.Fatal(err)
	}
	const conflicting = "unrelated private file"
	writeServiceLogFixture(t, first.root, serviceLogPending, []byte(conflicting))
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	log, err := OpenServiceLog(cache, profileDir, []string{"form_patterns"})
	if !errors.Is(err, errServiceLogFormat) || log == nil {
		t.Fatalf("expected a verified archive with the open failure: %v", err)
	}
	defer log.Close()
	if log.CurrentOpen() {
		t.Fatal("archive-only owner reported a current writer")
	}
	if got, err := log.Read(true); err != nil || !strings.Contains(got, `"operation":"form_patterns"`) {
		t.Fatalf("archive lost its last saved event: %v", err)
	}
	if got, err := log.root.ReadFile(serviceLogPending); err != nil || string(got) != conflicting {
		t.Fatal("reopen changed the unrelated file blocking publication")
	}
}
