package dump

import (
	"os"
	"path/filepath"
	"strings"
)

// A literal group can include an unshown declaration. Pin the directory
// only for this search. Revalidate each file on both sides of selection.
type literalPaths struct {
	root      *os.Root
	directory os.FileInfo
	files     map[string]os.FileInfo
	changed   bool
}

func (p *literalPaths) close() {
	if p.root != nil {
		p.root.Close()
	}
}

func (p *literalPaths) stamp(dir, path string) (fileStamp, bool) {
	if p == nil {
		if !pathWithinRoot(dir, path) {
			return fileStamp{}, false
		}
		return statStamp(path)
	}

	here, err := os.Lstat(dir)
	if err != nil {
		return fileStamp{}, false
	}
	ordinary := here.IsDir() && filepath.IsAbs(dir) && filepath.Clean(dir) == dir
	if !here.IsDir() {
		here, err = os.Stat(dir)
		if err != nil {
			return fileStamp{}, false
		}
	}
	if p.directory == nil {
		p.directory = here
		if ordinary {
			if root, err := os.OpenRoot(dir); err == nil {
				p.root = root
				opened, err := root.Stat(".")
				if err != nil {
					p.close()
					p.root = nil
				} else if !os.SameFile(here, opened) {
					p.changed = true
					return fileStamp{}, false
				}
			}
		}
	} else if !os.SameFile(p.directory, here) {
		p.changed = true
		return fileStamp{}, false
	}

	var anchored os.FileInfo
	if rel, ok := strings.CutPrefix(path, dir+"/"); ok && p.root != nil && ordinary && filepath.IsLocal(rel) && filepath.Clean(rel) == rel {
		anchored, _ = p.root.Stat(rel)
	}
	// Root.Stat can require permission to open a directory where the
	// ordinary lookup only needs traversal. It also rejects absolute links.
	if anchored == nil && !pathWithinRoot(dir, path) {
		return fileStamp{}, false
	}

	// A pinned descriptor alone does not establish that the current name
	// still points to this file under the same directory.
	live, err := os.Stat(path)
	if err != nil {
		return fileStamp{}, false
	}
	now, err := os.Stat(dir)
	prior := p.files[path]
	if err != nil || !os.SameFile(p.directory, now) ||
		anchored != nil && (!os.SameFile(anchored, live) || stampOf(anchored) != stampOf(live)) ||
		prior != nil && !os.SameFile(prior, live) {
		p.changed = true
		return fileStamp{}, false
	}
	p.files[path] = live
	return stampOf(live), true
}
