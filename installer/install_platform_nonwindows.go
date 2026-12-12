//go:build !windows

package installer

import "os"

func windowsInstallExecutable(string) (string, os.FileInfo, designerPathGuard, error) {
	return "", nil, nil, InvalidFirstInstallInput{"platform", "Выберите Конфигуратор для вашей платформы."}
}
