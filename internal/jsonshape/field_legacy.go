//go:build !goexperiment.jsonv2

package jsonshape

import "strings"

// The classic decoder includes embedded Go type names in promoted-field paths.
func callerFieldName(path string) string {
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		return path[i+1:]
	}
	return path
}
