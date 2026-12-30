package dump

import (
	"strings"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search/query"
	"github.com/feenlace/mcp-1c/bsl"
)

type smartOperation struct {
	name, opposite, object, alias, operation string
	declaration                              query.Query
	anchor                                   smartContentRead
}

func searchOperation(params SearchParams, written string) smartOperation {
	if params.Namespace != "" || params.Category != "" || params.Module != "" {
		return smartOperation{}
	}
	parts := strings.Fields(written)
	if name, opposite, natural := SearchDocumentOperation(written); natural {
		op := smartOperation{name: name, opposite: opposite}
		op.declaration = bleve.NewConjunctionQuery(
			smartTerm(smartExactField, smartNamePrefix+strings.ToLower(name)),
			smartTerm("category", "Документ"), smartTerm("module", "МодульОбъекта"),
		)
		// Keep the existing event match but do not infer an exclusion from syntax.
		for _, part := range parts {
			if !validMethodName(part) || strings.IndexFunc(part, func(r rune) bool { return !identifierRune(r) }) >= 0 {
				return op
			}
		}
		op.object = strings.ToLower(parts[1])
		op.operation = "РежимЗаписиДокумента." + documentPostingMode
		if name == documentUndoPosting {
			op.object = strings.ToLower(parts[2])
			op.operation = "РежимЗаписиДокумента." + documentUndoPostingMode
		}
		return op
	}
	if len(parts) == 2 && strings.EqualFold(parts[0], "создать") {
		for _, fn := range bsl.PersistedFunctions {
			owner, name, _ := strings.Cut(fn.Name, ".")
			if !strings.HasSuffix(owner, "Менеджер") || !strings.EqualFold(name, parts[0]+parts[1]) {
				continue
			}
			key := smartDeclarationParts(name)
			if key != smartPartsPrefix+strings.ToLower(parts[0]+":"+parts[1]) {
				continue
			}
			_, alias, _ := strings.Cut(fn.NameEn, ".")
			return smartOperation{name: name, alias: alias, operation: fn.Name, object: strings.ToLower(parts[1]), declaration: smartTerm(smartTermsField, key)}
		}
	}
	return smartOperation{}
}

func (idx *Index) uniqueSmartID(q query.Query) (string, error) {
	result, err := idx.searchSmartRequest(q, 1, nil)
	if err != nil || result.Total != 1 || len(result.Hits) != 1 {
		return "", err
	}
	return result.Hits[0].ID, nil
}

// The live parse can acquire idx.mu itself. Only the two posting probes and
// the final revision check run under the search lock.
func (idx *Index) prepareSmartOperation(params SearchParams, written string) (smartOperation, error) {
	op := searchOperation(params, written)
	if op.object == "" {
		return op, nil
	}
	idx.mu.RLock()
	notice := idx.attachmentNotice
	id, err := idx.uniqueSmartID(idx.smartFilter(params)(op.declaration))
	idx.mu.RUnlock()
	if err != nil || id == "" {
		return op, err
	}
	read, ok := idx.readContent(id)
	if !ok || read.notice != notice || read.entry.revision == 0 {
		return op, nil
	}
	body := stripBOM(read.entry.content)
	layout := idx.scanSmartMethods(body, len(splitLines(body)), read)
	if layout.incomplete || layout.uniqueNamedMethod(op.name).nameLine == 0 {
		return op, nil
	}
	if op.opposite == "" {
		key := smartDeclarationParts(op.name)
		for _, m := range layout.methods {
			if !strings.EqualFold(m.name, op.name) && smartDeclarationParts(m.name) == key {
				return op, nil
			}
		}
	}
	read.entry.methods = layout
	op.anchor = read
	return op, nil
}

func (idx *Index) smartAnchorCurrentLocked(read smartContentRead) bool {
	return idx.smartAnchorAtLocked(read, nil)
}

func (idx *Index) smartAnchorAtLocked(read smartContentRead, paths *literalPaths) bool {
	if idx.attachmentNotice != read.notice || idx.ctx.Err() != nil {
		return false
	}
	idx.contentMu.RLock()
	rev := idx.contentByName[read.id].revision
	idx.contentMu.RUnlock()
	if rev != read.entry.revision {
		return false
	}
	if !read.entry.fromFile {
		return true
	}
	path := read.entry.source.path
	if idx.pathByName[read.id] != path {
		return false
	}
	stamp, ok := paths.stamp(idx.dir, path)
	return ok && stamp == read.entry.stamp
}

// Only the unscored exclusion changes. The direct query still supplies both
// the score and the witnesses for inflected supplemental terms.
func (op smartOperation) commonOnly(words []smartExtraWord) smartPostingFilter {
	weak := bleve.NewBooleanQuery()
	weak.AddMust(smartTerm("content", op.object))
	weak.AddMustNot(bleve.NewDocIDQuery([]string{op.anchor.id}), smartTerm(smartExactField, smartQualifiedTerm))
	seen := make(map[string]bool)
	qualified := func(spelling string) {
		member := spelling[strings.LastIndexByte(spelling, '.')+1:]
		key := smartQualifiedKey(member)
		if !seen[key] {
			seen[key] = true
			weak.AddMustNot(smartTerm(smartExactField, key))
		}
	}
	protect := func(word string) {
		for _, spelling := range append(BSLSearchAliases(word), word) {
			qualified(spelling)
			term := smartTermWord(spelling)
			weak.AddMustNot(smartTerm("content", term), smartTerm(smartTermsField, "p_"+term), smartTerm(smartExactField, smartNamePrefix+term))
			if stem := BSLWordStem(term); stem != "" {
				weak.AddMustNot(smartTerm(smartTermsField, "s_"+stem))
			}
		}
	}
	for _, w := range words {
		if w.term != op.object {
			protect(w.term)
		}
	}
	protect(op.name)
	if op.alias != "" {
		protect(op.alias)
	}
	qualified(op.operation)
	for _, alias := range BSLSearchAliases(op.operation) {
		qualified(alias)
	}
	if pair, ok := priorCodeSynonyms[op.operation]; ok {
		for _, spelling := range pair {
			qualified(spelling)
		}
	}
	return smartPostingFilter{query: weak}
}
