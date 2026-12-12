package configure

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/feenlace/mcp-1c/internal/profile"
	"golang.org/x/sys/unix"
)

const shortcutName = "Настройки MCP для 1С.app"
const shortcutLocation = "Applications/" + shortcutName
const shortcutMarker = "FEENLACE_MCP_SHORTCUT"
const packageAsset = "mcp-1c-darwin-arm64"
const executablePath = "Contents/MacOS/" + packageAsset
const plistPath = "Contents/Info.plist"
const receiptPath = "Contents/Installation.json"

const shortcutPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleName</key><string>Настройки MCP для 1С</string>
<key>CFBundleExecutable</key><string>` + packageAsset + `</string>
<key>CFBundleIdentifier</key><string>com.feenlace.mcp-1c.settings</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>LSUIElement</key><true/>
<key>LSEnvironment</key><dict><key>` + shortcutMarker + `</key><string>1</string></dict>
</dict></plist>
`

type shortcutIdentity struct {
	Device int32
	Inode  uint64
}

type shortcutReceipt struct {
	Package           shortcutPackage
	Home              string
	Applications, App shortcutIdentity
}

func ShortcutLaunch() bool {
	if os.Getenv(shortcutMarker) != "1" {
		return false
	}
	input, inErr := os.Stdin.Stat()
	null, nullErr := os.Stat(os.DevNull)
	return inErr == nil && nullErr == nil && os.SameFile(input, null)
}

func OpenShortcut(ctx context.Context) error {
	self, err := os.Executable()
	if err != nil {
		return errShortcutFiles
	}
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(self)))
	home := filepath.Dir(filepath.Dir(bundle))
	// LaunchServices may return the on-disk Unicode spelling of the app name.
	selfInfo, a := os.Stat(self)
	installed, b := os.Stat(filepath.Join(home, shortcutLocation, executablePath))
	if a != nil || b != nil || !os.SameFile(selfInfo, installed) {
		return errShortcutFiles
	}
	apps, err := openClientRoot(filepath.Join(home, "Applications"))
	if err != nil {
		return errShortcutFiles
	}
	defer apps.Close()
	pin, err := readShortcut(home, apps, shortcutName)
	if err != nil {
		return errShortcutOccupied
	}
	// Finder supplies the login HOME. The verified bundle stays bound to its installation home.
	if err := os.Setenv("HOME", home); err != nil {
		return errShortcutFiles
	}
	dir, err := profile.Directory(false)
	if err != nil {
		return errPrivateSettings
	}
	if _, err := shortcutHome(dir); err != nil {
		return errPrivateSettings
	}
	open := chatEntry{ShortcutOpened: true, ShortcutPin: pin}
	if os.Getenv(shortcutCommitMarker) == "1" {
		return openShortcutForUpdate(ctx, open)
	}
	return openDetached(ctx, standaloneRole, open)
}

func currentShortcutPackage() shortcutPackage {
	tag, sha, _ := strings.Cut(os.Getenv("FEENLACE_MCP_SHORTCUT_PACKAGE"), ":")
	p := shortcutPackage{Tag: tag, SHA: sha}
	home, hErr := os.UserHomeDir()
	self, sErr := os.Executable()
	if hErr != nil || sErr != nil || !p.valid() {
		return shortcutPackage{}
	}
	source, err := p.source(home)
	if err != nil || self != source {
		return shortcutPackage{}
	}
	return p
}

func (p shortcutPackage) source(home string) (string, error) {
	cache, err := filepath.EvalSymlinks(filepath.Join(home, "Library", "Caches"))
	return filepath.Join(cache, "Feenlace", "mcp-1c", p.Tag, packageAsset), err
}

func shortcutHome(profileDir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(profileDir)
	if err != nil || resolved != profileDir {
		return "", errShortcutFiles
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(profileDir))), nil
}

func installedShortcut(profileDir string) string {
	home, err := shortcutHome(profileDir)
	if err != nil {
		return ""
	}
	apps, err := openClientRoot(filepath.Join(home, "Applications"))
	if err != nil {
		return ""
	}
	defer apps.Close()
	if _, err := readShortcut(home, apps, shortcutName); err != nil {
		return ""
	}
	return shortcutLocation
}

func installShortcut(profileDir string, p shortcutPackage) (string, error) {
	home, err := shortcutHome(profileDir)
	if err != nil {
		return "", errShortcutFiles
	}
	homeDir, err := openShortcutHome(home)
	if err != nil {
		return "", errShortcutFiles
	}
	defer homeDir.Close()
	if err := unix.Mkdirat(int(homeDir.Fd()), "Applications", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", errShortcutFiles
	}
	apps, err := openClientRoot(filepath.Join(home, "Applications"))
	if err != nil {
		return "", errShortcutFiles
	}
	defer apps.Close()
	if previous, err := readShortcut(home, apps, shortcutName); err == nil {
		if previous == p {
			return shortcutLocation, nil
		}
		return "", errShortcutOccupied
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", errShortcutOccupied
	}

	source, err := openPackageBinary(home, p)
	if err != nil {
		return "", errShortcutSource
	}
	defer source.Close()
	stage, identity, err := stageShortcut(home, apps, source, p)
	if err != nil {
		return "", err
	}
	defer removeShortcutStage(apps, stage, identity)
	checkedHome, err := shortcutHome(profileDir)
	if err != nil || checkedHome != home || !sameShortcutDirectory(apps) || !sameShortcutDirectory(homeDir) {
		return "", errShortcutFiles
	}
	appsFD := int(apps.Fd())
	if err := unix.RenameatxNp(appsFD, stage, appsFD, shortcutName, unix.RENAME_EXCL); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", errShortcutOccupied
		}
		return "", errShortcutFiles
	}
	if installed, err := readShortcut(home, apps, shortcutName); err != nil || installed != p || !sameShortcutDirectory(apps) {
		return "", errShortcutFiles
	}
	return shortcutLocation, nil
}

func openPackageBinary(home string, p shortcutPackage) (*os.File, error) {
	sourcePath, err := p.source(home)
	if err != nil {
		return nil, errShortcutSource
	}
	sourceDir, err := openClientRoot(filepath.Dir(sourcePath))
	if err != nil {
		return nil, errShortcutSource
	}
	defer sourceDir.Close()
	return openShortcutFile(sourceDir, packageAsset)
}

func stageShortcut(home string, apps, source *os.File, p shortcutPackage) (stage string, identity shortcutIdentity, result error) {
	stage = ".mcp-1c-settings-" + rand.Text()
	appsFD := int(apps.Fd())
	if err := unix.Mkdirat(appsFD, stage, 0700); err != nil {
		return "", identity, errShortcutFiles
	}
	var stageStat unix.Stat_t
	if err := unix.Fstatat(appsFD, stage, &stageStat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return "", identity, errShortcutFiles
	}
	identity = shortcutIdentity{stageStat.Dev, stageStat.Ino}
	name := stage
	defer func() {
		if result != nil {
			removeShortcutStage(apps, name, identity)
		}
	}()
	stagePath := filepath.Join(apps.Name(), stage)
	root, err := os.OpenRoot(stagePath)
	if err != nil {
		return "", identity, errShortcutFiles
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || shortcutID(info) != identity {
		return "", identity, errShortcutFiles
	}
	if root.MkdirAll("Contents/MacOS", 0700) != nil ||
		root.WriteFile(plistPath, []byte(shortcutPlist), 0600) != nil {
		return "", identity, errShortcutFiles
	}
	if err := copyShortcutBinary(root, source, p.SHA); err != nil {
		return "", identity, err
	}
	appsInfo, err := apps.Stat()
	if err != nil {
		return "", identity, errShortcutFiles
	}
	receipt := shortcutReceipt{p, home, shortcutID(appsInfo), shortcutID(info)}
	data, _ := json.Marshal(receipt)
	if root.WriteFile(receiptPath, data, 0600) != nil {
		return "", identity, errShortcutFiles
	}
	return stage, identity, nil
}

func removeShortcutStage(apps *os.File, stage string, identity shortcutIdentity) {
	var current unix.Stat_t
	if unix.Fstatat(int(apps.Fd()), stage, &current, unix.AT_SYMLINK_NOFOLLOW) == nil &&
		identity == (shortcutIdentity{current.Dev, current.Ino}) && sameShortcutDirectory(apps) {
		os.RemoveAll(filepath.Join(apps.Name(), stage))
	}
}

func openShortcutFile(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	file, err := openOwned(fd, err, name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, errShortcutOccupied
	}
	return file, nil
}

func openShortcutHome(home string) (*os.File, error) {
	return openMacOwnerHome(home, onlyDenyACL)
}

func onlyDenyACL(dir *os.File) bool {
	tail, ok := macDirectoryACL(dir)
	if !ok {
		return false
	}
	for _, line := range strings.Split(tail, "\n") {
		if !strings.Contains(line, " deny ") || strings.Contains(line, " allow ") {
			return false
		}
	}
	return true
}

func shortcutID(info os.FileInfo) shortcutIdentity {
	stat := info.Sys().(*syscall.Stat_t)
	return shortcutIdentity{stat.Dev, stat.Ino}
}

func readShortcut(home string, apps *os.File, name string) (shortcutPackage, error) {
	app, err := openShortcutDirectory(apps, name)
	if err != nil {
		return shortcutPackage{}, err
	}
	defer app.Close()
	contents, err := openShortcutDirectory(app, "Contents")
	if err != nil {
		return shortcutPackage{}, errShortcutOccupied
	}
	defer contents.Close()
	mac, err := openShortcutDirectory(contents, "MacOS")
	if err != nil {
		return shortcutPackage{}, errShortcutOccupied
	}
	defer mac.Close()
	sizes := [...]int{1, 3, 1}
	for index, dir := range []*os.File{app, contents, mac} {
		names, err := dir.Readdirnames(sizes[index] + 1)
		if (err != nil && err != io.EOF) || len(names) != sizes[index] {
			return shortcutPackage{}, errShortcutOccupied
		}
	}
	data, err := readShortcutFile(contents, filepath.Base(receiptPath), 4096)
	var receipt shortcutReceipt
	appsInfo, a := apps.Stat()
	appInfo, b := app.Stat()
	if err != nil || json.Unmarshal(data, &receipt) != nil || !receipt.Package.valid() || receipt.Home != home ||
		a != nil || b != nil || receipt.Applications != shortcutID(appsInfo) || receipt.App != shortcutID(appInfo) {
		return shortcutPackage{}, errShortcutOccupied
	}
	plist, err := readShortcutFile(contents, filepath.Base(plistPath), 4096)
	if err != nil || !bytes.Equal(plist, []byte(shortcutPlist)) {
		return shortcutPackage{}, errShortcutOccupied
	}
	binary, err := openShortcutFile(mac, packageAsset)
	if err != nil {
		return shortcutPackage{}, errShortcutOccupied
	}
	defer binary.Close()
	info, err := binary.Stat()
	hash := sha256.New()
	if err != nil || info.Mode().Perm()&0100 == 0 {
		return shortcutPackage{}, errShortcutOccupied
	}
	if _, err := io.Copy(hash, binary); err != nil || hex.EncodeToString(hash.Sum(nil)) != receipt.Package.SHA {
		return shortcutPackage{}, errShortcutOccupied
	}
	return receipt.Package, nil
}

func openShortcutDirectory(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	return openOwned(fd, err, name)
}

func readShortcutFile(dir *os.File, name string, limit int64) ([]byte, error) {
	file, err := openShortcutFile(dir, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if int64(len(data)) > limit {
		return nil, errShortcutOccupied
	}
	return data, err
}

func copyShortcutBinary(root *os.Root, source *os.File, expected string) error {
	target, err := root.OpenFile(executablePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		return errShortcutFiles
	}
	defer target.Close()
	hash := sha256.New()
	if _, err := io.Copy(target, io.TeeReader(source, hash)); err != nil {
		return errShortcutFiles
	}
	if hex.EncodeToString(hash.Sum(nil)) != expected {
		return errShortcutSource
	}
	// Keep Gatekeeper treatment of the downloaded executable.
	const quarantine = "com.apple.quarantine"
	var attr [4096]byte
	size, err := unix.Fgetxattr(int(source.Fd()), quarantine, attr[:])
	if err == nil {
		err = unix.Fsetxattr(int(target.Fd()), quarantine, attr[:size], 0)
	} else if errors.Is(err, unix.ENOATTR) {
		err = nil
	}
	if err != nil || target.Sync() != nil {
		return errShortcutFiles
	}
	return target.Close()
}
