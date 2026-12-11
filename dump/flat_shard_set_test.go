package dump

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// flatShardSetFixture builds a two-shard flat cache over 4000 modules plus one
// module, ОбщийМодуль.Marker<n>.Модуль with the word FlatShardMarker, that
// shardForID routes to shard_1.
func flatShardSetFixture(t *testing.T) (dir, cache string) {
	t.Helper()
	if shardCount(4001) != 2 {
		t.Skipf("4001 modules make %d shards on this runtime, not 2", shardCount(4001))
	}
	dir, cache = t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 4000)
	for i := 0; ; i++ {
		if shardForID(fmt.Sprintf("ОбщийМодуль.Marker%03d.Модуль", i), 2) == 1 {
			mkBSLFile(t, dir, fmt.Sprintf("CommonModules/Marker%03d/Ext/Module.bsl", i), "// FlatShardMarker\n")
			break
		}
	}
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	return dir, cache
}

// copyFlatCache copies the flat cache of dir from cache into a new cache dir.
func copyFlatCache(t *testing.T, dir, cache string) (copied, cpath string) {
	t.Helper()
	from, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	copied = t.TempDir()
	if cpath, err = CacheDir(dir, copied); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(cpath, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
	return copied, cpath
}

func shardMetaTime(t *testing.T, cpath string) time.Time {
	t.Helper()
	info, err := os.Stat(filepath.Join(cpath, "shard_0", "index_meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

// checkCompleteIndex requires every module in the shards and the marker in smart
// search, which reads only the shards.
func checkCompleteIndex(t *testing.T, idx *Index) {
	t.Helper()
	var docs uint64
	for _, shard := range idx.shards {
		n, err := shard.DocCount()
		if err != nil {
			t.Fatal(err)
		}
		docs += n
	}
	if docs != 4001 || len(idx.shards) != 2 {
		t.Fatalf("%d documents in %d shards, want 4001 in 2", docs, len(idx.shards))
	}
	if smart, _, _ := countAllModes(t, idx, "FlatShardMarker"); smart != 1 {
		t.Fatalf("smart search finds the marker in %d modules, want 1", smart)
	}
}

// A flat cache with a shard missing is neither opened as it is nor adopted as a
// generation: the flat open rebuilds it and the serve open builds a generation
// of its own. An intact cache, also after a flat update, opens without a rebuild.
func TestFlatCacheShardsMatchManifest(t *testing.T) {
	dir, cache := flatShardSetFixture(t)

	t.Run("shard missing/flat", func(t *testing.T) {
		copied, cpath := copyFlatCache(t, dir, cache)
		removeShard1(t, cpath)
		idx := migOpen(t, dir, copied, false)
		defer idx.Close()
		checkCompleteIndex(t, idx)
	})
	t.Run("shard missing/serve", func(t *testing.T) {
		copied, cpath := copyFlatCache(t, dir, cache)
		removeShard1(t, cpath)
		idx, err := OpenForServe(dir, copied)
		if err != nil {
			t.Fatal(err)
		}
		defer idx.Close()
		waitReady(t, idx, 60*time.Second)
		if err := idx.BuildError(); err != nil {
			t.Fatal(err)
		}
		checkCompleteIndex(t, idx)
		if len(cacheShardDirs(cpath)) == 0 {
			t.Fatal("the flat shards were adopted as the generation")
		}
	})
	t.Run("intact", func(t *testing.T) {
		copied, cpath := copyFlatCache(t, dir, cache)
		built := shardMetaTime(t, cpath)
		idx := migOpen(t, dir, copied, false)
		checkCompleteIndex(t, idx)
		idx.Close()
		if !shardMetaTime(t, cpath).Equal(built) {
			t.Fatal("an intact flat cache was rebuilt")
		}

		// A flat update that adds a module and removes another changes the
		// document counts of the shards and the manifest together: it is
		// applied without a rebuild, and the next open needs none either.
		mkBSLFile(t, dir, "CommonModules/FlatShardAdded/Ext/Module.bsl", "// FlatShardUpdate\n")
		if err := os.RemoveAll(filepath.Join(dir, "CommonModules", "Fixture00000")); err != nil {
			t.Fatal(err)
		}
		idx = migOpen(t, dir, copied, false)
		if smart, _, _ := countAllModes(t, idx, "FlatShardUpdate"); smart != 1 {
			t.Fatalf("the flat update was not applied: smart finds the added module %d times", smart)
		}
		idx.Close()
		if !shardMetaTime(t, cpath).Equal(built) {
			t.Fatal("the flat update rebuilt the cache")
		}
		idx = migOpen(t, dir, copied, false)
		defer idx.Close()
		checkCompleteIndex(t, idx)
		if !shardMetaTime(t, cpath).Equal(built) {
			t.Fatal("a flat cache was rebuilt after a flat update")
		}
	})
}

func removeShard1(t *testing.T, cpath string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(cpath, "shard_1")); err != nil {
		t.Fatal(err)
	}
}
