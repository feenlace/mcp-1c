package installer

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/extension"
)

func TestFirstOnlyChecksTargetUnderLockAndRefusesKnownExtension(t *testing.T) {
	dir := newFakeDesigner(t, fakeModeOK)
	if err := seedFakeTarget(dir, "0.4.8", false, false); err != nil {
		t.Fatal(err)
	}
	sources, err := preparedSources(extension.Source, "")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sources)
	checked := false
	guard := func() error {
		checked = true
		lock, err := lockInstallDatabase(dir, false)
		if err == nil {
			lock.Close()
			t.Fatal("target recheck ran outside the CLI target lock")
		}
		if len(fakeCalls(t, dir)) != 0 {
			t.Fatal("DESIGNER ran before the physical target was rechecked")
		}
		return nil
	}
	applied, err := installLegacyExtension(t.Context(), sources, legacyDesigner{platform: fakePlatformExe(t), database: dir},
		shippedPlatform, false, &installConfirmation{recheck: guard}, func(stage InstallStage) { t.Fatalf("unexpected stage %v", stage) })
	if !checked || applied || err == nil || !strings.Contains(err.Error(), "уже занято") {
		t.Fatalf("known old extension was not refused: checked=%v applied=%v, error %v", checked, applied, err)
	}
	if ops := writtenOps(fakeCalls(t, dir)); len(ops) != 0 {
		t.Fatalf("first-only request wrote to an occupied name: %v", ops)
	}
}

func TestFirstOnlyReportsTypedStagesAndNeverPrintsToStdout(t *testing.T) {
	dir := newFakeDesigner(t, fakeModeOK)
	sources, err := preparedSources(extension.Source, "")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sources)
	var events []InstallStage
	var applied bool
	stdout := captureStdout(t, func() {
		applied, err = installLegacyExtension(t.Context(), sources, legacyDesigner{platform: fakePlatformExe(t), database: dir},
			shippedPlatform, false, &installConfirmation{recheck: func() error { return nil }}, func(stage InstallStage) { events = append(events, stage) })
	})
	if err != nil || !applied || !slices.Equal(events, []InstallStage{InstallLoading, InstallApplying, InstallApplied}) {
		t.Fatalf("first installation events %v, applied=%v, error=%v", events, applied, err)
	}
	if stdout != "" {
		t.Fatalf("native operation produced stdio: %q", stdout)
	}
	for _, call := range fakeCalls(t, dir) {
		if slices.Contains(call.args, "/N") || slices.Contains(call.args, "/P") {
			t.Fatalf("first-only path passed credentials into %s", call.op)
		}
	}
}

func TestFirstInstallTargetRejectsFileReplacementInSameFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the local installer checks POSIX executable permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "1Cv8.1CD")
	if err := os.WriteFile(path, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	platform := fakePlatformExe(t)
	first, err := captureFirstInstallTarget(dir, platform)
	if err != nil {
		t.Fatal(err)
	}
	same, err := captureFirstInstallTarget(dir, platform)
	if err != nil || !first.same(same) {
		t.Fatal("same physical target was not recognized")
	}
	if err := os.WriteFile(path+".replacement", []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".replacement", path); err != nil {
		t.Fatal(err)
	}
	replaced, err := captureFirstInstallTarget(dir, platform)
	if err != nil || first.same(replaced) {
		t.Fatal("replacement file was not distinguished")
	}
}

func TestFirstOnlyRechecksPhysicalFileAtWriteAndReceiptEdges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the local installer checks POSIX executable permissions")
	}
	cases := []struct {
		name, mode, operations, message string
		replaceAt                       int
	}{
		{"before Load", fakeModeOK, "", "остановлена до записи", 2},
		{"before Apply", fakeModeOK, "/LoadConfigFromFiles", "Применение остановлено до запуска", 3},
		{"before success", fakeModeOK, "/LoadConfigFromFiles /UpdateDBCfg", "Результат применения требует проверки", 4},
		{"before retry", fakeModeRunModeMismatch, "/LoadConfigFromFiles /UpdateDBCfg", "Повторная загрузка остановлена", 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := newFakeDesigner(t, tc.mode)
			database := filepath.Join(dir, "1Cv8.1CD")
			if err := os.WriteFile(database, []byte("first"), 0600); err != nil {
				t.Fatal(err)
			}
			platform := fakePlatformExe(t)
			original, err := captureFirstInstallTarget(dir, platform)
			if err != nil {
				t.Fatal(err)
			}
			sources, err := preparedSources(extension.Source, "")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(sources)
			checks := 0
			guard := func() error {
				checks++
				if checks == tc.replaceAt {
					if err := os.WriteFile(database+".next", []byte("replacement"), 0600); err != nil {
						return err
					}
					if err := os.Rename(database+".next", database); err != nil {
						return err
					}
				}
				current, err := captureFirstInstallTarget(dir, platform)
				if err != nil || !original.same(current) {
					return errors.New("Файл базы изменился.")
				}
				return nil
			}
			applied, err := installLegacyExtension(t.Context(), sources, legacyDesigner{platform: platform, database: dir},
				shippedPlatform, false, &installConfirmation{recheck: guard}, func(InstallStage) {})
			if applied || err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("unsafe result after target change: applied=%v, error %v", applied, err)
			}
			if got := strings.Join(writtenOps(fakeCalls(t, dir)), " "); got != tc.operations {
				t.Fatalf("mutations: %s, expected %s", got, tc.operations)
			}
		})
	}
}

func TestFirstOnlyPreservesKnownAccessRefusalsWithoutNativeLog(t *testing.T) {
	for _, tc := range []struct {
		mode, message, guidance string
		want                    designerAccessRefusal
	}{
		{"catalog-access-denied", "недостаточно прав", "правами администратора", designerAccessDenied},
		{"catalog-user-unknown", "не опознал пользователя", "Проверьте имя и пароль пользователя этой базы, затем повторите проверку", designerUserUnknown},
		{"catalog-error", "не подтвердил список", "", designerAccessUnknown},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			dir := newFakeDesigner(t, tc.mode)
			designer := legacyDesigner{platform: fakePlatformExe(t), database: dir, dir: t.TempDir(), limitReads: true}
			_, err := designer.initialState(t.Context())
			if err == nil || !strings.Contains(err.Error(), tc.message) || strings.Contains(err.Error(), "RELEASE_TEST_SECRET") {
				t.Fatalf("unexpected access diagnosis: %v", err)
			}
			if !strings.Contains(err.Error(), "остановлена до записи") ||
				(tc.guidance != "" && !strings.Contains(err.Error(), tc.guidance)) ||
				(tc.want == designerAccessUnknown && strings.Contains(err.Error(), "Проверьте имя и пароль")) {
				t.Fatalf("unexpected recovery guidance: %v", err)
			}
			var received designerAccessRefusal
			if typed := errors.As(err, &received); typed != (tc.want != designerAccessUnknown) || received != tc.want {
				t.Fatalf("access result lost or invented: %v", err)
			}
			if ops := writtenOps(fakeCalls(t, dir)); len(ops) != 0 {
				t.Fatalf("unexpected write: %v", ops)
			}
		})
	}
}
