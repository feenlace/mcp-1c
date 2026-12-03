//go:build goexperiment.jsonv2

package jsonshape

// The modern decoder reports the complete JSON path, including map keys and indices.
func callerFieldName(path string) string { return path }
