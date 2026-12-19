// Package configureui provides shared settings views and their static assets.
package configureui

import (
	"bytes"
	"embed"
	"html/template"
	"io"
	"io/fs"
	"net/http"
)

//go:embed shell.html http-connection.html service.html service-facts.js service-journal.js folder-picker.js ui.css layout.css ui.js inputs.js form-inputs.js select-choices.js
var files embed.FS

// Page supplies the shell data. Embed it in a view with the application's fields.
type Page struct {
	Edition string
	Theme   string
	CSRF    string
}

// HTTPConnectionFields supplies the display values for the HTTP connection
// templates. HasPassword indicates a saved credential. The password itself is
// entered into the form by the user.
type HTTPConnectionFields struct {
	Base, User     string
	HasPassword    bool
	TimeoutSeconds int64
	MaxResponseMiB int
}

// Data exposes only explicit template keys, independent of Go names after garble.
// The zero value is for an entry document without page data.
type Data struct {
	fields map[string]any
}

// Data starts a settings view with the shared shell fields.
func (p Page) Data() Data {
	return Data{fields: map[string]any{"Edition": p.Edition, "Theme": p.Theme, "CSRF": p.CSRF}}
}

// Set adds a display value to a view created by Page.Data.
func Set[T string | bool | HTTPConnectionFields](data Data, key string, value T) {
	if h, ok := any(value).(HTTPConnectionFields); ok {
		data.fields[key] = map[string]any{
			"Base": h.Base, "User": h.User, "HasPassword": h.HasPassword,
			"TimeoutSeconds": h.TimeoutSeconds, "MaxResponseMiB": h.MaxResponseMiB,
		}
		return
	}
	data.fields[key] = value
}

// Render serves a named settings template with explicitly projected fields.
func (d Data) Render(w http.ResponseWriter, page *template.Template, name string) {
	WriteHTML(w, func(out io.Writer) error { return page.ExecuteTemplate(out, name, d.fields) })
}

// WriteHTML delays the HTTP response until even the last template field succeeded.
func WriteHTML(w http.ResponseWriter, render func(io.Writer) error) {
	var content bytes.Buffer
	if err := render(&content); err != nil {
		http.Error(w, "Не удалось открыть настройки. Обновите страницу.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = content.WriteTo(w)
}

// Parse combines the shell with trusted application templates. Call Execute on
// the result with a Page or a view that embeds Page. The application defines
// menu, screens and assets. Each menu link points to a direct main section
// labelled by its focusable h1. The checkbox template takes the value returned
// by the checkbox function (id, name, label, checked). A view with a
// ProductVersion string can call version-footer from screens or the optional
// shell-footer template, and define the optional version-action template.
// The optional header-status template sits before the theme control.
// Use http-connection-fields and http-request-limits with HTTPConnectionFields
// inside the application's HTTP form. Import form-inputs.js for password
// visibility and input normalization, and select-choices.js for labeled selects.
// The full settings layout uses layout.css after ui.css and the optional
// action-toasts, source-confirmation and setup-steps templates with inputs.js.
func Parse(app fs.FS, names ...string) (*template.Template, error) {
	shell, err := template.New("shell.html").Funcs(template.FuncMap{
		"checkbox": func(id, name, label string, checked bool) map[string]any {
			return map[string]any{"ID": id, "Name": name, "Label": label, "Checked": checked}
		},
		"pathPicker": func(id, label, purpose string) map[string]string {
			return map[string]string{"ID": id, "Label": label, "Purpose": purpose}
		},
		"cacheForm": func(id, inputID, pickerPurpose, statusID, errorID, root, help string, revision int64) map[string]any {
			return map[string]any{"ID": id, "InputID": inputID, "PickerPurpose": pickerPurpose, "StatusID": statusID,
				"ErrorID": errorID, "Root": root, "Help": help, "Revision": revision}
		},
	}).ParseFS(files, "shell.html", "http-connection.html", "service.html")
	if err != nil {
		return nil, err
	}
	return shell.ParseFS(app, names...)
}

// Asset returns the requested public stylesheet or script.
func Asset(name string) ([]byte, bool) {
	switch name {
	case "service-facts.js", "service-journal.js", "folder-picker.js", "ui.css", "layout.css", "ui.js", "inputs.js", "form-inputs.js", "select-choices.js":
		data, err := files.ReadFile(name)
		return data, err == nil
	default:
		return nil, false
	}
}
