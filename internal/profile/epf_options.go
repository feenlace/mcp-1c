package profile

import (
	"context"
	"database/sql"
	"errors"
)

const EPFAutomatic = "automatic"
const EPFFile = "file"

type EPFOptions struct {
	Mode, Name, CodeFile, WebOrigin string
	Port, MaxResponseMiB            int
	TimeoutSeconds, Revision        int64
}

// ReadEPFOptions defaults to the historical automatic listener on older profiles.
func (s *Store) ReadEPFOptions(ctx context.Context) (EPFOptions, error) {
	options := EPFOptions{Mode: EPFAutomatic}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM sqlite_schema WHERE name='epf_options' AND type='table')`).Scan(&exists); err != nil || !exists {
		return options, databaseError(err)
	}
	err := s.db.QueryRowContext(ctx, `SELECT mode,name,port,code_file,web_origin,timeout_seconds,max_response_mib,revision
		FROM epf_options WHERE id=1`).Scan(&options.Mode, &options.Name, &options.Port, &options.CodeFile, &options.WebOrigin,
		&options.TimeoutSeconds, &options.MaxResponseMiB, &options.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return options, nil
	}
	return options, databaseError(err)
}

func (s *Store) SaveEPFOptions(ctx context.Context, options EPFOptions) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, databaseError(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS epf_options (
		id INTEGER PRIMARY KEY CHECK(id=1), mode TEXT NOT NULL CHECK(mode IN ('automatic','file')),
		name TEXT NOT NULL, port INTEGER NOT NULL CHECK(port BETWEEN 0 AND 65535),
		code_file TEXT NOT NULL, web_origin TEXT NOT NULL,
		timeout_seconds INTEGER NOT NULL CHECK(timeout_seconds>=0), max_response_mib INTEGER NOT NULL CHECK(max_response_mib>=0),
		revision INTEGER NOT NULL)`); err != nil {
		return 0, databaseError(err)
	}
	statement := `INSERT INTO epf_options(id,mode,name,port,code_file,web_origin,timeout_seconds,max_response_mib,revision)
		VALUES(1,?,?,?,?,?,?,?,1) ON CONFLICT(id) DO NOTHING`
	args := []any{options.Mode, options.Name, options.Port, options.CodeFile, options.WebOrigin, options.TimeoutSeconds, options.MaxResponseMiB}
	if options.Revision != 0 {
		statement = `UPDATE epf_options SET mode=?,name=?,port=?,code_file=?,web_origin=?,timeout_seconds=?,max_response_mib=?,
			revision=revision+1 WHERE id=1 AND revision=?`
		args = append(args, options.Revision)
	}
	result, err := tx.ExecContext(ctx, statement, args...)
	if err := changed(result, err); err != nil {
		return 0, err
	}
	return options.Revision + 1, databaseError(tx.Commit())
}
