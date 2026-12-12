package profile

import (
	"context"
	"database/sql"
	"errors"
)

// DumpSettings is the selected local source and its transport restriction.
type DumpSettings struct {
	Path, Mode, CacheRoot string
	DeepScan              int
	Revision              int64
}

// ReadDump treats the optional settings table as empty in older profiles.
func (s *Store) ReadDump(ctx context.Context) (DumpSettings, error) {
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM sqlite_schema WHERE name='dump_settings' AND type='table')`).Scan(&exists); err != nil {
		return DumpSettings{}, databaseError(err)
	}
	if !exists {
		return DumpSettings{}, nil
	}
	var p DumpSettings
	err := s.db.QueryRowContext(ctx, "SELECT path,mode,cache_root,deep_scan,revision FROM dump_settings WHERE id=1").
		Scan(&p.Path, &p.Mode, &p.CacheRoot, &p.DeepScan, &p.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return DumpSettings{}, nil
	}
	return p, databaseError(err)
}

// SaveDump creates the optional storage only when a user applies a change.
func (s *Store) SaveDump(ctx context.Context, p DumpSettings) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, databaseError(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS dump_settings (
		id INTEGER PRIMARY KEY CHECK(id=1), path TEXT NOT NULL, mode TEXT NOT NULL
		CHECK(mode IN ('offline','http','epf')), cache_root TEXT NOT NULL,
		deep_scan INTEGER NOT NULL CHECK(deep_scan>0), revision INTEGER NOT NULL)`); err != nil {
		return 0, databaseError(err)
	}
	statement := "INSERT INTO dump_settings(id,path,mode,cache_root,deep_scan,revision) VALUES(1,?,?,?,?,1) ON CONFLICT(id) DO NOTHING"
	args := []any{p.Path, p.Mode, p.CacheRoot, p.DeepScan}
	if p.Revision != 0 {
		statement = "UPDATE dump_settings SET path=?,mode=?,cache_root=?,deep_scan=?,revision=revision+1 WHERE id=1 AND revision=?"
		args = append(args, p.Revision)
	}
	result, err := tx.ExecContext(ctx, statement, args...)
	if err := changed(result, err); err != nil {
		return 0, err
	}
	return p.Revision + 1, databaseError(tx.Commit())
}
