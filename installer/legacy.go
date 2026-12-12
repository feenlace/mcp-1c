package installer

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/feenlace/mcp-1c/internal/profile"
)

const inspectExtension = "Откройте «Расширения конфигурации» выбранной базы и вместе с администратором проверьте издателя и обе версии MCP_HTTPService, включая неприменённые изменения."
const installObservationEnded = "Срок наблюдения истёк."

type installConfirmation struct {
	intent  InstallIntent
	before  nativeExtensionState
	recheck func() error
}

func (confirmation installConfirmation) checkState(initial nativeExtensionState) error {
	switch confirmation.intent {
	case InstallFirstIntent:
		if initial.count != 0 {
			return fmt.Errorf("Установка остановлена до записи. Имя MCP_HTTPService уже занято. %s", inspectExtension)
		}
	case InstallUpdateIntent, InstallRoleIntent:
		if initial != confirmation.before || !confirmation.intent.accepts(initial) {
			return fmt.Errorf("Расширение изменилось после проверки или выбранное действие больше недоступно. Проверьте базу заново.")
		}
	default:
		return fmt.Errorf("Проверьте выбранное действие заново.")
	}
	return nil
}

func installLegacyExtension(ctx context.Context, extDir string, designer legacyDesigner, platformVersion string, stripRoles bool, confirmed *installConfirmation, progress func(InstallStage)) (bool, error) {
	nativeVersion := designer.nativeVersion
	if nativeVersion == "" {
		nativeVersion = selectedPlatformVersion(designer.platform, platformVersion)
	}
	major, minor := parsePlatformVersion(nativeVersion, "")
	if major != 0 && platformOlderThan(major, minor, 3, 14) {
		return false, fmt.Errorf("платформа 8.%d.%d не поддерживается, минимальная версия 8.3.14", major, minor)
	}
	nativeFormat := formatVersionForPlatform(nativeVersion)
	if nativeFormat == defaultFormatVersion {
		return false, fmt.Errorf("не удалось определить формат нативной выгрузки. Укажите версию Конфигуратора через --platform-version")
	}
	sourceFormat := nativeFormat
	if platformVersion != "" {
		sourceFormat = formatVersionForPlatform(platformVersion)
		if sourceFormat == defaultFormatVersion {
			return false, fmt.Errorf("укажите в --platform-version поддерживаемую версию Конфигуратора 8.3.14 или новее")
		}
	}
	if err := patchFormatVersion(extDir, sourceFormat); err != nil {
		return false, fmt.Errorf("не удалось подготовить XML расширения")
	}
	cfgPath := filepath.Join(extDir, "Configuration.xml")
	cfg, err := os.ReadFile(cfgPath)
	if err != nil || extractXMLTag(string(cfg), "ConfigurationExtensionCompatibilityMode") != "Version8_3_14" {
		return false, fmt.Errorf("не подтверждён режим совместимости расширения 8.3.14")
	}
	if stripRoles {
		if err := stripDefaultRoles(cfgPath); err != nil {
			return false, fmt.Errorf("не удалось снять объявление основной роли в копии XML")
		}
	}

	lock, err := lockInstallDatabase(designer.database, designer.server)
	if err != nil {
		return false, err
	}
	defer lock.Close()

	if confirmed != nil {
		if err := confirmed.recheck(); err != nil {
			return false, err
		}
	}
	dir, err := os.MkdirTemp(designer.workRoot, "mcp-1c-readback-*")
	if err != nil {
		return false, fmt.Errorf("не удалось создать временную папку проверки")
	}
	defer os.RemoveAll(dir)
	designer.dir, designer.exportFormat = dir, nativeFormat
	if confirmed != nil {
		designer.limitReads = true
	}
	initial, err := designer.initialState(ctx)
	if confirmed != nil && installObservationExpired(ctx) {
		return false, fmt.Errorf("%s Запись остановлена до загрузки.", installObservationEnded)
	}
	if err != nil {
		return false, err
	}
	if confirmed != nil {
		if err := confirmed.checkState(initial); err != nil {
			return false, err
		}
	}
	wanted := currentExtension(stripRoles, initial.content.withoutRunMode)
	if initial.content == wanted {
		progress(InstallCurrent)
		return false, nil
	}
	if wanted.withoutRunMode && stripDefaultRunMode(cfgPath) != nil {
		return false, fmt.Errorf("не удалось сохранить форму основного режима запуска в копии XML")
	}
	write := func(stage InstallStage, operation string, args ...string) designerReceipt {
		if confirmed == nil {
			progress(stage)
			return designer.run(operation, "", args...)
		}
		return designer.command(ctx, func() { progress(stage) }, operation, "", args...)
	}

	var priorApplyError error
	for {
		if confirmed != nil && installObservationExpired(ctx) {
			if priorApplyError != nil {
				return false, fmt.Errorf("%s Повторная загрузка остановлена до запуска. %w", installObservationEnded, priorApplyError)
			}
			return false, fmt.Errorf("%s Запись остановлена до загрузки.", installObservationEnded)
		}
		if ctx.Err() != nil {
			if priorApplyError != nil {
				return false, fmt.Errorf("Повторная загрузка отменена. %w", priorApplyError)
			}
			return false, fmt.Errorf("установка отменена до загрузки")
		}
		stage := InstallLoading
		if priorApplyError != nil {
			stage = InstallRetrying
		}
		if confirmed != nil {
			if err := confirmed.recheck(); err != nil {
				if priorApplyError != nil {
					return false, fmt.Errorf("Повторная загрузка остановлена. %w %s", priorApplyError, err)
				}
				return false, fmt.Errorf("Установка остановлена до записи. %w", err)
			}
		}
		load := write(stage, "/LoadConfigFromFiles", extDir, "-Extension", extensionName)
		if !load.started {
			if load.deadline {
				if priorApplyError != nil {
					return false, fmt.Errorf("%s Повторная загрузка остановлена до запуска. %w", installObservationEnded, priorApplyError)
				}
				return false, fmt.Errorf("%s Запись остановлена до загрузки.", installObservationEnded)
			}
			if priorApplyError != nil {
				if load.preparation != "" {
					return false, fmt.Errorf("Повторная загрузка остановлена. %w %w", priorApplyError, load.preparation)
				}
				return false, fmt.Errorf("Не удалось запустить повторную загрузку. %w", priorApplyError)
			}
			return false, initial.writeError("Загрузка", load, initial, false)
		}
		staged := designer.readState(context.WithoutCancel(ctx))
		verifiedLoad := load.ok() && staged.content == wanted && staged.sameApplied(initial)
		if confirmed != nil && installObservationExpired(ctx) {
			if verifiedLoad {
				return false, fmt.Errorf("%s Редакторская загрузка подтверждена. Применение остановлено до запуска. %s", installObservationEnded, inspectExtension)
			}
			return false, fmt.Errorf("%s Применение остановлено до запуска. %w", installObservationEnded, staged.writeError("Загрузка", load, initial, false))
		}
		if !verifiedLoad || ctx.Err() != nil {
			return false, staged.writeError("Загрузка", load, initial, false)
		}

		if confirmed != nil {
			if err := confirmed.recheck(); err != nil {
				return false, fmt.Errorf("Загрузка уже запускалась. Применение остановлено до запуска. %w %s", err, inspectExtension)
			}
		}
		apply := write(InstallApplying, "/UpdateDBCfg", "-Extension", extensionName)
		if !apply.started {
			if apply.deadline {
				return false, fmt.Errorf("%s Редакторская загрузка подтверждена. Применение остановлено до запуска. %s", installObservationEnded, inspectExtension)
			}
			return false, staged.writeError("Применение", apply, initial, true)
		}
		after := designer.readState(context.WithoutCancel(ctx))
		if confirmed != nil {
			if err := confirmed.recheck(); err != nil {
				return false, fmt.Errorf("Загрузка и применение уже запускались. Результат применения требует проверки. %w %s", err, inspectExtension)
			}
		}
		if after.content == wanted && after.applied == after.editor && after.applied.valid() {
			progress(InstallApplied)
			return true, nil
		}
		priorApplyError = after.writeError("Применение", apply, initial, false)
		// A refused Apply can reserialize the editor container without changing any source file.
		if initial.content.version == wanted.version || wanted.withoutRunMode || !apply.runModeMismatch() ||
			after.content != staged.content || !after.sameApplied(initial) {
			return false, priorApplyError
		}
		if err := stripDefaultRunMode(cfgPath); err != nil {
			return false, priorApplyError
		}
		wanted = currentExtension(stripRoles, true)
	}
}

func lockInstallDatabase(dbPath string, serverMode bool) (*os.File, error) {
	var target string
	if serverMode {
		target = "server:" + serverInstallLockIdentity(dbPath)
	} else {
		identity, err := fileTargetIdentity(dbPath)
		if err != nil {
			return nil, fmt.Errorf("не удалось определить физическую папку файловой базы")
		}
		target = "file:" + identity
	}
	lock, err := profile.LockInstallTarget(target)
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return nil, fmt.Errorf("для этой базы уже выполняется установка")
	}
	return lock, nil
}

func selectedPlatformVersion(platform, hint string) string {
	if executable, err := exec.LookPath(platform); err == nil {
		if physical, err := filepath.EvalSymlinks(executable); err == nil {
			if _, _, ok := extractPlatformMinor(physical); ok {
				return physical
			}
		}
	}
	if _, _, ok := extractPlatformMinor(platform); ok {
		return platform
	}
	return hint
}
