package dump

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2/util"
	bolt "go.etcd.io/bbolt"
)

func TestFlatZapMissingActiveSegmentRebuildsWithoutAdoptingUnrelatedDamage(t *testing.T) {
	dir, cache, cpath, active := flatZapFixture(t)
	shards := cacheShardDirs(cpath)
	manifest, err := LoadManifest(cpath)
	if err != nil || manifest == nil {
		t.Fatalf("flat manifest: %v", err)
	}
	unreferenced := filepath.Join(filepath.Dir(active), "0000000000ff.zap")
	if err := os.WriteFile(unreferenced, breakSegmentFooter(readFlatFixtureFile(t, active)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(active); err != nil {
		t.Fatal(err)
	}
	var openErr cachedShardOpenError
	if err := verifyFlatShards(shards, manifest); !errors.As(err, &openErr) || openErr.number != 0 || errors.Is(err, errDamagedShard) {
		t.Fatalf("a missing active segment must fail opening without certifying damage: %v", err)
	}

	before := snapshotShardTree(t, shards)
	manifestBytes := readFlatFixtureFile(t, manifestPath(cpath))
	gen := mustPrepareServeGeneration(t, dir, cache)
	if gen.cacheUse != CacheBuilt {
		gen.Release()
		t.Fatal("serve did not build a separate generation from the dump")
	}
	idx := NewServePlaceholder(dir)
	idx.FinishServeOpen(cache, gen, nil)
	defer idx.Close()
	if !idx.Ready() || !GenerationReady(dir, cache, gen.Gensig()) {
		t.Fatalf("replacement generation was not opened: %v", idx.BuildError())
	}
	requireModuleHits(t, idx, "witnessflatsegment", "", "", map[string]string{
		"ОбщийМодуль.Witness.Модуль": "// witnessflatsegment\n",
	})
	requireIntactFlat(t, cpath, shards, before, manifestBytes)
}

func TestFlatZapDiagnosticRefusesExternalSegmentLink(t *testing.T) {
	_, _, cpath, active := flatZapFixture(t)
	shard := cacheShardDirs(cpath)[0]
	broken := breakSegmentFooter(readFlatFixtureFile(t, active))
	if err := os.WriteFile(active, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	if !flatShardHasZapVersionMismatch(shard) {
		t.Fatal("fixture did not establish the active segment mismatch before replacing it")
	}
	outside := filepath.Join(t.TempDir(), filepath.Base(active))
	if err := os.Rename(active, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, active); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if flatShardHasZapVersionMismatch(shard) {
		t.Fatal("a symlink outside the shard established a format mismatch")
	}
}

func TestFlatZapDiagnosticRefusesForeignSnapshotVersion(t *testing.T) {
	_, _, cpath, active := flatZapFixture(t)
	shard := cacheShardDirs(cpath)[0]
	if err := os.WriteFile(active, breakSegmentFooter(readFlatFixtureFile(t, active)), 0o600); err != nil {
		t.Fatal(err)
	}
	if !flatShardHasZapVersionMismatch(shard) {
		t.Fatal("fixture did not establish the current snapshot mismatch")
	}
	db, err := bolt.Open(filepath.Join(shard, "store", "root.bolt"), 0o600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		snapshots := tx.Bucket(util.BoltSnapshotsBucket)
		key, _ := snapshots.Cursor().Last()
		meta := snapshots.Bucket(key).Bucket(util.BoltMetaDataKey)
		var version [binary.MaxVarintLen32]byte
		binary.BigEndian.PutUint32(version[:], zapSegmentVersion-1)
		return meta.Put(util.BoltMetaDataSegmentVersionKey, version[:])
	})
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	if flatShardHasZapVersionMismatch(shard) {
		t.Fatal("a foreign-format snapshot was classified as current damage")
	}
}

func flatZapFixture(t *testing.T) (dir, cache, cpath, active string) {
	t.Helper()
	dir, cache = t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Witness/Ext/Module.bsl", "// witnessflatsegment\n")
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	cpath, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	shards := cacheShardDirs(cpath)
	if len(shards) != 1 {
		t.Fatalf("want one shard in the flat fixture, got %d", len(shards))
	}
	store := filepath.Join(shards[0], "store")
	db, err := bolt.Open(filepath.Join(store, "root.bolt"), 0o600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	err = db.View(func(tx *bolt.Tx) error {
		snapshots := tx.Bucket(util.BoltSnapshotsBucket)
		if snapshots == nil {
			return errors.New("fixture has no persisted snapshots")
		}
		cursor := snapshots.Cursor()
		key, _ := cursor.First()
		snapshot := snapshots.Bucket(key)
		next, _ := cursor.Next()
		if snapshot == nil || next != nil {
			return errors.New("expected one persisted snapshot in the fixture")
		}
		return snapshot.ForEach(func(key, value []byte) error {
			if child := snapshot.Bucket(key); child != nil {
				if name := child.Get(util.BoltPathKey); len(name) != 0 {
					if active != "" {
						return errors.New("expected one referenced segment in the fixture")
					}
					active = filepath.Join(store, string(name))
				}
			}
			return nil
		})
	})
	if err := errors.Join(err, db.Close()); err != nil || active == "" {
		t.Fatalf("locating the snapshot's active segment: %v", err)
	}
	return dir, cache, cpath, active
}
