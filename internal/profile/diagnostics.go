package profile

import (
	"context"
	"database/sql"
	"errors"
)

type DiagnosticsSettings struct {
	Debug     bool
	Verbosity ServiceLogVerbosity
	Revision  int64
}

// ReadDiagnostics keeps profiles from older releases and shortcut trials readable.
func (s *Store) ReadDiagnostics(ctx context.Context) (DiagnosticsSettings, error) {
	settings := DiagnosticsSettings{Verbosity: ServiceDefault}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM sqlite_schema WHERE name='diagnostics_settings' AND type='table')`).Scan(&exists); err != nil || !exists {
		return settings, databaseError(err)
	}
	err := s.db.QueryRowContext(ctx, `SELECT debug,verbosity,revision FROM diagnostics_settings WHERE id=1`).
		Scan(&settings.Debug, &settings.Verbosity, &settings.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return settings, nil
	}
	return settings, databaseError(err)
}

func (s *Store) SaveDiagnostics(ctx context.Context, settings DiagnosticsSettings) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, databaseError(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS diagnostics_settings (
		id INTEGER PRIMARY KEY CHECK(id=1), debug INTEGER NOT NULL CHECK(debug IN (0,1)),
		verbosity TEXT NOT NULL CHECK(verbosity IN ('default','verbose','quiet')), revision INTEGER NOT NULL)`); err != nil {
		return 0, databaseError(err)
	}
	statement := `INSERT INTO diagnostics_settings(id,debug,verbosity,revision) VALUES(1,?,?,1) ON CONFLICT(id) DO NOTHING`
	args := []any{settings.Debug, settings.Verbosity}
	if settings.Revision != 0 {
		statement = `UPDATE diagnostics_settings SET debug=?,verbosity=?,revision=revision+1 WHERE id=1 AND revision=?`
		args = append(args, settings.Revision)
	}
	result, err := tx.ExecContext(ctx, statement, args...)
	if err := changed(result, err); err != nil {
		return 0, err
	}
	return settings.Revision + 1, databaseError(tx.Commit())
}
