package installer

import (
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/extension"
	"github.com/feenlace/mcp-1c/internal/profile"
)

func installIntentFixture(t *testing.T, input FirstInstallInput, version string) (FirstInstallTarget, FirstInstallInput, string) {
	t.Helper()
	dir := newFakeDesigner(t, fakeModeOK)
	if input.Server == "" {
		input.Folder = dir
		if err := os.WriteFile(filepath.Join(dir, "1Cv8.1CD"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if version != "" {
		if err := seedFakeTarget(dir, version, false, false); err != nil {
			t.Fatal(err)
		}
	}
	program := fakePlatformExe(t)
	platform := filepath.Join(t.TempDir(), firstInstallPlatformVersion, filepath.Base(program))
	if err := os.Mkdir(filepath.Dir(platform), 0700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		// Windows keeps the running test image locked through all of its hard links.
		data, err := os.ReadFile(program)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(platform, data, 0700); err != nil {
			t.Fatal(err)
		}
	} else if err := os.Link(program, platform); err != nil {
		t.Fatal(err)
	}
	target, err := captureInstallTarget(input, platform, firstInstallPlatformVersion)
	if err != nil {
		t.Fatal(err)
	}
	return target, input, dir
}

func TestInstallRoleIntentRefusesAnOldPreviewAndAStaleConfirmation(t *testing.T) {
	target, input, dir := installIntentFixture(t, FirstInstallInput{Intent: InstallRoleIntent, StripDefaultRoles: true}, bundledExtensionVersion)
	preview, err := prepareInstallOnTarget(t.Context(), target, input)
	if err != nil || preview.Target == nil {
		t.Fatalf("current role action unavailable: %v", err)
	}
	for _, version := range []string{"0.4.8", "0.4.12"} {
		if err := seedFakeTarget(dir, version, false, false); err != nil {
			t.Fatal(err)
		}
		if old, err := prepareInstallOnTarget(t.Context(), target, input); err == nil || old.Target != nil {
			t.Fatalf("offered a role-only confirmation on %s", version)
		}
	}
	applied, err := InstallConfirmed(t.Context(), extension.Source, preview.Target, input, func(InstallStage) {})
	if err == nil || applied || len(writtenOps(fakeCalls(t, dir))) != 0 {
		t.Fatalf("the stale role confirmation did not stop safely: %v", err)
	}
}

func TestInstallRoleIntentPreservesMissingRunModeAndSkipsTheSameValue(t *testing.T) {
	target, input, dir := installIntentFixture(t, FirstInstallInput{Intent: InstallRoleIntent, StripDefaultRoles: true}, bundledExtensionVersion)
	for _, path := range []string{fakeInfobaseFile, "applied.xml"} {
		if err := stripDefaultRunMode(filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
	}
	preview, err := prepareInstallOnTarget(t.Context(), target, input)
	if err != nil || preview.Target == nil || preview.InstalledVersion != bundledExtensionVersion || !preview.InstalledRoleDeclared || preview.TargetRoleDeclared {
		t.Fatalf("unexpected role preview: %v", err)
	}
	if applied, err := InstallConfirmed(t.Context(), extension.Source, preview.Target, input, func(InstallStage) {}); err != nil || !applied {
		t.Fatalf("role change did not apply: %v", err)
	}
	for _, path := range []string{fakeInfobaseFile, "applied.xml"} {
		data, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil || extractXMLTag(string(data), "Version") != bundledExtensionVersion || strings.Contains(string(data), "<DefaultRunMode>") || declaresOurRoleAsDefault(filepath.Join(dir, path)) {
			t.Fatal("role-only change did not preserve the extension version and absent run mode")
		}
	}
	same, err := prepareInstallOnTarget(t.Context(), target, input)
	if err != nil || !same.Unchanged || same.Target != nil || !slices.Equal(writtenOps(fakeCalls(t, dir)), []string{"/LoadConfigFromFiles", "/UpdateDBCfg"}) {
		t.Fatalf("same role should be a no-op: %v", err)
	}
}

func TestInstallUpdateIntentKeepsRoleAndUsesTheConfirmedXMLHint(t *testing.T) {
	target, input, dir := installIntentFixture(t, FirstInstallInput{Intent: InstallUpdateIntent, PlatformVersion: "8.3.14"}, "0.4.8")
	input.Platform = filepath.Join(t.TempDir(), "Конфигуратор предприятия"+filepath.Ext(target.platform))
	if err := os.Rename(target.platform, input.Platform); err != nil {
		t.Fatal(err)
	}
	target, err := captureInstallTarget(input, input.Platform, target.platformVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "native-xml-format"), []byte("2.20"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateInstallPlatformVersion(input.PlatformVersion, target.platformVersion); err != nil {
		t.Fatal(err)
	}
	preview, err := prepareInstallOnTarget(t.Context(), target, input)
	if err != nil || preview.Target == nil || !preview.UpdateAvailable || preview.InstalledVersion != "0.4.8" || preview.BundledVersion != bundledExtensionVersion || !preview.TargetRoleDeclared {
		t.Fatalf("unexpected update preview: %v", err)
	}
	nativeCount := len(fakeCalls(t, dir))
	changed := input
	changed.Platform = filepath.Join(filepath.Dir(input.Platform), "Другой конфигуратор")
	if applied, err := InstallConfirmed(t.Context(), extension.Source, preview.Target, changed, func(InstallStage) {}); err == nil || applied || len(fakeCalls(t, dir)) != nativeCount {
		t.Fatal("a changed executable path reused the previous confirmation")
	}
	changed = input
	changed.PlatformVersion = "8.3.15"
	if applied, err := InstallConfirmed(t.Context(), extension.Source, preview.Target, changed, func(InstallStage) {}); err == nil || applied || len(fakeCalls(t, dir)) != nativeCount {
		t.Fatal("a changed source format reused the previous confirmation")
	}
	if applied, err := InstallConfirmed(t.Context(), extension.Source, preview.Target, input, func(InstallStage) {}); err != nil || !applied {
		t.Fatalf("the confirmed update failed: %v", err)
	}
	config := loadedConfiguration(t, dir, 1)
	if !strings.Contains(config, `version="2.8"`) || extractXMLTag(config, "Version") != bundledExtensionVersion ||
		extractXMLTag(config, "ConfigurationExtensionCompatibilityMode") != "Version8_3_14" || !declaresOurRoleAsDefault(filepath.Join(dir, "applied.xml")) ||
		!slices.Equal(writtenOps(fakeCalls(t, dir)), []string{"/LoadConfigFromFiles", "/UpdateDBCfg"}) {
		t.Fatal("upgrade did not keep default role or extension compatibility with the chosen XML hint")
	}
}

func TestInstallUpdateIntentPreviewsKnown0412WithoutWriting(t *testing.T) {
	target, input, dir := installIntentFixture(t, FirstInstallInput{Intent: InstallUpdateIntent}, "0.4.12")
	preview, err := prepareInstallOnTarget(t.Context(), target, input)
	if err != nil || preview.Target == nil || !preview.UpdateAvailable || preview.Unchanged || preview.InstalledVersion != "0.4.12" || preview.BundledVersion != bundledExtensionVersion {
		t.Fatalf("expected an update confirmation for the known 0.4.12: %+v, %v", preview, err)
	}
	if got := writtenOps(fakeCalls(t, dir)); len(got) != 0 {
		t.Fatalf("update preview wrote to the database: %v", got)
	}
}

func TestInstallUpdateIntentPreservesStrippedRoleAndOmittedRunMode(t *testing.T) {
	for _, oldVersion := range []string{"0.4.10", "0.4.11", "0.4.12"} {
		t.Run(oldVersion, func(t *testing.T) {
			target, input, dir := installIntentFixture(t, FirstInstallInput{Intent: InstallUpdateIntent}, oldVersion)
			for _, name := range []string{fakeInfobaseFile, "applied.xml"} {
				path := filepath.Join(dir, name)
				if err := stripDefaultRunMode(path); err != nil {
					t.Fatal(err)
				}
				if err := stripDefaultRoles(path); err != nil {
					t.Fatal(err)
				}
			}
			preview, err := prepareInstallOnTarget(t.Context(), target, input)
			if err != nil || preview.Target == nil || !preview.UpdateAvailable || preview.InstalledVersion != oldVersion || preview.BundledVersion != bundledExtensionVersion ||
				preview.InstalledRoleDeclared || preview.TargetRoleDeclared || len(writtenOps(fakeCalls(t, dir))) != 0 {
				t.Fatalf("unexpected %s update preview: %+v, %v", oldVersion, preview, err)
			}
			if applied, err := InstallConfirmed(t.Context(), extension.Source, preview.Target, input, func(InstallStage) {}); err != nil || !applied {
				t.Fatalf("the confirmed %s update failed: %v", oldVersion, err)
			}
			repeat, err := prepareInstallOnTarget(t.Context(), target, input)
			if err != nil || !repeat.Unchanged || repeat.UpdateAvailable || repeat.Target != nil || repeat.InstalledVersion != bundledExtensionVersion {
				t.Fatalf("the current extension still offered an update: %v", err)
			}
			if got := writtenOps(fakeCalls(t, dir)); !slices.Equal(got, []string{"/LoadConfigFromFiles", "/UpdateDBCfg"}) {
				t.Fatalf("unexpected writes: %v", got)
			}
			config := loadedConfiguration(t, dir, 1)
			if extractXMLTag(config, "Version") != bundledExtensionVersion || strings.Contains(config, "<DefaultRunMode>") ||
				declaresOurRoleAsDefault(filepath.Join(dir, "applied.xml")) {
				t.Fatal("update changed the omitted run mode or restored the stripped role")
			}
		})
	}
}

func TestInstallPlatformVersionHintIsBoundedByTheDiscoveredExecutable(t *testing.T) {
	for _, tc := range []struct{ hint, field string }{
		{"", ""},
		{"8.3.27.2130", ""},
		{"8.3.13", "platform-version"},
		{"8.3.28", "platform-version"},
		{"unsafe8.3.14", "platform-version"},
	} {
		err := validateInstallPlatformVersion(tc.hint, firstInstallPlatformVersion)
		if (tc.field == "") != (err == nil) || err != nil && (err.Field != tc.field || strings.Contains(err.Message, "unsafe")) {
			t.Fatal("wrong platform validation result")
		}
	}
}

func TestDesignerPathGuardHoldsUntilExitAndStopsNextCommand(t *testing.T) {
	dir := newFakeDesigner(t, fakeModeOK)
	checks, releases := 0, 0
	designer := legacyDesigner{platform: fakePlatformExe(t), database: dir, dir: t.TempDir(), holdPlatform: func(*exec.Cmd) (func(), error) {
		checks++
		if checks > 1 {
			return nil, os.ErrPermission
		}
		return func() {
			releases++
			if len(fakeCalls(t, dir)) != 1 {
				t.Fatal("released the selected platform before the original process ran")
			}
		}, nil
	}}
	first := designer.command(t.Context(), nil, "/DumpDBCfgList", "")
	if !first.started || !first.ok() || releases != 1 {
		t.Fatal("the approved Designer command did not finish and release its guard")
	}
	second := designer.command(t.Context(), func() { t.Fatal("write started after the Designer changed") }, "/UpdateDBCfg", "", "-Extension", extensionName)
	if second.started || second.preparation != designerPathChanged || len(fakeCalls(t, dir)) != 1 {
		t.Fatal("the changed Designer received a second command")
	}
}

func TestConfirmedServerDispatchUsesProtectedTargetAndActor(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("the protected Designer descriptor is qualified on macOS arm64")
	}
	endpoint, ref, _ := strings.Cut(fakeProtectedServer, "/")
	input := FirstInstallInput{Server: endpoint, Ref: ref, User: fakeProtectedUser, Password: fakeProtectedPassword, StripDefaultRoles: true}
	target, input, dir := installIntentFixture(t, input, "")
	preview, err := prepareInstallOnTarget(t.Context(), target, input)
	if err != nil || preview.Target == nil || preview.TargetRoleDeclared || preview.DatabaseAddress != fakeProtectedServer {
		t.Fatalf("unexpected server fixture preview: %v", err)
	}
	count := len(fakeCalls(t, dir))
	for _, change := range []func(*FirstInstallInput){
		func(input *FirstInstallInput) { input.Ref += " 2" },
		func(input *FirstInstallInput) { input.User += " 2" },
		func(input *FirstInstallInput) { input.Password += " 2" },
	} {
		changed := input
		change(&changed)
		if applied, err := InstallConfirmed(t.Context(), extension.Source, preview.Target, changed, func(InstallStage) {}); err == nil || applied || len(fakeCalls(t, dir)) != count {
			t.Fatal("changed server registration or actor reused a confirmation")
		}
	}
	if applied, err := InstallConfirmed(t.Context(), extension.Source, preview.Target, input, func(InstallStage) {}); err != nil || !applied {
		t.Fatalf("the synthetic server operation failed: %v", err)
	}
	calls := fakeCalls(t, dir)
	for _, call := range calls {
		if !slices.Equal(call.args, []string{"protected-target-and-actor-match"}) {
			t.Fatalf("inconsistent target on %s", call.op)
		}
	}
	if !slices.Equal(writtenOps(calls), []string{"/LoadConfigFromFiles", "/UpdateDBCfg"}) || declaresOurRoleAsDefault(filepath.Join(dir, "applied.xml")) {
		t.Fatal("first installation did not respect the selected role option")
	}
}

func TestWindowsServerUsesDirectCLIArgumentsAndPrivateFiles(t *testing.T) {
	_, ref, _ := strings.Cut(fakeProtectedServer, "/")
	for _, tc := range []struct{ actor, user, password string }{
		{"anonymous", "", ""},
		{"user", fakeProtectedUser, ""},
		{"password", fakeProtectedUser, fakeProtectedPassword},
	} {
		t.Run(tc.actor, func(t *testing.T) {
			endpoint := "test-server-" + rand.Text() + ".invalid:25441"
			input := FirstInstallInput{Server: endpoint, Ref: ref, User: tc.user, Password: tc.password}
			target, input, dir := installIntentFixture(t, input, "")
			target.windowsServer = true
			physical, err := filepath.EvalSymlinks(target.platform)
			if err != nil {
				t.Fatal(err)
			}
			target.platform = physical
			home := filepath.Join(dir, "Личный профиль")
			if err := os.Mkdir(home, 0700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"HOME", "LOCALAPPDATA", "XDG_CONFIG_HOME"} {
				t.Setenv(name, home)
			}
			t.Setenv(fakeDirectServerEnv, tc.actor)
			t.Setenv(fakeDirectServerAddressEnv, endpoint+"/"+ref)
			preview, err := prepareInstallOnTarget(t.Context(), target, input)
			if err != nil || preview.Target == nil || !preview.FirstOnly {
				t.Fatalf("direct first-install preview failed: %v", err)
			}
			if tc.actor == "password" {
				applied, err := InstallConfirmed(t.Context(), extension.Source, preview.Target, input, func(InstallStage) {})
				if err != nil || !applied {
					t.Fatalf("direct confirmed installation failed: %v", err)
				}
				occupied, err := prepareInstallOnTarget(t.Context(), target, input)
				if err != nil || occupied.Target != nil || !occupied.FirstOnly || occupied.UpdateAvailable || occupied.InstalledVersion != bundledExtensionVersion {
					t.Fatalf("occupied first-install preview failed: %v", err)
				}
			}
			calls := fakeCalls(t, dir)
			if len(calls) == 0 {
				t.Fatal("the fake Designer never read the target")
			}
			for _, call := range calls {
				if !slices.Equal(call.args, []string{"direct-target-actor-and-paths-match"}) {
					t.Fatalf("direct invocation or private paths differed on %s", call.op)
				}
			}
			var wantWrites []string
			if tc.actor == "password" {
				wantWrites = []string{"/LoadConfigFromFiles", "/UpdateDBCfg"}
			}
			if !slices.Equal(writtenOps(calls), wantWrites) {
				t.Fatal("unexpected writes")
			}
			root, err := profile.Directory(false)
			if err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 0 {
				t.Fatal("installer left temporary files in the private profile")
			}
		})
	}
}

func TestServerPreviewAndConfirmationRefuseIncompleteOrDeniedReceipts(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("the protected Designer descriptor is qualified on macOS arm64")
	}
	endpoint, ref, _ := strings.Cut(fakeProtectedServer, "/")
	input := FirstInstallInput{Server: endpoint, Ref: ref, User: fakeProtectedUser, Password: fakeProtectedPassword}
	for _, mode := range []string{"missing-result", "catalog-access-denied", "catalog-user-unknown"} {
		t.Run(mode, func(t *testing.T) {
			target, input, dir := installIntentFixture(t, input, "")
			checked, err := prepareInstallOnTarget(t.Context(), target, input)
			if err != nil || checked.Target == nil {
				t.Fatalf("synthetic server was not ready before %s: %v", mode, err)
			}
			if err := os.WriteFile(filepath.Join(dir, fakeModeFile), []byte(mode), 0600); err != nil {
				t.Fatal(err)
			}
			preview, err := prepareInstallOnTarget(t.Context(), target, input)
			if err == nil || preview.Target != nil {
				t.Fatal("an incomplete or denied native preview returned a confirmation")
			}
			if applied, err := InstallConfirmed(t.Context(), extension.Source, checked.Target, input, func(InstallStage) {}); err == nil || applied || len(writtenOps(fakeCalls(t, dir))) != 0 {
				t.Fatal("the prior confirmation started a write after a failed native recheck")
			}
		})
	}
}
