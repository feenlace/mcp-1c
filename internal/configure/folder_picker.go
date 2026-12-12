package configure

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/internal/profile"
)

const FolderPickerChildArg = "--folder-picker-child"

const folderPickTimeout = 5 * time.Minute

var (
	errFolderCancelled   = errors.New("folder selection cancelled")
	errFolderUnavailable = errors.New("folder selection unavailable")
)

type folderChoice struct {
	Outcome string
	Path    string `json:",omitempty"`
}

type pickerMode string

const (
	pickFolder     pickerMode = "folder"
	pickExecutable pickerMode = "executable"
	pickXML        pickerMode = "xml"
	pickFileName   pickerMode = "file-name"
)

func (e *editor) chooseFolder(w http.ResponseWriter, r *http.Request, pick func(context.Context, pickerMode) (string, error)) {
	purpose := r.PostForm["purpose"]
	if len(r.PostForm) != 1 || len(purpose) != 1 {
		reply(w, http.StatusBadRequest, response{Error: "Укажите одно поле для выбора пути."})
		return
	}
	mode := pickFolder
	switch purpose[0] {
	case "extension-folder", "dump-path", "dump-cache", "project-root", "project-file-db", "project-output":
	case "extension-platform-choice", "project-platform":
		mode = pickExecutable
	case "project-manifest":
		mode = pickXML
	case "epf-code-file", "stdio-epf-file":
		mode = pickFileName
	default:
		reply(w, http.StatusBadRequest, response{Error: "Укажите поле для выбора пути."})
		return
	}
	show := func(outcome, path string) {
		reply(w, http.StatusOK, response{FolderChoice: &folderChoice{Outcome: outcome, Path: path}})
	}
	if !e.folderPicker.TryLock() {
		show("busy", "")
		return
	}
	defer e.folderPicker.Unlock()
	deadline := time.Now().Add(folderPickTimeout)
	// Other editor responses retain the ordinary server write deadline.
	if err := http.NewResponseController(w).SetWriteDeadline(deadline.Add(2 * time.Second)); err != nil {
		show("unavailable", "")
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()
	var project profile.ProjectSettings
	if mode == pickXML {
		var err error
		project, err = e.store.ReadProject(ctx)
		if err != nil {
			show("unavailable", "")
			return
		}
		if !validProjectRoot(project.Root) {
			show("outside-project", "")
			return
		}
	}
	path, err := pick(ctx, mode)
	switch {
	case r.Context().Err() != nil:
		return
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		show("expired", "")
	case errors.Is(err, errFolderCancelled):
		show("cancelled", "")
	case err != nil || !validFolderPath(path):
		show("unavailable", "")
	case mode == pickExecutable && !isPickerExecutable(path):
		show("not-executable", "")
	case mode == pickXML:
		relative, pathErr := dump.RelativeExternalXMLPath(project.Root, path)
		current, err := e.store.ReadProject(ctx)
		switch {
		case r.Context().Err() != nil:
			return
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			show("expired", "")
		case err != nil:
			show("unavailable", "")
		case current.Revision != project.Revision || current.Root != project.Root:
			show("stale-project", "")
		case pathErr != nil:
			show("outside-project", "")
		default:
			show("selected", relative)
		}
	default:
		show("selected", path)
	}
}

func isPickerExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Ext(path), ".exe")
	}
	return info.Mode().Perm()&0111 != 0
}

func validFolderPath(path string) bool {
	return utf8.ValidString(path) && !strings.ContainsAny(path, "\x00\r\n") && filepath.IsAbs(path)
}

func folderCommandOutput(cmd *exec.Cmd, cancelCode int) (string, error) {
	output, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if cancelCode != 0 && errors.As(err, &exit) && exit.ExitCode() == cancelCode {
			return "", errFolderCancelled
		}
		return "", errFolderUnavailable
	}
	path := strings.TrimSuffix(string(output), "\n")
	if path == "cancelled" {
		return "", errFolderCancelled
	}
	return path, nil
}
