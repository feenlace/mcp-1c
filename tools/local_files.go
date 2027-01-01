package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

func localDecode(data []byte, target any) error {
	if data = bytes.TrimSpace(data); len(data) == 0 || data[0] != '{' {
		return errors.New("expected one JSON object")
	}
	// Duplicate manifest keys could otherwise silently discard prior records.
	check := json.NewDecoder(bytes.NewReader(data))
	check.UseNumber()
	nodes := 0
	var value func(int) error
	value = func(depth int) error {
		nodes++
		if depth > 64 || nodes > 100000 {
			return errors.New("JSON depth or value limit exceeded")
		}
		token, err := check.Token()
		if err != nil {
			return err
		}
		if delimiter, ok := token.(json.Delim); ok {
			switch delimiter {
			case '{':
				seen := map[string]bool{}
				for check.More() {
					key, err := check.Token()
					if err != nil {
						return err
					}
					name, ok := key.(string)
					if !ok || seen[name] {
						return errors.New("duplicate or invalid JSON object key")
					}
					seen[name] = true
					if err := value(depth + 1); err != nil {
						return err
					}
				}
			case '[':
				for check.More() {
					if err := value(depth + 1); err != nil {
						return err
					}
				}
			default:
				return errors.New("unexpected JSON delimiter")
			}
			_, err = check.Token()
			return err
		}
		return nil
	}
	if err := value(0); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON object")
	}
	return nil
}

// localArguments decodes the arguments of a tool within the checks of localDecode
// and compares their names with the schema exactly, as decodeKnownArguments does.
func localArguments(data json.RawMessage, known map[string]json.RawMessage, target any) error {
	var given map[string]json.RawMessage
	if err := localDecode(data, &given); err != nil {
		return argumentDecodeError(err)
	}
	return decodeKnownArguments(data, known, target)
}

func localHash(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func localPath(path string) bool {
	return len(path) <= 1024 && utf8.ValidString(path) && strings.IndexFunc(path, unicode.IsControl) < 0 && path != "." && filepath.IsLocal(path) && filepath.ToSlash(filepath.Clean(path)) == path && !strings.Contains(path, "\\")
}

// ValidateProjectRoot checks the same directory contract used by the local helpers.
func ValidateProjectRoot(path string) error {
	root, err := openLocalRoot(path)
	if err != nil {
		return err
	}
	return root.Close()
}

// localPathError explains an already rejected path without exposing its value.
func localPathError(field, path string) error {
	reason := "укажите относительный путь внутри проекта без лишних частей"
	switch {
	case filepath.IsAbs(path):
		reason = "абсолютный путь недопустим. Укажите путь от корня проекта"
	case strings.Contains(path, "\\"):
		reason = "разделяйте части пути прямой косой чертой /"
	case path == ".." || strings.HasPrefix(path, "../"):
		reason = "путь выходит за пределы проекта. Выберите файл внутри проекта"
	case filepath.ToSlash(filepath.Clean(path)) != path || path == ".":
		reason = "уберите лишние разделители, «.» и «..» из пути"
	}
	return fmt.Errorf("%s: %s", field, reason)
}

func openLocalRoot(path string) (*os.Root, error) {
	if path == "" {
		return nil, errors.New("Нет каталога для записи. Укажите существующий каталог проекта через --project-root или --dump. В режиме только для чтения запись запрещена.")
	}
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("Укажите прямой путь к существующему каталогу проекта без символической ссылки.")
	}
	r, err := os.OpenRoot(path)
	if err != nil {
		return nil, errors.New("Не удалось открыть каталог проекта. Проверьте путь и права доступа.")
	}
	return r, nil
}

// localStat refuses symlinks even when they would remain inside the declared root.
func localStat(root *os.Root, path string, missingLeaf bool) (os.FileInfo, error) {
	if !localPath(path) {
		return nil, errors.New("Укажите относительный путь внутри проекта без переходов в родительский каталог.")
	}
	parts := strings.Split(path, "/")
	for i := range parts {
		st, err := root.Lstat(strings.Join(parts[:i+1], "/"))
		if errors.Is(err, os.ErrNotExist) && missingLeaf && i == len(parts)-1 {
			return nil, nil
		}
		if err != nil {
			return nil, errors.New("Путь в проекте недоступен. Проверьте, что родительский каталог существует и доступен.")
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("Выберите путь внутри проекта без символических ссылок.")
		}
		if i < len(parts)-1 && !st.IsDir() {
			return nil, errors.New("Проверьте путь в проекте. Все его промежуточные части должны быть каталогами.")
		}
		if i == len(parts)-1 {
			return st, nil
		}
	}
	return nil, errors.New("invalid project path")
}

func localRead(ctx context.Context, root *os.Root, path string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	selected, err := localStat(root, path, false)
	if err != nil {
		return nil, err
	}
	if !selected.Mode().IsRegular() || selected.Size() > limit {
		return nil, errors.New("selected file must be a bounded regular file")
	}
	f, err := root.OpenFile(path, os.O_RDONLY|localNonblock, 0)
	if err != nil {
		return nil, errors.New("selected file cannot be opened")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(selected, st) {
		return nil, errors.New("selected file changed during open")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("selected file read limit exceeded")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return data, nil
}

func localUnique(path, suffix string) string {
	var token [12]byte
	if _, err := rand.Read(token[:]); err != nil {
		panic(err)
	}
	return filepath.ToSlash(filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+"."+hex.EncodeToString(token[:])+suffix))
}

// Stage in the destination directory, then publish with Link: an existing output is never replaced.
func localStage(ctx context.Context, root *os.Root, path string, data []byte) (string, error) {
	if _, err := localStat(root, path, true); err != nil {
		return "", err
	}
	stage := localUnique(path, ".tmp")
	f, err := root.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", errors.New("cannot stage selected output")
	}
	ok := false
	defer func() {
		f.Close()
		if !ok {
			root.Remove(stage)
		}
	}()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		return "", errors.New("output write failed")
	}
	if err := f.Sync(); err != nil {
		return "", errors.New("output sync failed")
	}
	if err := f.Close(); err != nil {
		return "", errors.New("output close failed")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ok = true
	return stage, nil
}

func localCreate(ctx context.Context, root *os.Root, path string, data []byte) error {
	st, err := localStat(root, path, true)
	if err != nil {
		return err
	}
	if st != nil {
		return errors.New("output already exists; select a separate new output path")
	}
	stage, err := localStage(ctx, root, path, data)
	if err != nil {
		return err
	}
	defer root.Remove(stage)
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := localStat(root, path, true); err != nil {
		return err
	}
	if err := root.Link(stage, path); err != nil {
		return errors.New("output collision or publication failure; original files preserved")
	}
	return nil
}
