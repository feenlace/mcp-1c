package dump

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"
)

func summarySynonymQuery(name string) string {
	name = strings.TrimSpace(name)
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) {
		return ""
	}
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == "." || part == ".." {
			return ""
		}
	}
	return norm.NFC.String(name)
}

func summarySynonymMatches(query, content string) bool {
	return strings.EqualFold(query, norm.NFC.String(strings.TrimSpace(content)))
}

func summaryObjectSynonymHint(ctx context.Context, root dumpReadRoot, prefix, folder, kind, input string, declarations *summaryXML, cause error, extensionWarning string) error {
	query := summarySynonymQuery(input)
	if query == "" {
		return summarySelectionFailure(cause, extensionWarning)
	}
	prefix = filepath.Join(prefix, ".")
	layout, err := readDirInRoot(root, prefix)
	if err != nil {
		return summarySynonymHint(cause, nil, true, extensionWarning)
	}
	var layoutEntries []os.DirEntry
	for _, entry := range layout {
		if SameName(entry.Name(), folder) || SameName(entry.Name(), kind) {
			layoutEntries = append(layoutEntries, entry)
		}
	}
	names := map[string]string{}
	declared := map[string]bool{}
	if declarations != nil {
		for _, child := range declarations.children {
			if name := NFC(strings.TrimSpace(child.text)); child.name == kind && summaryIdentifier(name) {
				key := eventSourceNameKey(name)
				names[key], declared[key] = name, true
			}
		}
	}
	// Group equivalent entries once so the regular selector sees both layouts without a full rescan for each name.
	folders := map[string]map[string][]os.DirEntry{}
	for _, folderName := range []string{folder, kind} {
		if err := ctx.Err(); err != nil {
			return err
		}
		parent, err := summaryFixedDir(root, prefix, folderName, layoutEntries)
		if err != nil {
			return summarySynonymHint(cause, nil, true, extensionWarning)
		}
		if _, seen := folders[parent]; parent == "" || seen {
			continue
		}
		entries, err := readDirInRoot(root, parent)
		if err != nil {
			return summarySynonymHint(cause, nil, true, extensionWarning)
		}
		groups := map[string][]os.DirEntry{}
		for _, entry := range entries {
			name := NFC(entry.Name())
			if ext := filepath.Ext(name); strings.EqualFold(ext, ".xml") {
				name = strings.TrimSuffix(name, ext)
			} else if !entry.IsDir() && entry.Type().IsRegular() {
				continue
			}
			if summaryIdentifier(name) {
				key := eventSourceNameKey(name)
				groups[key] = append(groups[key], entry)
				names[key] = name
			}
		}
		folders[parent] = groups
	}
	var matches []string
	incomplete := false
	for key, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		obj, _, err := readSummarySelectedObjectWithListing(ctx, root, prefix, folder, kind, name, func(dir string) ([]os.DirEntry, error) {
			if dir == prefix {
				return layoutEntries, nil
			}
			if groups, found := folders[dir]; found {
				return groups[key], nil
			}
			return readDirInRoot(root, dir)
		})
		if err != nil {
			incomplete = incomplete || declared[key] || !errors.Is(err, errMetadataNotFound)
			continue
		}
		props := obj.child("Properties")
		name = NFC(props.value("Name"))
		if obj.outsideText || !summaryIdentifier(name) || len(props.child("Name").children) != 0 {
			incomplete = true
			continue
		}
		if synonym := props.child("Synonym"); synonym != nil {
			for _, item := range synonym.children {
				content := item.child("content")
				if item.name == "item" && content != nil && len(content.children) == 0 && summarySynonymMatches(query, content.text) {
					matches = append(matches, name)
					break
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	sort.Strings(matches)
	return summarySynonymHint(cause, matches, incomplete, extensionWarning)
}

func summarySubsystemSynonymHint(ctx context.Context, root dumpReadRoot, prefix string, subs []Subsystem, warnings []string, name, extensionWarning string, incomplete bool) error {
	cause := errSubsystemNotFound
	query := summarySynonymQuery(name)
	if query == "" || strings.HasPrefix(query, "Подсистема.") {
		return summarySelectionFailure(cause, extensionWarning)
	}
	for _, warning := range warnings {
		if strings.HasPrefix(NFC(warning), "подсистема "+name+": ") {
			return summarySelectionFailure(cause, extensionWarning)
		}
	}
	counts := map[string]int{}
	var candidates []Subsystem
	var walk func([]Subsystem, bool, string)
	walk = func(nodes []Subsystem, validAncestors bool, parentSource string) {
		for _, s := range nodes {
			if ctx.Err() != nil {
				return
			}
			if s.sourcePath == "" {
				s.sourcePath = parentSource
			}
			path, short := NFC(s.Path), NFC(s.Name)
			counts[path]++
			if short != path {
				counts[short]++
			}
			valid := validAncestors && summaryIdentifier(short)
			for _, synonym := range s.synonyms {
				if summarySynonymMatches(query, synonym.Content) {
					if valid {
						candidates = append(candidates, s)
					} else {
						incomplete = true
					}
					break
				}
			}
			walk(s.Children, valid, s.sourcePath)
		}
	}
	walk(subs, true, "")
	readDir := summarySubsystemSynonymListing(root)
	// Legacy children share the descriptor of their top-level subsystem.
	verified := map[[2]string]bool{}
	var matches []string
	for _, s := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := NFC(s.Path)
		if counts[path] != 1 {
			incomplete = true
			continue
		}
		rel, identity, err := summarySubsystemSourcePath(root, prefix, s, readDir)
		if err != nil {
			incomplete = true
			continue
		}
		key := [2]string{rel, identity[0]}
		ok, seen := verified[key]
		if !seen {
			_, _, err := readSummarySubsystemSource(ctx, root, rel, identity[0])
			ok = err == nil
			verified[key] = ok
		}
		if !ok {
			incomplete = true
			continue
		}
		matches = append(matches, path)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	sort.Strings(matches)
	return summarySynonymHint(cause, matches, incomplete, extensionWarning)
}

func summarySubsystemNames(declarations *summaryXML) []string {
	if declarations == nil {
		return nil
	}
	var names []string
	for _, child := range declarations.children {
		if name := strings.TrimSpace(child.text); child.name == "Subsystem" && name != "" {
			names = append(names, name)
		}
	}
	return names
}

func summarySubsystemTreeMissing(nodes []Subsystem, declared []string) bool {
	if summarySubsystemsMissing(nodes, declared) {
		return true
	}
	for _, node := range nodes {
		if summarySubsystemTreeMissing(node.Children, node.declaredChildren) {
			return true
		}
	}
	return false
}

func summarySubsystemsMissing(nodes []Subsystem, declared []string) bool {
	if len(declared) == 0 {
		return false
	}
	found := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		found[NFC(node.Name)] = true
	}
	for _, name := range declared {
		if !found[NFC(name)] {
			return true
		}
	}
	return false
}

func summarySubsystemSynonymListing(root dumpReadRoot) func(string, string) ([]os.DirEntry, error) {
	type listing struct {
		entries map[string][]os.DirEntry
		err     error
	}
	dirs := map[string]listing{}
	return func(dir, name string) ([]os.DirEntry, error) {
		l, found := dirs[dir]
		if !found {
			entries, err := readDirInRoot(root, dir)
			l = listing{entries: map[string][]os.DirEntry{}, err: err}
			for _, entry := range entries {
				key := eventSourceNameKey(entry.Name())
				l.entries[key] = append(l.entries[key], entry)
			}
			dirs[dir] = l
		}
		return l.entries[eventSourceNameKey(name)], l.err
	}
}
