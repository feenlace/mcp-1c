//go:build !darwin || !arm64

package configure

import (
	"context"
	"net/http"
)

func ShortcutLaunch() bool                                    { return false }
func OpenShortcut(context.Context) error                      { return errShortcutSource }
func currentShortcutPackage() shortcutPackage                 { return shortcutPackage{} }
func installedShortcut(string) string                         { return "" }
func RunShortcutUpdate(context.Context, string) error         { return errShortcutSource }
func (e *editor) shortcutUpdateView(chatEntry) (bool, string) { return false, "" }
func (e *editor) updateShortcut(w http.ResponseWriter, r *http.Request, _ chatEntry) {
	http.NotFound(w, r)
}
func installShortcut(string, shortcutPackage) (string, error) {
	return "", errShortcutSource
}
