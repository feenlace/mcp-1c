package configure

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
)

func TestChooseFolderRequiresOwnedEditorPost(t *testing.T) {
	e := &editor{host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole, service: &service{},
		csrf:  "csrf",
		entry: entry{tabs: map[string]chatEntry{routeFixtureTab: {ID: "fixture-chat"}}}}
	for _, fixture := range []struct {
		path, csrf, body string
		want             int
	}{
		{"/scope/choose-folder", "csrf", "purpose=dump-path", 404},
		{"/chat/choose-folder", "csrf", "purpose=dump-path", 403},
		{"/chat/choose-folder", tabCSRF(e.csrf, routeFixtureTab), "purpose=dump-path", 404},
		{"/choose-folder", "", "purpose=dump-path", 403},
		{"/choose-folder", "csrf", "purpose=dump-path&purpose=project-root", 400},
		{"/choose-folder", "csrf", "purpose=dump-path&path=/tmp/other", 400},
		{"/choose-folder", "csrf", "purpose=unknown", 400},
		{"/choose-folder", "csrf", "purpose=project-manifest&root=/tmp/other", 400},
		{"/choose-folder", "csrf", "purpose=dump-path", 200},
		{"/choose-folder", "csrf", "purpose=project-platform", 200},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://"+e.host+fixture.path, strings.NewReader(fixture.body))
		r.Header.Set("Origin", "http://"+e.host)
		r.Header.Set("X-CSRF-Token", fixture.csrf)
		if fixture.path == "/chat/choose-folder" {
			r.Header.Set(settingsTabHeader, routeFixtureTab)
		}
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		// The recorder cannot extend the write deadline. No test opens a real dialog here.
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		if w.Code != fixture.want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: HTTP %d, want %d with no-store", fixture.path, w.Code, fixture.want)
		}
		if fixture.want == 200 && readFolderChoice(t, w) != (folderChoice{Outcome: "unavailable"}) {
			t.Fatal("an unsupported write deadline did not decline the picker")
		}
	}
}

func TestChooseFolderKeepsSlotThroughNativeCancellation(t *testing.T) {
	e := &editor{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := pickerRequest(t, ctx, "project-root")
	first := &extensionDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	started, interrupted, allowExit, done := make(chan time.Time, 1), make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(allowExit)
	go func() {
		defer close(done)
		e.chooseFolder(first, r, func(ctx context.Context, _ pickerMode) (string, error) {
			deadline, _ := ctx.Deadline()
			started <- deadline
			<-ctx.Done()
			close(interrupted)
			<-allowExit
			return "/stale-result", nil
		})
	}()
	deadline := <-started
	if deadline.IsZero() || first.deadline.Sub(deadline) != 2*time.Second || time.Until(deadline) > folderPickTimeout {
		t.Fatal("the dialog did not receive its own longer request/write deadline")
	}
	cancel()
	<-interrupted
	busy := httptest.NewRecorder()
	e.chooseFolder(busy, pickerRequest(t, t.Context(), "project-root"), func(context.Context, pickerMode) (string, error) {
		t.Fatal("started a second native picker while the first is being cancelled")
		return "", nil
	})
	if readFolderChoice(t, busy) != (folderChoice{Outcome: "busy"}) {
		t.Fatal("busy request disclosed the first result")
	}
	// The native wait is allowed to complete only after the busy receipt was returned.
	allowExit <- struct{}{}
	<-done
	if first.Body.Len() != 0 {
		t.Fatal("the cancelled request received a late native path")
	}
	path := filepath.Join(t.TempDir(), "Путь с пробелами ")
	for _, fixture := range []struct {
		path string
		err  error
		want folderChoice
	}{
		{path, nil, folderChoice{Outcome: "selected", Path: path}},
		{"", errFolderCancelled, folderChoice{Outcome: "cancelled"}},
		{path + "\n", nil, folderChoice{Outcome: "unavailable"}},
		{path + "\xff", nil, folderChoice{Outcome: "unavailable"}},
	} {
		w := &extensionDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		e.chooseFolder(w, pickerRequest(t, t.Context(), "project-root"), func(context.Context, pickerMode) (string, error) {
			return fixture.path, fixture.err
		})
		if got := readFolderChoice(t, w.ResponseRecorder); got != fixture.want {
			t.Fatalf("folder result: got %q, want %q", got.Outcome, fixture.want.Outcome)
		}
	}
}

func TestChooseProjectXMLUsesSavedRootAndRevision(t *testing.T) {
	store := dumpTestStore(t)
	e := &editor{store: store}
	project, outside := filepath.Join(t.TempDir(), "Проект Case"), t.TempDir()
	path := filepath.Join(project, "Исходники", "Мой отчёт.xml")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, filepath.Join(outside, "Другой.xml")} {
		if err := os.WriteFile(file, []byte("Only explicit inspection should read this."), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var settings profile.ProjectSettings
	saveRoot := func(t *testing.T, root string) {
		t.Helper()
		settings.Root = root
		revision, err := store.SaveProject(t.Context(), settings)
		if err != nil {
			t.Fatal(err)
		}
		settings.Revision = revision
	}
	saveRoot(t, project)
	check := func(t *testing.T, want folderChoice, pick func() string) {
		t.Helper()
		w := &extensionDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		e.chooseFolder(w, pickerRequest(t, t.Context(), "project-manifest"), func(_ context.Context, mode pickerMode) (string, error) {
			if mode != pickXML {
				t.Fatalf("picker mode %q, want %q", mode, pickXML)
			}
			return pick(), nil
		})
		if got := readFolderChoice(t, w.ResponseRecorder); got != want {
			t.Fatalf("picker result %+v, want %+v", got, want)
		}
	}
	wantSelected := folderChoice{Outcome: "selected", Path: "Исходники/Мой отчёт.xml"}
	check(t, wantSelected, func() string { return path })
	check(t, folderChoice{Outcome: "outside-project"}, func() string { return filepath.Join(outside, "Другой.xml") })
	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(project, "Связанные исходники")
		if err := os.Symlink(filepath.Dir(path), link); err != nil {
			if runtime.GOOS == "windows" {
				t.Skip("creating symlinks requires an authorized Windows test process")
			}
			t.Fatal(err)
		}
		check(t, folderChoice{Outcome: "outside-project"}, func() string { return filepath.Join(link, filepath.Base(path)) })
	})
	t.Run("canonical-os-path-after-saving-a-parent-alias", func(t *testing.T) {
		alias := filepath.Join(outside, "Родитель проекта")
		if err := os.Symlink(filepath.Dir(project), alias); err != nil {
			if runtime.GOOS == "windows" {
				t.Skip("creating symlinks requires an authorized Windows test process")
			}
			t.Fatal(err)
		}
		aliasedRoot := filepath.Join(alias, filepath.Base(project))
		saveRoot(t, aliasedRoot)
		resolvedPath, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		check(t, wantSelected, func() string { return resolvedPath })
		check(t, folderChoice{Outcome: "outside-project"}, func() string { return filepath.Join(outside, "Другой.xml") })
		saveRoot(t, project)
		check(t, folderChoice{Outcome: "outside-project"}, func() string {
			return filepath.Join(aliasedRoot, filepath.FromSlash(wantSelected.Path))
		})
	})
	t.Run("canonical-os-path-after-saving-different-case", func(t *testing.T) {
		alias := filepath.Join(filepath.Dir(project), "Проект case")
		if _, err := os.Stat(alias); os.IsNotExist(err) {
			t.Skip("the project filesystem distinguishes case")
		} else if err != nil {
			t.Fatal(err)
		}
		saveRoot(t, alias)
		resolvedPath, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		check(t, wantSelected, func() string { return resolvedPath })
		saveRoot(t, project)
	})
	t.Run("canonical-os-path-after-saving-composed-unicode", func(t *testing.T) {
		parent, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		composed := filepath.Join(parent, "Мой проект")
		decomposed := filepath.Join(parent, "Мои\u0306 проект")
		if err := os.MkdirAll(filepath.Join(composed, "Исходники"), 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(decomposed); os.IsNotExist(err) {
			t.Skip("the project filesystem distinguishes Unicode normalization forms")
		} else if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(composed, filepath.FromSlash(wantSelected.Path)), nil, 0600); err != nil {
			t.Fatal(err)
		}
		saveRoot(t, composed)
		defer saveRoot(t, project)
		check(t, wantSelected, func() string { return filepath.Join(decomposed, filepath.FromSlash(wantSelected.Path)) })
	})
	if runtime.GOOS == "windows" {
		volume := "Z:"
		if strings.EqualFold(filepath.VolumeName(project), volume) {
			volume = "Y:"
		}
		check(t, folderChoice{Outcome: "outside-project"}, func() string { return volume + `\Report.xml` })
	}
	check(t, folderChoice{Outcome: "stale-project"}, func() string {
		saveRoot(t, outside)
		return path
	})
}

func TestChooseFileUsesFixedModeAndOnlyReturnsPath(t *testing.T) {
	e := &editor{}
	directory := t.TempDir()
	program := filepath.Join(directory, "Конфигуратор.exe")
	existing := filepath.Join(directory, "Существующий код.txt")
	newName := filepath.Join(directory, "Новый код.txt")
	if err := os.WriteFile(program, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existing, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		purpose, path string
		mode          pickerMode
		want          folderChoice
	}{
		{"extension-platform-choice", program, pickExecutable, folderChoice{Outcome: "selected", Path: program}},
		{"project-platform", program, pickExecutable, folderChoice{Outcome: "selected", Path: program}},
		{"project-platform", existing, pickExecutable, folderChoice{Outcome: "not-executable"}},
		{"epf-code-file", newName, pickFileName, folderChoice{Outcome: "selected", Path: newName}},
		{"stdio-epf-file", existing, pickFileName, folderChoice{Outcome: "selected", Path: existing}},
	} {
		w := &extensionDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		e.chooseFolder(w, pickerRequest(t, t.Context(), fixture.purpose), func(_ context.Context, mode pickerMode) (string, error) {
			if mode != fixture.mode {
				t.Fatalf("%s: picker mode %q, want %q", fixture.purpose, mode, fixture.mode)
			}
			return fixture.path, nil
		})
		if got := readFolderChoice(t, w.ResponseRecorder); got != fixture.want {
			t.Fatalf("%s: picker result %+v, want %+v", fixture.purpose, got, fixture.want)
		}
	}
	if _, err := os.Stat(newName); !os.IsNotExist(err) {
		t.Fatal("selecting a new name changed the target")
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != "keep me" {
		t.Fatal("selecting an existing name changed the file")
	}
}

func pickerRequest(t *testing.T, ctx context.Context, purpose string) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/choose-folder", strings.NewReader("purpose="+purpose))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := r.ParseForm(); err != nil {
		t.Fatal(err)
	}
	return r
}

func readFolderChoice(t *testing.T, w *httptest.ResponseRecorder) folderChoice {
	t.Helper()
	var data response
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || data.FolderChoice == nil {
		t.Fatal("missing picker response")
	}
	return *data.FolderChoice
}
