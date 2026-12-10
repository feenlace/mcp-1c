package dump

import (
	"cmp"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// bslWalkWorkers bounds the concurrent os.ReadDir calls of walkBSLFiles. On a
// 131 915-directory dump (Windows, NTFS, NVMe) 4 readers had the lowest median
// walk time of 2, 3, 4, 6, 8, 16 and 32; 3, 6 and 8 were close, 2 and 16 or
// more 50-80 % slower.
const bslWalkWorkers = 4

// bslFile is one .bsl file found by walkBSLFiles.
type bslFile struct {
	path  string      // root joined with the names, as filepath.WalkDir builds it
	rel   string      // slash-separated path relative to root
	entry fs.DirEntry // from the parent directory's read, as WalkDir passes it
}

// walkBSLFiles lists the .bsl files under root (name suffix, any case) in the
// order filepath.WalkDir visits them. A configuration dump has about one
// directory per file, so a sequential walk spends its time waiting for one
// os.ReadDir after another; here several directories are read at once.
//
// It keeps WalkDir's rules: the root is Lstat'ed and a root that is not a
// directory is not entered (it is listed itself if its name ends in .bsl); a
// symlink to a directory is not entered either (listed if named *.bsl). On a
// read error it returns the error of the directory WalkDir would have reached
// first. Unlike a WalkDir callback that stops at the first error, the rest of
// the tree is still read before the error is returned. Once ctx is done no
// reader starts another directory read (reads already started finish) and
// ctx's error is returned.
func walkBSLFiles(ctx context.Context, root string) ([]bslFile, error) {
	return walkBSLFilesWith(ctx, root, os.ReadDir)
}

// walkBSLFilesWith is walkBSLFiles reading directories with readDir; tests pass
// a reader that injects errors.
func walkBSLFilesWith(ctx context.Context, root string, readDir func(string) ([]fs.DirEntry, error)) ([]bslFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if !isBSLName(info.Name()) {
			return nil, nil
		}
		return []bslFile{{path: root, rel: ".", entry: fs.FileInfoToDirEntry(info)}}, nil
	}

	type dirJob struct{ path, rel string }
	type readErr struct {
		rel string
		err error
	}
	var (
		mu      sync.Mutex
		cond    = sync.NewCond(&mu)
		queue   = []dirJob{{path: root}}
		pending = 1 // directories queued or being read
		files   []bslFile
		errs    []readErr
		wg      sync.WaitGroup
	)
	for range bslWalkWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var found []bslFile
			for {
				mu.Lock()
				for len(queue) == 0 && pending > 0 {
					cond.Wait()
				}
				if pending == 0 {
					files = append(files, found...)
					mu.Unlock()
					return
				}
				job := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				mu.Unlock()

				// A cancelled walk drains the queue without reading.
				var entries []fs.DirEntry
				var err error
				if ctx.Err() == nil {
					entries, err = readDir(job.path)
				}
				var subdirs []dirJob
				for _, e := range entries {
					if !e.IsDir() && !isBSLName(e.Name()) {
						continue
					}
					rel := e.Name()
					if job.rel != "" {
						rel = job.rel + "/" + rel
					}
					path := filepath.Join(job.path, e.Name())
					if e.IsDir() {
						subdirs = append(subdirs, dirJob{path, rel})
					} else {
						found = append(found, bslFile{path, rel, e})
					}
				}

				mu.Lock()
				if err != nil {
					errs = append(errs, readErr{job.rel, err})
				}
				queue = append(queue, subdirs...)
				pending += len(subdirs) - 1
				mu.Unlock()
				// Wakes readers for the new directories or, once pending is
				// zero, all of them to exit.
				cond.Broadcast()
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if len(errs) > 0 {
		first := slices.MinFunc(errs, func(a, b readErr) int { return compareWalkOrder(a.rel, b.rel) })
		return nil, first.err
	}
	slices.SortFunc(files, func(a, b bslFile) int { return compareWalkOrder(a.rel, b.rel) })
	return files, nil
}

func isBSLName(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".bsl")
}

// compareWalkOrder orders slash-separated relative paths as filepath.WalkDir
// visits them: os.ReadDir sorts each directory by name, so the walk order is the
// order of the name sequences, which is byte order with '/' sorting below every
// byte a name can hold.
func compareWalkOrder(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] == b[i] {
			continue
		}
		if a[i] == '/' {
			return -1
		}
		if b[i] == '/' {
			return 1
		}
		return cmp.Compare(a[i], b[i])
	}
	return cmp.Compare(len(a), len(b))
}
