//go:build !darwin && !windows

package profile

func privateACL(string) bool { return true }
