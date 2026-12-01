package dump

import (
	"os"
	"path/filepath"
	"strings"
)

// FormLanguage returns the code of the default language (for example "en" or
// "ru") of the configuration or extension that owns the dumped form at
// formPath, a path returned by FindFormFiles for dumpDir. The owner is the
// directory that holds the form's kind directory: dumpDir itself, or the
// extension directory inside it. The code is read from
// <owner>/Configuration.xml (DefaultLanguage = Language.<Name>) and
// <owner>/Languages/<Name>.xml (LanguageCode).
//
// Every failure returns "", which makes ParseFormXMLLang keep the first
// non-empty item, the order it used before the language was read. Both files are read with
// readManifestInRoot, through an os.Root on dumpDir and within the same
// maxManifestHeadBytes window as the extension manifest: DefaultLanguage sits
// in <Properties> (byte 11 485 of the Russian ERP manifest), and a language
// file is about 1.3 KB.
func FormLanguage(dumpDir, formPath string) string {
	rel, err := filepath.Rel(dumpDir, formPath)
	if err != nil {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	n := len(parts)
	if n < 4 || parts[n-1] != "Form.xml" || parts[n-2] != "Ext" {
		return ""
	}
	var owner []string
	switch {
	case parts[n-4] == commonFormsDumpDir:
		owner = parts[:n-4]
	case n >= 6 && parts[n-4] == "Forms":
		owner = parts[:n-6]
	default:
		return ""
	}
	for _, p := range owner {
		if p == ".." {
			return ""
		}
	}
	prefix := filepath.Join(append([]string{"."}, owner...)...)

	if dumpDirIsNonDir(dumpDir) {
		return ""
	}
	root, err := os.OpenRoot(dumpDir)
	if err != nil {
		return ""
	}
	defer func() { _ = root.Close() }()

	var cost extensionScanCost
	ref, ok := manifestElementText(root, prefix, extManifestClassic, "DefaultLanguage", &cost)
	if !ok {
		return ""
	}
	name, ok := strings.CutPrefix(ref, "Language.")
	if !ok || name == "" || strings.ContainsAny(name, `/\`+"\x00") || strings.Contains(name, "..") {
		return ""
	}
	code, _ := manifestElementText(root, filepath.Join(prefix, "Languages"), name+".xml", "LanguageCode", &cost)
	return code
}

// manifestElementText returns the text of the first <tag> in the head of the
// file name in dir under root, read by readManifestInRoot.
func manifestElementText(root *os.Root, dir, name, tag string, cost *extensionScanCost) (string, bool) {
	head, _, present, reason := readManifestInRoot(root, dir, name, cost)
	if !present || reason != 0 {
		return "", false
	}
	return elementText(head, tag)
}
