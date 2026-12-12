package configure

import "github.com/feenlace/mcp-1c/internal/profile"

func manualShortcutPending(dir string) bool {
	var result string
	return readShortcutJSON(dir, shortcutUpdateResult, &result) == nil && result == shortcutPending
}

func manualShortcutAdmission(dir string) (manualAdmission, error) {
	if manualShortcutPending(dir) {
		return manualAdmission{}, errManualShortcutBusy
	}
	file, err := profile.LockShortcutUpdate(dir, true)
	if err != nil {
		return manualAdmission{}, errPrivateSettings
	}
	if file == nil {
		return manualAdmission{}, errManualShortcutBusy
	}
	if manualShortcutPending(dir) {
		file.Close()
		return manualAdmission{}, errManualShortcutBusy
	}
	return manualAdmission{file: file}, nil
}
