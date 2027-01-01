package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// AnalyzeSubsystemsTool returns the MCP tool definition for analyze_subsystems.
//
// The action parameter is intentionally free-text (no JSON enum): it is
// validated in the handler so an unknown value yields a clear, actionable
// error instead of a schema rejection.
func AnalyzeSubsystemsTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "analyze_subsystems",
		Title:       "Анализ топологии подсистем",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: "Анализ распределения объектов конфигурации 1С по подсистемам. " +
			"action=orphans: объекты вне подсистем. В заголовке указано число видимых объектов. Скрытые справочники присоединённых файлов вне подсистем подсчитываются отдельно, каждый один раз. " +
			"Проверяются виды объектов верхнего уровня, которые могут входить в состав подсистемы: прикладные (справочники, документы, регистры, отчёты, обработки, планы, бизнес-процессы, задачи, перечисления) и служебные (константы, общие модули, общие формы, команды и группы команд, общие макеты и картинки, роли, определяемые типы, HTTP и web сервисы, пакеты XDTO, параметры сеанса, регламентные задания, функциональные опции и их параметры, подписки на события, журналы документов, хранилища настроек, стили и элементы стиля, критерии отбора, последовательности, общие реквизиты, нумераторы, WS ссылки, внешние источники данных), кроме самого контейнера (подсистемы) и языков (язык не входит в состав подсистемы). " +
			"action=containing: список подсистем, содержащих указанный объект (параметр object, полное имя вида Документ.РеализацияТоваровУслуг или короткое РеализацияТоваровУслуг). " +
			"action=intersections: объекты, входящие сразу в несколько подсистем (при cross_branch_only=true остаются только пересечения между разными корневыми подсистемами). " +
			"Используй для аудита архитектуры: найти неучтённые объекты, понять к каким подсистемам относится объект, выявить дублирование между ветвями.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": {
					"type": "string",
					"description": "Вид анализа: orphans (объекты вне подсистем), containing (подсистемы, содержащие объект), intersections (объекты в нескольких подсистемах)."
				},
				"object": {
					"type": "string",
					"description": "Для action=containing: имя объекта. Полное (Документ.РеализацияТоваровУслуг; вид можно указать и по-английски, в единственном или множественном числе, и по-русски во множественном: Document.РеализацияТоваровУслуг, Documents.РеализацияТоваровУслуг, Документы.РеализацияТоваровУслуг) или короткое (РеализацияТоваровУслуг). Регистр не важен. При коротком неоднозначном имени возвращаются все совпадения."
				},
				"object_type": {
					"type": "string",
					"description": "Необязательный фильтр для action=containing: вид метаданных по-русски или по-английски, в единственном или множественном числе (Справочник, Справочники, Документ, РегистрСведений, Catalog, Catalogs, Document, InformationRegister). Регистр не важен."
				},
				"cross_branch_only": {
					"type": "boolean",
					"description": "Для action=intersections: если true, оставить только объекты, входящие в подсистемы из разных корневых веток дерева."
				}
			},
			"required": ["action"]
		}`),
	}
}

// analyzeSubsystemsInput is the decoded argument set for analyze_subsystems.
type analyzeSubsystemsInput struct {
	Action          string `json:"action"`
	Object          string `json:"object"`
	ObjectType      string `json:"object_type"`
	CrossBranchOnly bool   `json:"cross_branch_only"`
}

// NewAnalyzeSubsystemsHandler returns a ToolHandler that fetches the subsystem
// forest from the live 1C extension over /subsystems and runs the requested
// topology analysis on it. It is exactly the live-only case of
// NewAnalyzeSubsystemsHandlerWithSource: NewAnalyzeSubsystemsHandler(client) ==
// NewAnalyzeSubsystemsHandlerWithSource(client, nil).
func NewAnalyzeSubsystemsHandler(client *onec.Client) mcp.ToolHandler {
	return NewAnalyzeSubsystemsHandlerWithSource(client, nil)
}

// NewAnalyzeSubsystemsHandlerWithSource returns a ToolHandler that runs the
// topology analysis on a subsystem forest obtained either from an offline source
// or from the live 1C extension.
//
// When src is non-nil the forest comes from src(ctx) and the 1C client is never
// contacted (offline path; a source error is surfaced verbatim). When src is nil
// the forest is fetched over HTTP with client.Get(ctx, "/subsystems", ...) and
// the behaviour is byte-for-byte identical to the legacy live path. Validation,
// analysis and formatting are shared, so a source and the live extension that
// yield the same forest yield identical output.
func NewAnalyzeSubsystemsHandlerWithSource(client *onec.Client, src onec.SubsystemForestFunc) mcp.ToolHandler {
	return NewAnalyzeSubsystemsHandlerWithSources(client, src, "")
}

func NewAnalyzeSubsystemsHandlerWithSources(client *onec.Client, src onec.SubsystemForestFunc, dumpDir string) mcp.ToolHandler {
	return newAnalyzeSubsystemsHandler(func(ctx context.Context, input analyzeSubsystemsInput) (string, error) {
		switch {
		case src != nil:
			forest, err := src(ctx)
			if err != nil {
				return "", err
			}
			return analyzeSubsystemForest(ctx, forest, input, nil)
		case dumpDir != "":
			if err := ctx.Err(); err != nil {
				return "", err
			}
			root, err := dump.OpenSubsystemRoot(dumpDir)
			if err != nil {
				return "", err
			}
			if root == nil {
				return analyzeSubsystemForest(ctx, onec.SubsystemForest{}, input, nil)
			}
			defer root.Close()
			nameInfo, nameErr := os.Lstat(dumpDir)
			rootInfo, rootErr := root.Stat(".")
			allowAbsence := nameErr == nil && rootErr == nil && nameInfo.IsDir() && os.SameFile(nameInfo, rootInfo)
			return analyzeDumpSubsystems(ctx, root, nil, input, allowAbsence)
		default:
			var forest onec.SubsystemForest
			if err := client.Get(ctx, "/subsystems", &forest); err != nil {
				return "", fmt.Errorf("fetching subsystems from 1C: %w", err)
			}
			return analyzeSubsystemForest(ctx, forest, input, nil)
		}
	})
}

// NewAnalyzeSubsystemsHandlerAtRoot obtains topology and verifies containment
// using the same borrowed root and read observation for the entire call.
func NewAnalyzeSubsystemsHandlerAtRoot(root *os.Root, read *dump.ReadObservation) mcp.ToolHandler {
	return newAnalyzeSubsystemsHandler(func(ctx context.Context, input analyzeSubsystemsInput) (string, error) {
		return analyzeDumpSubsystems(ctx, root, read, input, true)
	})
}

func analyzeDumpSubsystems(ctx context.Context, root *os.Root, read *dump.ReadObservation, input analyzeSubsystemsInput, allowAbsence bool) (out string, err error) {
	defer recoverToDumpError(&err)
	forest, err := buildDumpForest(ctx, root, read)
	if err != nil {
		return "", err
	}
	var absent func(string, string) bool
	if allowAbsence {
		absent = func(kind, name string) bool {
			return dump.SubsystemObjectAbsentAtRoot(ctx, root, kind, name, forest.AllObjects, read)
		}
	}
	out, err = analyzeSubsystemForest(ctx, forest, input, absent)
	if err == nil && read != nil && !read.Current(ctx, root) {
		return "", dump.ErrDumpSourceChanged
	}
	return out, err
}

func analyzeSubsystemForest(ctx context.Context, forest onec.SubsystemForest, input analyzeSubsystemsInput, absent func(string, string) bool) (string, error) {
	switch input.Action {
	case "orphans":
		return computeOrphans(forest), nil
	case "containing":
		return computeContainingWithSource(ctx, forest, input.Object, input.ObjectType, absent)
	default:
		return computeIntersections(forest, input.CrossBranchOnly), nil
	}
}

func newAnalyzeSubsystemsHandler(run func(context.Context, analyzeSubsystemsInput) (string, error)) mcp.ToolHandler {
	return WithToolErrors(headingSubsystems, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input analyzeSubsystemsInput
		if err := decodeToolArguments(req.Params.Arguments, &input); err != nil {
			return nil, InvalidParams(err)
		}

		input.Action = strings.TrimSpace(input.Action)
		switch input.Action {
		case "orphans", "containing", "intersections":
			// valid
		case "":
			return nil, fmt.Errorf("action is required (allowed: orphans, containing, intersections)")
		default:
			return nil, fmt.Errorf("unknown action: %q (allowed: orphans, containing, intersections)", input.Action)
		}

		input.Object = strings.TrimSpace(input.Object)
		if input.Action == "containing" && input.Object == "" {
			return nil, fmt.Errorf("action=containing requires the object parameter (full or short metadata name)")
		}

		out, err := run(ctx, input)
		if errors.Is(err, errDumpSubsystemPanic) {
			return nil, InternalError(err)
		}
		if err != nil {
			return nil, err
		}
		return textResult(out), nil
	})
}

// subsystemRef identifies one subsystem that directly contains an object, along
// with the name of its top-level (root) ancestor in the tree.
type subsystemRef struct {
	name string // subsystem short name
	path string // dot-separated names from the root to this subsystem
	root string // name of the top-level ancestor subsystem
}

// flattenForest walks the whole subsystem tree and returns a membership index:
// object full name -> every subsystem whose direct Состав lists it, each tagged
// with its root ancestor. Membership is by direct composition only (an object in
// a child subsystem's Состав is NOT implicitly a member of the parent).
func flattenForest(forest onec.SubsystemForest) map[string][]subsystemRef {
	membership := make(map[string][]subsystemRef)

	var walk func(nodes []onec.SubsystemNode, parentPath, root string)
	walk = func(nodes []onec.SubsystemNode, parentPath, root string) {
		for _, n := range nodes {
			r := root
			// Live sources can omit FullName. The tree provides the same path for both sources.
			path := n.Name
			if parentPath == "" {
				r = n.Name // this node is itself a root
			} else {
				path = parentPath + "." + n.Name
			}
			for _, obj := range n.Content {
				membership[obj] = append(membership[obj], subsystemRef{
					name: n.Name,
					path: path,
					root: r,
				})
			}
			if len(n.Subsystems) > 0 {
				walk(n.Subsystems, path, r)
			}
		}
	}
	walk(forest.Subsystems, "", "")
	return membership
}

// shortName returns the segment after the last dot of a full metadata name,
// e.g. "Документ.РеализацияТоваровУслуг" -> "РеализацияТоваровУслуг".
func shortName(full string) string {
	if i := strings.LastIndex(full, "."); i >= 0 {
		return full[i+1:]
	}
	return full
}

// kindPrefix returns the segment before the first dot of a full metadata name,
// e.g. "Документ.РеализацияТоваровУслуг" -> "Документ".
func kindPrefix(full string) string {
	if i := strings.Index(full, "."); i >= 0 {
		return full[:i]
	}
	return ""
}

// kindKey is the form two kind names are compared in: the Russian singular
// dump.CategoryNameRu resolves a kind to, case-folded. "Catalog", "catalogs" and
// "Справочник" share one key, so a kind matches whichever language and number
// the caller wrote it in and whichever the membership is keyed by. An unknown
// kind keeps its own case-folded spelling. The name is NFC-composed first, as
// the search filters compose theirs: a decomposed "ОбщийМодуль" is the same kind.
func kindKey(kind string) string {
	return strings.ToLower(dump.CategoryNameRu(dump.NFC(kind)))
}

// fullNameKey is kindKey for a full metadata name: the kind prefix goes through
// kindKey and the rest is case-folded, so "Catalogs.Partners", "Catalog.Partners"
// and "Справочник.Partners" compare equal. A name without a dot is only
// case-folded. dump.canonicalizeContentPath is not reused: it reads an applied
// kind's prefix case-sensitively, knows no plural spelling and drops a name
// without a dot.
func fullNameKey(full string) string {
	full = dump.NFC(full)
	kind, rest, ok := strings.Cut(full, ".")
	if !ok {
		return strings.ToLower(full)
	}
	return kindKey(kind) + "." + strings.ToLower(rest)
}

// filterByType keeps only full names whose kind prefix names the same kind as
// objectType (kindKey), so a Russian prefix and an English kind name, singular
// or plural, select against a Russian or an English (ScriptVariant = English)
// full name alike.
func filterByType(candidates []string, objectType string) []string {
	raw := strings.TrimSpace(objectType)
	if raw == "" {
		return candidates
	}
	want := kindKey(raw)
	var out []string
	for _, full := range candidates {
		if kindKey(kindPrefix(full)) == want {
			out = append(out, full)
		}
	}
	return out
}

// dedupeRefs counts repeated content entries in one subsystem only once.
func dedupeRefs(refs []subsystemRef) []subsystemRef {
	seen := make(map[string]bool, len(refs))
	out := make([]subsystemRef, 0, len(refs))
	for _, r := range refs {
		if seen[r.path] {
			continue
		}
		seen[r.path] = true
		out = append(out, r)
	}
	return out
}

// sortRefs orders subsystem references deterministically by name, then root,
// then path.
func sortRefs(refs []subsystemRef) {
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].name != refs[j].name {
			return refs[i].name < refs[j].name
		}
		if refs[i].root != refs[j].root {
			return refs[i].root < refs[j].root
		}
		return refs[i].path < refs[j].path
	})
}

// distinctRoots counts the distinct root ancestors among a set of references.
func distinctRoots(refs []subsystemRef) int {
	s := make(map[string]bool, len(refs))
	for _, r := range refs {
		s[r.root] = true
	}
	return len(s)
}

// writeForestWarnings emits a short RU diagnostics line when the 1C universe
// builder reported non-fatal warnings (an applied collection threw while being
// enumerated and was skipped), so a degraded / partial universe is visible to
// the caller instead of being silently trusted as complete. Customer-facing RU:
// no em/en dash.
func writeForestWarnings(b *strings.Builder, forest onec.SubsystemForest) {
	if len(forest.Warnings) == 0 {
		return
	}
	fmt.Fprintf(b, "> Диагностика: данные о подсистемах или объектах неполны. Причины: %s\n\n",
		diagnosticCauses(forest.Warnings))
}

// orphanObjects lists objects that belong to no subsystem and counts hidden catalogs. The universe is
// forest.AllObjects: the full set of top-level, Состав-eligible metadata kinds the
// source enumerates (applied kinds PLUS service kinds like common modules, roles,
// constants and defined types), not applied kinds only. Noise objects (auto-generated
// attachments) are filtered out via the shared isNoise.
func orphanObjects(forest onec.SubsystemForest) ([]string, int) {
	membership := flattenForest(forest)

	seen := make(map[string]bool)
	var orphans []string
	hidden := 0
	for _, obj := range forest.AllObjects {
		if seen[obj] {
			continue
		}
		if _, contained := membership[obj]; contained {
			continue
		}
		seen[obj] = true
		if isNoise(obj) {
			hidden++
			continue
		}
		orphans = append(orphans, obj)
	}
	// Intentional UTF-8 byte-order sort (not linguistic collation): this output is
	// machine-consumed and must be deterministic across runs and platforms. A
	// linguistic Ё/ё-folding order is deliberately NOT applied (and would pull in
	// a golang.org/x/text/collate dependency we do not want here).
	sort.Strings(orphans)
	return orphans, hidden
}

func computeOrphans(forest onec.SubsystemForest) string {
	orphans, hiddenCatalogs := orphanObjects(forest)
	var b strings.Builder
	fmt.Fprintf(&b, "# Объекты вне подсистем (%d)\n\n", len(orphans))
	writeForestWarnings(&b, forest)
	writeHiddenCatalogs(&b, hiddenCatalogs)
	if len(forest.AllObjects) == 0 {
		// Distinguish an empty or unavailable universe from genuine full coverage:
		// with no applicable objects at all, "everything is distributed" would be a
		// misleading claim.
		b.WriteString("Универсум применимых объектов пуст или недоступен.\n")
		return b.String()
	}
	if len(orphans) == 0 && hiddenCatalogs == 0 {
		b.WriteString("Все применимые объекты распределены по подсистемам.\n")
		return b.String()
	}
	for _, o := range orphans {
		fmt.Fprintf(&b, "- %s\n", o)
	}
	return b.String()
}

// computeContaining lists the subsystems that directly contain the given object.
// The object may be a full name (exact match) or a short name (last segment); an
// ambiguous short name matches every object sharing that segment and all are
// listed. object_type filters matching names by kind.
func computeContaining(forest onec.SubsystemForest, object, objectType string) string {
	out, _ := computeContainingWithSource(context.Background(), forest, object, objectType, nil)
	return out
}

func computeContainingWithSource(ctx context.Context, forest onec.SubsystemForest, object, objectType string, absent func(string, string) bool) (out string, err error) {
	defer recoverToDumpError(&err)

	objectType = strings.TrimSpace(objectType)
	if objectType != "" {
		if !dump.IsMetadataObjectKind(objectType) {
			return "", fmt.Errorf("unknown object_type: %q", objectType)
		}
		if kind, _, full := strings.Cut(strings.TrimSpace(object), "."); full && kindKey(kind) != kindKey(objectType) {
			return "", fmt.Errorf("object kind %q conflicts with object_type %q", kind, objectType)
		}
	}
	membership := flattenForest(forest)

	// Case-insensitive matching (bug #4): fold case on both the query and the
	// stored names, but keep the original-case full names in the output. The
	// kind prefix is compared as a KIND on both sides (fullNameKey), the way
	// filterByType compares it: the dump and a Russian configuration key
	// membership by Russian full names, a configuration with ScriptVariant =
	// English by English ones ("Catalog.Partners"), and the caller may write the
	// kind in either language and either number. A short name is compared by the
	// same key, so it is composed and case-folded as a full name is.
	want := fullNameKey(strings.TrimSpace(object))

	var matched []string
	for full := range membership {
		if fullNameKey(full) == want {
			matched = append(matched, full) // full-name hit, kind and case folded
		}
	}
	if len(matched) == 0 {
		for full := range membership {
			if fullNameKey(shortName(full)) == want {
				matched = append(matched, full)
			}
		}
	}
	matched = filterByType(matched, objectType)
	sort.Strings(matched)

	total := 0
	for _, full := range matched {
		total += len(dedupeRefs(membership[full]))
	}

	var b strings.Builder
	// object IS THE CALLER'S, reached this H1 through a bare %s, and needs no index
	// content to get here: the heading is written before anything is matched, so a
	// name that exists nowhere is still rendered. Same defect and same containment as
	// the search result header; see tools/search.go:searchResultHeading.
	fmt.Fprintf(&b, "# Подсистемы, содержащие %s (%d)\n\n", inlineCode(object), total)
	writeForestWarnings(&b, forest)
	if len(matched) == 0 {
		kind, name, full := strings.Cut(strings.TrimSpace(object), ".")
		if !full {
			name = kind
			kind = strings.TrimSpace(objectType)
		}
		for _, obj := range forest.AllObjects {
			match := fullNameKey(obj) == want
			if !full {
				match = fullNameKey(shortName(obj)) == want && (kind == "" || kindKey(kindPrefix(obj)) == kindKey(kind))
			}
			if match {
				b.WriteString("Объект найден в конфигурации, в доступных данных он не входит ни в одну подсистему.\n")
				return b.String(), nil
			}
		}
		complete := absent != nil && kind != "" && kind == strings.TrimSpace(kind) && len(forest.Warnings) == 0
		if complete {
			known := make(map[string]bool)
			for _, obj := range forest.AllObjects {
				known[fullNameKey(obj)] = true
			}
			for obj := range membership {
				if kindKey(kindPrefix(obj)) == kindKey(kind) && !known[fullNameKey(obj)] {
					complete = false
					break
				}
			}
		}
		if complete && absent(kind, name) {
			b.WriteString("Объекта с таким именем в конфигурации нет. Проверьте имя.\n")
		} else {
			b.WriteString("Объект не найден ни в одной подсистеме. Существование объекта в конфигурации не проверено.\n")
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return b.String(), nil
	}
	for _, full := range matched {
		fmt.Fprintf(&b, "## %s\n", full)
		refs := dedupeRefs(membership[full])
		sortRefs(refs)
		for _, r := range refs {
			fmt.Fprintf(&b, "- %s (корень: %s)\n", r.path, r.root)
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// computeIntersections lists objects that belong to two or more subsystems. When
// crossBranchOnly is set, only objects whose subsystems span two or more distinct
// root branches are kept. Each object is shown with its subsystems and roots.
func computeIntersections(forest onec.SubsystemForest, crossBranchOnly bool) string {
	membership := flattenForest(forest)

	type entry struct {
		object string
		refs   []subsystemRef
	}
	var entries []entry
	for obj, refs := range membership {
		if isNoise(obj) {
			continue // parity with computeOrphans: auto-generated noise is never reported
		}
		d := dedupeRefs(refs)
		if len(d) < 2 {
			continue
		}
		if crossBranchOnly && distinctRoots(d) < 2 {
			continue
		}
		entries = append(entries, entry{object: obj, refs: d})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].object < entries[j].object })

	var b strings.Builder
	fmt.Fprintf(&b, "# Объекты в нескольких подсистемах (%d)\n\n", len(entries))
	writeForestWarnings(&b, forest)
	if len(entries) == 0 {
		if crossBranchOnly {
			b.WriteString("Нет объектов, входящих в подсистемы из разных корневых веток.\n")
		} else {
			b.WriteString("Нет объектов, входящих более чем в одну подсистему.\n")
		}
		return b.String()
	}
	for _, e := range entries {
		sortRefs(e.refs)
		fmt.Fprintf(&b, "## %s\n", e.object)
		for _, r := range e.refs {
			fmt.Fprintf(&b, "- %s (корень: %s)\n", r.path, r.root)
		}
		b.WriteByte('\n')
	}
	return b.String()
}
