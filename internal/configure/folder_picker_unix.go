//go:build !windows

package configure

import (
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func macPickerScript(mode pickerMode) string {
	var command string
	switch mode {
	case pickFolder:
		command = `choose folder with prompt "Выберите папку"`
	case pickExecutable:
		command = `choose file with prompt "Выберите исполняемый файл Конфигуратора" showing package contents true`
	case pickXML:
		command = `choose file with prompt "Выберите XML-файл внешней обработки или отчёта" of type {"public.xml"}`
	case pickFileName:
		command = `choose file name with prompt "Укажите имя файла кода EPF"`
	}
	return `try
	set selectedPath to ` + command + `
	return POSIX path of selectedPath
on error number -128
	return "cancelled"
end try`
}

func nativePicker(ctx context.Context, mode pickerMode) (string, error) {
	switch runtime.GOOS {
	case "darwin":
		path, err := folderCommandOutput(exec.CommandContext(ctx, "/usr/bin/osascript", "-e", macPickerScript(mode)), 0)
		if mode == pickFolder {
			path = stripMacFolderTerminator(path)
		}
		return path, err
	case "linux":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return "", errFolderUnavailable
		}
		args := []string{"--file-selection"}
		switch mode {
		case pickFolder:
			args = append(args, "--directory")
		case pickExecutable:
			args = append(args, "--title=Выберите исполняемый файл Конфигуратора")
		case pickXML:
			args = append(args, "--title=Выберите XML-файл внешней обработки или отчёта", "--file-filter=XML | *.xml *.XML")
		case pickFileName:
			args = append(args, "--save", "--title=Укажите имя файла кода EPF")
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/zenity", args...)
		// The dialog's cancellation status must differ from a failed GTK startup.
		cmd.Env = append(os.Environ(), "G_FILENAME_ENCODING=UTF-8", "CHARSET=UTF-8",
			"ZENITY_OK=0", "ZENITY_CANCEL=42", "ZENITY_ESC=42")
		return folderCommandOutput(cmd, 42)
	default:
		return "", errFolderUnavailable
	}
}

func stripMacFolderTerminator(path string) string {
	if path == "/" {
		return path
	}
	return strings.TrimSuffix(path, "/")
}

// RunFolderPickerChild is used only by the Windows executable.
func RunFolderPickerChild(io.Writer, []string) error { return errFolderUnavailable }
