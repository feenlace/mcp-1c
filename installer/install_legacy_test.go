package installer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/extension"
)

func TestOpenInstallRefusesDuplicateBeforeWriting(t *testing.T) {
	dir := newFakeDesigner(t, "duplicate-name")
	err := Install(extension.Source, dir, false, fakePlatformExe(t), "", "", shippedPlatform, false)
	for _, call := range fakeCalls(t, dir) {
		switch call.op {
		case "/LoadConfigFromFiles", "/UpdateDBCfg", "/ManageCfgExtensions":
			t.Fatalf("occupied name reached %s before refusal (error %v)", call.op, err)
		}
	}
	if err == nil {
		t.Fatal("installation accepted duplicate target name")
	}
}

func TestOpenInstallReadbackRefusals(t *testing.T) {
	tests := []struct {
		mode, preset string
	}{
		{"catalog-error", ""},
		{"missing-result", ""},
		{"mixed-absence", ""},
		{"partial-absence", ""},
		{"output-error", ""},
		{fakeModeOK, "foreign"},
		{fakeModeOK, "staged"},
		{fakeModeOK, "blank"},
	}
	for _, test := range tests {
		t.Run(test.mode+test.preset, func(t *testing.T) {
			dir := newFakeDesigner(t, test.mode)
			if test.preset != "" {
				if err := seedFakeTarget(dir, "0.4.10", test.preset == "staged", test.preset != "staged"); err != nil {
					t.Fatal(err)
				}
				if test.preset == "blank" {
					for _, name := range []string{fakeInfobaseFile, "applied.xml"} {
						if err := os.WriteFile(filepath.Join(dir, name), []byte("blank configuration data"), 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			var err error
			out := captureStdout(t, func() {
				err = Install(extension.Source, dir, false, fakePlatformExe(t), "TestOperator", "RELEASE_TEST_SECRET", shippedPlatform, false)
			})
			if err == nil || !strings.Contains(err.Error(), "остановлена до записи") || strings.Contains(out+err.Error(), "RELEASE_TEST_SECRET") {
				t.Fatalf("unsafe or unsanitized diagnostic: %v", err)
			}
			if ops := writtenOps(fakeCalls(t, dir)); len(ops) != 0 {
				t.Fatalf("unexpected writes: %v", ops)
			}
		})
	}
}

func TestOpenInstallRoleTransitionsAndNoWritesOnMatches(t *testing.T) {
	for _, mode := range []string{fakeModeOK, fakeModeRunModeMismatch} {
		t.Run(mode, func(t *testing.T) {
			dir := newFakeDesigner(t, mode)
			fresh := 2
			if mode == fakeModeRunModeMismatch {
				fresh = 4
			}
			steps := []struct {
				strip  bool
				writes int
			}{{false, fresh}, {false, 0}, {true, 2}, {true, 0}, {false, 2}, {false, 0}}
			written := 0
			for i, step := range steps {
				var err error
				out := captureStdout(t, func() {
					err = Install(extension.Source, dir, false, fakePlatformExe(t), "", "", shippedPlatform, step.strip)
				})
				if err != nil {
					t.Fatalf("step %d: %v", i, err)
				}
				written += step.writes
				if ops := writtenOps(fakeCalls(t, dir)); len(ops) != written || slices.Contains(ops, "/ManageCfgExtensions") {
					t.Fatalf("step %d: %v", i, ops)
				}
				if (step.writes == 0) != strings.Contains(out, "Запись не выполнялась.") {
					t.Fatalf("step %d: wrong outcome message", i)
				}
				if step.writes == 0 && strings.Contains(out, roleNoteCannotDoIt) {
					t.Fatalf("step %d: note claims access on a read-only result", i)
				}
				applied := readFakeFile(dir, "applied.xml")
				if strings.Contains(applied, "<DefaultRoles>") == step.strip || strings.Contains(applied, "<DefaultRunMode>") != (mode == fakeModeOK) || extractXMLTag(applied, "ConfigurationExtensionCompatibilityMode") != "Version8_3_14" {
					t.Fatalf("step %d changed an unexpected property", i)
				}
			}
		})
	}
}

func TestOpenInstallUpdatesKnownOldInPlaceAndKeepsDesignerArgs(t *testing.T) {
	dir := newFakeDesigner(t, fakeModeOK)
	if err := seedFakeTarget(dir, "0.4.8", false, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "native-xml-format"), []byte("2.8"), 0600); err != nil {
		t.Fatal(err)
	}
	const target = `srv-1c\TestInfobase`
	if err := Install(extension.Source, target, true, fakePlatformExe(t), "TestOperator", "TestPassword", "8.3.14", false); err != nil {
		t.Fatal(err)
	}
	calls := fakeCalls(t, dir)
	if got := strings.Join(writtenOps(calls), " "); got != "/LoadConfigFromFiles /UpdateDBCfg" {
		t.Fatalf("update commands: %s", got)
	}
	seen := map[string]bool{}
	for _, call := range calls {
		if call.args[0] != "DESIGNER" || fakeArg(call.args, "/S") != target || fakeArg(call.args, "/F") != "" || fakeArg(call.args, "/N") != "TestOperator" || fakeArg(call.args, "/P") != "TestPassword" {
			t.Fatalf("wrong Designer arguments on %s", call.op)
		}
		for _, option := range []string{"/Out", "/DumpResult"} {
			path := fakeArg(call.args, option)
			if path == "" || seen[path] {
				t.Fatalf("missing or reused %s on %s", option, call.op)
			}
			seen[path] = true
		}
	}
	cfg := loadedConfiguration(t, dir, 1)
	if extractXMLTag(cfg, "Version") != bundledExtensionVersion || extractXMLTag(cfg, "ConfigurationExtensionCompatibilityMode") != "Version8_3_14" || !strings.Contains(cfg, `version="2.8"`) {
		t.Fatal("upgrade did not keep 8.3.14 and the requested XML format")
	}
}

func TestOpenInstallUpdatesStrippedAndRepeatsWithoutWriting(t *testing.T) {
	for _, version := range []string{"0.4.10", "0.4.12"} {
		t.Run(version, func(t *testing.T) {
			dir := newFakeDesigner(t, fakeModeOK)
			if err := seedFakeTarget(dir, version, false, false); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{fakeInfobaseFile, "applied.xml"} {
				if err := stripDefaultRoles(filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if err := Install(extension.Source, dir, false, fakePlatformExe(t), "", "", shippedPlatform, true); err != nil {
					t.Fatal(err)
				}
			}
			if got := writtenOps(fakeCalls(t, dir)); !slices.Equal(got, []string{"/LoadConfigFromFiles", "/UpdateDBCfg"}) {
				t.Fatalf("unexpected writes: %v", got)
			}
			config := loadedConfiguration(t, dir, 1)
			if extractXMLTag(config, "Version") != bundledExtensionVersion || declaresOurRoleAsDefault(filepath.Join(dir, "applied.xml")) {
				t.Fatal("explicit strip flag did not preserve the removed default role during update")
			}
		})
	}
}

func TestOpenAcceptsObservedAppliedStateAfterMissingReceiptWithoutRetry(t *testing.T) {
	dir := newFakeDesigner(t, "unknown-apply-result")
	if err := Install(extension.Source, dir, false, fakePlatformExe(t), "", "", shippedPlatform, false); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(writtenOps(fakeCalls(t, dir)), " "); got != "/LoadConfigFromFiles /UpdateDBCfg" {
		t.Fatalf("unnecessary write after readback: %s", got)
	}
}

func TestOpenInstallReadsNativeFormatOnFreshAndRepeat(t *testing.T) {
	dir := newFakeDesigner(t, fakeModeOK)
	if err := os.WriteFile(filepath.Join(dir, "native-xml-format"), []byte("2.8"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Install(extension.Source, dir, false, fakePlatformExe(t), "", "", "8.3.14", false); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(writtenOps(fakeCalls(t, dir)), " "); got != "/LoadConfigFromFiles /UpdateDBCfg" {
		t.Fatalf("mutations: %s", got)
	}
}

func TestOpenRoleOnlyCannotRetryWithoutExistingRunMode(t *testing.T) {
	for _, strip := range []bool{false, true} {
		dir := newFakeDesigner(t, fakeModeRunModeMismatch)
		if err := seedFakeTarget(dir, bundledExtensionVersion, false, false); err != nil {
			t.Fatal(err)
		}
		appliedPath := filepath.Join(dir, "applied.xml")
		if !strip {
			for _, path := range []string{appliedPath, filepath.Join(dir, fakeInfobaseFile)} {
				if err := stripDefaultRoles(path); err != nil {
					t.Fatal(err)
				}
			}
		}
		before := readFakeFile(dir, "applied.xml")
		err := Install(extension.Source, dir, false, fakePlatformExe(t), "", "", shippedPlatform, strip)
		if err == nil || !strings.Contains(err.Error(), "прежняя применённая версия "+bundledExtensionVersion) {
			t.Fatalf("role-only request failed to report the retained version: %v", err)
		}
		if got := strings.Join(writtenOps(fakeCalls(t, dir)), " "); got != "/LoadConfigFromFiles /UpdateDBCfg" {
			t.Fatalf("role-only request changed more than requested: %s", got)
		}
		if readFakeFile(dir, "applied.xml") != before || !strings.Contains(loadedConfiguration(t, dir, 1), "<DefaultRunMode>ManagedApplication</DefaultRunMode>") {
			t.Fatal("existing run mode or applied content changed")
		}
	}
}

func TestOpenStopsBeforeNativeCommandsIfPlatformVersionIsUnknown(t *testing.T) {
	dir := newFakeDesigner(t, fakeModeOK)
	err := Install(extension.Source, dir, false, fakePlatformExe(t), "", "", "", false)
	if err == nil || !strings.Contains(err.Error(), "--platform-version") || len(fakeCalls(t, dir)) != 0 {
		t.Fatalf("unknown platform version reached native operations: %v", err)
	}
}
