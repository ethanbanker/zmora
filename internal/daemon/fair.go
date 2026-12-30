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

// seat is a slot of a provider (and, where the provider caps models
// separately, of one model) and whose task is in it; provider "-" is none.
type seat struct{ provider, model, profile string }

type candidate struct {
	t                          core.Task
	tier, why, provider, model string
	note                       string // dispatch note: small-first/spill, or why it queues
}

// share deals out the slots of each provider among people. Admission is
// two caps at once: the provider's total, and the model's own where one
// is set (model_slots) — so a saturated big model does not block its
// small sibling, and the sibling does not eat the big model's room.
type share struct {
	used   map[string]int // provider -> tasks on it
	usedM  map[string]int // provider/model -> tasks on it
	held   map[seat]int
	turn   map[seat]int // when this person last got a slot there
	nturns int
}

func newShare() *share {
	return &share{used: map[string]int{}, usedM: map[string]int{}, held: map[seat]int{}, turn: map[seat]int{}}
}

func modelKey(provider, model string) string { return provider + "/" + model }

func (s *share) take(at seat) {
	s.nturns++
	s.used[at.provider]++
	s.usedM[modelKey(at.provider, at.model)]++
	s.held[at]++
	s.turn[at] = s.nturns
}

func (s *share) leave(at seat) {
	s.used[at.provider]--
	s.usedM[modelKey(at.provider, at.model)]--
	s.held[at]--
}

// full reports whether admitting one more task on this provider/model
// would break a cap: the provider total, or the model's own cap where
// caps gives one (0 = no model cap). It is also the spill test: a full
// first model with a sibling that is not full spills.
func (s *share) full(provider, model string, caps func(provider, model string) (providerCap, modelCap int)) bool {
	if provider == "-" {
		return false
	}
	pc, mc := caps(provider, model)
	if s.used[provider] >= max(1, pc) {
		return true
	}
	return mc > 0 && s.usedM[modelKey(provider, model)] >= mc
}

// next takes out the task to start now: where there is room, the first of the
// person with the fewest slots there, or among equals who waited longest for one.
func (s *share) next(could *[]candidate, caps func(provider, model string) (providerCap, modelCap int)) (candidate, bool) {
	best := -1
	var at seat
	for i, x := range *could {
		if s.full(x.provider, x.model, caps) {
			continue
		}
		me := seat{x.provider, x.model, x.t.Profile}
		if best < 0 || (x.provider == at.provider && x.model == at.model && (s.held[me] < s.held[at] || s.held[me] == s.held[at] && s.turn[me] < s.turn[at])) {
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
