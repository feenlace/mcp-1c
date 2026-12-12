package installer

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
)

const detachedDarwinLauncherVersion = "8.3.27.2130"
const darwinInstallRoot = "/opt"
const darwinApplicationsRoot = "/Applications"

var darwinInstallVersion = regexp.MustCompile(`^8\.[0-9]+\.[0-9]+\.[0-9]+$`)

// Find only the directly waited executable for the Open installer. The public
// FindPlatform also serves callers that open the application bundle.
func findInstallPlatform(explicit string) (string, error) {
	if runtime.GOOS == "darwin" {
		return darwinInstallPlatform(explicit, darwinInstallRoot, darwinApplicationsRoot)
	}
	if explicit != "" {
		return explicit, nil
	}
	return FindPlatform()
}

func darwinInstallPlatform(explicit, opt, applications string) (string, error) {
	fullRoot := filepath.Join(opt, "1cv8")
	launcher := darwinInstallLauncher(applications)
	if explicit != "" {
		executable, err := exec.LookPath(explicit)
		if err == nil && launcher != nil {
			chosen, err := os.Stat(executable)
			if err == nil && os.SameFile(chosen, launcher) {
				direct := filepath.Join(fullRoot, detachedDarwinLauncherVersion, "1cv8")
				return "", fmt.Errorf("выбран ярлык запуска 1С. Проверьте прямой файл Конфигуратора по штатному пути %q и укажите его через --platform", direct)
			}
		}
		return explicit, nil
	}
	if direct := latestDarwinInstaller(fullRoot, "1cv8", launcher); direct != "" {
		return direct, nil
	}
	return "", fmt.Errorf("не удалось найти Конфигуратор для автоматической установки. Укажите прямой исполняемый файл через --platform")
}

func darwinInstallLauncher(applications string) os.FileInfo {
	platform := filepath.Join(applications, "1cv8.localized", detachedDarwinLauncherVersion, "1cv8.app", "Contents", "MacOS", "1cv8")
	info, _ := os.Stat(platform)
	return info
}

func directDarwinInstaller(path string, launcher os.FileInfo) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || (launcher != nil && os.SameFile(info, launcher)) {
		return false
	}
	_, err = exec.LookPath(path)
	return err == nil
}

func latestDarwinInstaller(root, name string, launcher os.FileInfo) string {
	matches, _ := filepath.Glob(filepath.Join(root, "*", name))
	for i := len(matches) - 1; i >= 0; i-- {
		path := matches[i]
		if !darwinInstallVersion.MatchString(filepath.Base(filepath.Dir(path))) {
			continue
		}
		if directDarwinInstaller(path, launcher) {
			return path
		}
	}
	return ""
}
