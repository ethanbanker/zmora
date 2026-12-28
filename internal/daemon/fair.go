package daemon

import (
	"sort"

	"zmora/internal/core"
)

// byPriority lets a person's queued tasks trade places among themselves only, so
// nobody gets ahead of somebody else by calling everything urgent.
func byPriority(ts []core.Task) []core.Task {
	at, queued := map[string][]int{}, map[string][]core.Task{}
	for i, t := range ts {
		if t.State == core.StateQueued {
			at[t.Profile], queued[t.Profile] = append(at[t.Profile], i), append(queued[t.Profile], t)
		}
	}
	for p, q := range queued {
		sort.SliceStable(q, func(i, j int) bool { return q[i].Priority > q[j].Priority })
		for i, t := range q {
			ts[at[p][i]] = t
		}
	}
	return ts
}

// seat is a slot of a provider and whose task is in it; provider "-" is none.
type seat struct{ provider, profile string }

type candidate struct {
	t                   core.Task
	tier, why, provider string
}

// share deals out the slots of each provider among people.
type share struct {
	used   map[string]int
	held   map[seat]int
	turn   map[seat]int // when this person last got a slot there
	nturns int
}

func newShare() *share {
	return &share{used: map[string]int{}, held: map[seat]int{}, turn: map[seat]int{}}
}

func (s *share) take(at seat) {
	s.nturns++
	s.used[at.provider]++
	s.held[at]++
	s.turn[at] = s.nturns
}

func (s *share) leave(at seat) {
	s.used[at.provider]--
	s.held[at]--
}

// next takes out the task to start now: where there is room, the first of the
// person with the fewest slots there, or among equals who waited longest for one.
func (s *share) next(could *[]candidate, slots func(string) int) (candidate, bool) {
	best := -1
	var at seat
	room := map[string]bool{}
	for i, x := range *could {
		free, known := room[x.provider]
		if !known {
			free = x.provider == "-" || s.used[x.provider] < slots(x.provider)
			room[x.provider] = free
		}
		if !free {
			continue
		}
		me := seat{x.provider, x.t.Profile}
		if best < 0 || (x.provider == at.provider && (s.held[me] < s.held[at] || s.held[me] == s.held[at] && s.turn[me] < s.turn[at])) {
			best, at = i, me
		}
	}
	if best < 0 {
		return candidate{}, false
	}
	x := (*could)[best]
	*could = append((*could)[:best], (*could)[best+1:]...)
	return x, true
}
