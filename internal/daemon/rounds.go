package daemon

import (
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// Shared is one finished task that had help: how often its owner model had to think,
// how many helpers it had and how many of them really ran at the same time.
type Shared struct {
	ID          string  `json:"id"`
	Profile     string  `json:"profile"`
	Goal        string  `json:"goal"`
	State       string  `json:"state"`
	EndedAt     string  `json:"ended_at"`
	Rounds      int     `json:"rounds"`
	Helpers     int     `json:"helpers"`
	Width       int     `json:"width"`
	WallS       float64 `json:"wall_s"`
	LocalTokens int     `json:"local_tokens"`
	CloudTokens int     `json:"cloud_tokens"`
}

func (s Shared) LocalPct() int {
	return uiPct(float64(s.LocalTokens), float64(s.LocalTokens+s.CloudTokens))
}

// ByWidth compares tasks by how many helpers ran at once. If more at once does not
// mean fewer rounds for each helper, it shows here.
type ByWidth struct {
	From     int     `json:"from"`
	To       int     `json:"to,omitempty"` // 0: and more
	Tasks    int     `json:"tasks"`
	Helpers  float64 `json:"helpers"`    // per task
	Rounds   float64 `json:"rounds"`     // per task
	PerHelp  float64 `json:"per_helper"` // rounds
	WallS    float64 `json:"wall_s"`     // per task
	LocalPct int     `json:"local_pct"`  // of tokens
}

type SharedWork struct {
	Tasks  []Shared  `json:"tasks"` // newest first
	Widths []ByWidth `json:"widths"`
}

// shared adds up finished tasks that delegated. A helper on the board counts as a
// task of its own, because nobody waited for it.
func shared(ts []core.Task, tokens map[string][2]int) (out SharedWork) {
	by := map[string]int{}
	root := map[string]string{}
	for i, t := range ts {
		by[t.ID] = i
	}
	var rootOf func(t core.Task) string
	rootOf = func(t core.Task) string {
		if r, ok := root[t.ID]; ok {
			return r
		}
		r := t.ID
		if up, ok := by[t.Spec.ParentID]; ok && t.Spec.Lifetime != core.Board {
			r = rootOf(ts[up])
		}
		root[t.ID] = r
		return r
	}
	helpers := map[string][]core.Task{}
	for _, t := range ts {
		if r := rootOf(t); r != t.ID {
			helpers[r] = append(helpers[r], t)
		}
	}
	for id, hs := range helpers {
		t := ts[by[id]]
		if !t.Terminal() {
			continue
		}
		x := Shared{ID: id, Profile: t.Profile, Goal: t.Spec.Goal, State: t.State, EndedAt: t.UpdatedAt, Rounds: core.StepCount(t), Helpers: len(hs),
			Width: atOnce(hs), WallS: at(t.UpdatedAt).Sub(at(t.CreatedAt)).Seconds()}
		for _, h := range append(hs, t) {
			x.LocalTokens += tokens[h.ID][0]
			x.CloudTokens += tokens[h.ID][1]
		}
		out.Tasks = append(out.Tasks, x)
	}
	slices.SortFunc(out.Tasks, func(a, b Shared) int { return strings.Compare(b.EndedAt+b.ID, a.EndedAt+a.ID) })
	for _, w := range [][2]int{{0, 1}, {2, 4}, {5, 0}} {
		g := ByWidth{From: w[0], To: w[1]}
		var rounds, help, local, all int
		for _, x := range out.Tasks {
			if x.Width < w[0] || w[1] > 0 && x.Width > w[1] {
				continue
			}
			g.Tasks++
			g.WallS += x.WallS
			rounds, help = rounds+x.Rounds, help+x.Helpers
			local, all = local+x.LocalTokens, all+x.LocalTokens+x.CloudTokens
		}
		if g.Tasks > 0 {
			n := float64(g.Tasks)
			g.Helpers, g.Rounds, g.PerHelp, g.WallS, g.LocalPct = float64(help)/n, float64(rounds)/n, float64(rounds)/float64(help), g.WallS/n, uiPct(float64(local), float64(all))
			out.Widths = append(out.Widths, g)
		}
	}
	return out
}

// atOnce is the most of them that ran at the same moment.
func atOnce(ts []core.Task) int {
	type edge struct {
		t time.Time
		d int
	}
	var es []edge
	for _, t := range ts {
		if t.StartedAt == "" {
			continue
		}
		a, b := at(t.StartedAt), at(t.UpdatedAt)
		if !b.After(a) {
			b = a.Add(time.Millisecond)
		}
		es = append(es, edge{a, 1}, edge{b, -1})
	}
	slices.SortFunc(es, func(a, b edge) int {
		if c := a.t.Compare(b.t); c != 0 {
			return c
		}
		return a.d - b.d // one that ends makes room for the next
	})
	most, now := 0, 0
	for _, e := range es {
		now += e.d
		most = max(most, now)
	}
	return most
}

// Shared covers the tasks of everyone sees says yes to, since a day ("" for all).
func (e *Engine) Shared(sees func(profile string) bool, since string) (SharedWork, error) {
	tokens, err := e.store.TokensByTask(model.Free)
	if err != nil {
		return SharedWork{}, err
	}
	var ts []core.Task
	for _, t := range e.Tasks() {
		if sees(t.Profile) && t.UpdatedAt >= since {
			ts = append(ts, t)
		}
	}
	return shared(ts, tokens), nil
}
