//go:build !darwin || !arm64

package configure

import "net/http"

func currentClaudeScope(shortcutPackage) string { return "" }

func (e *editor) showClaudeCutover(chatEntry) bool { return false }

func (e *editor) configureClaudeCutover(w http.ResponseWriter, r *http.Request, _ chatEntry) {
	http.NotFound(w, r)
}
