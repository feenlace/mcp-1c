package installer

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
)

type InstallStage uint8

const (
	InstallLoading InstallStage = iota + 1
	InstallApplying
	InstallRetrying
	InstallApplied
	InstallCurrent
)

const firstInstallPlatformVersion = "8.3.27.2130"
const windowsFirstInstallPlatformVersion = "8.3.27.2342"
const designerReadTimeout = 25 * time.Second

// FirstInstallPreviewTimeout covers the catalog and up to three extension exports.
const FirstInstallPreviewTimeout = 4 * designerReadTimeout

// InvalidInstallFolder describes a folder input the operator can correct.
type InvalidInstallFolder string

func (e InvalidInstallFolder) Error() string { return string(e) }

type InstallIntent uint8

const (
	InstallFirstIntent InstallIntent = iota
	InstallUpdateIntent
	InstallRoleIntent
)

func (intent InstallIntent) accepts(state nativeExtensionState) bool {
	switch intent {
	case InstallFirstIntent:
		return state.listed && state.count == 0
	case InstallUpdateIntent:
		return state.count == 1 && state.editor.valid() && state.editor == state.applied &&
			(state.content.version == "0.4.8" || state.content.version == "0.4.10" || state.content.version == "0.4.11" || state.content.version == "0.4.12")
	case InstallRoleIntent:
		return state.count == 1 && state.editor.valid() && state.editor == state.applied && state.content.version == bundledExtensionVersion
	}
	return false
}

type FirstInstallInput struct {
	Folder, Server, Ref       string
	User, Password            string
	Platform, PlatformVersion string
	Intent                    InstallIntent
	StripDefaultRoles         bool
}

type InvalidFirstInstallInput struct {
	Field, Message string
}

func (e InvalidFirstInstallInput) Error() string { return e.Message }

func (input FirstInstallInput) Validate() *InvalidFirstInstallInput {
	if input.Server != "" || input.Ref != "" {
		if input.Folder != "" {
			return &InvalidFirstInstallInput{"server", "Выберите файловую или серверную базу."}
		}
		if _, err := ParseServerInstallTarget(input.Server, input.Ref); err != nil {
			return err
		}
	}
	if input.Intent > InstallRoleIntent || (input.Intent == InstallUpdateIntent && input.StripDefaultRoles) {
		return &InvalidFirstInstallInput{"intent", "Выберите одно действие для выбранной базы."}
	}
	if !validDesignerOperand(input.Folder, input.User != "" || input.Password != "") {
		return &InvalidFirstInstallInput{"folder", "Не удаётся передать такой путь. Укажите путь без управляющих символов и кавычек, либо установите расширение в Конфигураторе."}
	}
	if !validDesignerOperand(input.User, true) {
		return &InvalidFirstInstallInput{"db-user", "Укажите имя пользователя без управляющих символов, кавычек и обратной косой черты, либо войдите в Конфигураторе."}
	}
	if !validDesignerOperand(input.Password, true) {
		return &InvalidFirstInstallInput{"db-password", "Не удаётся безопасно передать такой пароль. Воспользуйтесь установкой в Конфигураторе."}
	}
	if input.Password != "" && input.User == "" {
		return &InvalidFirstInstallInput{"db-user", "Укажите пользователя 1С."}
	}
	return nil
}

type FirstInstallTarget struct {
	requested, folder, platform, platformVersion string
	directory, database, executable              os.FileInfo
	server                                       ServerInstallTarget
	intent                                       InstallIntent
	stripRoles                                   bool
	windowsServer                                bool
	holdPlatform                                 designerPathGuard
	before                                       nativeExtensionState
	inputBinding                                 [sha256.Size]byte
}

func (t *FirstInstallTarget) Folder() string { return t.folder }

func (t *FirstInstallTarget) DatabaseAddress() string {
	if t.server != (ServerInstallTarget{}) {
		return t.server.DesignerAddress()
	}
	return t.folder
}

type FirstInstallPreview struct {
	Folder, DatabaseAddress, PlatformPath, PlatformVersion, BundledVersion, InstalledVersion string
	InstalledRoleDeclared, TargetRoleDeclared, Unchanged                                     bool
	UpdateAvailable                                                                          bool
	FirstOnly                                                                                bool
	Target                                                                                   *FirstInstallTarget `json:"-"`
}

// PrepareFirstInstall reads the selected file infobase as the installation user.
func PrepareFirstInstall(ctx context.Context, input FirstInstallInput) (FirstInstallPreview, error) {
	if input.Intent != InstallFirstIntent {
		return FirstInstallPreview{}, errors.New("Выберите первую установку.")
	}
	return PrepareInstall(ctx, input)
}

// PrepareInstall reads the current state and prepares only the selected installation action.
func PrepareInstall(ctx context.Context, input FirstInstallInput) (FirstInstallPreview, error) {
	preview := FirstInstallPreview{BundledVersion: bundledExtensionVersion}
	if err := input.Validate(); err != nil {
		return preview, err
	}
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		if input.Server == "" || input.Intent != InstallFirstIntent {
			return preview, errors.New("В Windows автоматическая установка доступна для первой установки в серверную базу. Для других действий используйте Конфигуратор.")
		}
		platform, executable, hold, err := windowsInstallExecutable(input.Platform)
		if err != nil {
			return preview, err
		}
		if err := validateInstallPlatformVersion(input.PlatformVersion, windowsFirstInstallPlatformVersion); err != nil {
			return preview, err
		}
		server, _ := ParseServerInstallTarget(input.Server, input.Ref)
		target := FirstInstallTarget{server: server, platform: platform, platformVersion: windowsFirstInstallPlatformVersion,
			executable: executable, windowsServer: true, holdPlatform: hold}
		return prepareInstallOnTarget(ctx, target, input)
	}
	platform, version, err := selectInstallPlatform(input.Platform)
	if err != nil {
		return preview, err
	}
	if err := validateInstallPlatformVersion(input.PlatformVersion, version); err != nil {
		return preview, err
	}
	target, err := captureInstallTarget(input, platform, version)
	if err != nil {
		return preview, err
	}
	return prepareInstallOnTarget(ctx, target, input)
}

func prepareInstallOnTarget(ctx context.Context, target FirstInstallTarget, input FirstInstallInput) (FirstInstallPreview, error) {
	ctx, cancel := context.WithTimeout(ctx, FirstInstallPreviewTimeout)
	defer cancel()
	preview := FirstInstallPreview{BundledVersion: bundledExtensionVersion, FirstOnly: target.windowsServer}
	if input.User != "" && target.server == (ServerInstallTarget{}) && !validDesignerOperand(target.folder, true) {
		return preview, InvalidInstallFolder("Не удалось передать путь выбранной базы. Воспользуйтесь установкой в Конфигураторе.")
	}
	preview.Folder, preview.DatabaseAddress, preview.PlatformPath = target.folder, target.DatabaseAddress(), target.platform
	preview.PlatformVersion = target.platformVersion
	designer, err := target.designer(input)
	if err != nil {
		return preview, err
	}
	lock, err := lockInstallDatabase(designer.database, designer.server)
	if err != nil {
		return preview, err
	}
	defer lock.Close()
	if err := target.recheck(); err != nil {
		return preview, err
	}
	dir, err := os.MkdirTemp(designer.workRoot, "mcp-1c-readback-*")
	if err != nil {
		return preview, errors.New("Не удалось создать временную папку проверки.")
	}
	defer os.RemoveAll(dir)
	designer.dir, designer.exportFormat, designer.limitReads = dir, formatVersionForPlatform(target.platformVersion), true
	state, err := designer.initialState(ctx)
	if err != nil {
		return preview, err
	}
	preview.UpdateAvailable = !preview.FirstOnly && InstallUpdateIntent.accepts(state)
	preview.InstalledVersion = state.content.version
	preview.InstalledRoleDeclared = state.count != 0 && !state.content.stripRoles
	target.intent, target.stripRoles, target.before = input.Intent, input.StripDefaultRoles, state
	if target.intent == InstallUpdateIntent {
		target.stripRoles = state.content.stripRoles
	}
	preview.TargetRoleDeclared = !target.stripRoles
	if !target.intent.accepts(state) {
		switch target.intent {
		case InstallFirstIntent:
			return preview, nil
		case InstallUpdateIntent:
			if state.content.version == preview.BundledVersion {
				preview.Unchanged = true
				return preview, nil
			}
			return preview, errors.New("Обновление доступно для проверенных версий 0.4.8, 0.4.10, 0.4.11 и 0.4.12.")
		case InstallRoleIntent:
			return preview, errors.New("Изменение объявления роли доступно для проверенной версии " + bundledExtensionVersion + ". Для версий 0.4.8, 0.4.10, 0.4.11 и 0.4.12 сначала проверьте отдельное обновление.")
		default:
			return preview, errors.New("Проверьте выбранное действие заново.")
		}
	}
	if target.intent == InstallRoleIntent && state.content.stripRoles == target.stripRoles {
		preview.Unchanged = true
		return preview, nil
	}
	target.inputBinding = bindInstallInput(input)
	preview.Target = &target
	return preview, nil
}

// InstallFirst installs only on a revalidated target whose extension name is still free.
func InstallFirst(ctx context.Context, source embed.FS, target *FirstInstallTarget, input FirstInstallInput, progress func(InstallStage)) error {
	if target != nil && target.intent != InstallFirstIntent {
		return errors.New("Проверьте выбранное действие заново.")
	}
	_, err := InstallConfirmed(ctx, source, target, input, progress)
	return err
}

// InstallConfirmed rechecks the prepared target and the same requested action under the shared lock.
func InstallConfirmed(ctx context.Context, source embed.FS, target *FirstInstallTarget, input FirstInstallInput, progress func(InstallStage)) (bool, error) {
	if target == nil {
		return false, errors.New("Сначала проверьте выбранную базу.")
	}
	if err := input.Validate(); err != nil {
		return false, err
	}
	binding := bindInstallInput(input)
	if !hmac.Equal(binding[:], target.inputBinding[:]) {
		return false, errors.New("Параметры или реквизиты установки изменились. Проверьте базу заново.")
	}
	designer, err := target.designer(input)
	if err != nil {
		return false, err
	}
	dir, err := preparedSources(source, designer.workRoot)
	if err != nil {
		return false, errors.New("Не удалось подготовить комплектные файлы расширения.")
	}
	defer os.RemoveAll(dir)
	confirmed := installConfirmation{intent: target.intent, before: target.before, recheck: target.recheck}
	return installLegacyExtension(ctx, dir, designer, input.PlatformVersion, target.stripRoles, &confirmed, progress)
}

var installInputKey = []byte(rand.Text())

func bindInstallInput(input FirstInstallInput) (binding [sha256.Size]byte) {
	encoded, _ := json.Marshal(input)
	mac := hmac.New(sha256.New, installInputKey)
	mac.Write(encoded)
	mac.Sum(binding[:0])
	return binding
}

func (t FirstInstallTarget) designer(input FirstInstallInput) (legacyDesigner, error) {
	server := t.server != (ServerInstallTarget{})
	designer := legacyDesigner{platform: t.platform, nativeVersion: t.platformVersion, holdPlatform: t.holdPlatform, database: t.DatabaseAddress(), server: server,
		user: input.User, password: input.Password, protectedArgs: server || input.User != ""}
	if t.windowsServer {
		root, err := profile.Directory(true)
		if err != nil {
			return legacyDesigner{}, errors.New("Не удалось открыть личную папку установщика. Воспользуйтесь установкой в Конфигураторе.")
		}
		designer.workRoot, designer.protectedArgs = root, false
	}
	return designer, nil
}

// AvailableInstallPlatform returns the locally discovered direct Designer available for explicit selection.
func AvailableInstallPlatform() (path, version string, err error) {
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		path, _, _, err := windowsInstallExecutable("")
		if err != nil {
			return "", "", err
		}
		return path, windowsFirstInstallPlatformVersion, nil
	}
	return selectInstallPlatform(darwinQualifiedInstallPath(darwinInstallRoot))
}

func selectInstallPlatform(explicit string) (path, version string, err error) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return "", "", errors.New("Для этой платформы используйте установку в Конфигураторе.")
	}
	return selectDarwinInstallPlatform(explicit, darwinInstallRoot, darwinApplicationsRoot)
}

func darwinQualifiedInstallPath(opt string) string {
	return filepath.Join(opt, "1cv8", firstInstallPlatformVersion, "1cv8")
}

func selectDarwinInstallPlatform(explicit, opt, applications string) (path, version string, err error) {
	standardPath := darwinQualifiedInstallPath(opt)
	if explicit == "" {
		selected, err := darwinInstallPlatform("", opt, applications)
		if err != nil {
			return "", "", errors.New("Не удалось найти Конфигуратор для автоматической установки. Используйте ручную установку в Конфигураторе.")
		}
		if selected != standardPath {
			return "", "", errors.New("Автоматическая установка проверена на macOS с 1С 8.3.27.2130. Выберите этот Конфигуратор или используйте ручную установку.")
		}
	}
	physical, err := filepath.EvalSymlinks(standardPath)
	root, rootErr := filepath.EvalSymlinks(filepath.Join(opt, "1cv8"))
	if err != nil || rootErr != nil || physical != filepath.Join(root, firstInstallPlatformVersion, "1cv8") ||
		(explicit != "" && explicit != standardPath && explicit != physical) ||
		!directDarwinInstaller(standardPath, darwinInstallLauncher(applications)) {
		return "", "", InvalidFirstInstallInput{"platform", "Не удалось подтвердить прямой Конфигуратор 1С 8.3.27.2130 по этому пути. Укажите полный путь к проверенной установке или установите расширение в Конфигураторе."}
	}
	return physical, firstInstallPlatformVersion, nil
}

var installVersionHint = regexp.MustCompile(`^8\.[0-9]+\.[0-9]+(?:\.[0-9]+)?$`)

func validateInstallPlatformVersion(hint, version string) *InvalidFirstInstallInput {
	if hint != "" {
		nativeMajor, nativeMinor := parsePlatformVersion(version, "")
		hintMajor, hintMinor := parsePlatformVersion(hint, "")
		if !installVersionHint.MatchString(hint) || platformOlderThan(hintMajor, hintMinor, 3, 14) ||
			platformOlderThan(nativeMajor, nativeMinor, hintMajor, hintMinor) {
			return &InvalidFirstInstallInput{"platform-version", "Укажите поддерживаемую версию формата XML для выбранного Конфигуратора, начиная с 8.3.14."}
		}
	}
	return nil
}

func captureInstallTarget(input FirstInstallInput, platform, version string) (FirstInstallTarget, error) {
	if input.Server == "" {
		target, err := captureFirstInstallTarget(input.Folder, platform)
		target.platformVersion = version
		return target, err
	}
	server, field := ParseServerInstallTarget(input.Server, input.Ref)
	if field != nil {
		return FirstInstallTarget{}, field
	}
	executable, err := statInstallExecutable(platform)
	if err != nil {
		return FirstInstallTarget{}, err
	}
	return FirstInstallTarget{server: server, platform: platform, platformVersion: version, executable: executable}, nil
}

func captureFirstInstallTarget(folder, platform string) (FirstInstallTarget, error) {
	if !filepath.IsAbs(folder) {
		return FirstInstallTarget{}, InvalidInstallFolder("Укажите полный путь к папке файловой базы 1С.")
	}
	physical, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return FirstInstallTarget{}, InvalidInstallFolder("Не удалось открыть выбранную папку файловой базы.")
	}
	directory, err := os.Stat(physical)
	if err != nil || !directory.IsDir() {
		return FirstInstallTarget{}, InvalidInstallFolder("Выберите папку файловой базы 1С.")
	}
	database, err := os.Lstat(filepath.Join(physical, "1Cv8.1CD"))
	if err != nil || !database.Mode().IsRegular() {
		return FirstInstallTarget{}, InvalidInstallFolder("В выбранной папке нет обычного файла 1Cv8.1CD.")
	}
	executable, err := statInstallExecutable(platform)
	if err != nil {
		return FirstInstallTarget{}, err
	}
	return FirstInstallTarget{requested: folder, folder: physical, platform: platform, directory: directory, database: database, executable: executable}, nil
}

func statInstallExecutable(platform string) (os.FileInfo, error) {
	executable, err := os.Stat(platform)
	if err != nil || !executable.Mode().IsRegular() || (runtime.GOOS != "windows" && executable.Mode().Perm()&0111 == 0) {
		return nil, errors.New("Не удалось открыть выбранный Конфигуратор 1С.")
	}
	return executable, nil
}

func directWindowsInstallPath(path string) bool {
	physical, err := filepath.EvalSymlinks(path)
	return err == nil && strings.EqualFold(physical, path)
}

func (t FirstInstallTarget) recheck() error {
	if t.server != (ServerInstallTarget{}) {
		executable, err := statInstallExecutable(t.platform)
		if err != nil || (t.windowsServer && !directWindowsInstallPath(t.platform)) || !os.SameFile(t.executable, executable) {
			return errors.New("Конфигуратор изменился. Проверьте выбранную серверную базу заново.")
		}
		return nil
	}
	current, err := captureFirstInstallTarget(t.requested, t.platform)
	if err != nil || !t.same(current) {
		return errors.New("Папка базы, файл 1Cv8.1CD или Конфигуратор изменились. Проверьте базу заново.")
	}
	return nil
}

func (t FirstInstallTarget) same(current FirstInstallTarget) bool {
	return t.folder == current.folder && t.platform == current.platform && os.SameFile(t.directory, current.directory) &&
		os.SameFile(t.database, current.database) && os.SameFile(t.executable, current.executable)
}
