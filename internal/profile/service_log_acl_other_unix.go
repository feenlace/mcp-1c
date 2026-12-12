//go:build !darwin && !linux && !windows

package profile

import "os"

func serviceLogPrivateACL(f *os.File) bool { return privateACL(f.Name()) }
