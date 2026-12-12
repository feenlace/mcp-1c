package profile

import (
	"context"
	"database/sql"
	"errors"
)

type ProjectSettings struct {
	Root, Platform, FileDB, OutputRoot string
	SharedWrite, SharedBuild           bool
	Revision                           int64
}

func (s *Store) ReadProject(ctx context.Context) (ProjectSettings, error) {
	var settings ProjectSettings
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM sqlite_schema WHERE name='project_settings' AND type='table')`).Scan(&exists); err != nil || !exists {
		return settings, databaseError(err)
	}
	err := s.db.QueryRowContext(ctx, `SELECT root,platform,file_db,output_root,shared_write,shared_build,revision
		FROM project_settings WHERE id=1`).Scan(&settings.Root, &settings.Platform, &settings.FileDB, &settings.OutputRoot,
		&settings.SharedWrite, &settings.SharedBuild, &settings.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return settings, nil
	}
	return settings, databaseError(err)
}

func (s *Store) SaveProject(ctx context.Context, settings ProjectSettings) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, databaseError(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS project_settings (
		id INTEGER PRIMARY KEY CHECK(id=1), root TEXT NOT NULL, platform TEXT NOT NULL, file_db TEXT NOT NULL,
		output_root TEXT NOT NULL, shared_write INTEGER NOT NULL CHECK(shared_write IN (0,1)),
		shared_build INTEGER NOT NULL CHECK(shared_build IN (0,1) AND shared_build<=shared_write), revision INTEGER NOT NULL)`); err != nil {
		return 0, databaseError(err)
	}
	statement := `INSERT INTO project_settings(id,root,platform,file_db,output_root,shared_write,shared_build,revision)
		VALUES(1,?,?,?,?,?,?,1) ON CONFLICT(id) DO NOTHING`
	args := []any{settings.Root, settings.Platform, settings.FileDB, settings.OutputRoot, settings.SharedWrite, settings.SharedBuild}
	if settings.Revision != 0 {
		statement = `UPDATE project_settings SET root=?,platform=?,file_db=?,output_root=?,shared_write=?,shared_build=?,
			revision=revision+1 WHERE id=1 AND revision=?`
		args = append(args, settings.Revision)
	}
	result, err := tx.ExecContext(ctx, statement, args...)
	if err := changed(result, err); err != nil {
		return 0, err
	}
	return settings.Revision + 1, databaseError(tx.Commit())
}
