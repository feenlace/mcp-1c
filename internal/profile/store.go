package profile

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/feenlace/mcp-1c/internal/config"
	"github.com/feenlace/mcp-1c/onec"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const Name = "default"
const databaseName = "profile.sqlite3"

var (
	ErrMissing  = errors.New("Профиль не сохранён. Откройте mcp-1c configure и сохраните подключение")
	ErrBusy     = errors.New("Настройки заняты другим окном. Повторите действие")
	ErrConflict = errors.New("Профиль изменён в другом окне. Обновите страницу и повторите действие")
	errPrivate  = errors.New("Папка и файлы настроек должны принадлежать вам и быть доступны только вам")
	errDatabase = errors.New("Не удалось открыть настройки. Проверьте папку профиля и сохраните исходный файл для восстановления")
	errSchema   = errors.New("Версия файла настроек не поддерживается. Сохраните исходный файл для восстановления")
)

type Connection struct {
	Name, Base, User string
	Password         string `json:"-"`
	Revision         int64
	UseInMarketplace bool
	TimeoutSeconds   int64
	MaxResponseMiB   int
	Check            Check
}

type Check struct {
	Status, VersionStatus string
	Name, Version         string
	Time                  int64
	Millis                int64
}

type Store struct {
	db          *sql.DB
	version     int
	marketplace bool
	Directory   string
}

// Directory returns the validated private directory shared by the editor and its callers.
func Directory(create bool) (string, error) {
	parent, err := os.UserConfigDir()
	if runtime.GOOS == "windows" {
		parent = os.Getenv("LOCALAPPDATA")
	}
	if parent == "" || !filepath.IsAbs(parent) || (err != nil && runtime.GOOS != "windows") {
		return "", errDatabase
	}
	dir := filepath.Join(parent, directoryName())
	if create {
		if err := os.MkdirAll(parent, 0700); err != nil {
			return "", errDatabase
		}
		if err := createDirectory(dir); err != nil && !os.IsExist(err) {
			return "", errDatabase
		}
	}
	if err := checkDirectory(dir); err != nil {
		return "", err
	}
	return dir, nil
}

func directoryName() string {
	if runtime.GOOS == "windows" {
		return "mcp-1c-settings"
	}
	return "mcp-1c"
}

func checkDirectory(dir string) error {
	if err := checkPrivate(dir, true); err != nil {
		if os.IsNotExist(err) {
			return ErrMissing
		}
		return errPrivate
	}
	return nil
}

func Open(ctx context.Context, editor bool) (*Store, error) {
	return open(ctx, editor, false)
}

// OpenReadOnlyDirectory opens the private profile directory selected by a stdio entry.
func OpenReadOnlyDirectory(ctx context.Context, dir string) (*Store, error) {
	if !filepath.IsAbs(dir) || filepath.Base(filepath.Clean(dir)) != directoryName() {
		return nil, errors.New("Укажите полный путь к каталогу профиля из записи stdio")
	}
	dir = filepath.Clean(dir)
	if err := checkDirectory(dir); err != nil {
		return nil, err
	}
	return openDirectory(ctx, dir, false, false)
}

// OpenUnchangedEditor opens the current editor schema without creating or migrating it.
func OpenUnchangedEditor(ctx context.Context) (*Store, error) {
	return open(ctx, true, true)
}

func open(ctx context.Context, editor, unchanged bool) (*Store, error) {
	dir, err := Directory(editor && !unchanged)
	if err != nil {
		return nil, err
	}
	return openDirectory(ctx, dir, editor, unchanged)
}

func openDirectory(ctx context.Context, dir string, editor, unchanged bool) (*Store, error) {
	path := filepath.Join(dir, databaseName)
	if editor && !unchanged {
		f, err := createPrivateFile(path)
		if err == nil {
			if f.Close() != nil {
				return nil, errDatabase
			}
		} else if !os.IsExist(err) {
			return nil, errDatabase
		}
	}
	if err := checkPrivate(path, false); err != nil {
		if os.IsNotExist(err) {
			return nil, ErrMissing
		}
		return nil, errPrivate
	}
	if err := prepareCompanions(path); err != nil {
		return nil, errDatabase
	}
	if err := checkCompanions(path); err != nil {
		return nil, err
	}

	sqlPath := filepath.ToSlash(path)
	if runtime.GOOS == "windows" {
		sqlPath = "/" + sqlPath
	}
	uri := (&url.URL{Scheme: "file", Path: sqlPath}).String()
	mode := "ro"
	if editor {
		mode = "rw"
	}
	db, err := sql.Open("sqlite", uri+"?mode="+mode+"&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, databaseError(err)
	}
	s := &Store{db: db, Directory: dir}
	if err := s.initialize(ctx, editor, unchanged); err != nil {
		db.Close()
		return nil, err
	}
	if err := checkCompanions(path); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func checkCompanions(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := checkPrivate(path+suffix, false); err != nil && !os.IsNotExist(err) {
			return errPrivate
		}
	}
	return nil
}

func (s *Store) initialize(ctx context.Context, editor, unchanged bool) error {
	var version int
	var unknownUnversioned bool
	if err := s.db.QueryRowContext(ctx, `SELECT user_version,
		user_version = 0 AND EXISTS (SELECT 1 FROM sqlite_schema) FROM pragma_user_version`).
		Scan(&version, &unknownUnversioned); err != nil {
		return databaseError(err)
	}
	if unchanged && version != 2 {
		return errSchema
	}
	switch version {
	case 0:
		if !editor {
			if unknownUnversioned {
				return errSchema
			}
			return ErrMissing
		}
		if err := s.createSchema(ctx); err != nil {
			return err
		}
	case 1, 2:
	default:
		return errSchema
	}
	s.version = version
	if editor && !unchanged {
		if version < 2 {
			if err := s.migrateService(ctx); err != nil {
				return err
			}
			s.version = 2
		}
		if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS marketplace (
			id INTEGER PRIMARY KEY CHECK(id=1), enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
			revision INTEGER NOT NULL, entry TEXT NOT NULL)`); err != nil {
			return databaseError(err)
		}
		s.marketplace = true
		var mode string
		if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode = WAL").Scan(&mode); err != nil {
			return databaseError(err)
		}
		if mode != "wal" {
			return errDatabase
		}
		// SQLite opens the WAL files at the first read after the switch. Read now, so
		// another window cannot delete them on close and leave SQLite to recreate them
		// with the default owner (see prepareCompanions).
		var objects int
		if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
			return databaseError(err)
		}
	} else if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM sqlite_schema WHERE name='marketplace' AND type='table')`).Scan(&s.marketplace); err != nil {
		return databaseError(err)
	}
	if unchanged && !s.marketplace {
		return errSchema
	}
	return nil
}

func (s *Store) createSchema(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return databaseError(err)
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return databaseError(err)
	}
	if version == 1 || version == 2 {
		return nil
	}
	var objects int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
		return databaseError(err)
	}
	if version != 0 || objects != 0 {
		return errSchema
	}
	_, err = tx.ExecContext(ctx, `
		CREATE TABLE profile (id INTEGER PRIMARY KEY CHECK(id=1), title TEXT NOT NULL, base TEXT NOT NULL,
			username TEXT NOT NULL, password TEXT NOT NULL, revision INTEGER NOT NULL, check_result TEXT NOT NULL DEFAULT '');
		CREATE TABLE preferences (id INTEGER PRIMARY KEY CHECK(id=1), theme TEXT NOT NULL CHECK(theme IN ('light','dark')));
		PRAGMA user_version = 1;`)
	if err != nil {
		return databaseError(err)
	}
	return databaseError(tx.Commit())
}

func (s *Store) migrateService(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return databaseError(err)
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return databaseError(err)
	}
	if version == 2 {
		return nil
	}
	if version != 1 {
		return errSchema
	}
	_, err = tx.ExecContext(ctx, `
		ALTER TABLE profile ADD COLUMN timeout_seconds INTEGER NOT NULL DEFAULT 300 CHECK(timeout_seconds > 0);
		ALTER TABLE profile ADD COLUMN max_response_mib INTEGER NOT NULL DEFAULT 128 CHECK(max_response_mib > 0);
		CREATE TABLE service (id INTEGER PRIMARY KEY CHECK(id=1), mcp_port INTEGER NOT NULL CHECK(mcp_port BETWEEN 1 AND 65535));
		PRAGMA user_version = 2;`)
	if err != nil {
		return databaseError(err)
	}
	return databaseError(tx.Commit())
}

type ServiceSettings struct {
	Port int
	EPF  bool
}

// Service reads the source and its port from one SQLite snapshot.
func (s *Store) Service(ctx context.Context) (ServiceSettings, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ServiceSettings{}, databaseError(err)
	}
	defer tx.Rollback()
	return readService(ctx, tx)
}

func readService(ctx context.Context, tx *sql.Tx) (ServiceSettings, error) {
	var http, epf bool
	err := tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM sqlite_schema WHERE name='service' AND type='table'),
		EXISTS(SELECT 1 FROM sqlite_schema WHERE name='service_epf' AND type='table')`).Scan(&http, &epf)
	if err != nil {
		return ServiceSettings{}, databaseError(err)
	}
	if http == epf {
		return ServiceSettings{}, errSchema
	}
	query := "SELECT mcp_port FROM service WHERE id=1"
	if epf {
		query = "SELECT mcp_port FROM service_epf WHERE id=1"
	}
	settings := ServiceSettings{EPF: epf}
	err = tx.QueryRowContext(ctx, query).Scan(&settings.Port)
	if !epf && errors.Is(err, sql.ErrNoRows) {
		return settings, nil
	}
	if err != nil {
		return ServiceSettings{}, databaseError(err)
	}
	if settings.Port < 1 || settings.Port > 65535 {
		return ServiceSettings{}, errSchema
	}
	return settings, nil
}

func (s *Store) SelectEPF(ctx context.Context, enabled bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return databaseError(err)
	}
	defer tx.Rollback()
	current, err := readService(ctx, tx)
	if err != nil {
		return err
	}
	if current.EPF != enabled {
		if current.Port == 0 {
			return errSchema
		}
		query := "ALTER TABLE service_epf RENAME TO service"
		if enabled {
			query = "ALTER TABLE service RENAME TO service_epf"
		}
		if _, err := tx.ExecContext(ctx, query); err != nil {
			return databaseError(err)
		}
	}
	return databaseError(tx.Commit())
}

func (s *Store) RecordPort(ctx context.Context, port int) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO service(id,mcp_port) VALUES(1,?)", port)
	return databaseError(err)
}

func Defaults() Connection {
	return Connection{
		TimeoutSeconds: int64(config.DefaultRequestTimeout / time.Second),
		MaxResponseMiB: config.DefaultMaxResponseSizeMiB,
	}
}

func (s *Store) Close() error { return s.db.Close() }

func databaseError(err error) error {
	if err == nil {
		return nil
	}
	var dbErr *sqlite.Error
	if errors.As(err, &dbErr) && dbErr.Code()&255 == sqlite3.SQLITE_BUSY {
		return ErrBusy
	}
	return errDatabase
}

func (s *Store) Read(ctx context.Context) (Connection, error) {
	p := Defaults()
	var check string
	columns := "title,base,username,password,revision,check_result"
	fields := []any{&p.Name, &p.Base, &p.User, &p.Password, &p.Revision, &check}
	if s.version == 2 {
		columns += ",timeout_seconds,max_response_mib"
		fields = append(fields, &p.TimeoutSeconds, &p.MaxResponseMiB)
	}
	err := s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM profile WHERE id=1").Scan(fields...)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrMissing
	}
	if err != nil {
		return p, databaseError(err)
	}
	return validateConnection(p, check)
}

// ReadMarketplace resolves the choice, revision and matching editor entry in one read.
func (s *Store) ReadMarketplace(ctx context.Context) (Connection, string, error) {
	if !s.marketplace {
		return Defaults(), "", nil
	}
	return s.readWithChoice(ctx, true)
}

// ReadEditor returns saved form fields even when their use in Marketplace is disabled.
func (s *Store) ReadEditor(ctx context.Context) (Connection, error) {
	p, _, err := s.readWithChoice(ctx, false)
	return p, err
}

func (s *Store) readWithChoice(ctx context.Context, selectedOnly bool) (Connection, string, error) {
	p := Defaults()
	choice := int64(-1)
	var present bool
	var entry, check string
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(m.enabled,0), p.id IS NOT NULL,
		coalesce(p.title,''),coalesce(p.base,''),coalesce(p.username,''),coalesce(p.password,''),
		coalesce(p.revision,0),coalesce(p.check_result,''),coalesce(p.timeout_seconds,?),coalesce(p.max_response_mib,?),
		coalesce(CASE WHEN m.revision=p.revision THEN m.entry END,'')
		FROM (SELECT 1) LEFT JOIN marketplace m ON m.id=1
		LEFT JOIN profile p ON p.id=1 AND (NOT ? OR m.enabled=1)`, p.TimeoutSeconds, p.MaxResponseMiB, selectedOnly).
		Scan(&choice, &present, &p.Name, &p.Base, &p.User, &p.Password, &p.Revision, &check, &p.TimeoutSeconds, &p.MaxResponseMiB, &entry)
	if err != nil {
		return p, "", databaseError(err)
	}
	if choice != 0 && choice != 1 {
		return p, "", errDatabase
	}
	p.UseInMarketplace = choice == 1
	if selectedOnly && !p.UseInMarketplace {
		return p, "", nil
	}
	if !present {
		return p, "", ErrMissing
	}
	p, err = validateConnection(p, check)
	return p, entry, err
}

func validateConnection(p Connection, check string) (Connection, error) {
	_, timeoutOK := config.RequestTimeoutSeconds(strconv.FormatInt(p.TimeoutSeconds, 10))
	_, sizeOK := config.ResponseSizeMiB(strconv.Itoa(p.MaxResponseMiB))
	if !timeoutOK || !sizeOK {
		return p, errDatabase
	}
	target, err := onec.PublicationURL(p.Base)
	if err != nil {
		p.Base, p.Password = "", ""
		return p, onec.ErrPublicationURL
	}
	p.Base = target.String()
	if check != "" && json.Unmarshal([]byte(check), &p.Check) != nil {
		return p, errDatabase
	}
	p.Check.Name = safeProbeText(p.Check.Name, p.Password)
	p.Check.Version = safeProbeText(p.Check.Version, p.Password)
	return p, nil
}

func safeProbeText(value, password string) string {
	if password != "" && strings.Contains(value, password) {
		return ""
	}
	return value
}

func (s *Store) Save(ctx context.Context, p Connection) (int64, error) {
	return s.SaveFromEditor(ctx, p, "")
}

func (s *Store) SaveFromEditor(ctx context.Context, p Connection, entry string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, databaseError(err)
	}
	defer tx.Rollback()
	args := []any{p.Name, p.Base, p.User, p.Password, p.TimeoutSeconds, p.MaxResponseMiB}
	statement := "INSERT INTO profile(id,title,base,username,password,timeout_seconds,max_response_mib,revision) VALUES(1,?,?,?,?,?,?,1) ON CONFLICT(id) DO NOTHING"
	if p.Revision != 0 {
		statement = "UPDATE profile SET title=?,base=?,username=?,password=?,timeout_seconds=?,max_response_mib=?,revision=revision+1,check_result='' WHERE id=1 AND revision=?"
		args = append(args, p.Revision)
	}
	result, err := tx.ExecContext(ctx, statement, args...)
	if err := changed(result, err); err != nil {
		return 0, err
	}
	revision := p.Revision + 1
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace(id,enabled,revision,entry) VALUES(1,?,?,?)
		ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled,revision=excluded.revision,entry=excluded.entry`,
		p.UseInMarketplace, revision, entry)
	if err != nil {
		return 0, databaseError(err)
	}
	return revision, databaseError(tx.Commit())
}

func (s *Store) RecordCheck(ctx context.Context, p Connection, c Check) error {
	c.Name = safeProbeText(c.Name, p.Password)
	c.Version = safeProbeText(c.Version, p.Password)
	data, err := json.Marshal(c)
	if err != nil {
		return errDatabase
	}
	result, err := s.db.ExecContext(ctx, "UPDATE profile SET check_result=? WHERE id=1 AND revision=?", string(data), p.Revision)
	return changed(result, err)
}

func changed(result sql.Result, err error) error {
	if err != nil {
		return databaseError(err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return databaseError(err)
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

func (s *Store) Theme(ctx context.Context) (string, error) {
	var theme string
	err := s.db.QueryRowContext(ctx, "SELECT theme FROM preferences WHERE id=1").Scan(&theme)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return theme, databaseError(err)
}

func (s *Store) SetTheme(ctx context.Context, theme string) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO preferences(id,theme) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET theme=excluded.theme", theme)
	return databaseError(err)
}
