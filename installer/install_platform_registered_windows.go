package installer

import (
	"crypto/sha256"
	"debug/pe"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Machine-installed Client component of the qualified full x86 8.3.27.2342 package.
const windowsDesignerProduct = "{70ECD9FC-6E04-5C3F-C3A6-10A4704F7C73}"
const windowsDesignerComponent = "{6F61ABD9-4F71-2683-EB76-796F620262B2}"
const windowsDesignerCoreComponent = "{20FF84D6-0064-422E-8D51-4EB9EED6325D}"
const windowsDesignerUIComponent = "{1B6C064B-67F8-42D4-820E-AA6F8330ABA8}"
const windowsDesignerSHA256 = "799d40790a22573ea90174ac1504ffadcd6255e044e6b1da32a5bf06962656f1"
const windowsDesignerSignerSHA256 = "fd9bbc63bd3abc06d7fcc3c4b2bb44a7c1abaf47fa56f1e6c124b579d2149237"

var installerComponentPath = windows.NewLazySystemDLL("msi.dll").NewProc("MsiGetComponentPathExW")
var designerWinTrust = windows.NewLazySystemDLL("wintrust.dll")
var designerProviderData = designerWinTrust.NewProc("WTHelperProvDataFromStateData")
var designerProviderSigner = designerWinTrust.NewProc("WTHelperGetProvSignerFromChain")
var designerProviderCert = designerWinTrust.NewProc("WTHelperGetProvCertFromChain")

func registeredWindowsDesigner() string {
	return registeredWindowsComponent(windowsDesignerComponent)
}

func registeredWindowsComponent(componentCode string) string {
	if installerComponentPath.Find() != nil {
		return ""
	}
	product, _ := windows.UTF16PtrFromString(windowsDesignerProduct)
	component, _ := windows.UTF16PtrFromString(componentCode)
	var buf [windows.MAX_LONG_PATH]uint16
	size := uint32(len(buf))
	const machineContext, installedLocally = 4, 3
	state, _, _ := installerComponentPath.Call(uintptr(unsafe.Pointer(product)), uintptr(unsafe.Pointer(component)), 0, machineContext,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if int32(state) != installedLocally || size == 0 || size >= uint32(len(buf)) {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

func sameWindowsDesignerSelection(path string, registered os.FileInfo) bool {
	selected, err := openWindowsDesignerObject(path, false)
	if err != nil {
		return false
	}
	defer selected.Close()
	info, err := selected.Stat()
	return err == nil && os.SameFile(info, registered)
}

func setWindowsDesignerLoaderEnvironment(cmd *exec.Cmd) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	root, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return err
	}
	const separator = string(os.PathListSeparator)
	if !filepath.IsAbs(system) || !filepath.IsAbs(root) ||
		strings.Contains(system, separator) || strings.Contains(root, separator) {
		return os.ErrPermission
	}
	// Windows already searches the application directory, which we also use as
	// this child's working directory. Do not retain the caller's PATH fallback.
	cmd.Dir = filepath.Dir(cmd.Path)
	cmd.Env = append(os.Environ(), "PATH="+system+separator+root)
	return nil
}

func holdRegisteredWindowsDesigner(path string, expected os.FileInfo) (os.FileInfo, func(), error) {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Base(path), "1cv8.exe") || path != registeredWindowsDesigner() {
		return nil, nil, fmt.Errorf("path does not match the installed Designer component: %w", os.ErrPermission)
	}
	bin := filepath.Dir(path)
	var held []*os.File
	release := func() {
		for i := len(held) - 1; i >= 0; i-- {
			_ = held[i].Close()
		}
	}
	accepted := false
	defer func() {
		if !accepted {
			release()
		}
	}()
	// Pin the path to the process image. An installation folder or its parent may
	// otherwise be renamed after the MSI and file checks have finished.
	for dir := bin; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		folder, err := openWindowsDesignerObject(dir, true)
		if err != nil {
			return nil, nil, fmt.Errorf("opening the Designer installation path: %w", err)
		}
		held = append(held, folder)
		if dir == bin || dir == filepath.Dir(bin) {
			if !protectedWindowsDesignerObject(folder) {
				return nil, nil, fmt.Errorf("untrusted Designer installation directory permissions: %w", os.ErrPermission)
			}
		}
	}
	if !directWindowsInstallPath(path) || path != registeredWindowsDesigner() {
		return nil, nil, fmt.Errorf("Designer path changed while it was being opened: %w", os.ErrPermission)
	}
	executable, err := openWindowsDesignerObject(path, false)
	if err != nil {
		return nil, nil, err
	}
	held = append(held, executable)
	info, err := executable.Stat()
	if err != nil || !info.Mode().IsRegular() || expected != nil && !os.SameFile(info, expected) || !protectedWindowsDesignerObject(executable) {
		return nil, nil, fmt.Errorf("untrusted Designer file identity or permissions: %w", os.ErrPermission)
	}
	image, err := pe.NewFile(executable)
	if err != nil || image.Machine != pe.IMAGE_FILE_MACHINE_I386 || !qualifiedWindowsInstallVersion(path) {
		return nil, nil, fmt.Errorf("unexpected Designer architecture or version: %w", os.ErrPermission)
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, executable); err != nil || fmt.Sprintf("%x", sum.Sum(nil)) != windowsDesignerSHA256 {
		return nil, nil, fmt.Errorf("installed Designer does not match the signed reference: %w", os.ErrPermission)
	}
	if !authenticodeWindowsDesigner(executable) {
		return nil, nil, fmt.Errorf("local Authenticode validation failed for Designer: %w", os.ErrPermission)
	}
	if registeredWindowsComponent(windowsDesignerCoreComponent) != filepath.Join(bin, "core83.dll") ||
		registeredWindowsComponent(windowsDesignerUIComponent) != filepath.Join(bin, "frame.dll") {
		return nil, nil, fmt.Errorf("registered Designer runtime does not belong to this installation: %w", os.ErrPermission)
	}
	libraries, err := holdWindowsDesignerLibraries(bin)
	if err != nil {
		return nil, nil, err
	}
	held = append(held, libraries...)
	// The loader can open DLLs beside the approved executable even when their
	// individual names are not in its PE import table.
	neighbors, err := os.ReadDir(bin)
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range neighbors {
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".dll") {
			continue
		}
		library, err := openWindowsDesignerObject(filepath.Join(bin, entry.Name()), false)
		if err != nil {
			return nil, nil, fmt.Errorf("opening an adjacent Designer DLL: %w", err)
		}
		trusted := protectedWindowsDesignerObject(library)
		library.Close()
		if !trusted {
			return nil, nil, fmt.Errorf("untrusted permissions on an adjacent Designer DLL: %w", os.ErrPermission)
		}
	}
	accepted = true
	return info, release, nil
}

func holdWindowsDesignerLibraries(bin string) ([]*os.File, error) {
	// Direct 1C imports from the qualified .2342 Designer. The core and UI MSI
	// components provide these files in the same bin as their Client component.
	required := [...]string{"core83.dll", "nuke83.dll", "wbase83.dll"}
	held := make([]*os.File, 0, len(required))
	for _, name := range required {
		path := filepath.Join(bin, name)
		library, err := openWindowsDesignerObject(path, false)
		if err == nil {
			held = append(held, library)
			if !protectedWindowsDesignerObject(library) || !qualifiedWindowsInstallVersion(path) || !authenticodeWindowsDesigner(library) {
				err = os.ErrPermission
			}
		}
		if err != nil {
			for _, opened := range held {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("required Designer library %s could not be verified: %w", name, err)
		}
	}
	return held, nil
}

func openWindowsDesignerObject(path string, directory bool) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	access := uint32(windows.GENERIC_READ)
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if directory {
		access = windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, err
	}
	var attrs windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &attrs) != nil || attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(attrs.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory || !directory && attrs.NumberOfLinks != 1 {
		windows.CloseHandle(h)
		return nil, os.ErrPermission
	}
	return os.NewFile(uintptr(h), path), nil
}

func protectedWindowsDesignerObject(file *os.File) bool {
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !windowsInstallPrincipal(owner) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return false
	}
	const write = windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER |
		windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES | 0x40 // FILE_DELETE_CHILD
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return false
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.IsValid() {
			return false
		}
		if ace.Mask&write != 0 && !windowsInstallPrincipal(sid) &&
			!(ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 && sid.IsWellKnown(windows.WinCreatorOwnerSid)) {
			return false
		}
	}
	return true
}

func windowsInstallPrincipal(sid *windows.SID) bool {
	// TrustedInstaller is the Windows servicing account that owns Program Files.
	return sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
		sid.String() == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
}

func authenticodeWindowsDesigner(file *os.File) bool {
	path, err := windows.UTF16PtrFromString(file.Name())
	if err != nil {
		return false
	}
	image := windows.WinTrustFileInfo{Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: path, File: windows.Handle(file.Fd())}
	data := windows.WinTrustData{Size: uint32(unsafe.Sizeof(windows.WinTrustData{})), UIChoice: windows.WTD_UI_NONE,
		RevocationChecks: windows.WTD_REVOKE_NONE, UnionChoice: windows.WTD_CHOICE_FILE, StateAction: windows.WTD_STATEACTION_VERIFY,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&image), ProvFlags: windows.WTD_CACHE_ONLY_URL_RETRIEVAL}
	verified := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data) == nil &&
		windowsDesignerSignerMatches(data.StateData)
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	closed := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	return verified && closed == nil
}

func windowsDesignerSignerMatches(state windows.Handle) bool {
	if state == 0 || designerProviderData.Find() != nil || designerProviderSigner.Find() != nil || designerProviderCert.Find() != nil {
		return false
	}
	provider, _, _ := designerProviderData.Call(uintptr(state))
	if provider == 0 {
		return false
	}
	signer, _, _ := designerProviderSigner.Call(provider, 0, 0, 0)
	if signer == 0 {
		return false
	}
	leaf, _, _ := designerProviderCert.Call(signer, 0)
	if leaf == 0 {
		return false
	}
	// CRYPT_PROVIDER_CERT starts with the structure size and PCCERT_CONTEXT.
	// The certificate remains owned by the WinTrust state until CLOSE.
	var cert struct {
		size    uint32
		context *windows.CertContext
	}
	if windows.ReadProcessMemory(windows.CurrentProcess(), leaf, (*byte)(unsafe.Pointer(&cert)), unsafe.Sizeof(cert), nil) != nil ||
		cert.context == nil || cert.context.EncodedCert == nil || cert.context.Length == 0 {
		return false
	}
	return fmt.Sprintf("%x", sha256.Sum256(unsafe.Slice(cert.context.EncodedCert, cert.context.Length))) == windowsDesignerSignerSHA256
}
