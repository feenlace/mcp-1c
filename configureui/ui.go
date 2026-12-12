// Package configureui provides a settings window shell and its static assets.
package configureui

import (
	"embed"
	"html/template"
	"io/fs"
)

//go:embed shell.html ui.css ui.js
var files embed.FS

// Page supplies the shell data. Embed it in a view with the application's fields.
type Page struct {
	Edition string
	Theme   string
	CSRF    string
}

type checkbox struct {
	ID, Name, Label string
	Checked         bool
}

type pathPicker struct {
	ID, Label, Purpose string
}

type cacheForm struct {
	ID, InputID, PickerPurpose, StatusID, ErrorID, Root, Help string
	Revision                                                  int64
}

// Parse combines the shell with trusted application templates. Call Execute on
// the result with a Page or a view that embeds Page. The application defines
// menu, screens and assets. Each menu link points to a direct main section
// labelled by its focusable h1. The checkbox template takes the value returned
// by the checkbox function (id, name, label, checked). A view with a
// ProductVersion string can call version-footer from screens or the optional
// shell-footer template, and define the optional version-action template.
// The optional header-status template sits before the theme control.
func Parse(app fs.FS, names ...string) (*template.Template, error) {
	shell, err := template.New("shell.html").Funcs(template.FuncMap{
		"checkbox": func(id, name, label string, checked bool) checkbox {
			return checkbox{ID: id, Name: name, Label: label, Checked: checked}
		},
		"pathPicker": func(id, label, purpose string) pathPicker {
			return pathPicker{ID: id, Label: label, Purpose: purpose}
		},
		"cacheForm": func(id, inputID, pickerPurpose, statusID, errorID, root, help string, revision int64) cacheForm {
			return cacheForm{ID: id, InputID: inputID, PickerPurpose: pickerPurpose, StatusID: statusID,
				ErrorID: errorID, Root: root, Help: help, Revision: revision}
		},
	}).ParseFS(files, "shell.html")
	if err != nil {
		return nil, err
	}
	return shell.ParseFS(app, names...)
}

// Asset returns the contents of ui.css or ui.js, for serving under those names
// alongside the application's assets and action routes.
func Asset(name string) ([]byte, bool) {
	switch name {
	case "ui.css", "ui.js":
		data, err := files.ReadFile(name)
		return data, err == nil
	default:
		return nil, false
	}
}
