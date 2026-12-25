package dump

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// ReadObservation records files and directories that participated in resolving a
// dump result, including expected paths that did not exist. Use one per read.
// Its zero value is ready to use. It does not own the root.
type ReadObservation struct {
	paths   map[string]os.FileInfo
	invalid bool
}

// Observe includes an entry selected by the caller in the read witness.
func (r *ReadObservation) Observe(root *os.Root, path string) {
	_, _ = observedDumpRoot{root, r}.Lstat(path)
}

// Current verifies the recorded entries against the caller's selected root.
func (r *ReadObservation) Current(ctx context.Context, root *os.Root) bool {
	if r.invalid || len(r.paths) == 0 {
		return false
	}
	for path, before := range r.paths {
		if ctx.Err() != nil {
			return false
		}
		after, err := root.Lstat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) || !sameObservedEntry(before, after) {
			return false
		}
	}
	return true
}

func (r *ReadObservation) record(path string, info os.FileInfo, err error) {
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		r.invalid = true
		return
	}
	if before, ok := r.paths[path]; ok {
		r.invalid = r.invalid || !sameObservedEntry(before, info)
		return
	}
	if r.paths == nil {
		r.paths = make(map[string]os.FileInfo)
	}
	r.paths[path] = info
}

func sameObservedEntry(before, after os.FileInfo) bool {
	if before == nil || after == nil {
		return before == nil && after == nil
	}
	return os.SameFile(before, after) && before.Size() == after.Size() &&
		before.Mode() == after.Mode() && before.ModTime().Equal(after.ModTime())
}

type dumpReadRoot interface {
	Lstat(string) (os.FileInfo, error)
	OpenFile(string, int, os.FileMode) (*os.File, error)
}

type observedDumpRoot struct {
	*os.Root
	read *ReadObservation
}

func withReadObservation(root *os.Root, read *ReadObservation) dumpReadRoot {
	if read == nil {
		return root
	}
	read.Observe(root, ".")
	return observedDumpRoot{root, read}
}

func (root observedDumpRoot) Lstat(path string) (os.FileInfo, error) {
	path = filepath.Clean(path)
	for parent := filepath.Dir(path); parent != "." && filepath.IsLocal(parent); parent = filepath.Dir(parent) {
		if _, seen := root.read.paths[parent]; !seen {
			info, err := root.Root.Lstat(parent)
			root.read.record(parent, info, err)
		}
	}
	info, err := root.Root.Lstat(path)
	root.read.record(path, info, err)
	return info, err
}

func (root observedDumpRoot) OpenFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	file, err := root.Root.OpenFile(path, flags, mode)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	path = filepath.Clean(path)
	if before, ok := root.read.paths[path]; err != nil || !ok || !sameObservedEntry(before, info) {
		root.read.invalid = true
		file.Close()
		return nil, ErrDumpSourceChanged
	}
	return file, nil
}
