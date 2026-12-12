package installer

import (
	"strconv"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/extension"
)

const shippedPlatform = "8.3.27"

func shippedConfiguration(t *testing.T) string {
	t.Helper()
	raw, err := extension.Source.ReadFile("src/Configuration.xml")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func writtenOps(calls []designerCall) []string {
	var ops []string
	for _, call := range calls {
		switch call.op {
		case "/LoadConfigFromFiles", "/UpdateDBCfg", "/ManageCfgExtensions":
			ops = append(ops, call.op)
		}
	}
	return ops
}

func TestInstallRetriesOnlyTheVerifiedRunModeMismatch(t *testing.T) {
	dir := newFakeDesigner(t, "runmode-cfe-drift")
	if err := Install(extension.Source, dir, false, fakePlatformExe(t), "", "", shippedPlatform, false); err != nil {
		t.Fatal(err)
	}
	calls := fakeCalls(t, dir)
	if got := strings.Join(writtenOps(calls), " "); got != "/LoadConfigFromFiles /UpdateDBCfg /LoadConfigFromFiles /UpdateDBCfg" {
		t.Fatalf("mutations: %s", got)
	}
	first := loadedConfiguration(t, dir, 1)
	second := loadedConfiguration(t, dir, 2)
	if !strings.Contains(first, "<DefaultRunMode>ManagedApplication</DefaultRunMode>") || defaultRunModeRe.ReplaceAllString(first, "") != second {
		t.Fatal("retry must remove only DefaultRunMode")
	}
	for _, cfg := range []string{first, second} {
		if extractXMLTag(cfg, "ConfigurationExtensionCompatibilityMode") != "Version8_3_14" || !strings.Contains(cfg, `version="2.20"`) {
			t.Fatal("compatibility or dump format changed")
		}
	}
}

func TestOpenWriteFailuresStopAndDescribeObservedState(t *testing.T) {
	tests := []struct{ mode, operations, diagnosis string }{
		{fakeModeExistsThenRunModeAlways, "/LoadConfigFromFiles", "Этап «Загрузка»"},
		{fakeModeLoadFails, "/LoadConfigFromFiles", "Редакторская версия могла измениться"},
		{fakeModeCompatNotFound, "/LoadConfigFromFiles", "Ожидаемое состояние не подтверждено"},
		{"compat-error", "/LoadConfigFromFiles", "режимом 8.3.14"},
		{"late-collision", "/LoadConfigFromFiles", "Применённое состояние не подтверждено"},
		{"runmode-editor-changed", "/LoadConfigFromFiles /UpdateDBCfg", "основного режима запуска"},
		{"runmode-contradicted-result", "/LoadConfigFromFiles /UpdateDBCfg", "код 101, результат 1."},
		{fakeModeBothPredicates, "/LoadConfigFromFiles /UpdateDBCfg", "Применённая версия отсутствует"},
		{fakeModeInheritedOverride, "/LoadConfigFromFiles /UpdateDBCfg", "Этап «Применение»"},
		{fakeModeUnrelatedApplyFailure, "/LoadConfigFromFiles /UpdateDBCfg", "Применённая версия отсутствует"},
		{fakeModeRunModeAlways, "/LoadConfigFromFiles /UpdateDBCfg /LoadConfigFromFiles /UpdateDBCfg", "основного режима запуска"},
	}
	for _, test := range tests {
		t.Run(test.mode, func(t *testing.T) {
			dir := newFakeDesigner(t, test.mode)
			err := Install(extension.Source, dir, false, fakePlatformExe(t), "", "", shippedPlatform, false)
			if err == nil || !strings.Contains(err.Error(), test.diagnosis) || strings.Contains(err.Error(), unrelatedApplyLog) {
				t.Fatalf("diagnosis: %v", err)
			}
			if actual := strings.Join(writtenOps(fakeCalls(t, dir)), " "); actual != test.operations {
				t.Fatalf("mutations %q, want %q", actual, test.operations)
			}
			for i := 1; i <= countFakeCalls(dir, "/LoadConfigFromFiles"); i++ {
				if cfg := readFakeFile(dir, "loaded-"+strconv.Itoa(i)+".xml"); cfg != "" && extractXMLTag(cfg, "ConfigurationExtensionCompatibilityMode") != "Version8_3_14" {
					t.Fatal("compatibility mode changed")
				}
			}
		})
	}
}
