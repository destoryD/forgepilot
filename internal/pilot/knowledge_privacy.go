package pilot

import (
	"slices"

	"forgepilot/internal/agent"
)

func (e *Engine) privateKnowledge(s string) bool {
	return agent.SensitivePrompt(s) || e.containsModelCredential(s)
}

// Index snapshots are immutable once published. Keep the original timestamp,
// scope and revision, and mark incomplete legacy snapshots until reindexed.
func (e *Engine) filteredKnowledge(idx RepoIndex) RepoIndex {
	privateSymbol := func(s Symbol) bool { return e.privateKnowledge(s.Name) }
	var files []IndexFile
	for i, f := range idx.Files {
		remove := e.privateKnowledge(f.Path)
		if remove || slices.ContainsFunc(f.Symbols, privateSymbol) {
			if files == nil {
				files = make([]IndexFile, 0, len(idx.Files))
				files = append(files, idx.Files[:i]...)
			}
			if remove {
				continue
			}
			f.Symbols = slices.DeleteFunc(slices.Clone(f.Symbols), privateSymbol)
		}
		if files != nil {
			files = append(files, f)
		}
	}
	if files != nil {
		idx.Files, idx.Truncated = files, true
	}
	return idx
}

// Called on startup after validating the original volume, before saving it.
// Historical tasks and planning receipts are never rewritten by this cleanup.
func (e *Engine) scrubKnowledge() {
	for name, idx := range e.db.Knowledge {
		e.db.Knowledge[name] = e.filteredKnowledge(idx)
	}
}
