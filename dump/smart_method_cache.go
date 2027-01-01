package dump

import "context"

const smartMethodBudget = 12 * 1024 * 1024

type smartContentRead struct {
	id     string
	notice *attachmentNotice
	entry  cachedModule
}

type smartMethodRange struct {
	start, end         int
	name               string
	nameLine, nameByte int
}

type smartMethodIndex struct {
	codeEnds   []int
	methods    []smartMethodRange
	incomplete bool
}

// setCachedModule requires contentMu or exclusive ownership while building.
// The revision also distinguishes replacement by a caller supplying identical bytes.
func (idx *Index) setCachedModule(id string, entry cachedModule) cachedModule {
	idx.contentRevision++
	entry.revision = idx.contentRevision
	idx.contentByName[id] = entry
	return entry
}

func (idx *Index) scanSmartMethods(content string, lines int, read smartContentRead) *smartMethodIndex {
	if idx.ctx.Err() != nil {
		return &smartMethodIndex{codeEnds: make([]int, lines)}
	}
	if cached := read.entry.methods; cached != nil {
		return cached
	}
	layout, used := parseSmartMethods(idx.ctx, content, lines)
	if read.entry.revision != 0 && used <= smartMethodBudget && !layout.incomplete {
		idx.publishSmartMethods(read, layout, used)
	}
	return layout
}

func parseSmartMethods(ctx context.Context, content string, lines int) (*smartMethodIndex, int) {
	layout := &smartMethodIndex{codeEnds: make([]int, lines)}
	used := 56 + cap(layout.codeEnds)*8
	malformed := scanMethodLines(ctx, content, MethodTerms{}, func(line, end int) {
		layout.codeEnds[line-1] = end
	}, func(m MethodMatch) {
		oldCap := cap(layout.methods)
		layout.methods = append(layout.methods, smartRange(m))
		used += (cap(layout.methods)-oldCap)*48 + len(m.Name)
	})
	layout.incomplete = malformed || ctx.Err() != nil
	return layout, used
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
