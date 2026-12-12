//go:build !darwin || !arm64

package configure

func manualShortcutPending(string) bool { return false }

func manualShortcutAdmission(string) (manualAdmission, error) {
	return manualAdmission{}, nil
}
