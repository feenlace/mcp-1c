//go:build !darwin && !linux && !windows

package epf

// The managed file is refused when descriptor ACL privacy cannot be verified.
func privateCodeFileACL(int) bool { return false }
