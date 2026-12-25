package installer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	missingExtensionLog = "Операция не может быть выполнена, так как расширение конфигурации с указанным именем не найдено: " + extensionName + "\nОшибка открытия расширения конфигурации"
	savedExtensionLog   = "Сохранение конфигурации успешно завершено"
	runModeMismatchLog  = extensionName + ": Значение контролируемого свойства ОсновнойРежимЗапуска у объекта  не совпадает со значением в расширяемой конфигурации"
	emptyAppliedCFE     = "\xff\xff\xff\x7f\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"
)

var emptyAppliedLog = regexp.MustCompile(`^Файл не обнаружен 'v8srvr:[^'\r\n]+/ConfigCAS/0{40}'$`)

type designerPathGuard func(*exec.Cmd) (release func(), err error)

type legacyDesigner struct {
	platform, nativeVersion, database, user, password, workRoot, dir, exportFormat string
	server, limitReads, protectedArgs                                              bool
	holdPlatform                                                                   designerPathGuard
}

type designerReceipt struct {
	code, result    int
	log, output     string
	logged, started bool
	preparation     designerPreparationFailure
	deadline        bool
}

type designerPreparationFailure string

const designerProtectedPreparation designerPreparationFailure = "Не удалось подготовить безопасную передачу параметров Конфигуратора. Воспользуйтесь установкой в Конфигураторе."
const designerPathChanged designerPreparationFailure = "Не удалось подтвердить выбранный Конфигуратор. Проверьте путь и выбранную базу заново."

func (failure designerPreparationFailure) Error() string { return string(failure) }

func installObservationExpired(ctx context.Context) bool {
	deadline, set := ctx.Deadline()
	return context.Cause(ctx) == context.DeadlineExceeded || (set && !time.Now().Before(deadline))
}

func (r designerReceipt) ok() bool {
	return r.code == 0 && r.result == 0 && r.logged
}

type designerAccessRefusal uint8

const (
	designerAccessUnknown designerAccessRefusal = iota
	designerAccessDenied
	designerUserUnknown
)

func (r designerReceipt) accessRefusal() designerAccessRefusal {
	if r.code == 1 && r.result == 1 && r.logged {
		switch r.log {
		case "Недостаточно прав доступа!":
			return designerAccessDenied
		case "Пользователь ИБ не идентифицирован":
			return designerUserUnknown
		}
	}
	return designerAccessUnknown
}

func (reason designerAccessRefusal) Error() string {
	message := "Конфигуратор не опознал пользователя базы. Проверьте имя и пароль пользователя этой базы, затем повторите проверку."
	if reason == designerAccessDenied {
		message = "У пользователя базы недостаточно прав для установки расширения. Откройте нужную базу в Конфигураторе и войдите под пользователем с правами администратора."
	}
	return "Установка остановлена до записи. " + message
}

func (r designerReceipt) runModeMismatch() bool {
	return r.code == 101 && r.result == 101 && r.log == runModeMismatchLog
}

func (d legacyDesigner) run(operation, outputName string, extra ...string) designerReceipt {
	return d.command(context.Background(), nil, operation, outputName, extra...)
}

func (d legacyDesigner) command(ctx context.Context, onWriteStart func(), operation, outputName string, extra ...string) designerReceipt {
	r := designerReceipt{code: -1, result: -1}
	dir, err := os.MkdirTemp(d.dir, "designer-*")
	if err != nil {
		return r
	}
	outPath := filepath.Join(dir, "out")
	resultPath := filepath.Join(dir, "result")
	args := []string{operation}
	if outputName != "" {
		r.output = filepath.Join(dir, outputName)
		if operation == "/DumpConfigToFiles" && os.Mkdir(r.output, 0700) != nil {
			return r
		}
		args = append(args, r.output)
	}
	args = append(args, extra...)
	args = append(args, "/DumpResult", resultPath)
	args = buildDesignerArgs(d.database, d.server, d.user, d.password, outPath, args...)
	commandCtx := ctx
	if onWriteStart != nil {
		commandCtx = context.WithoutCancel(ctx)
	}
	var cmd *exec.Cmd
	if d.protectedArgs {
		file, err := protectedDesignerArgs(dir, args)
		if err != nil {
			r.preparation = designerProtectedPreparation
			return r
		}
		defer file.Close()
		cmd = exec.CommandContext(commandCtx, d.platform, "/@", "/dev/fd/3")
		cmd.ExtraFiles = []*os.File{file}
	} else {
		cmd = exec.CommandContext(commandCtx, d.platform, args...)
	}
	if d.holdPlatform != nil {
		release, err := d.holdPlatform(cmd)
		if err != nil {
			r.preparation = designerPathChanged
			return r
		}
		defer release()
	}
	if onWriteStart != nil {
		r.deadline = installObservationExpired(ctx)
		if r.deadline || ctx.Err() != nil {
			return r
		}
	}
	if err := cmd.Start(); err != nil {
		return r
	}
	r.started = true
	if onWriteStart != nil {
		onWriteStart()
	}
	// Wait for the original process before interpreting a receipt or issuing another command.
	_ = cmd.Wait()
	if cmd.ProcessState != nil {
		r.code = cmd.ProcessState.ExitCode()
	}
	if data, err := readReceiptFile(outPath, 1<<20); err == nil && len(data) > 0 {
		r.log = strings.TrimSuffix(strings.ReplaceAll(decodeDesignerLog(data), "\r\n", "\n"), "\n")
		r.logged = true
	}
	if data, err := readReceiptFile(resultPath, 64); err == nil {
		result := strings.TrimSpace(string(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
		if n, err := strconv.Atoi(result); err == nil && strconv.Itoa(n) == result {
			r.result = n
		}
	}
	return r
}

func validDesignerOperand(value string, protected bool) bool {
	return utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0 && !strings.ContainsRune(value, '"') &&
		(!protected || !strings.ContainsAny(value, "\\\u2028\u2029"))
}

func protectedDesignerArgs(dir string, args []string) (*os.File, error) {
	var line strings.Builder
	operand := false
	for i, arg := range args {
		if i > 0 {
			line.WriteByte(' ')
		}
		if operand {
			if !validDesignerOperand(arg, true) {
				return nil, fmt.Errorf("unsupported DESIGNER argument")
			}
			line.WriteByte('"')
			line.WriteString(arg)
			line.WriteByte('"')
			operand = false
			continue
		}
		switch arg {
		case "/F", "/S", "/N", "/P", "/Out", "/DumpResult", "/DumpCfg", "/DumpDBCfg", "/DumpConfigToFiles", "/LoadConfigFromFiles", "-Format", "-Extension":
			operand = true
		case "DESIGNER", "/WA-", "/DisableStartupDialogs", "/DisableStartupMessages", "/DumpDBCfgList", "-AllExtensions", "/UpdateDBCfg":
		default:
			return nil, fmt.Errorf("unknown DESIGNER option")
		}
		line.WriteString(arg)
	}
	if operand {
		return nil, fmt.Errorf("missing DESIGNER operand")
	}
	line.WriteByte('\n')
	file, err := os.CreateTemp(dir, "arguments-*")
	if err != nil {
		return nil, err
	}
	// Unlink before writing credentials so a crash cannot leave a named copy.
	if err := os.Remove(file.Name()); err != nil {
		file.Close()
		return nil, err
	}
	if _, err := file.WriteString(line.String()); err != nil {
		file.Close()
		return nil, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func readReceiptFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("invalid DESIGNER receipt")
	}
	return os.ReadFile(path)
}

func (d legacyDesigner) catalogCount(ctx context.Context) (int, bool, designerReceipt) {
	r := d.read(ctx, "/DumpDBCfgList", "", "-AllExtensions")
	if !r.ok() {
		return 0, false, r
	}
	if r.log == "" {
		return 0, true, r
	}
	count := 0
	for _, name := range strings.Split(r.log, "\n") {
		if name == "" {
			return 0, false, r
		}
		for i, ch := range name {
			if ch != '_' && !unicode.IsLetter(ch) && !(i > 0 && unicode.IsDigit(ch)) {
				return 0, false, r
			}
		}
		if strings.EqualFold(name, extensionName) {
			count++
		}
	}
	return count, true, r
}

type cfeDigest [sha256.Size]byte

func (sum cfeDigest) valid() bool { return sum != cfeDigest{} }

func dumpedCFE(r designerReceipt) cfeDigest {
	if !r.ok() || r.log != savedExtensionLog {
		return cfeDigest{}
	}
	info, err := os.Lstat(r.output)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= int64(len(emptyAppliedCFE)) {
		return cfeDigest{}
	}
	file, err := os.Open(r.output)
	if err != nil {
		return cfeDigest{}
	}
	defer file.Close()
	var magic [4]byte
	if _, err := io.ReadFull(file, magic[:]); err != nil || string(magic[:]) != emptyAppliedCFE[:4] {
		return cfeDigest{}
	}
	h := sha256.New()
	h.Write(magic[:])
	if n, err := io.Copy(h, file); err != nil || n+int64(len(magic)) != info.Size() {
		return cfeDigest{}
	}
	var sum cfeDigest
	h.Sum(sum[:0])
	return sum
}

type extensionContent struct {
	version                    string
	stripRoles, withoutRunMode bool
}

const bundledExtensionVersion = "0.4.13"

func currentExtension(stripRoles, withoutRunMode bool) extensionContent {
	return extensionContent{bundledExtensionVersion, stripRoles, withoutRunMode}
}

// Native hierarchical exports of Open 0.4.10 (v1.25.0/v1.25.1),
// 0.4.8 (v1.21.1), 0.4.11, 0.4.12 and 0.4.13, in that order.
// ConfigDumpInfo.xml is a generated index. All six remaining files are matched in full.
var knownFiles = map[string][5]string{
	"HTTPServices/MCPService.xml": {
		"ff9c88946d1175cd119bfdc19bfcbc38f81aa14faee7cfa451776e4e6e0613df",
		"7b65d09ba84908243d8a99d68b00ca2f9a4561d7a2bb9d452cc472752f4f7780",
		"ff9c88946d1175cd119bfdc19bfcbc38f81aa14faee7cfa451776e4e6e0613df",
		"ff9c88946d1175cd119bfdc19bfcbc38f81aa14faee7cfa451776e4e6e0613df",
		"ff9c88946d1175cd119bfdc19bfcbc38f81aa14faee7cfa451776e4e6e0613df",
	},
	"HTTPServices/MCPService/Ext/Module.bsl": {
		"1b7161fb6ff02f29963ee65a50ab753879d813b14ebda4d01ac8c9e543d916f6",
		"fc745192b1d0b9642dca4e110b9c0a221856bddffb27402f384c585b14cef853",
		"9e2cea75c27e2cdc2695f64699e46275a98b2bd974eb0f33488811757ad49b60",
		"fbd7cef45c382792438453789d98d2fcdd09ae32a2105bf8879b6ff4e60042a6",
		"a6e025a0ef96ae6ad9f198d5310a64922d61ef7125042853647df773dc8ad779",
	},
	"Languages/Русский.xml": {
		"695bda1ef5474ce6f6af279ccad60f2cc76c1bc7db79a2972bac884cab6c8658",
		"695bda1ef5474ce6f6af279ccad60f2cc76c1bc7db79a2972bac884cab6c8658",
		"695bda1ef5474ce6f6af279ccad60f2cc76c1bc7db79a2972bac884cab6c8658",
		"695bda1ef5474ce6f6af279ccad60f2cc76c1bc7db79a2972bac884cab6c8658",
		"695bda1ef5474ce6f6af279ccad60f2cc76c1bc7db79a2972bac884cab6c8658",
	},
	"Roles/MCP_ОсновнаяРоль.xml": {
		"8e788a3203a27e2b8cd0e2075cd112888aba5ae3b468c627755935106c57000b",
		"8e788a3203a27e2b8cd0e2075cd112888aba5ae3b468c627755935106c57000b",
		"8e788a3203a27e2b8cd0e2075cd112888aba5ae3b468c627755935106c57000b",
		"8e788a3203a27e2b8cd0e2075cd112888aba5ae3b468c627755935106c57000b",
		"8e788a3203a27e2b8cd0e2075cd112888aba5ae3b468c627755935106c57000b",
	},
	"Roles/MCP_ОсновнаяРоль/Ext/Rights.xml": {
		"ca20882b0b5e139822728f31acd4abb3ef4aa56c5bccfad5babd3c68c1aeecbb",
		"569bf8fe7dcd9cce35fffe7777388522846f40f529cca4185099f5e2a7dfcfd9",
		"ca20882b0b5e139822728f31acd4abb3ef4aa56c5bccfad5babd3c68c1aeecbb",
		"ca20882b0b5e139822728f31acd4abb3ef4aa56c5bccfad5babd3c68c1aeecbb",
		"ca20882b0b5e139822728f31acd4abb3ef4aa56c5bccfad5babd3c68c1aeecbb",
	},
}

var knownConfigurations = map[string]extensionContent{
	"bc7436c09e040ea81d6f6a8aaa863b4835b5ac931edf775030e6a949cb9413c8": {"0.4.10", false, false},
	"7092b3f89862706946ed37058151763e973a33b32ebaeb0857d00ea1aad0a919": {"0.4.10", true, false},
	"894194a8068623a1f7cc51d0b007d5a9dba4e417b89d45e2eaa537e598a73383": {"0.4.10", false, true},
	"eace52fd8477169841c324cd2fbb83f9343608339d7ec38d64cb579230079668": {"0.4.10", true, true},
	"43731e32e847f2aaadcc643cfb803e1b35178b43170c3b653e4d79671e400a9b": {version: "0.4.8"},
	"783c50c8be80b0d7c5efa2cf30c32e91044e7a2853693a6af0fec37c0ae39cb9": {"0.4.11", false, false},
	"bef2168c8e15cdcd59b83d27183a6c7589a5c8ce75c9ff0e288528d0e191f35d": {"0.4.11", true, false},
	"773b0ede4cc68cd4ecffd9b7e5de0e2bbf4d9047db97594305db982d36480f1a": {"0.4.11", false, true},
	"6a7f357367a6be0ae3b3a55cbc21da084e90ea8cea658cc2701a639ef08cd213": {"0.4.11", true, true},
	"722b67b8368ac8a0d0ec6e2af4c521194a3ba6f6e3063cf344d3e182d82f240e": {"0.4.12", false, false},
	"b4b3bbffbf61b6bc16e0194b4b24978eae64f7c2e2d3ee0c4a9f50cafada3384": {"0.4.12", true, false},
	"11e18cd2b3ee926548f0d51922d8aad839efdd9adf9b278dc27ba6ae2628d1cb": {"0.4.12", false, true},
	"1258a84e9c80e1e5dfc9f9ee592edfb73667364267bc6195882c925b7c571fe3": {"0.4.12", true, true},
	"83aeb967a2b2fc2062ea17a623140e397836e16ae10960eb4d9fbdee8f736dd6": {"0.4.13", false, false},
	"a253146153e74577931ee8ec92c40c3509e6ecf8c8f8af3db92e293f1eb2248b": {"0.4.13", true, false},
	"d76b1e26357040169d79c48d1130ec3a4902f90c0c2cec8833b53a348c5eedc8": {"0.4.13", false, true},
	"e15d640d4ce7557fe1ad0debd803ab324908b9d560e811115eb1567264dc27bd": {"0.4.13", true, true},
}

func knownExport(dir, exportFormat string) extensionContent {
	files := make(map[string]string, len(knownFiles)+2)
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name := filepath.ToSlash(strings.TrimPrefix(path, dir+string(filepath.Separator)))
		if _, known := knownFiles[name]; !known && name != "Configuration.xml" && name != "ConfigDumpInfo.xml" {
			return fmt.Errorf("unexpected native export file")
		}
		data, err := readReceiptFile(path, 1<<20)
		if err != nil || len(data) == 0 {
			return fmt.Errorf("incomplete native export")
		}
		if name != "ConfigDumpInfo.xml" && strings.HasSuffix(name, ".xml") {
			data = referenceExportFormat(data, name, exportFormat)
			if data == nil {
				return fmt.Errorf("unexpected native XML format")
			}
		}
		files[name] = fmt.Sprintf("%x", sha256.Sum256(data))
		return nil
	})
	if err != nil || len(files) != len(knownFiles)+2 {
		return extensionContent{}
	}
	content := knownConfigurations[files["Configuration.xml"]]
	var index int
	switch content.version {
	case "0.4.10":
		index = 0
	case "0.4.8":
		index = 1
	case "0.4.11":
		index = 2
	case "0.4.12":
		index = 3
	case "0.4.13":
		index = 4
	default:
		return extensionContent{}
	}
	for name, hashes := range knownFiles {
		if files[name] != hashes[index] {
			return extensionContent{}
		}
	}
	return content
}

// Keep every byte of the complete manifest except the selected DESIGNER's
// own format attribute on these native document roots.
func referenceExportFormat(data []byte, name, format string) []byte {
	expected := xml.Name{Space: "http://v8.1c.ru/8.3/MDClasses", Local: "MetaDataObject"}
	if name == "Roles/MCP_ОсновнаяРоль/Ext/Rights.xml" {
		expected = xml.Name{Space: "http://v8.1c.ru/8.2/roles", Local: "Rights"}
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		start := decoder.InputOffset()
		token, err := decoder.Token()
		if err != nil {
			return nil
		}
		root, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if root.Name != expected {
			return nil
		}
		for _, attr := range root.Attr {
			if attr.Name != (xml.Name{Local: "version"}) || attr.Value != format {
				continue
			}
			end := decoder.InputOffset()
			needle := []byte(` version="` + format + `"`)
			openingTag := data[start:end]
			if bytes.Count(openingTag, needle) != 1 {
				return nil
			}
			out := append([]byte(nil), data[:start]...)
			out = append(out, bytes.Replace(openingTag, needle, []byte(` version="2.20"`), 1)...)
			return append(out, data[end:]...)
		}
		return nil
	}
}

type nativeExtensionState struct {
	count           int
	listed          bool
	refusal         designerAccessRefusal
	content         extensionContent
	editor, applied cfeDigest
	appliedMissing  bool
	preparation     designerPreparationFailure
}

func (d legacyDesigner) read(ctx context.Context, operation, output string, args ...string) designerReceipt {
	if !d.limitReads {
		return d.run(operation, output, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, designerReadTimeout)
	defer cancel()
	return d.command(ctx, nil, operation, output, args...)
}

func (d legacyDesigner) readState(ctx context.Context) nativeExtensionState {
	count, listed, catalog := d.catalogCount(ctx)
	state := nativeExtensionState{count: count, listed: listed, refusal: catalog.accessRefusal(), preparation: catalog.preparation}
	if !listed || count != 1 {
		return state
	}
	editor := d.read(ctx, "/DumpCfg", "editor.cfe", "-Extension", extensionName)
	if editor.preparation != "" {
		state.preparation = editor.preparation
		return state
	}
	state.editor = dumpedCFE(editor)
	if d.limitReads && editor.accessRefusal() != designerAccessUnknown {
		state.refusal = editor.accessRefusal()
		return state
	}
	applied := d.read(ctx, "/DumpDBCfg", "applied.cfe", "-Extension", extensionName)
	if applied.preparation != "" {
		state.preparation = applied.preparation
		return state
	}
	state.applied = dumpedCFE(applied)
	if applied.code == 1 && applied.result == 1 && emptyAppliedLog.MatchString(applied.log) {
		data, err := readReceiptFile(applied.output, int64(len(emptyAppliedCFE)))
		state.appliedMissing = err == nil && string(data) == emptyAppliedCFE
	}
	if state.editor.valid() {
		export := d.read(ctx, "/DumpConfigToFiles", "export", "-Format", "Hierarchical", "-Extension", extensionName)
		state.preparation = export.preparation
		if export.ok() && export.log == "" {
			state.content = knownExport(export.output, d.exportFormat)
		}
	}
	return state
}

func (d legacyDesigner) initialState(ctx context.Context) (nativeExtensionState, error) {
	state := d.readState(ctx)
	if state.listed && state.count == 0 {
		r := d.read(ctx, "/DumpCfg", "editor.cfe", "-Extension", extensionName)
		if _, err := os.Lstat(r.output); r.code == 1 && r.result == 1 && r.log == missingExtensionLog && os.IsNotExist(err) {
			return state, nil
		}
		state.refusal = r.accessRefusal()
		state.preparation = r.preparation
	}
	if state.preparation != "" {
		return state, state.preparation
	}
	if d.limitReads && state.refusal != designerAccessUnknown {
		return state, state.refusal
	}
	if state.count == 1 && state.editor.valid() && state.editor == state.applied && state.content.version != "" {
		return state, nil
	}
	reason := "Содержимое MCP_HTTPService не подтверждено."
	switch {
	case !state.listed:
		reason = "Конфигуратор не подтвердил список расширений."
	case state.count == 0:
		reason = "Конфигуратор не подтвердил отсутствие редакторской версии."
	case state.count > 1:
		reason = "В списке несколько экземпляров MCP_HTTPService."
	case state.editor.valid() && state.applied.valid() && state.editor != state.applied:
		reason = "Редакторская и применённая версии различаются."
	}
	return state, fmt.Errorf("Установка остановлена до записи. %s %s", reason, inspectExtension)
}

func (s nativeExtensionState) sameApplied(initial nativeExtensionState) bool {
	if initial.count == 0 {
		return s.appliedMissing
	}
	return s.applied.valid() && s.applied == initial.applied
}

func (s nativeExtensionState) writeError(stage string, receipt designerReceipt, initial nativeExtensionState, verifiedLoad bool) error {
	if receipt.preparation != "" && !verifiedLoad {
		return fmt.Errorf("Этап «%s». %w", stage, receipt.preparation)
	}
	if !receipt.started && !verifiedLoad {
		return fmt.Errorf("Не удалось запустить Конфигуратор. Этап «%s». %s", stage, inspectExtension)
	}
	applied := "Применённое состояние не подтверждено."
	if s.sameApplied(initial) {
		if initial.count == 0 {
			applied = "Применённая версия отсутствует."
		} else {
			applied = "По выгрузке подтверждена прежняя применённая версия " + initial.content.version + "."
		}
	} else if s.applied.valid() && s.applied == s.editor && s.content.version != "" {
		applied = "По выгрузке подтверждена применённая версия " + s.content.version + "."
	}
	if !receipt.started {
		if receipt.preparation != "" {
			return fmt.Errorf("Редакторская загрузка подтверждена. Этап «%s». %s %w", stage, applied, receipt.preparation)
		}
		return fmt.Errorf("Редакторская загрузка подтверждена. Не удалось запустить Конфигуратор на этапе «%s». %s %s", stage, applied, inspectExtension)
	}
	reason := "Ожидаемое состояние не подтверждено."
	switch {
	case s.preparation != "":
		reason = s.preparation.Error()
	case receipt.runModeMismatch():
		reason = "Конфигуратор сообщил о несовпадении основного режима запуска."
	case strings.Contains(strings.ToLower(receipt.log), "режим совместимости"):
		reason = "Конфигуратор сообщил о несовместимом режиме. Проверьте поддержку расширений с режимом 8.3.14."
	case receipt.code < 0 || !receipt.logged || receipt.result < 0:
		reason = "Подтверждённого результата Конфигуратора нет."
	case !receipt.ok():
		reason = fmt.Sprintf("Конфигуратор вернул код %d, результат %d.", receipt.code, receipt.result)
	}
	return fmt.Errorf("Конфигуратор был запущен. Этап «%s». Редакторская версия могла измениться. %s %s %s", stage, applied, reason, inspectExtension)
}
