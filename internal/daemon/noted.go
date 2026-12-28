package daemon

import (
	"zmora/internal/core"
	"zmora/internal/memory"
)

const notedOf = 2 // passages of its notes a task is given

// noted is what of its notes fits a new task well, given it along with what memory
// has.
func (e *Engine) noted(profile string, sp core.Spec) string {
	if len(sp.Notes) == 0 || sp.Job != nil || e.memory == nil {
		return ""
	}
	n, err := e.notesFor(core.Task{Profile: profile, Spec: sp})
	if err != nil {
		return "" // note_search says what is wrong
	}
	defer n.Close()
	ps, err := n.Fitting(sp.Goal+"\n"+sp.Brief, notedOf)
	if err != nil {
		return ""
	}
	return memory.NotesBrief(ps)
}
