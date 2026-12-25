package dump

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ErrUnrecognizedDump means the inspected source yielded neither supported XML
// nor a module accepted by the index.
var ErrUnrecognizedDump = errors.New("в папке не найдена выгрузка 1С. Выберите папку с Configuration.xml, ConfigDumpInfo.xml, XML объектов или модулями BSL")

// ErrDumpSourceChanged means the selected path no longer names the inspected folder.
var ErrDumpSourceChanged = errors.New("папка выгрузки изменилась во время проверки. Повторите операцию")

// DumpSource describes a selected local root and its on-disk XML timestamp.
type DumpSource struct {
	Root              string
	XML               bool
	MetadataAmbiguous bool
	Marker            string
	Modified          time.Time
	MarkerIssue       MarkerIssue
}

type MarkerIssue string

const (
	MarkerMissing   MarkerIssue = "missing"
	MarkerUnusable  MarkerIssue = "unusable"
	MarkerAmbiguous MarkerIssue = "ambiguous"
)

// InspectDumpSource checks the selected root and its known manifests without a
// full tree walk. Code and partial XML may be confirmed later by opening it.
func (opts IndexOptions) InspectDumpSource(ctx context.Context, dir string) (DumpSource, error) {
	probe, err := opts.inspectDumpSource(ctx, dir)
	if err != nil {
		return DumpSource{}, err
	}
	defer probe.root.Close()
	return probe.source, nil
}

type dumpSourceProbe struct {
	ctx       context.Context
	root      *os.Root
	identity  os.FileInfo
	source    DumpSource
	layout    extensionLayout
	subLayout subsystemLayout
	modules   int
}

func (opts IndexOptions) inspectDumpSource(ctx context.Context, dir string) (*dumpSourceProbe, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("укажите абсолютный путь к локальной папке выгрузки")
	}
	dir = filepath.Clean(dir)
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("папка выгрузки недоступна: %w", err)
	}
	if !st.IsDir() {
		return nil, errors.New("выберите обычную папку выгрузки по её реальному пути")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("папка выгрузки недоступна: %w", err)
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(st, opened) {
		root.Close()
		return nil, ErrDumpSourceChanged
	}
	p := &dumpSourceProbe{ctx: ctx, root: root, identity: opened, source: DumpSource{Root: dir}}
	p.layout = detectExtensionLayoutWithLimit(dir, root, opts.deepScanLimit())
	p.subLayout, _ = detectLayoutInRoot(root)
	p.readMarkers()
	if err := errors.Join(ctx.Err(), p.checkCurrentRoot()); err != nil {
		root.Close()
		return nil, err
	}
	return p, nil
}

func (p *dumpSourceProbe) checkCurrentRoot() error {
	if p == nil {
		return nil
	}
	current, err := os.Lstat(p.source.Root)
	if err != nil || !os.SameFile(p.identity, current) {
		return ErrDumpSourceChanged
	}
	return nil
}

func (p *dumpSourceProbe) readMarkers() {
	prefixes := map[string]bool{"": true}
	for prefix := range maps.Keys(p.layout.byDir) {
		prefixes[prefix] = true
	}
	for prefix := range maps.Keys(p.layout.byPrefix) {
		prefixes[prefix] = true
	}
	inspection := InspectDumpRoot(p.source.Root)
	for _, prefix := range inspection.NestedRoots {
		prefixes[prefix] = true
	}
	if inspection.IsRoot {
		// The heuristic stops at a probable root. A root without its own
		// usable marker can still be a wrapper with a nested source.
		if root, err := readDirInRoot(p.root, "."); err == nil {
			count := 0
			for _, entry := range root {
				if entry.IsDir() {
					prefixes[entry.Name()] = true
					count++
				}
				if count == maxNestedRootScan {
					break
				}
			}
		}
	}
	var found []DumpSource
	p.source.MarkerIssue = MarkerMissing
	for _, prefix := range slices.Sorted(maps.Keys(prefixes)) {
		if p.ctx.Err() != nil {
			return
		}
		cfg, cfgTime := p.readMarker(prefix, dumpManifestConfiguration)
		info, infoTime := p.readMarker(prefix, dumpManifestConfigDumpInfo)
		if info == "" {
			info, infoTime = cfg, cfgTime
		}
		if info != "" {
			found = append(found, DumpSource{Marker: info, Modified: infoTime})
		}
	}
	p.source.XML = len(found) > 0
	topMarker := len(found) != 0 && filepath.Dir(found[0].Marker) == "."
	_, summaryErr := summarySourcePrefix(p.root)
	p.source.MetadataAmbiguous = errors.Is(summaryErr, errMetadataSourceAmbiguous)
	if len(found) == 1 || topMarker {
		p.source.Marker, p.source.Modified = found[0].Marker, found[0].Modified
		p.source.MarkerIssue = ""
	} else if len(found) > 1 {
		p.source.MarkerIssue = MarkerAmbiguous
	}
}

func (p *dumpSourceProbe) readMarker(prefix, name string) (string, time.Time) {
	if prefix == "" {
		prefix = "."
	}
	rel := filepath.Join(prefix, name)
	before, err := p.root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return "", time.Time{}
	}
	p.source.MarkerIssue = MarkerUnusable
	if err != nil || !before.Mode().IsRegular() {
		return "", time.Time{}
	}
	head, _, present, reason := readManifestInRoot(p.root, prefix, name, &extensionScanCost{})
	if !present || reason != 0 {
		return "", time.Time{}
	}
	switch name {
	case dumpManifestConfiguration:
		doc, _, err := summaryRead(p.ctx, p.root, rel)
		if err != nil {
			return "", time.Time{}
		}
		if _, err := summaryObject(doc, "Configuration"); err != nil {
			return "", time.Time{}
		}
	case dumpManifestConfigDumpInfo:
		if !hasDumpInfoRoot(head) {
			return "", time.Time{}
		}
	}
	after, err := p.root.Lstat(rel)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		return "", time.Time{}
	}
	return filepath.ToSlash(rel), after.ModTime()
}

func hasDumpInfoRoot(head []byte) bool {
	decoder := xml.NewDecoder(bytes.NewReader(head))
	for {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		switch t := token.(type) {
		case xml.StartElement:
			return t.Name.Local == "ConfigDumpInfo"
		case xml.Directive:
			return false
		case xml.CharData:
			if len(bytes.TrimSpace(t)) != 0 {
				return false
			}
		}
	}
}

// inspectXML considers partial exports during the normal signature walk.
func (p *dumpSourceProbe) inspectXML(rel string) {
	if p == nil || p.source.XML || p.ctx.Err() != nil {
		return
	}
	parts := strings.Split(rel, "/")
	switch {
	case parts[0] == "Subsystems" && len(parts) == 2 && p.subLayout == layoutRoot:
		p.source.XML = p.hasSubsystem(rel, false)
	case parts[0] == "Subsystems" && len(parts) == 4 && parts[2] == "Ext" && parts[3] == "Subsystem.xml" && p.subLayout == layoutExt:
		p.source.XML = p.hasSubsystem(rel, true)
	case parts[len(parts)-1] == "Form.xml":
		p.source.XML = p.hasForm(rel, parts)
	}
}

func (p *dumpSourceProbe) hasSubsystem(rel string, ext bool) bool {
	w := subsystemWalker{ctx: p.ctx, root: p.root}
	f, ok := w.openSubsystemFile("", filepath.FromSlash(rel))
	if !ok {
		return false
	}
	defer f.Close()
	if ext {
		_, err := parseSubsystemXML(f)
		return err == nil
	}
	_, err := parseSubsystemHierarchical(f, "")
	return err == nil
}

func (p *dumpSourceProbe) hasForm(rel string, parts []string) bool {
	prefix, _, _ := p.layout.indexedExtensionPrefix(rel)
	if prefix != "" {
		parts = parts[strings.Count(prefix, "/")+1:]
	}
	var kind string
	switch {
	case len(parts) == 4 && parts[0] == "CommonForms" && parts[2] == "Ext":
		kind = "CommonForm"
	case len(parts) == 6 && parts[2] == "Forms" && parts[4] == "Ext":
		kind = dumpDirNames[parts[0]]
	}
	if kind == "" {
		return false
	}
	found, err := FindFormFiles(p.source.Root, kind, parts[1])
	wanted := filepath.Join(p.source.Root, filepath.FromSlash(rel))
	if err != nil {
		return false
	}
	for path := range maps.Values(found) {
		if path == wanted {
			return p.readForm(rel)
		}
	}
	return false
}

func (p *dumpSourceProbe) readForm(rel string) bool {
	const maxProbeFormBytes = 16 << 20
	w := subsystemWalker{ctx: p.ctx, root: p.root}
	f, ok := w.openSubsystemFile("", filepath.FromSlash(rel))
	if !ok {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxProbeFormBytes+1))
	if err != nil || int64(len(data)) > maxProbeFormBytes {
		return false
	}
	form, err := parseFormXMLDataLang(data, "")
	return err == nil && !form.NoFormRoot && (!form.ParseIncomplete || form.Title != "" ||
		len(form.Elements)+len(form.Commands)+len(form.Handlers)+len(form.DynamicLists) > 0)
}
