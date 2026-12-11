package dump

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBuildCachePreservesSupplementAfterFlatCleanup(t *testing.T) {
	for _, scenario := range []string{"force", "recover", "failed recovery"} {
		t.Run(scenario, func(t *testing.T) {
			dir, cache, cpath, _ := smallFlatShardFixture(t, 2)
			metadata, err := OpenDumpInfoMetadata(dir, cache)
			if err != nil {
				t.Fatal(err)
			}
			if err := metadata.Update(DumpInfoField{"extra", json.RawMessage("42")}); err != nil {
				t.Fatal(err)
			}
			if err := metadata.Close(); err != nil {
				t.Fatal(err)
			}
			summary := filepath.Join(cpath, "dump.json")
			checkSummary := func(modules int) {
				t.Helper()
				var fields struct {
					Extra   int
					Modules int
				}
				err := json.Unmarshal(readFlatFixtureFile(t, summary), &fields)
				if err != nil || fields.Extra != 42 || fields.Modules != modules {
					t.Fatalf("summary: %+v, expect extra=42, modules=%d, error %v", fields, modules, err)
				}
			}
			checkSummary(12)
			force := scenario == "force"
			if !force {
				meta := filepath.Join(cpath, "shard_0", "index_meta.json")
				if err := os.WriteFile(meta, []byte("damaged"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "failed recovery" {
				source := filepath.Join(dir, "CommonModules", "Fixture00001", "Ext", "Module.bsl")
				restore := denyModuleRead(t, source)
				if err := BuildCache(dir, cache, false); !errors.Is(err, os.ErrPermission) {
					t.Fatalf("recovering with unreadable source: %v", err)
				}
				restore()
				checkSummary(12)
			}
			mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "// newmetadatafixture\n")
			for attempt := 0; attempt < 2; attempt++ {
				if err := BuildCache(dir, cache, force && attempt == 0); err != nil {
					t.Fatal(err)
				}
				checkSummary(13)
				idx := migOpen(t, dir, cache, false)
				requireModuleHits(t, idx, "newmetadatafixture", "", "", map[string]string{
					"ОбщийМодуль.Added.Модуль": "// newmetadatafixture\n",
				})
				if err := idx.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestFlatRecoveryDetectsLostBoltBeforeOpening(t *testing.T) {
	for _, lost := range []bool{true, false} {
		name := "empty"
		if lost {
			name = "missing"
		}
		t.Run(name, func(t *testing.T) {
			for _, offline := range []bool{true, false} {
				label := "NewIndex"
				if offline {
					label = "BuildCache"
				}
				t.Run(label, func(t *testing.T) {
					dir, cache, cpath, previous := smallFlatShardFixture(t, 2)
					gen := generationDir(cpath, previous)
					neighbor := snapshotShardTree(t, []string{gen})
					store := filepath.Join(cpath, "shard_0", "store", "root.bolt")
					var err error
					if lost {
						err = os.Remove(store)
					} else {
						err = os.Truncate(store, 0)
					}
					if err != nil {
						t.Fatal(err)
					}
					if offline {
						if err := BuildCache(dir, cache, false); err != nil {
							t.Fatal(err)
						}
					}
					for attempt := 0; attempt < 2; attempt++ {
						idx := migOpen(t, dir, cache, false)
						requireModuleHits(t, idx, "fixturemissingmarker", "", "", map[string]string{
							"ОбщийМодуль.Fixture00001.Модуль": "// fixturemissingmarker\n",
						})
						physical := uint64(0)
						for _, shard := range idx.shards {
							count, err := shard.DocCount()
							if err != nil {
								t.Fatal(err)
							}
							physical += count
						}
						if idx.readOnly || physical != 12 || idx.ModuleCount() != 12 {
							t.Errorf("flat after recovery: readOnly=%v, physical=%d, modules=%d", idx.readOnly, physical, idx.ModuleCount())
						}
						if err := idx.Close(); err != nil {
							t.Fatal(err)
						}
					}
					if !sameSnapshot(snapshotShardTree(t, []string{gen}), neighbor) {
						t.Fatal("neighboring READY changed")
					}
				})
			}
		})
	}
}

func denyModuleRead(t *testing.T, path string) func() {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires enforcing Unix permission bits for this user")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	restore := func() {
		if err := os.Chmod(path, info.Mode().Perm()); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(restore)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("Stat must still succeed: %v", err)
	}
	if file, err := os.Open(path); !errors.Is(err, os.ErrPermission) {
		if file != nil {
			file.Close()
		}
		t.Fatalf("expected a real EACCES: %v", err)
	}
	return restore
}
