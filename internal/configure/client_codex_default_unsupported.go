//go:build !darwin || !arm64

package configure

import "net/http"

func currentCodexPackageVersion() string { return "" }

func (e *editor) configureCodexDefault(w http.ResponseWriter, r *http.Request, _ chatEntry) {
	http.NotFound(w, r)
}
