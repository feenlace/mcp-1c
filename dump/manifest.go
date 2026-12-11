package dump

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

const manifestVersion = 1
const manifestFileName = "manifest.json"

// FileEntry tracks metadata for a single BSL file in the manifest.
type FileEntry struct {
	ModTime int64  `json:"m"`
	Size    int64  `json:"s"`
	DocID   string `json:"d"`
	SHA256  string `json:"sha256,omitempty"`
}

// Manifest tracks mtime+size per BSL file to detect changes for incremental indexing.
//
// SchemaVersion/ZapVersion stamp the index schema and on-disk zap format the cache
// was built with (see the BUMP PROTOCOL in generation.go). They let the
// legacy-flat → generation migration verify the existing flat shards are
// format-compatible with the current binary before adopting them. A manifest
// written before stamping carries neither field (both unmarshal to 0); the
// schemaVersion()/zapVersion() accessors map a 0 to the frozen baseline.
type Manifest struct {
	Version       int                  `json:"v"`
	SchemaVersion int                  `json:"sv,omitempty"`
	ZapVersion    int                  `json:"zv,omitempty"`
	Files         map[string]FileEntry `json:"f"` // key = relative path (forward-slash normalized)
}

// schemaVersion returns the index schema version the manifest was built with,
// mapping an unstamped (0) legacy manifest to the frozen baseline.
func (m *Manifest) schemaVersion() int {
	if m.SchemaVersion == 0 {
		return baselineSchemaVersion
	}
	return m.SchemaVersion
}

// zapVersion returns the on-disk zap segment version the manifest was built with,
// mapping an unstamped (0) legacy manifest to the frozen baseline.
func (m *Manifest) zapVersion() int {
	if m.ZapVersion == 0 {
		return baselineZapVersion
	}
	return m.ZapVersion
}

// DiffResult describes what changed between the manifest and the current filesystem.
type DiffResult struct {
	Added    []string // relative paths of new files
	Modified []string // relative paths of changed files (mtime or size differ)
	Deleted  []string // relative paths removed from disk
}

// Empty reports whether no changes were detected.
func (d *DiffResult) Empty() bool {
	return len(d.Added) == 0 && len(d.Modified) == 0 && len(d.Deleted) == 0
}

// manifestPath returns the full path to manifest.json inside the cache directory.
func manifestPath(cacheDir string) string {
	return filepath.Join(cacheDir, manifestFileName)
}

// LoadManifest reads a manifest from the cache directory.
// Returns nil, nil if the file does not exist (first run or after --reindex).
func LoadManifest(cacheDir string) (*Manifest, error) {
	data, err := os.ReadFile(manifestPath(cacheDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading manifest: %w", err)
	}

	return decodeManifest(data)
}

func decodeManifest(data []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parsing manifest: %w", err)
	}

	if m.Version != manifestVersion {
		// Incompatible version — treat as missing.
		return nil, nil
	}

	return &m, nil
}

// Save writes the manifest to the cache directory atomically.
func (m *Manifest) Save(cacheDir string) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("marshaling manifest: %w", err)
	}

	return saveManifestBytes(cacheDir, data)
}

func saveManifestBytes(cacheDir string, data []byte) error {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return fmt.Errorf("creating cache dir for manifest: %w", err)
	}

	target := manifestPath(cacheDir)
	tmp := target + ".tmp"

	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("writing manifest tmp: %w", err)
	}

	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("renaming manifest: %w", err)
	}

	return nil
}

// Diff walks dumpDir and compares the current BSL files against the manifest.
// Returns which files were added, modified, or deleted.
func (m *Manifest) Diff(dumpDir string) (*DiffResult, error) {
	return m.diff(dumpDir, nil)
}

func (m *Manifest) diff(dumpDir string, include func(rel, path string, entry fs.DirEntry) bool) (*DiffResult, error) {
	result := &DiffResult{}
	seen := make(map[string]bool, len(m.Files))

	err := filepath.WalkDir(dumpDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".bsl") {
			return nil
		}

		rel, err := filepath.Rel(dumpDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if include != nil && !include(rel, path, d) {
			return nil
		}
		seen[rel] = true

		info, err := d.Info()
		if err != nil {
			return err
		}

		existing, ok := m.Files[rel]
		if !ok {
			result.Added = append(result.Added, rel)
			return nil
		}

		// No persisted flat stamp proves the identity of a link's previous
		// target. Re-read admitted links when updating a legacy flat index.
		if info.Mode()&fs.ModeSymlink != 0 || existing.ModTime != info.ModTime().UnixMilli() || existing.Size != info.Size() {
			result.Modified = append(result.Modified, rel)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking dump dir for diff: %w", err)
	}

	// Files present in manifest but not on disk.
	for rel := range m.Files {
		if !seen[rel] {
			result.Deleted = append(result.Deleted, rel)
		}
	}

	return result, nil
}

// diffAndPaths uses the cold loader's file eligibility for both the diff and
// the whole-inventory document ID assignment.
func (m *Manifest) diffAndPaths(dir string) (*DiffResult, []string, error) {
	var paths []string
	diff, err := m.diff(dir, func(rel, path string, entry fs.DirEntry) bool {
		if !indexableBSLPath(dir, path, entry.Type()) {
			return false
		}
		paths = append(paths, rel)
		return true
	})
	return diff, paths, err
}

func (m *Manifest) sameRevision(prior *Manifest) bool {
	return m.Version == prior.Version && m.SchemaVersion == prior.SchemaVersion &&
		m.ZapVersion == prior.ZapVersion && maps.Equal(m.Files, prior.Files)
}

// buildManifest compares current file metadata with readStamps when provided.
// pathToDocID maps relative paths (forward-slash) to their document IDs.
func buildManifest(ctx context.Context, dumpDir string, pathToDocID map[string]string, readStamps map[string]*fileStamp) (*Manifest, error) {
	m := &Manifest{
		Version:       manifestVersion,
		SchemaVersion: dumpIndexSchemaVersion,
		ZapVersion:    zapSegmentVersion,
		Files:         make(map[string]FileEntry, len(pathToDocID)),
	}

	for relPath, docID := range pathToDocID {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		absPath := filepath.Join(dumpDir, filepath.FromSlash(relPath))
		info, err := os.Stat(absPath)
		if err != nil {
			if readStamps != nil && os.IsNotExist(err) {
				return nil, fmt.Errorf("%w: stat %q: %w", ErrGenerationSourceMoved, relPath, err)
			}
			return nil, fmt.Errorf("stat %q: %w", relPath, err)
		}
		stamp := stampOf(info)
		if readStamps != nil {
			readStamp := readStamps[docID]
			if readStamp == nil || *readStamp != stamp {
				return nil, fmt.Errorf("%w: %q changed after indexing", ErrGenerationSourceMoved, relPath)
			}
			stamp = *readStamp
		}
		m.Files[relPath] = FileEntry{ModTime: stamp.modTime, Size: stamp.size, DocID: docID}
	}

	return m, nil
}
