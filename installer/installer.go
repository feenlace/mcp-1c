package installer

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

const extensionName = "MCP_HTTPService"

// defaultFormatVersion is the fallback XML dump format version used when the
// platform version cannot be detected. 2.7 is the format for platforms older
// than 8.3.14 (the lowest entry in platformFormatVersions).
const defaultFormatVersion = "2.7"

// platform85FormatVersion is the XML dump format version for 1C 8.5.x.
const platform85FormatVersion = "2.21"

// platformFormatVersions maps 1C platform minor versions to the XML dump format
// version they introduced. Platforms can load XML with format versions up to and
// including their own, but reject anything newer.
//
// Source: official 1C release notes (1cv8upd), each version states
// "Версия формата выгрузки конфигурации в XML-файлы стала равной X.XX".
//
// The extension only uses basic objects (HTTPService, Role, Language) that exist
// in all format versions, so downgrading is always safe for this extension.
// MUST be sorted by minMinor descending.
var platformFormatVersions = []struct {
	minMinor int    // minimum platform minor version (8.3.X)
	version  string // XML format version
}{
	{27, "2.20"},
	{26, "2.19"},
	{25, "2.18"},
	{24, "2.17"},
	{23, "2.16"},
	{22, "2.15"},
	{21, "2.14"},
	{20, "2.13"},
	{19, "2.12"},
	{18, "2.11"},
	{17, "2.10"},
	{16, "2.9.1"},
	{15, "2.9"},
	{14, "2.8"},
}

// platformOlderThan performs a tuple comparison of (major, minor) against
// (targetMajor, targetMinor). This correctly handles cross-major comparisons:
// e.g. platform 8.5.1 (major=5, minor=1) is NOT older than 8.3.14 (target 3, 14).
func platformOlderThan(major, minor, targetMajor, targetMinor int) bool {
	if major != targetMajor {
		return major < targetMajor
	}
	return minor < targetMinor
}

// parsePlatformVersion determines the platform major and minor version numbers
// (where major is the second number in 8.X and minor is the third number in
// 8.X.Y). If overrideVersion is provided (e.g. "8.3.13" or "8.3.14.1234"),
// it takes priority. Otherwise the version is extracted from the platform
// executable path. Returns (0, 0) when the version cannot be determined.
func parsePlatformVersion(platformExe, overrideVersion string) (major, minor int) {
	src := overrideVersion
	if src == "" {
		src = platformExe
	}
	maj, min, ok := extractPlatformMinor(src)
	if !ok {
		return 0, 0
	}
	return maj, min
}

// Install extracts embedded XML sources to a temp dir, patches the XML format
// version for compatibility with the detected platform, and loads it into 1C.
// If platformExe is empty, the platform is auto-detected.
// platformVersion is an optional override (e.g. "8.3.14") for cases when the
// version cannot be detected from the platform path automatically.
// When serverMode is true, the database is treated as a client-server infobase
// (MS SQL, PostgreSQL) and DESIGNER is invoked with /S instead of /F.
// When stripRoles is true, the default-role declaration is removed from the copy
// being loaded (see --strip-default-roles).
//
//garble:ignore
func Install(srcFS embed.FS, dbPath string, serverMode bool, platformExe, dbUser, dbPassword, platformVersion string, stripRoles bool) error {
	persistent, err := fs.Glob(srcFS, "src/InformationRegisters/*.xml")
	if err != nil {
		return fmt.Errorf("checking persistent extension metadata: %w", err)
	}
	if len(persistent) == 0 {
		platformExe, err = findInstallPlatform(platformExe)
	} else if platformExe == "" {
		platformExe, err = FindPlatform()
	}
	if err != nil {
		return fmt.Errorf("finding 1C platform: %w", err)
	}
	fmt.Printf("Platform: %s\n", platformExe)

	extDir, err := preparedSources(srcFS, "")
	if err != nil {
		return err
	}
	defer os.RemoveAll(extDir)
	cfgPath := filepath.Join(extDir, "Configuration.xml")
	if len(persistent) > 0 {
		if stripRoles {
			if err := stripDefaultRoles(cfgPath); err != nil {
				return fmt.Errorf("stripping default roles: %w", err)
			}
		}
		err = installPersistentExtension(extDir, dbPath, serverMode, platformExe, dbUser, dbPassword)
	} else {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		var applied bool
		applied, err = installLegacyExtension(ctx, extDir, legacyDesigner{platform: platformExe, database: dbPath, user: dbUser, password: dbPassword, server: serverMode},
			platformVersion, stripRoles, nil, printInstallStage)
		if !applied {
			return err
		}
	}
	if err != nil {
		return err
	}
	printRoleNote(!declaresOurRoleAsDefault(cfgPath))
	return nil
}

func preparedSources(srcFS embed.FS, workRoot string) (string, error) {
	extDir, err := os.MkdirTemp(workRoot, "mcp-1c-ext-*")
	if err != nil {
		return "", fmt.Errorf("creating temp dir: %w", err)
	}
	if err := extractFS(srcFS, "src", extDir); err != nil {
		os.RemoveAll(extDir)
		return "", fmt.Errorf("extracting extension sources: %w", err)
	}
	return extDir, nil
}

func printInstallStage(stage InstallStage) {
	switch stage {
	case InstallLoading:
		fmt.Println("Загрузка расширения в редакторскую конфигурацию...")
	case InstallApplying:
		fmt.Println("Применение расширения к базе данных...")
	case InstallRetrying:
		fmt.Println("Основной режим запуска отличается от режима базы. Повторяем загрузку без этого свойства.")
		fmt.Println("Загрузка расширения в редакторскую конфигурацию...")
	case InstallApplied:
		fmt.Printf("Расширение %s применено.\n", bundledExtensionVersion)
	case InstallCurrent:
		fmt.Printf("Расширение %s уже соответствует запросу. Запись не выполнялась.\n", bundledExtensionVersion)
	}
}

func installPersistentExtension(extDir, dbPath string, serverMode bool, platformExe, dbUser, dbPassword string) error {
	fmt.Println("Loading extension into database...")
	if err := runDesigner(platformExe, dbPath, serverMode, dbUser, dbPassword,
		"/LoadConfigFromFiles", extDir, "-Extension", extensionName,
	); err != nil {
		return fmt.Errorf("loading persistent extension in place: %w", err)
	}
	fmt.Println("Updating database...")
	if err := runDesigner(platformExe, dbPath, serverMode, dbUser, dbPassword,
		"/UpdateDBCfg", "-Extension", extensionName,
	); err != nil {
		return fmt.Errorf("applying persistent extension: %w; the load succeeded but the applied database state is not verified; preserve the extension and its data, inspect the database before retrying", err)
	}
	return nil
}

// roleNoteLines is what a successful install tells the customer about access
// when the loaded configuration DOES declare our role as a default role, which
// is the shipped default.
//
// This comment used to say the extension no longer declares the role at all.
// That described a removal which was measured wrong and reverted: the shipped
// Configuration.xml declares it, and the declaration is what grants the service
// to an ordinary least-privileged account.
//
// Measured on two synthetic file bases and again on a real typical
// configuration, БухгалтерияПредприятияУчебная 3.0.111.25. The readings agree on
// the ordinary least-privileged account and disagree on the administrator: an
// account holding roles of the configuration answers 200 with the declaration
// and 403 without it on both, while an administrator dropped to 403 on the
// synthetic bases and kept 200 on the real one. A user holding no roles at all
// is refused either way. Both notes below say what survives both readings, and
// nothing more. See extension/default_roles_test.go for the full tables.
//
// The last line of this note used to be «назначьте роль MCP_ОсновнаяРоль вручную
// в Конфигураторе», printed on EVERY successful install. It is false wherever the
// configuration has the Управление доступом subsystem. Measured on a twin of a
// real Бухгалтерия 3.0.111.25 with nine users: one call to
// УправлениеДоступомСлужебный.ОбновитьРолиПользователей() took Demo from 199
// roles to 198, removing MCP_ОсновнаяРоль and ONLY it, the surviving 198 being
// byte-identical to the pre-assignment baseline. The same call flipped the
// extension's ИспользоватьОсновныеРолиДляВсехПользователей from True to False,
// and Demo went from 200 to 403 «Недостаточно прав» while the administrator
// stayed at 200. Both HTTP rows were taken after an iisreset; without one the
// "after" row lied 200 out of a pooled session.
//
// So on such a configuration BOTH mechanisms this note used to rely on are
// undone by one ordinary administrative action: the direct assignment is
// deleted, and the attachment property that carries the automatic access is
// switched off. Access has to be delivered through a профиль групп доступа.
//
// Only users that exist in Справочник.Пользователи are reconciled: a user with
// no directory entry kept the role. That is recorded because it explains the
// mechanism, and it is explicitly NOT advice. Telling customers to keep a
// service account out of the user directory to dodge the reconciliation would be
// irresponsible, and no text of ours says anything of the kind.
//
// Nor can we automate our way out of it. The extension runs in safe mode, and an
// attempt to administer infobase users through /execute comes back HTTP 500
// carrying the platform's security warning. Nothing in either note may imply the
// product can fix this for the customer.
//
// The reader is given a check they can run BEFORE losing access, not only the
// after-the-fact symptom: if the configuration has профили групп доступа then it
// has Управление доступом. That is a capability check and needs no version
// grounding, because Справочник.ПрофилиГруппДоступа is a constituent of the
// subsystem: its presence implies the subsystem, and the subsystem brings it, so
// the absence of profiles puts the reader in the other branch. The symptom stays
// as well, for anyone who is already bitten.
//
// The trigger is deliberately NOT described as automatic or inevitable. It was
// not established: installing did not fire it, a new extension defaults the flag
// to True, an ordinary login did not fire it, re-saving a user card did not, and
// the scheduled job our source reading pointed at does not exist in that
// configuration. What is written is what was demonstrated, that a recalculation
// of user roles does it and that a recalculation is a normal administrative
// event.
//
//garble:ignore
var roleNoteLines = []string{
	"Примечание: роль MCP_ОсновнаяРоль установлена и объявлена основной ролью расширения.",
	"Если расширение активно и сервис опубликован, объявление даёт доступ пользователям с ролями конфигурации без дополнительных действий. Пользователю без ролей сервис отвечает отказом.",
	"Какой у вас случай, видно заранее: если в конфигурации есть справочник профилей групп доступа, значит в ней есть и подсистема Управление доступом.",
	"Тогда выдавайте доступ профилем групп доступа: пересчёт ролей пользователей стирает роль, назначенную пользователю напрямую, и выключает свойство расширения, которым держится автоматический доступ.",
	"Пересчёт ролей это обычное административное действие, поэтому на прямое назначение там полагаться нельзя.",
	"Если справочника профилей групп доступа в конфигурации нет, роль MCP_ОсновнаяРоль назначается пользователю напрямую, и назначение сохраняется.",
	"Признак того, что вы всё же в первом случае: доступ работал и перестал, а роль у пользователя пропала.",
	roleNoteCannotDoIt,
}

// roleNoteStrippedLines describes access when the loaded configuration does not
// declare our role.
//
// It used to say that users holding «Полные права» are refused along with
// everyone else. On a real typical configuration that is false: an
// administrator account keeps the service and notices nothing. What the flag
// actually costs is the ordinary least-privileged account, which is exactly the
// account a careful customer points the connector at, so that is what the note
// names.
//
//garble:ignore
var roleNoteStrippedLines = []string{
	"Внимание: в загруженной конфигурации объявления основной роли нет, а вместе с ним нет и автоматического доступа.",
	"Флаг --strip-default-roles снимает это объявление. Чтобы восстановить комплектное объявление в распознанном расширении Открытой редакции, повторите установку с --strip-default-roles=false.",
	"Померено на реальной типовой базе: учётная запись администратора доступ сохраняет и ничего не заметит, а обычная учётная запись с ограниченными правами теряет сервис целиком.",
	"Поэтому доступ той учётной записи, на которую настроен коннектор, нужно выдать явно: если в конфигурации есть справочник профилей групп доступа, то через профиль групп доступа, иначе прямым назначением роли MCP_ОсновнаяРоль.",
	"Справочник профилей групп доступа означает, что в конфигурации есть подсистема Управление доступом, и там прямое назначение не держится: пересчёт ролей пользователей его стирает.",
	"Признак: доступ работал и перестал, а роль у пользователя пропала.",
	roleNoteCannotDoIt,
}

// roleNoteCannotDoIt is true under every configuration and in both notes, so it
// is written once and shared. Measured: the extension runs in safe mode and an
// attempt to administer infobase users through /execute returns HTTP 500 with
// the platform's security warning.
//
//garble:ignore
const roleNoteCannotDoIt = "Сделать это за вас расширение не может: оно работает в безопасном режиме, и платформа отвергает администрирование пользователей информационной базы из расширения."

// roleName is the role the extension ships and the one both notes talk about.
const roleName = "MCP_ОсновнаяРоль"

// declaresOurRoleAsDefault reports whether the configuration at cfgPath, which
// is the copy that was loaded into the base, still names our role in its
// DefaultRoles.
//
// An empty <DefaultRoles/> counts as NOT declared, because an empty declaration
// grants nobody anything. A read failure also counts as not declared: the note
// then tells the customer to assign the role by hand, which is safe advice to
// follow needlessly and unsafe advice to omit.
//
//garble:ignore
func declaresOurRoleAsDefault(cfgPath string) bool {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return false
	}
	declaration := defaultRolesRe.Find(data)
	return declaration != nil && bytes.Contains(declaration, []byte("Role."+roleName))
}

// printRoleNote prints the note that matches what was actually loaded. It is
// called from exactly one place, the single successful exit of Install, so no
// path can print a note twice or print both.
//
//garble:ignore
func printRoleNote(stripped bool) {
	lines := roleNoteLines
	if stripped {
		lines = roleNoteStrippedLines
	}
	for _, line := range lines {
		fmt.Println(line)
	}
}

// runDesigner executes 1C DESIGNER with given arguments, capturing output via /Out.
// When serverMode is true, uses /S (server connection string) instead of /F (file database).
func runDesigner(platformExe, dbPath string, serverMode bool, dbUser, dbPassword string, extraArgs ...string) error {
	logFile, err := os.CreateTemp("", "mcp-1c-log-*.txt")
	if err != nil {
		return fmt.Errorf("creating log file: %w", err)
	}
	logFile.Close()
	defer os.Remove(logFile.Name())

	args := buildDesignerArgs(dbPath, serverMode, dbUser, dbPassword, logFile.Name(), extraArgs...)

	cmd := exec.Command(platformExe, args...)
	cmd.CombinedOutput() //nolint:errcheck // exit code checked via log
	logData, _ := os.ReadFile(logFile.Name())
	logStr := strings.TrimSpace(decodeDesignerLog(logData))

	if cmd.ProcessState == nil {
		return fmt.Errorf("1C DESIGNER failed to start: %s", platformExe)
	}
	if !cmd.ProcessState.Success() {
		if logStr != "" {
			return fmt.Errorf("1C DESIGNER failed (exit code %d):\n%s", cmd.ProcessState.ExitCode(), logStr)
		}
		return fmt.Errorf("1C DESIGNER failed with exit code %d (no log output)", cmd.ProcessState.ExitCode())
	}
	if logStr != "" {
		fmt.Println(logStr)
	}
	return nil
}

func decodeDesignerLog(logData []byte) string {
	logData = bytes.TrimPrefix(logData, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(logData) {
		if decoded, err := charmap.Windows1251.NewDecoder().Bytes(logData); err == nil {
			logData = decoded
		}
	}
	return string(logData)
}

// buildDesignerArgs constructs the argument list for 1C DESIGNER.
// When serverMode is true, uses /S (server connection) instead of /F (file database).
func buildDesignerArgs(dbPath string, serverMode bool, dbUser, dbPassword, logPath string, extraArgs ...string) []string {
	connFlag := "/F"
	if serverMode {
		connFlag = "/S"
	}
	args := []string{"DESIGNER", connFlag, dbPath}
	if dbUser != "" {
		args = append(args, "/N", dbUser)
	}
	if dbPassword != "" {
		args = append(args, "/P", dbPassword)
	}
	args = append(args, "/WA-", "/DisableStartupDialogs", "/DisableStartupMessages")
	args = append(args, extraArgs...)
	args = append(args, "/Out", logPath)
	return args
}

// extractXMLTag extracts the text content of a simple XML tag like <TagName>value</TagName>.
func extractXMLTag(xml, tag string) string {
	re := regexp.MustCompile(`<` + tag + `>([^<]+)</` + tag + `>`)
	m := re.FindStringSubmatch(xml)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

func extractFS(fsys embed.FS, root, destDir string) error {
	return fs.WalkDir(fsys, root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		target := filepath.Join(destDir, rel)

		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := fsys.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

// FindPlatform searches for the 1C platform executable on the current OS.
// Returns the last match from sorted glob results (latest version by lexical order).
func FindPlatform() (string, error) {
	patterns := platformPatterns()
	for _, pattern := range patterns {
		matches, _ := filepath.Glob(pattern)
		if len(matches) > 0 {
			return matches[len(matches)-1], nil
		}
	}
	return "", fmt.Errorf("1C platform not found in standard paths")
}

// versionAttrRe matches the 1C XML dump format version attribute (version="2.X" or
// version="2.X.Y"). The "2." prefix naturally excludes the XML declaration
// (<?xml version="1.0"?>), so no separate guard is needed.
//
//garble:ignore
var versionAttrRe = regexp.MustCompile(`(version=")2\.\d+(?:\.\d+)?(")`)

// platformVersionRe extracts the 8.Major.Minor.Patch version from a platform path.
// Works with paths like:
//   - C:\Program Files\1cv8\8.3.27.1859\bin\1cv8.exe
//   - /opt/1cv8/x86_64/8.3.22.1709/1cv8
//   - /Applications/1cv8.localized/8.3.25.1000/1cv8.app/Contents/MacOS/1cv8
//
//garble:ignore
var platformVersionRe = regexp.MustCompile(`8\.(\d+)\.(\d+)`)

// extractPlatformMinor parses the platform path and returns the minor version number.
// For "8.3.27.1859" it returns (3, 27, true). For "8.5.1.100" it returns (5, 1, true).
// If the version cannot be parsed, it returns (0, 0, false).
func extractPlatformMinor(platformExe string) (major, minor int, ok bool) {
	m := platformVersionRe.FindStringSubmatch(platformExe)
	if len(m) < 3 {
		return 0, 0, false
	}
	maj, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return maj, min, true
}

// formatVersionForPlatform determines the best XML format version for the given
// platform executable path. If the platform version cannot be detected, returns
// defaultFormatVersion (the safest baseline).
func formatVersionForPlatform(platformExe string) string {
	major, minor, ok := extractPlatformMinor(platformExe)
	if !ok {
		return defaultFormatVersion
	}

	// Platform 8.5+ uses format 2.21.
	if major >= 5 {
		return platform85FormatVersion
	}

	// Platform 8.3.X: find the highest format version it supports.
	if major == 3 {
		for _, pv := range platformFormatVersions {
			if minor >= pv.minMinor {
				return pv.version
			}
		}
	}

	return defaultFormatVersion
}

// patchFormatVersion walks the extension directory and rewrites the 1C XML dump
// format version attribute (version="2.X") in all XML files to match the target
// platform. This allows the same extension source to be loaded by older 1C
// platforms that do not recognize newer format versions.
func patchFormatVersion(dir, targetVersion string) error {
	replacement := []byte("${1}" + targetVersion + "${2}")
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(path), ".xml") {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}

		patched := versionAttrRe.ReplaceAll(data, replacement)
		if bytes.Equal(patched, data) {
			return nil
		}

		return os.WriteFile(path, patched, 0o644)
	})
}

// keepMappingRe matches the KeepMappingToExtendedConfigurationObjectsByIDs
// element introduced in 1C 8.3.15. Older platforms reject this element.
//
//garble:ignore
var defaultRunModeRe = regexp.MustCompile(`\s*<DefaultRunMode>[^<]*</DefaultRunMode>`)

var defaultRolesRe = regexp.MustCompile(
	`(?s)\s*<DefaultRoles>.*?</DefaultRoles>|\s*<DefaultRoles\s*/>`,
)

// stripDefaultRoles removes ONLY the DefaultRoles element, for customers whose
// Standard Subsystems configuration refuses to start a session while our role is
// in the configuration's effective ОсновныеРоли.
//
// This is not the default, and the reason is measured rather than reasoned. On
// every base measured, an ordinary least-privileged account holding roles of the
// configuration answers 200 with this element and 403 without it, while a user
// holding MCP_ОсновнаяРоль answers 200 either way. So the declaration is what
// grants the service to the restricted account a careful customer points the
// connector at, and stripping it makes an explicit assignment of
// MCP_ОсновнаяРоль mandatory for that account.
//
// An administrator is NOT a witness for this: on a real typical configuration an
// account holding ПолныеПрава and АдминистраторСистемы kept the service in every
// arm. Testing the flag from an administrator session will show nothing wrong.
//
// What the flag can and cannot do. It removes our contribution to ОсновныеРоли.
// On a Standard Subsystems library whose check COUNTS that list, that can return
// the count to an accepted value, but only if our role is the only extra entry.
// On a library like the one measured here, whose check tests only that
// АдминистраторСистемы and ПолныеПрава are present and ignores the count, our
// entry cannot cause the abort at all and the flag has nothing to fix. The
// tables and the two fingerprints are in extension/default_roles_test.go.
//
//garble:ignore
func stripDefaultRoles(cfgPath string) error {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	return os.WriteFile(cfgPath, defaultRolesRe.ReplaceAll(data, nil), 0o644)
}

// stripDefaultRunMode removes ONLY the DefaultRunMode element from
// Configuration.xml, for the case where the base configuration sets a different
// run mode and the platform treats that property as controlled.
//
//garble:ignore
func stripDefaultRunMode(cfgPath string) error {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	return os.WriteFile(cfgPath, defaultRunModeRe.ReplaceAll(data, nil), 0o644)
}

const windowsX86PlatformRoot = `C:\Program Files (x86)\1cv8`

func platformPatterns() []string {
	switch runtime.GOOS {
	case "windows":
		return []string{
			`C:\Program Files\1cv8\8.*\bin\1cv8.exe`,
			filepath.Join(windowsX86PlatformRoot, "8.*", "bin", "1cv8.exe"),
			`C:\Program Files\1cv8t\8.*\bin\1cv8t.exe`,
			`C:\Program Files (x86)\1cv8t\8.*\bin\1cv8t.exe`,
			`C:\Program Files\1cv82\8.*\bin\1cv8.exe`,
			`C:\Program Files (x86)\1cv82\8.*\bin\1cv8.exe`,
		}
	case "darwin":
		return []string{
			"/Applications/1cv8.localized/*/1cv8.app/Contents/MacOS/1cv8",
			"/Applications/1cv8t.localized/*/1cv8t.app/Contents/MacOS/1cv8t",
		}
	case "linux":
		return []string{
			"/opt/1cv8/x86_64/8.3.*/1cv8",
			"/opt/1cv8/x86_64/8.5.*/1cv8",
			"/opt/1C/v8.3/x86_64/1cv8",
		}
	default:
		return nil
	}
}
