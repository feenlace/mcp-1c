package dump

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blevesearch/bleve/v2"
)

const (
	generationSeedVersion   = 1
	maxGenerationDeltaDepth = 8
	maxGenerationDeltaPaths = 64
	maxGenerationDeltaBytes = 8 << 20
)

type generationCertificate struct {
	depth    int
	manifest string
}

func saveCertifiedManifest(dir string, manifest *Manifest, depth int) (*generationCertificate, error) {
	data, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	if err := saveManifestBytes(dir, data); err != nil {
		return nil, err
	}
	return &generationCertificate{depth: depth, manifest: generationDigest(data)}, nil
}

func generationDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (input generationInput) generationManifest() *Manifest {
	paths := make([]string, 0, len(input.files))
	for _, file := range input.files {
		if link, ok := input.links[file.rel]; !ok || link.target != "" {
			paths = append(paths, file.rel)
		}
	}
	ids := assignBSLDocIDs(paths, input.layout)
	manifest := &Manifest{
		Version: manifestVersion, SchemaVersion: dumpIndexSchemaVersion, ZapVersion: zapSegmentVersion,
		Files: make(map[string]FileEntry, len(paths)),
	}
	for _, file := range input.files {
		id, ok := ids[file.rel]
		if !ok {
			continue
		}
		stamp := fileStamp{modTime: file.mod, size: file.size}
		if link, ok := input.links[file.rel]; ok {
			stamp = link.stamp
		}
		manifest.Files[file.rel] = FileEntry{ModTime: stamp.modTime, Size: stamp.size, DocID: id}
	}
	return manifest
}

// Every shard reads its own documents, so each digest has exactly one writer.
type sampledGenerationModule struct {
	rel    string
	stamp  fileStamp
	digest string
}

type sampledGenerationSource struct {
	root    *os.Root
	modules map[string]*sampledGenerationModule
	certify bool
}

func (s *sampledGenerationSource) read(id string) (string, error) {
	module := s.modules[id]
	path := filepath.FromSlash(module.rel)
	sampled, err := readStampedModule(path, s.root.Open, &module.stamp)
	if err != nil {
		return "", err
	}
	if s.certify {
		module.digest = generationDigest(sampled.data)
	}
	return stripBOM(string(sampled.data)), nil
}

func validGenerationHex(value string, length int) bool {
	if len(value) != length {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Seed admission is stricter than ordinary warm attachment. The added READY
// fields attest to the manifest produced by the same reads as the shard data.
func readGenerationCertificate(dir, sig string) (generationCertificate, time.Time, bool) {
	var cert generationCertificate
	info, err := os.Lstat(readySentinelPath(dir))
	if err != nil || !info.Mode().IsRegular() {
		return cert, time.Time{}, false
	}
	body, err := os.ReadFile(readySentinelPath(dir))
	if err != nil {
		return cert, time.Time{}, false
	}
	fields := make(map[string]string)
	for line := range strings.SplitSeq(string(body), "\n") {
		if key, val, ok := strings.Cut(line, "="); ok {
			fields[key] = val
		}
	}
	depth, err := strconv.Atoi(fields["delta_depth"])
	if err != nil || depth < 0 || depth > maxGenerationDeltaDepth ||
		fields["gensig"] != sig ||
		fields["gensig_version"] != strconv.Itoa(genSigVersion) ||
		fields["schema_version"] != strconv.Itoa(dumpIndexSchemaVersion) ||
		fields["zap_version"] != strconv.Itoa(zapSegmentVersion) ||
		fields["seed_version"] != strconv.Itoa(generationSeedVersion) ||
		!validGenerationHex(fields["manifest_sha256"], sha256.Size*2) {
		return cert, time.Time{}, false
	}
	return generationCertificate{depth: depth, manifest: fields["manifest_sha256"]}, info.ModTime(), true
}

func latestGenerationSeed(cpath, target string) string {
	dirs, _ := os.ReadDir(generationsDir(cpath))
	var selected string
	var newest time.Time
	for _, dir := range dirs {
		name := dir.Name()
		if !dir.IsDir() || name == target || !validGenerationHex(name, 16) {
			continue
		}
		_, ready, ok := readGenerationCertificate(generationDir(cpath, name), name)
		if ok && (ready.After(newest) || ready.Equal(newest) && name > selected) {
			selected, newest = name, ready
		}
	}
	return selected
}

func loadSeedManifest(dir string, cert generationCertificate) (*Manifest, error) {
	path := manifestPath(dir)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("seed manifest is unavailable or not regular")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if generationDigest(data) != cert.manifest {
		return nil, fmt.Errorf("seed manifest does not match READY")
	}
	manifest, err := decodeManifest(data)
	if err != nil {
		return nil, err
	}
	if manifest == nil || manifest.SchemaVersion != dumpIndexSchemaVersion ||
		manifest.ZapVersion != zapSegmentVersion || len(manifest.Files) == 0 {
		return nil, fmt.Errorf("incompatible seed manifest")
	}
	ids := make(map[string]bool, len(manifest.Files))
	for rel, file := range manifest.Files {
		if !fs.ValidPath(rel) || !strings.HasSuffix(strings.ToLower(rel), ".bsl") ||
			file.Size < 0 || file.DocID == "" || NFC(file.DocID) != file.DocID ||
			ids[file.DocID] || !validGenerationHex(file.SHA256, sha256.Size*2) {
			return nil, fmt.Errorf("invalid seed manifest entry")
		}
		ids[file.DocID] = true
	}
	return manifest, nil
}

type generationDeltaBudget struct {
	paths, limit int
	bytes        int64
}

func (b *generationDeltaBudget) add(before, after int64) bool {
	b.paths++
	if b.paths > b.limit || before > maxGenerationDeltaBytes-b.bytes ||
		after > maxGenerationDeltaBytes-b.bytes-before {
		return false
	}
	b.bytes += before + after
	return true
}

type generationEdit struct {
	id, content string
	deleted     bool
}

var errGenerationDeltaIneligible = errors.New("generation requires a full build")

func planGenerationEdits(input generationInput, dumpDir string, old, target *Manifest, count int) ([][]generationEdit, error) {
	budget := generationDeltaBudget{limit: min(maxGenerationDeltaPaths, max(len(old.Files), len(target.Files))/4)}
	edits := make([][]generationEdit, count)
	changedStamps := make(map[string]bool)
	liveIDs := make(map[string]bool, len(target.Files))
	for rel, after := range target.Files {
		liveIDs[after.DocID] = true
		before, exists := old.Files[rel]
		if exists && before.DocID != after.DocID {
			return nil, errGenerationDeltaIneligible
		}
		if !exists || before.ModTime != after.ModTime || before.Size != after.Size {
			if !budget.add(before.Size, after.Size) {
				return nil, errGenerationDeltaIneligible
			}
			changedStamps[rel] = true
		}
	}
	for rel, before := range old.Files {
		if _, exists := target.Files[rel]; exists {
			continue
		}
		if !budget.add(before.Size, 0) {
			return nil, errGenerationDeltaIneligible
		}
		if !liveIDs[before.DocID] {
			shard := shardForID(before.DocID, count)
			edits[shard] = append(edits[shard], generationEdit{id: before.DocID, deleted: true})
		}
	}

	root, err := os.OpenRoot(dumpDir)
	if err != nil {
		return nil, generationSourceError{err}
	}
	defer root.Close()
	ctx := input.context()
	workers := min(count, runtime.GOMAXPROCS(0), 4)
	results := make([]struct {
		digest string
		err    error
		buf    []byte
	}, workers)
	for i := range results {
		results[i].buf = make([]byte, 32<<10)
	}
	for start := 0; start < len(input.files); start += workers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch := input.files[start:min(start+workers, len(input.files))]
		read := func(i int) {
			result := &results[i]
			if err := ctx.Err(); err != nil {
				result.err = err
				return
			}
			rel := batch[i].rel
			entry := target.Files[rel]
			path := filepath.FromSlash(rel)
			result.digest, result.err = retryModuleRead(path, func() (string, error) {
				return fingerprintModule(root, path, fileStamp{modTime: entry.ModTime, size: entry.Size}, result.buf)
			})
		}
		if len(batch) == 1 {
			read(0)
		} else {
			var readers sync.WaitGroup
			for i := range batch {
				readers.Go(func() { read(i) })
			}
			readers.Wait()
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Prefer a known source movement to errors that could allow a full rebuild.
		var readErr error
		for i := range batch {
			err := results[i].err
			if errors.Is(err, ErrGenerationSourceMoved) {
				return nil, generationSourceError{err}
			}
			if err != nil && readErr == nil {
				readErr = err
			}
		}
		if readErr != nil {
			return nil, generationSourceError{readErr}
		}
		for i, f := range batch {
			entry := target.Files[f.rel]
			prior := old.Files[f.rel]
			entry.SHA256 = results[i].digest
			target.Files[f.rel] = entry
			if prior.SHA256 == entry.SHA256 {
				continue
			}
			if !changedStamps[f.rel] && !budget.add(prior.Size, entry.Size) {
				return nil, errGenerationDeltaIneligible
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			path := filepath.FromSlash(f.rel)
			content, err := retryModuleRead(path, func() ([]byte, error) {
				return readBoundedModule(root, path, entry.Size)
			})
			if err != nil {
				return nil, generationSourceError{err}
			}
			if generationDigest(content) != entry.SHA256 {
				return nil, fmt.Errorf("%w: content of %q changed after fingerprinting", ErrGenerationSourceMoved, f.rel)
			}
			shard := shardForID(entry.DocID, count)
			edits[shard] = append(edits[shard], generationEdit{id: entry.DocID, content: stripBOM(string(content))})
		}
	}
	return edits, nil
}

func fingerprintModule(root *os.Root, path string, expected fileStamp, buf []byte) (string, error) {
	file, err := root.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	stamp, err := moduleReadStamp(file, &expected)
	if err != nil {
		return "", err
	}
	digest := sha256.New()
	n, err := io.CopyBuffer(digest, io.LimitReader(file, stamp.size), buf)
	if err != nil {
		return "", err
	}
	var extra [1]byte
	if count, err := file.Read(extra[:]); count != 0 || n != stamp.size {
		return "", fmt.Errorf("%w: size of %q changed during fingerprinting", ErrGenerationSourceMoved, path)
	} else if err != io.EOF {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// Only files budgeted for replacement reach this read. Bound the allocation
// even if a file grows after its fingerprint has been computed.
func readBoundedModule(root *os.Root, path string, size int64) ([]byte, error) {
	file, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, size+1))
}

func numericGenerationShards(dir string, count int) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	paths, err := numberedShardPaths(dir, entries, count)
	if err != nil {
		return nil, err
	}
	for i, path := range paths {
		meta, err := os.Lstat(filepath.Join(path, "index_meta.json"))
		if err != nil || !meta.Mode().IsRegular() {
			return nil, fmt.Errorf("invalid metadata for seed shard %d", i)
		}
		storePath := filepath.Join(path, "store")
		store, err := os.Lstat(storePath)
		if err != nil || !store.IsDir() {
			return nil, fmt.Errorf("invalid store for seed shard %d", i)
		}
		members, err := os.ReadDir(storePath)
		if err != nil {
			return nil, err
		}
		for _, member := range members {
			if !member.Type().IsRegular() {
				return nil, fmt.Errorf("nonregular seed shard member %q", member.Name())
			}
		}
	}
	return paths, nil
}

func generationShardCounts(manifest *Manifest, count int) []uint64 {
	counts := make([]uint64, count)
	for _, file := range manifest.Files {
		counts[shardForID(file.DocID, count)]++
	}
	return counts
}

func validateShardCount(shard bleve.Index, expected uint64) error {
	actual, err := shard.DocCount()
	if err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("%w: document count %d does not match manifest count %d", errShardSetMismatch, actual, expected)
	}
	return nil
}

var copyGenerationShard = func(shard bleve.Index, dst string) error {
	copyable, ok := shard.(bleve.IndexCopyable)
	if !ok {
		return fmt.Errorf("seed shard cannot be copied")
	}
	return copyable.CopyTo(bleve.FileSystemDirectory(dst))
}

// recoverSeedDamage turns a panic of Bleve on a damaged seed segment into an error, which leads to a full build.
func recoverSeedDamage(err *error) {
	if value := recover(); value != nil {
		*err = fmt.Errorf("damaged seed shard: %v", value)
	}
}

func copySeedShard(source, target string, expected uint64) (err error) {
	defer recoverSeedDamage(&err)
	shards, err := openCachedShards([]string{source}, true, defaultBoltTimeout)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, shards[0].Close()) }()
	if err := validateShardCount(shards[0], expected); err != nil {
		return err
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		return err
	}
	return copyGenerationShard(shards[0], target)
}

func updatePrivateShard(target string, edits []generationEdit) (err error) {
	defer recoverSeedDamage(&err) // the copy inherits the damage of the seed
	shard, err := bleve.OpenUsing(target, map[string]any{
		"read_only": false, "unsafe_batch": false, "bolt_timeout": defaultBoltTimeout,
		"scorchPersisterOptions": map[string]any{"PersisterNapTimeMSec": 0},
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, shard.Close()) }()
	batch := shard.NewBatch()
	for _, edit := range edits {
		if edit.deleted {
			batch.Delete(edit.id)
		} else if err := batch.Index(edit.id, bslDocumentFor(parseModuleName(edit.id), edit.content)); err != nil {
			return err
		}
	}
	return shard.Batch(batch)
}

func verifyPrivateShard(target string, expected uint64) (err error) {
	shards, err := openCachedShards([]string{target}, true, defaultBoltTimeout)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, shards[0].Close()) }()
	return validateShardCount(shards[0], expected)
}

func buildIncrementalGeneration(input generationInput, dumpDir, seedDir, seedSig, targetDir string) (*generationCertificate, error) {
	if !input.regular || len(input.files) == 0 || !validGenerationHex(seedSig, 16) {
		return nil, errGenerationDeltaIneligible
	}
	info, err := os.Lstat(seedDir)
	if err != nil || !info.IsDir() {
		return nil, errGenerationDeltaIneligible
	}
	reg, err := registerReader(seedDir)
	if err != nil {
		return nil, err
	}
	defer reg.Close()
	cert, _, ok := readGenerationCertificate(seedDir, seedSig)
	if !ok || cert.depth == maxGenerationDeltaDepth {
		return nil, errGenerationDeltaIneligible
	}
	old, err := loadSeedManifest(seedDir, cert)
	if err != nil {
		return nil, err
	}
	count := shardCount(len(input.files))
	if count != shardCount(len(old.Files)) {
		return nil, errGenerationDeltaIneligible
	}
	paths, err := numericGenerationShards(seedDir, count)
	if err != nil {
		return nil, err
	}
	if err := checkGenerationFileSizes(seedDir); err != nil {
		return nil, err
	}
	target := input.generationManifest()
	edits, err := planGenerationEdits(input, dumpDir, old, target, count)
	if err != nil {
		return nil, err
	}
	oldCounts, newCounts := generationShardCounts(old, count), generationShardCounts(target, count)
	progress := input.progress.begin(IndexBuilding, len(target.Files))
	ctx := input.context()
	for i, source := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !protectedRegistration(reg) {
			return nil, fmt.Errorf("lost seed claim before copying shard %d", i)
		}
		dst := filepath.Join(targetDir, filepath.Base(source))
		if err := copySeedShard(source, dst, oldCounts[i]); err != nil {
			return nil, fmt.Errorf("copying seed shard %d: %w", i, err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Check now rather than waiting for the heartbeat to detect a missing claim.
		reg.touch(time.Now())
		if !protectedRegistration(reg) {
			return nil, fmt.Errorf("lost seed claim while copying shard %d", i)
		}
		if len(edits[i]) != 0 {
			if err := updatePrivateShard(dst, edits[i]); err != nil {
				return nil, fmt.Errorf("updating private shard %d: %w", i, err)
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := verifyPrivateShard(dst, newCounts[i]); err != nil {
			return nil, fmt.Errorf("verifying private shard %d: %w", i, err)
		}
		progress.processed.Add(int64(newCounts[i]))
	}
	return saveCertifiedManifest(targetDir, target, cert.depth+1)
}
