package dump

import (
	"bytes"
	"encoding/xml"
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
// <owner>/Languages/<Name>.xml (LanguageCode); the language file is found by
// its name in either Unicode normal form (entryNamedNFC).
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
	langDir := filepath.Join(prefix, "Languages")
	file, ok := entryNamedNFC(root, langDir, name+".xml", &cost)
	if !ok {
		return ""
	}
	code, _ := manifestElementText(root, langDir, file, "LanguageCode", &cost)
	return code
}

// entryNamedNFC returns the name, spelled as the directory lists it, of the
// entry of dir under root that is named name up to the normal form NFC
// recomposes (nfc.go).
//
// The name of a language file comes from XML content, DefaultLanguage, and
// manifestElementText hands it over composed. The directory entry it refers to
// need not be: a dump unpacked on macOS lists Languages/Русский.xml decomposed. Asked for
// by the composed name, that file is not found on a filesystem that tells the
// two forms apart, and on one that does not it is found and then refused by
// readManifestInRoot, which confirms the name byte for byte against the listing.
// So the listing is searched first and the name it holds is the one opened: the
// read that follows runs every one of its checks on a name that exists as
// spelled.
//
// An entry spelled exactly as name wins. Failing that, it is the first entry in
// listing order that equals it after NFC, the rule findFormsAtRoot applies to
// form directories: the composed spelling is the name, and among decomposed
// spellings of it the listing order decides, the same way on every run.
func entryNamedNFC(root *os.Root, dir, name string, cost *extensionScanCost) (string, bool) {
	cost.ReadDirs++
	entries, err := readDirInRoot(root, dir)
	if err != nil {
		return "", false
	}
	want := NFC(name)
	found := ""
	for _, entry := range entries {
		switch listed := entry.Name(); {
		case listed == name:
			return listed, true
		case found == "" && NFC(listed) == want:
			found = listed
		}
	}
	return found, found != ""
}

// manifestElementText returns the value of the <tag> that is a child of the
// first <Properties> of the file name in dir under root, read by
// readManifestInRoot. The value is read by an XML decoder, so a character
// reference, an entity and a CDATA section give the value they spell, and a
// tag that is commented out, quoted in character data or sits outside
// <Properties> is not an element there. An element the file head does not
// close, or a head the decoder rejects before it, gives no value.
func manifestElementText(root *os.Root, dir, name, tag string, cost *extensionScanCost) (string, bool) {
	head, _, present, reason := readManifestInRoot(root, dir, name, cost)
	if !present || reason != 0 {
		return "", false
	}
	decoder := xml.NewDecoder(bytes.NewReader(head))
	inProperties := false
	for {
		tok, err := decoder.Token()
		if err != nil {
			return "", false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case !inProperties:
				inProperties = t.Name.Local == "Properties"
			case t.Name.Local == tag:
				var text string
				if decoder.DecodeElement(&text, &t) != nil {
					return "", false
				}
				text = NFC(strings.TrimSpace(text))
				return text, text != ""
			default:
				if decoder.Skip() != nil {
					return "", false
				}
			}
		case xml.EndElement:
			if inProperties {
				return "", false
			}
		}
	}
}
