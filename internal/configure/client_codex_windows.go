package configure

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
)

const codexConfigDetails = "Проверьте синтаксис TOML, владельца и наследуемые права личного config.toml."
const codexDirectoryReceipt = true

func (c installedCLI) codexReceiptPath(path string) string { return strings.ToLower(path) }
func (c installedCLI) codexReceiptStamp(endpoint string) []byte {
	return []byte(c.identity + "\x00" + endpoint)
}

func readCodexConfig(dir *os.File) (codexConfig, error) {
	f, err := openWindowsClientChild(dir, "config.toml", clientRead, windows.FILE_OPEN, false)
	if errors.Is(err, os.ErrNotExist) {
		return parseCodexConfig(nil)
	}
	if err != nil {
		return codexConfig{}, err
	}
	defer f.Close()
	if err := checkWindowsClientObject(f, false, true); err != nil {
		return codexConfig{}, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return codexConfig{}, err
	}
	return parseCodexConfig(data)
}

func checkWindowsCodexReplacement(dir *os.File) error {
	current, err := openWindowsClientChild(dir, "config.toml", clientRead, windows.FILE_OPEN, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer current.Close()
	if err := checkWindowsClientObject(current, false, true); err != nil {
		return err
	}
	// Match the ACL that NTFS actually inherits in this directory for a new file.
	probe, err := openWindowsClientChildWithOptions(dir, ".mcp-1c-acl-"+rand.Text(), clientRead|windows.DELETE,
		windows.FILE_CREATE, false, windows.FILE_DELETE_ON_CLOSE)
	if err != nil {
		return err
	}
	expected, expectedErr := windowsFileOwnerAndDACL(probe)
	if err := errors.Join(expectedErr, probe.Close()); err != nil {
		return err
	}
	actual, err := windowsFileOwnerAndDACL(current)
	if err != nil {
		return err
	}
	if actual != expected {
		return os.ErrPermission
	}
	return nil
}

func windowsFileOwnerAndDACL(file *os.File) (string, error) {
	descriptor, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", err
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return "", err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return "", err
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return "", err
	}
	// Windows may also return the group and the auto-inherited flag, which SetSecurityInfo
	// adds by itself. Neither grants anything, so equal permissions must not differ by them.
	compared, err := windows.NewSecurityDescriptor()
	if err != nil {
		return "", err
	}
	if err := errors.Join(compared.SetOwner(owner, false), compared.SetDACL(dacl, true, false),
		compared.SetControl(windows.SE_DACL_PROTECTED, control&windows.SE_DACL_PROTECTED)); err != nil {
		return "", err
	}
	encoded := compared.String()
	runtime.KeepAlive(descriptor)
	if encoded == "" {
		return "", os.ErrPermission
	}
	return encoded, nil
}
