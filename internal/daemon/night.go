package daemon

import (
	"html/template"
	"slices"
	"strconv"
	"time"

	"zmora/internal/core"
)

// The strip at the top of the board: what ran in the last hours, drawn from the
// tasks already on the page. Each bar runs from a task's start to its end. A task
// that waits for a person goes on in the one warm colour until it is answered.
// Everything in it is also in the lists below, as text.

const (
	nightLong   = 12 * time.Hour
	nightUpkeep = "Upkeep"

	nightRows = 5 // bars above each other in one tier; more share the last row
)

type uiBarAt struct {
	ID, Title, Key string // key is the state, as in uiState
	Style          template.CSS
}

type uiLane struct {
	Tier string
	Rows [][]uiBarAt
}

type uiHour struct {
	Label string
	Style template.CSS
}

type uiNight struct {
	Title string // how far back it goes
	Lanes []uiLane
	Hours []uiHour
	Said  string // the strip in one sentence
	Any   bool
}

func uiNightOf(p BoardPage) uiNight { return nightAt(p, time.Now()) }

func nightAt(p BoardPage, now time.Time) uiNight {
	place := func(a, b float64) template.CSS {
		f := func(x float64) string { return strconv.FormatFloat(x, 'f', 2, 64) + "%" }
		if a >= 50 { // the smallest bar is wider than its time: let it grow away from now
			return template.CSS("right:" + f(100-b) + ";width:" + f(b-a))
		}
		return template.CSS("left:" + f(a) + ";width:" + f(b-a))
	}

	seen := map[string]bool{}
	var ts []core.Task
	add := func(t core.Task) {
		if !seen[t.ID] && t.StartedAt != "" {
			seen[t.ID] = true
			ts = append(ts, t)
		}
	}
	for _, rs := range [][]Row{p.Running, p.Ended} {
		for _, r := range rs {
			add(r.T)
		}
	}
	for _, list := range [][]core.Task{p.Pending, p.Decide} {
		for _, t := range list {
			add(t)
		}
	}
	slices.SortStableFunc(ts, func(a, b core.Task) int { return at(a.StartedAt).Compare(at(b.StartedAt)) })

	// The shortest stretch that holds everything, so a first hour is not a speck.
	var n uiNight
	long, every := nightLong, 3*time.Hour
	n.Title = "Last 12 hours"
	oldest := now
	for _, t := range ts {
		if s := at(t.StartedAt); s.Before(oldest) && (!t.Terminal() || at(t.UpdatedAt).After(now.Add(-nightLong))) {
			oldest = s
		}
	}
	switch age := now.Sub(oldest); {
	case age <= time.Hour:
		long, every, n.Title = time.Hour, 15*time.Minute, "Last hour"
	case age <= 3*time.Hour:
		long, every, n.Title = 3*time.Hour, time.Hour, "Last 3 hours"
	}
	from := now.Add(-long)
	where := func(t time.Time) float64 {
		return min(max(float64(t.Sub(from))/float64(long)*100, 0), 100)
	}
	lanes := map[string]*uiLane{}
	free := map[string][]float64{} // where each row of a lane is empty again
	done, failed, open := 0, 0, 0
	for _, t := range ts {
		start, end := at(t.StartedAt), now
		st := uiStateOf(t, p.Halted != nil)
		stopped := st.Key == "needs"
		if t.Terminal() || stopped {
			end = at(t.UpdatedAt)
		}
		if !stopped && end.Before(from) || end.Before(start) {
			continue
		}
		switch st.Key {
		case "done":
			done++
		case "failed":
			failed++
		case "running", "held", "needs":
			open++
		}
		tier := uiTier(t.Tier)
		if core.IsRole(t.Tier) {
			tier = nightUpkeep // its own kinds of work share a lane, or the strip gets tall
		}
		l := lanes[tier]
		if l == nil {
			l = &uiLane{Tier: tier}
			lanes[tier] = l
		}
		a, b := where(start), where(end)
		upTo := b
		if stopped {
			upTo = 100
		}
		row := slices.IndexFunc(free[tier], func(x float64) bool { return x <= min(a, b-.4) })
		if row < 0 {
			if row = len(l.Rows); row == nightRows {
				row--
			} else {
				l.Rows = append(l.Rows, nil)
				free[tier] = append(free[tier], 0)
			}
		}
		// A short task still gets a mark one can see, so leave it room.
		free[tier][row] = max(free[tier][row], upTo+.4)
		title := uiLine(120, t.Spec.Goal) + ". " + st.Word
		if stopped {
			l.Rows[row] = append(l.Rows[row], uiBarAt{t.ID, title, "ran", place(a, b)}, uiBarAt{t.ID, title, "needs", place(b, 100)})
		} else {
			l.Rows[row] = append(l.Rows[row], uiBarAt{t.ID, title, st.Key, place(a, b)})
		}
		n.Any = true
	}
	for _, tier := range []string{core.TierOrchestrator, core.TierDeep, core.TierWorker, core.TierLight, core.TierLocal, ""} {
		if l := lanes[uiTier(tier)]; l != nil {
			n.Lanes = append(n.Lanes, *l)
		}
	}
	if l := lanes[nightUpkeep]; l != nil {
		n.Lanes = append(n.Lanes, *l)
	}
	step := min(every, time.Hour) // hours of the day are counted here, not in UTC
	for h := now.Local().Truncate(step); h.After(from.Add(long / 36)); h = h.Add(-step) {
		if (every <= time.Hour || h.Hour()%3 == 0) && now.Sub(h) > long/7 {
			n.Hours = append(n.Hours, uiHour{h.Format("15:04"), place(where(h), where(h))})
		}
	}
	n.Said = "In the l" + n.Title[1:] + ": " + uiCount(done, "task") + " finished, " + strconv.Itoa(failed) + " failed, " + strconv.Itoa(open) + " still open."
	return n
}
