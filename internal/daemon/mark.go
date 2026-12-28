package daemon

import (
	"cmp"
	"errors"
	"net/http"
	"slices"

	"zmora/internal/core"
)

// Whether an answer was right, said by the person who got it with one press. What comes
// of it: the next answer in that conversation knows, nothing is learned from a wrong one,
// and Costs shows how each model does with real work.

// Mark keeps it. The same mark again takes it back.
func (e *Engine) Mark(id, by, mark string) error {
	t, ok := e.Task(id)
	switch {
	case !ok || t.State != core.StateDone:
		return errors.New("there is no answer to mark")
	case mark != core.MarkRight && mark != core.MarkWrong:
		return errors.New("say right or wrong")
	case t.Marked != nil && t.Marked.Mark == mark:
		mark = ""
	}
	m := core.Marked{Mark: mark, By: by}
	if t.Marked != nil {
		m.Model = t.Marked.Model
	}
	for _, s := range t.Steps {
		if s.Response != nil && s.Response.Model != "" {
			m.Model = s.Response.Model
		}
	}
	return e.commit(core.EvTaskMarked, t.Profile, id, m)
}

// wrong reports whether its person said that the answer of this task was wrong.
func (e *Engine) wrong(id string) bool {
	t, ok := e.tasks[id]
	return ok && t.Marked != nil && t.Marked.Mark == core.MarkWrong
}

// MarkRow is how often one model was right, by those who asked.
type MarkRow struct {
	Model        string
	Right, Wrong int
}

func marks(tasks []core.Task, sees func(string) bool) (out []MarkRow) {
	at := map[string]int{}
	for _, t := range tasks {
		if t.Marked == nil || !sees(t.Profile) {
			continue
		}
		name := cmp.Or(t.Marked.Model, "not known any more")
		i, ok := at[name]
		if !ok {
			i = len(out)
			at[name], out = i, append(out, MarkRow{Model: name})
		}
		if t.Marked.Mark == core.MarkRight {
			out[i].Right++
		} else {
			out[i].Wrong++
		}
	}
	slices.SortFunc(out, func(a, b MarkRow) int {
		return cmp.Or((b.Right+b.Wrong)-(a.Right+a.Wrong), cmp.Compare(a.Model, b.Model))
	})
	return out
}

func (s *web) markRoutes() {
	s.onTask("mark", func(r *http.Request, t core.Task, by string) error {
		return s.e.Mark(t.ID, by, r.PostForm.Get("mark"))
	})
}
