package profile

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	serviceLogName     = "service.log"
	serviceLogPrevious = "service.log.previous"
	serviceLogPending  = "service.log.pending"
	serviceLogAppend   = os.O_RDWR | os.O_APPEND
	serviceLogLimit    = 8 << 20
	serviceLogLine     = 512
)

var (
	errServiceLogPath   = errors.New("Выберите абсолютный путь к папке кеша службы MCP")
	errServiceLogOwner  = errors.New("Папка и файлы журнала службы MCP должны принадлежать вам и быть доступны только вам")
	errServiceLogFormat = errors.New("Файл не является журналом службы MCP этого профиля")
	errServiceLogSize   = errors.New("Файл журнала службы MCP превысил 8 МиБ")
)

// ServiceLog belongs to the single GUI process that owns the profile's instance lock.
// A different profile under the same cache uses a different private directory.
type ServiceLog struct {
	mu     sync.Mutex
	root   *os.Root
	dir    os.FileInfo
	file   *os.File
	header string
	tools  map[string]struct{}
}

// ServiceLogPath names the current file at the requested cache even if opening it fails.
func ServiceLogPath(cacheDir, profileDir string) (string, error) {
	if !filepath.IsAbs(cacheDir) || !filepath.IsAbs(profileDir) {
		return "", errServiceLogPath
	}
	profileDir, err := filepath.EvalSymlinks(profileDir)
	if err != nil {
		return "", err
	}
	if err := checkPrivate(profileDir, true); err != nil {
		return "", errServiceLogOwner
	}
	return filepath.Join(cacheDir, fmt.Sprintf("mcp-1c-service-%x", sha256.Sum256([]byte(profileDir))), serviceLogName), nil
}

// OpenServiceLog opens the current GUI log for append. If opening it fails but
// the previous generation is readable, the returned handle owns that archive
// and must be closed even when err is non-nil. The server supplies registeredTools.
func OpenServiceLog(cacheDir, profileDir string, registeredTools []string) (*ServiceLog, error) {
	filePath, err := ServiceLogPath(cacheDir, profileDir)
	if err != nil {
		return nil, err
	}
	path := filepath.Dir(filePath)
	if err := os.MkdirAll(cacheDir, 0700); err != nil {
		return nil, err
	}
	if err := createDirectory(path); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	dir, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	defer dir.Close()
	info, err := checkServiceLogDescriptor(dir, true, 1)
	if err != nil {
		root.Close()
		return nil, err
	}
	l := &ServiceLog{root: root, dir: info, header: "MCP-1C GUI SERVICE LOG v1 " + filepath.Base(path) + "\n", tools: make(map[string]struct{})}
	for _, name := range registeredTools {
		if len(name) > 0 && len(name) <= 64 && strings.IndexFunc(name, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_')
		}) == -1 {
			l.tools[name] = struct{}{}
		}
	}
	if err := l.openCurrent(); err != nil {
		if l.checkDirectory() == nil {
			archive, archiveErr := l.openExisting(serviceLogPrevious, os.O_RDONLY)
			if archiveErr == nil {
				archive.Close()
				return l, err
			}
		}
		root.Close()
		return nil, err
	}
	return l, nil
}

// CurrentOpen reports whether this owner holds the current writer.
func (l *ServiceLog) CurrentOpen() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.file != nil
}

// Path identifies the current file, or the one retained generation when previous is true.
func (l *ServiceLog) Path(previous bool) string {
	return filepath.Join(l.root.Name(), serviceLogFilename(previous))
}

func serviceLogFilename(previous bool) string {
	if previous {
		return serviceLogPrevious
	}
	return serviceLogName
}

func (l *ServiceLog) checkDirectory() error {
	info, err := serviceLogDirectoryInfo(l.root.Name())
	if err != nil {
		return err
	}
	if !os.SameFile(info, l.dir) {
		return errServiceLogOwner
	}
	return nil
}

func (l *ServiceLog) checkFile(f *os.File, name string, links int) (os.FileInfo, error) {
	info, err := checkServiceLogDescriptor(f, false, links)
	if err != nil {
		return nil, err
	}
	named, err := l.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !named.Mode().IsRegular() || !os.SameFile(named, info) {
		return nil, errServiceLogOwner
	}
	return info, nil
}

func (l *ServiceLog) openNamed(name string, flags, links int) (*os.File, os.FileInfo, error) {
	info, err := l.root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errServiceLogOwner
	}
	f, err := l.root.OpenFile(name, flags|serviceLogNonblock, 0600)
	if err != nil {
		return nil, nil, err
	}
	opened, err := l.checkFile(f, name, links)
	if err == nil && !os.SameFile(info, opened) {
		err = errServiceLogOwner
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, opened, nil
}

func (l *ServiceLog) checkHeader(f *os.File, size int) error {
	header := make([]byte, size)
	if _, err := f.ReadAt(header, 0); err != nil || string(header) != l.header[:size] {
		return errServiceLogFormat
	}
	return nil
}

func (l *ServiceLog) openExisting(name string, flags int) (*os.File, error) {
	f, _, err := l.openNamed(name, flags, 1)
	if err != nil {
		return nil, err
	}
	if err := l.checkHeader(f, len(l.header)); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (l *ServiceLog) openCurrent() error {
	if err := l.checkDirectory(); err != nil {
		return err
	}
	f, err := l.openExisting(serviceLogName, serviceLogAppend)
	switch {
	case err == nil:
		l.file = f
		return nil
	case errors.Is(err, os.ErrNotExist):
		err = l.publishCurrent()
	case errors.Is(err, errServiceLogOwner):
		err = l.finishPublication()
	}
	if err != nil {
		return err
	}
	l.file, err = l.openExisting(serviceLogName, serviceLogAppend)
	return err
}

func (l *ServiceLog) publishCurrent() error {
	f, err := l.createPending()
	var info os.FileInfo
	if errors.Is(err, os.ErrExist) {
		f, info, err = l.openNamed(serviceLogPending, serviceLogAppend, 1)
	} else if err == nil {
		info, err = l.checkFile(f, serviceLogPending, 1)
	}
	if f != nil {
		defer f.Close()
	}
	if err != nil {
		return err
	}
	return l.publishHeader(f, info.Size())
}

func (l *ServiceLog) publishHeader(f *os.File, size int64) error {
	if size > int64(len(l.header)) || l.checkHeader(f, int(size)) != nil {
		return errServiceLogFormat
	}
	if size < int64(len(l.header)) {
		if _, err := f.WriteString(l.header[size:]); err != nil {
			return err
		}
	}
	// Link publishes the complete header without replacing an occupied current name.
	if err := l.root.Link(serviceLogPending, serviceLogName); err != nil {
		return err
	}
	return l.unlinkPending(f)
}

func (l *ServiceLog) finishPublication() error {
	f, info, err := l.openNamed(serviceLogName, serviceLogAppend, 2)
	if err != nil {
		return err
	}
	defer f.Close()
	if info.Size() != int64(len(l.header)) || l.checkHeader(f, len(l.header)) != nil {
		return errServiceLogOwner
	}
	return l.unlinkPending(f)
}

func (l *ServiceLog) unlinkPending(f *os.File) error {
	if _, err := l.checkFile(f, serviceLogName, 2); err != nil {
		return err
	}
	if _, err := l.checkFile(f, serviceLogPending, 2); err != nil {
		return err
	}
	return l.root.Remove(serviceLogPending)
}

// Append retains lifecycle and error events. Debug adds successful requests and
// request details. The editor's display verbosity is independent of retention.
func (l *ServiceLog) Append(event ServiceLogEvent, debug bool) error {
	if event.Kind == ServiceRequest && !debug {
		if event.Outcome == ServiceOK {
			return nil
		}
		event = ServiceLogEvent{Kind: event.Kind, Outcome: event.Outcome}
	}
	data, ok := l.safeRecord(serviceLogRecord{Time: time.Now(), ServiceLogEvent: event})
	if !ok {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.checkDirectory(); err != nil {
		return err
	}
	if l.file == nil {
		if err := l.openCurrent(); err != nil {
			return err
		}
	}
	info, err := l.checkFile(l.file, serviceLogName, 1)
	if err != nil {
		return err
	}
	if info.Size() > serviceLogLimit {
		return errServiceLogSize
	}
	var last [1]byte
	if _, err := l.file.ReadAt(last[:], info.Size()-1); err != nil {
		return err
	}
	if last[0] != '\n' {
		// A failed append can leave a partial record. Keep the next record separate.
		data = append([]byte{'\n'}, data...)
	}
	data = append(data, '\n')
	if info.Size()+int64(len(data)) > serviceLogLimit {
		if err := l.rotate(); err != nil {
			return fmt.Errorf("Не удалось обновить журнал службы MCP: %w", err)
		}
	}
	_, err = l.file.Write(data)
	return err
}

func (l *ServiceLog) rotate() error {
	previous, err := l.openExisting(serviceLogPrevious, os.O_RDONLY)
	if err == nil {
		err = previous.Close()
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := l.checkFile(l.file, serviceLogName, 1); err != nil {
		return err
	}
	if err := l.root.Rename(serviceLogName, serviceLogPrevious); err != nil {
		return err
	}
	_ = l.file.Close()
	l.file = nil
	// The previous generation remains readable if creating the new file fails.
	return l.openCurrent()
}

// Read returns normalized plain text for one generation. Only known structured
// records are presented, even if a damaged or manually edited file contains other text.
func (l *ServiceLog) Read(previous bool) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.checkDirectory(); err != nil {
		return "", err
	}
	f := l.file
	if previous {
		var err error
		f, err = l.openExisting(serviceLogPrevious, os.O_RDONLY)
		if err != nil {
			return "", err
		}
		defer f.Close()
	} else {
		if f == nil {
			return "", os.ErrNotExist
		}
		if _, err := l.checkFile(f, serviceLogName, 1); err != nil {
			return "", err
		}
		if err := l.checkHeader(f, len(l.header)); err != nil {
			return "", err
		}
	}
	scanner := bufio.NewScanner(io.NewSectionReader(f, int64(len(l.header)), serviceLogLimit-int64(len(l.header))))
	scanner.Buffer(make([]byte, serviceLogLine), serviceLogLine)
	var out strings.Builder
	for scanner.Scan() {
		if len(scanner.Bytes()) == 0 {
			continue
		}
		var record serviceLogRecord
		if json.Unmarshal(scanner.Bytes(), &record) != nil {
			continue
		}
		data, ok := l.safeRecord(record)
		if !ok {
			continue
		}
		if out.Len()+len(data)+1 > serviceLogLimit {
			break
		}
		out.Write(data)
		out.WriteByte('\n')
	}
	return out.String(), scanner.Err()
}

func (l *ServiceLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var err error
	if l.file != nil {
		err = l.file.Close()
		l.file = nil
	}
	return errors.Join(err, l.root.Close())
}
