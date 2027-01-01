package tools

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const schemaRegistrationFormat = "mcp-1c-schema-registration-v1"

// SchemaRegistrationMaxXSDBytes bounds the read of a supplied XSD.
const SchemaRegistrationMaxXSDBytes = 4 << 20

// SchemaRegistrationMaxManifestBytes bounds the manifest read and rewrite.
const SchemaRegistrationMaxManifestBytes = 1 << 20

type SchemaRegistrationRequest struct {
	XSDPath        string `json:"xsd_path"`
	Version        string `json:"version"`
	SourceURL      string `json:"source_url,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	ManifestPath   string `json:"manifest_path"`
}

// SchemaRegistration records provenance supplied by the caller, not authoritative validation.
type SchemaRegistration struct {
	XSDPath   string `json:"xsd_path"`
	Version   string `json:"version"`
	SourceURL string `json:"source_url,omitempty"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
}

type SchemaRegistrationResult struct {
	Schema         SchemaRegistration `json:"schema"`
	ManifestPath   string             `json:"manifest_path"`
	ManifestSHA256 string             `json:"manifest_sha256"`
	Status         string             `json:"status"`
	BackupPath     string             `json:"backup_path,omitempty"`
}

type schemaManifest struct {
	Format  string               `json:"format"`
	Schemas []SchemaRegistration `json:"schemas"`
}

func schemaText(s string, limit int) bool {
	return utf8.ValidString(s) && len(s) <= limit && strings.IndexFunc(s, unicode.IsControl) < 0
}

func schemaHash(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == 64 && err == nil
}

func recognizeXSD(ctx context.Context, data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	depth, roots, nodes := 0, 0, 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		t, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("malformed XSD XML")
		}
		switch t := t.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
				if roots != 1 || t.Name.Local != "schema" || t.Name.Space != "http://www.w3.org/2001/XMLSchema" {
					return errors.New("Проверьте XSD. Нужен один корневой элемент schema в пространстве имён http://www.w3.org/2001/XMLSchema.")
				}
			}
			depth++
			nodes++
			if depth > 64 || nodes > 50000 {
				return errors.New("XSD depth or element limit exceeded")
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(string(t)) != "" {
				return errors.New("XSD has text outside its root")
			}
		case xml.Directive:
			return errors.New("XSD directives and entities are unsupported")
		case xml.ProcInst:
			if t.Target != "xml" || roots != 0 {
				return errors.New("XSD processing instructions are unsupported")
			}
		}
	}
	if roots != 1 || depth != 0 {
		return errors.New("XSD root is missing or incomplete")
	}
	return nil
}

// RegisterSchema reads a supplied local XSD and updates only its selected provenance manifest.
// URLs are opaque declarations: no network, imports or schema validation are performed.
func RegisterSchema(ctx context.Context, projectRoot string, input SchemaRegistrationRequest) (SchemaRegistrationResult, error) {
	var result SchemaRegistrationResult
	if err := ValidateSchemaRegistrationRequest(input); err != nil {
		return result, err
	}
	root, err := openLocalRoot(projectRoot)
	if err != nil {
		return result, err
	}
	defer root.Close()
	data, err := localRead(ctx, root, input.XSDPath, SchemaRegistrationMaxXSDBytes)
	if err != nil {
		return result, err
	}
	entry, err := PrepareSchemaRegistration(ctx, input, data)
	if err != nil {
		return result, err
	}
	st, err := localStat(root, input.ManifestPath, true)
	if err != nil {
		return result, err
	}
	if st != nil && !st.Mode().IsRegular() {
		return result, errors.New("registration manifest must be a regular file")
	}
	// Serialize only this manifest. A stale lock is an explicit recovery case, never silently removed.
	lockPath := input.ManifestPath + ".lock"
	lock, err := root.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return result, errors.New("manifest is locked or its lock path collides; retry after its current writer finishes, or inspect a stale lock before removing it")
	}
	lockInfo, _ := lock.Stat()
	defer func() {
		lock.Close()
		if current, e := root.Lstat(lockPath); e == nil && lockInfo != nil && os.SameFile(lockInfo, current) {
			root.Remove(lockPath)
		}
	}()
	var original []byte
	// Reread after acquiring the lock, so concurrent calls cannot overwrite a completed registration.
	st, err = localStat(root, input.ManifestPath, true)
	if err != nil {
		return result, err
	}
	if st != nil {
		original, err = localRead(ctx, root, input.ManifestPath, SchemaRegistrationMaxManifestBytes)
		if err != nil {
			return result, err
		}
	}
	result, updated, err := PrepareSchemaManifest(input, entry, original, st != nil)
	if err != nil || result.Status == "unchanged" {
		return result, err
	}
	publishedHash := result.ManifestSHA256
	result.ManifestSHA256 = ""
	currentXSD, err := localRead(ctx, root, input.XSDPath, SchemaRegistrationMaxXSDBytes)
	if err != nil || !bytes.Equal(currentXSD, data) {
		return result, errors.New("XSD changed before registration; retry with its current hash")
	}
	if st == nil {
		if err := localCreate(ctx, root, input.ManifestPath, updated); err != nil {
			result.Status = "failed"
			return result, err
		}
	} else {
		backup, err := replaceSchemaManifest(ctx, root, input.ManifestPath, original, updated, st.Mode().Perm())
		result.BackupPath = backup
		if err != nil {
			result.Status = "failed"
			return result, err
		}
	}
	result.ManifestSHA256 = publishedHash
	return result, nil
}

// ValidateSchemaRegistrationRequest checks typed fields before files are read.
func ValidateSchemaRegistrationRequest(input SchemaRegistrationRequest) error {
	if !localPath(input.XSDPath) {
		return localPathError("xsd_path", input.XSDPath)
	}
	if !localPath(input.ManifestPath) {
		return localPathError("manifest_path", input.ManifestPath)
	}
	if input.XSDPath == input.ManifestPath {
		return errors.New("Укажите разные пути в xsd_path и manifest_path.")
	}
	if strings.TrimSpace(input.Version) == "" || !schemaText(input.Version, 256) || !schemaText(input.SourceURL, 2048) {
		return errors.New("Укажите непустую версию в version (до 256 байт). Для source_url допустимо до 2048 байт. Используйте UTF-8 без управляющих символов.")
	}
	if input.ExpectedSHA256 != "" && !schemaHash(input.ExpectedSHA256) {
		return errors.New("В expected_sha256 укажите SHA-256 файла XSD в виде 64 шестнадцатеричных цифр.")
	}
	return nil
}

// PrepareSchemaRegistration checks the format and the supplied digest, then
// records the provenance from the original bytes. It does not read other files.
func PrepareSchemaRegistration(ctx context.Context, input SchemaRegistrationRequest, data []byte) (SchemaRegistration, error) {
	if err := recognizeXSD(ctx, data); err != nil {
		return SchemaRegistration{}, err
	}
	hash := localHash(data)
	if input.ExpectedSHA256 != "" && !strings.EqualFold(input.ExpectedSHA256, hash) {
		return SchemaRegistration{}, errors.New("Хеш SHA-256 файла XSD не совпадает с expected_sha256. Перед регистрацией перечитайте файл и проверьте его хеш.")
	}
	return SchemaRegistration{XSDPath: input.XSDPath, Version: input.Version, SourceURL: input.SourceURL, SHA256: hash, Size: int64(len(data))}, nil
}

// PrepareSchemaManifest computes the response and next manifest from the
// caller's locked view. For unchanged data the next manifest is nil. A new
// hash describes the prepared bytes until the caller has committed them.
func PrepareSchemaManifest(input SchemaRegistrationRequest, entryToRegister SchemaRegistration, original []byte, exists bool) (SchemaRegistrationResult, []byte, error) {
	manifest := schemaManifest{Format: schemaRegistrationFormat, Schemas: []SchemaRegistration{}}
	if exists {
		if err := localDecode(original, &manifest); err != nil || manifest.Format != schemaRegistrationFormat || manifest.Schemas == nil || len(manifest.Schemas) > 512 {
			return SchemaRegistrationResult{}, nil, errors.New("existing schema manifest is malformed or unsupported; preserve it and select a new manifest path")
		}
	}
	seen := map[string]bool{}
	index := -1
	for i, entry := range manifest.Schemas {
		if !localPath(entry.XSDPath) || seen[entry.XSDPath] || strings.TrimSpace(entry.Version) == "" || !schemaText(entry.Version, 256) || !schemaText(entry.SourceURL, 2048) || !schemaHash(entry.SHA256) || entry.Size < 0 || entry.Size > SchemaRegistrationMaxXSDBytes {
			return SchemaRegistrationResult{}, nil, errors.New("existing schema manifest has invalid or conflicting records; preserve it and resolve the conflict")
		}
		seen[entry.XSDPath] = true
		if entry.XSDPath == entryToRegister.XSDPath {
			index = i
		}
	}
	result := SchemaRegistrationResult{Schema: entryToRegister, ManifestPath: input.ManifestPath, Status: "registered"}
	if index >= 0 {
		if manifest.Schemas[index] == entryToRegister {
			result.Status = "unchanged"
			result.ManifestSHA256 = localHash(original)
			return result, nil, nil
		}
		manifest.Schemas[index] = entryToRegister
		result.Status = "updated"
	} else {
		if len(manifest.Schemas) >= 512 {
			return result, nil, errors.New("schema manifest record limit reached")
		}
		manifest.Schemas = append(manifest.Schemas, entryToRegister)
	}
	sort.Slice(manifest.Schemas, func(i, j int) bool { return manifest.Schemas[i].XSDPath < manifest.Schemas[j].XSDPath })
	updated, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return result, nil, err
	}
	updated = append(updated, '\n')
	if len(updated) > SchemaRegistrationMaxManifestBytes {
		return result, nil, errors.New("schema manifest size limit reached")
	}
	result.ManifestSHA256 = localHash(updated)
	return result, updated, nil
}

func replaceSchemaManifest(ctx context.Context, root *os.Root, path string, original, updated []byte, mode os.FileMode) (string, error) {
	stage, err := localStage(ctx, root, path, updated)
	if err != nil {
		return "", err
	}
	defer root.Remove(stage)
	if err := root.Chmod(stage, mode); err != nil {
		return "", errors.New("cannot preserve manifest permissions")
	}
	current, err := localRead(ctx, root, path, SchemaRegistrationMaxManifestBytes)
	if err != nil || !bytes.Equal(current, original) {
		return "", errors.New("manifest changed before commit; no update applied")
	}
	backup := localUnique(path, ".bak")
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Move the original instead of blindly replacing it. Link below never overwrites a racing writer.
	if err := root.Rename(path, backup); err != nil {
		return "", errors.New("cannot preserve original manifest; no update applied")
	}
	moved, readErr := localRead(context.WithoutCancel(ctx), root, backup, SchemaRegistrationMaxManifestBytes)
	if readErr != nil || !bytes.Equal(moved, original) || ctx.Err() != nil {
		if root.Link(backup, path) == nil {
			root.Remove(backup)
			return "", errors.New("manifest changed or operation cancelled; original restored")
		}
		return backup, errors.New("manifest conflict; preserved backup requires inspection before recovery")
	}
	if err := root.Link(stage, path); err != nil {
		if root.Link(backup, path) == nil {
			root.Remove(backup)
			return "", errors.New("manifest publication failed; original restored")
		}
		return backup, errors.New("manifest publication conflict; original remains in the returned backup path, inspect before recovery")
	}
	return backup, nil
}

func SchemaRegistrationTool() *mcp.Tool {
	return &mcp.Tool{Name: "register_schema", Title: "Зарегистрировать локальную XSD", Description: "Записать SHA-256, размер и объявленные версию/источник локальной XSD в выбранный manifest проекта. Нужен --project-root (либо --dump); родительские каталоги должны существовать. source_url — только запись происхождения, без загрузки. Не валидирует XML и не подтверждает официальность схемы. Исходная XSD сохраняется; повтор без изменений — no-op, обновление manifest сохраняет backup.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"xsd_path":{"type":"string","description":"Канонический путь относительно --project-root или --dump, с разделителем / и без .."},"version":{"type":"string"},"source_url":{"type":"string"},"expected_sha256":{"type":"string"},"manifest_path":{"type":"string","description":"Канонический путь относительно --project-root или --dump, с разделителем / и без .."}},"required":["xsd_path","version","manifest_path"]}`)}
}

func NewSchemaRegistrationHandler(root string) mcp.ToolHandler {
	return WithToolErrors("Регистрация схемы не выполнена", func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		input, err := ParseSchemaRegistrationRequest(req.Params.Arguments)
		if err != nil {
			return nil, InvalidParams(err)
		}
		result, err := RegisterSchema(ctx, root, input)
		if err != nil {
			if result.BackupPath != "" {
				return textError("Регистрация схемы не выполнена\n\nСохранённый backup manifest: " + result.BackupPath + ". Проверьте текущий manifest и backup перед восстановлением."), nil
			}
			return nil, err
		}
		data, _ := json.MarshalIndent(result, "", "  ")
		return textResult(string(data)), nil
	})
}

// ParseSchemaRegistrationRequest reads the exact local XSD argument contract.
func ParseSchemaRegistrationRequest(raw json.RawMessage) (SchemaRegistrationRequest, error) {
	var input SchemaRegistrationRequest
	err := localArguments(raw, schemaArguments(SchemaRegistrationTool()), &input)
	return input, err
}
