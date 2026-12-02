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
// its name in either Unicode normal form and either case (entrySameName).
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
	ref, ok := manifestElementText(root, prefix, dumpManifestConfiguration, "DefaultLanguage", &cost)
	if !ok {
		return ""
	}
	name, ok := strings.CutPrefix(ref, "Language.")
	if !ok || name == "" || strings.ContainsAny(name, `/\`+"\x00") || strings.Contains(name, "..") {
		return ""
	}
	langDir := filepath.Join(prefix, languagesDumpDir)
	file, ok := entrySameName(root, langDir, name+".xml", &cost)
	if !ok {
		return ""
	}
	code, _ := manifestElementText(root, langDir, file, "LanguageCode", &cost)
	return code
}

// entrySameName returns the name, spelled as the directory lists it, of the
// entry of dir under root that SameName finds equal to name: the same up to the
// normal form NFC recomposes (nfc.go) and up to case, as 1C compares names.
//
// The name of a language file comes from XML content, DefaultLanguage, and
// manifestElementText hands it over composed. The directory entry it refers to
// need not be: a dump unpacked on macOS lists Languages/Русский.xml decomposed,
// and a name may differ in case from the reference. Asked for by the name as
// referenced, that file is not found on a filesystem that tells the spellings
// apart, and on one that does not it is found and then refused by
// readManifestInRoot, which confirms the name byte for byte against the listing.
// So the listing is searched first and the name it holds is the one opened: the
// read that follows runs every one of its checks on a name that exists as
// spelled.
//
// Of several such entries preferredSpelling picks one, the rule findFormsAtRoot
// applies to form directories, the same way on every run.
func entrySameName(root *os.Root, dir, name string, cost *extensionScanCost) (string, bool) {
	cost.ReadDirs++
	entries, err := readDirInRoot(root, dir)
	if err != nil {
		return "", false
	}
	var same []string
	for _, entry := range entries {
		if SameName(entry.Name(), name) {
			same = append(same, entry.Name())
		}
	}
	if len(same) == 0 {
		return "", false
	}
	return preferredSpelling(same, name), true
}

// preferredSpelling returns, of spellings of one name in listing order, the one
// read as that name: the one spelled exactly as want, else the first composed
// one (NFC leaves it as it is), else the first. A form directory has no want
// and passes "".
func preferredSpelling(spellings []string, want string) string {
	for _, s := range spellings {
		if s == want {
			return s
		}
	}
	for _, s := range spellings {
		if NFC(s) == s {
			return s
		}
	}
	return spellings[0]
}

// languagesDumpDir is the dump directory holding the language files.
const languagesDumpDir = "Languages"

// manifestPropertiesDepth is the depth of the <Properties> of the object a
// metadata file describes: MetaDataObject, then the object, then Properties,
// the depth InspectExternalSource reads an external object's name at.
const manifestPropertiesDepth = 3

// manifestElementText returns the value of the <tag> that is a child of the
// object's <Properties> (manifestPropertiesDepth) in the file name in dir under
// root, read by readManifestInRoot. The value is read by an XML decoder, so a
// character reference and a CDATA section give the value they spell, and a tag
// that is commented out, quoted in character data or sits outside that
// <Properties>, a nested one included, is not read. A named entity declared in
// a DTD is not expanded: the decoder refuses it, and the value is then not read.
// An element the file head does not close gives no value either.
func manifestElementText(root *os.Root, dir, name, tag string, cost *extensionScanCost) (string, bool) {
	head, _, present, reason := readManifestInRoot(root, dir, name, cost)
	if !present || reason != 0 {
		return "", false
	}
	decoder := xml.NewDecoder(bytes.NewReader(head))
	depth := 0
	inProperties := false
	for {
		tok, err := decoder.Token()
		if err != nil {
			return "", false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch {
			case inProperties && t.Name.Local == tag:
				var text string
				if decoder.DecodeElement(&text, &t) != nil {
					return "", false
				}
				text = NFC(strings.TrimSpace(text))
				return text, text != ""
			case depth == manifestPropertiesDepth && !inProperties && t.Name.Local == "Properties":
				inProperties = true
			case depth >= manifestPropertiesDepth:
				if decoder.Skip() != nil {
					return "", false
				}
				depth--
			}
		case xml.EndElement:
			if inProperties {
				return "", false
			}
			depth--
		}
	}
}
