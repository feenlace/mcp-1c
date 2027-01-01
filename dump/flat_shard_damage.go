package dump

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/blevesearch/bleve/v2/util"
	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
)

func flatShardToDiagnose(err error) (int, bool) {
	var openErr cachedShardOpenError
	var closeErr cachedShardCloseError
	ok := errors.As(err, &openErr) && !errors.As(err, &closeErr) &&
		!confirmedFlatShardDamage(err) && !errors.Is(err, errDamagedShard) &&
		!errors.Is(err, os.ErrPermission) && !errors.Is(err, bolterrors.ErrTimeout)
	return openErr.number, ok
}

var (
	errFlatZapUnverified      = errors.New("cannot verify the active flat zap segment")
	errFlatZapVersionMismatch = errors.New("active flat zap segment version differs from its snapshot")
)

// A failure to inspect the shard leaves the original open error in charge.
func flatShardHasZapVersionMismatch(shard string) (confirmed bool) {
	defer func() {
		if recover() != nil {
			confirmed = false
		}
	}()
	listed, err := os.Lstat(shard)
	if err != nil || !listed.IsDir() {
		return false
	}
	root, err := os.OpenRoot(shard)
	if err != nil {
		return false
	}
	defer func() { confirmed = root.Close() == nil && confirmed }()
	if opened, err := root.Stat("."); err != nil || !os.SameFile(listed, opened) {
		return false
	}
	listed, err = root.Lstat("store")
	if err != nil || !listed.IsDir() {
		return false
	}
	store, err := root.OpenRoot("store")
	if err != nil {
		return false
	}
	defer func() { confirmed = store.Close() == nil && confirmed }()
	if opened, err := store.Stat("."); err != nil || !os.SameFile(listed, opened) {
		return false
	}

	timeout, _ := time.ParseDuration(defaultBoltTimeout)
	var rootBolt *os.File
	db, err := bolt.Open("root.bolt", 0, &bolt.Options{
		ReadOnly: true,
		Timeout:  timeout,
		OpenFile: func(name string, _ int, _ os.FileMode) (*os.File, error) {
			file, err := openFlatCacheFile(store, name)
			rootBolt = file
			return file, err
		},
	})
	if err != nil {
		return false
	}
	defer func() { confirmed = db.Close() == nil && confirmed }()
	err = db.View(func(tx *bolt.Tx) error {
		if info, err := rootBolt.Stat(); err != nil || info.Size() < tx.Size() {
			return errFlatZapUnverified
		}
		snapshots := tx.Bucket(util.BoltSnapshotsBucket)
		if snapshots == nil {
			return errFlatZapUnverified
		}
		key, _ := snapshots.Cursor().Last()
		latest := snapshots.Bucket(key)
		if latest == nil {
			return errFlatZapUnverified
		}
		meta := latest.Bucket(util.BoltMetaDataKey)
		if meta == nil || string(meta.Get(util.BoltMetaDataSegmentTypeKey)) != "zap" {
			return errFlatZapUnverified
		}
		version := meta.Get(util.BoltMetaDataSegmentVersionKey)
		if len(version) != binary.MaxVarintLen32 || binary.BigEndian.Uint32(version) != zapSegmentVersion {
			return errFlatZapUnverified
		}
		return latest.ForEach(func(key, value []byte) error {
			if key[0] == util.BoltMetaDataKey[0] || key[0] == util.BoltInternalKey[0] {
				return nil
			}
			segment := latest.Bucket(key)
			if value != nil || segment == nil {
				return errFlatZapUnverified
			}
			return checkFlatZapFooter(store, string(segment.Get(util.BoltPathKey)))
		})
	})
	return errors.Is(err, errFlatZapVersionMismatch)
}

func checkFlatZapFooter(store *os.Root, name string) (err error) {
	stem, ok := strings.CutSuffix(name, ".zap")
	id, parseErr := strconv.ParseUint(stem, 16, 64)
	if !ok || parseErr != nil || fmt.Sprintf("%012x.zap", id) != name {
		return errFlatZapUnverified
	}
	file, err := openFlatCacheFile(store, name)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errFlatZapUnverified
		}
	}()
	var footer [8]byte
	info, err := file.Stat()
	if err != nil || info.Size() < int64(len(footer)) {
		return errFlatZapUnverified
	}
	if _, err := file.ReadAt(footer[:], info.Size()-int64(len(footer))); err != nil {
		return err
	}
	if binary.BigEndian.Uint32(footer[:4]) != zapSegmentVersion {
		return errFlatZapVersionMismatch
	}
	return nil
}

func openFlatCacheFile(root *os.Root, name string) (*os.File, error) {
	listed, err := root.Lstat(name)
	if err != nil || !listed.Mode().IsRegular() {
		return nil, errFlatZapUnverified
	}
	file, err := root.OpenFile(name, os.O_RDONLY|nonblockOpenFlag, 0)
	if err != nil {
		return nil, err
	}
	current, err := file.Stat()
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(listed, current) {
		_ = file.Close()
		return nil, errFlatZapUnverified
	}
	return file, nil
}
