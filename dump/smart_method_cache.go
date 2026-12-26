package dump

const smartMethodBudget = 12 * 1024 * 1024

type smartContentRead struct {
	id     string
	notice *attachmentNotice
	entry  cachedModule
}

type smartMethodRange struct {
	start, end int
	name       string
}

type smartMethodIndex struct {
	codeEnds []int
	methods  []smartMethodRange
}

// setCachedModule requires contentMu or exclusive ownership while building.
// The revision also distinguishes replacement by a caller supplying identical bytes.
func (idx *Index) setCachedModule(id string, entry cachedModule) cachedModule {
	idx.contentRevision++
	entry.revision = idx.contentRevision
	idx.contentByName[id] = entry
	return entry
}

func (idx *Index) scanSmartMethods(content string, lines int, read smartContentRead, visit func([]int, smartMethodRange)) {
	if cached := read.entry.methods; cached != nil {
		for _, method := range cached.methods {
			if idx.ctx.Err() != nil {
				break
			}
			visit(cached.codeEnds, method)
		}
		return
	}

	codeEnds := make([]int, lines)
	var methods []smartMethodRange
	// Use 64-bit sizes as conservative accounting on all supported platforms.
	used := 48 + cap(codeEnds)*8
	save := read.entry.revision != 0 && used <= smartMethodBudget
	malformed := scanMethodLines(idx.ctx, content, MethodTerms{}, func(line, end int) {
		codeEnds[line-1] = end
	}, func(m MethodMatch) {
		method := smartMethodRange{start: m.StartLine, end: m.EndLine, name: m.Name}
		if save {
			oldCap := cap(methods)
			methods = append(methods, method)
			used += (cap(methods)-oldCap)*32 + len(method.name)
			if used > smartMethodBudget {
				save = false
				methods = nil
			}
		}
		visit(codeEnds, method)
	})
	if save && !malformed && idx.ctx.Err() == nil {
		idx.publishSmartMethods(read, &smartMethodIndex{codeEnds: codeEnds, methods: methods}, used)
	}
}

func (idx *Index) publishSmartMethods(read smartContentRead, methods *smartMethodIndex, bytes int) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if read.notice != idx.attachmentNotice {
		return
	}
	idx.contentMu.Lock()
	defer idx.contentMu.Unlock()
	entry, ok := idx.contentByName[read.id]
	if !ok || entry.revision != read.entry.revision || entry.methods != nil ||
		bytes > smartMethodBudget-idx.smartMethodBytes || idx.ctx.Err() != nil {
		return
	}
	entry.methods = methods
	idx.contentByName[read.id] = entry
	idx.smartMethodBytes += bytes
}
