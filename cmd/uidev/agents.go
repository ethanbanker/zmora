package main

import (
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
)

func agentBoard(state string) daemon.AgentsPage {
	p := daemon.AgentsPage{Shell: shell(state, "Agents"), Yours: true}
	open, _ := projectItems(state)
	for _, x := range open {
		p.Projects = append(p.Projects, daemon.ProjectRef{ID: x.ID, Name: x.Name})
	}
	items := people(state).Agents
	if len(items) == 0 {
		return p
	}
	work := func(id, title, st, holder, held string) daemon.WorkRow {
		return daemon.WorkRow{Work: core.Work{ID: id, Title: title, State: st, Holder: holder, Held: held, Until: ts(-5 * h), Made: ts(9 * h), MadeBy: "Mara", Areas: []string{"site/shop", "prices.csv"}, SizeUSD: 8},
			In: "Garden shop", Changed: ts(20 * m), Story: []daemon.WorkStep{{TS: ts(9 * h), What: "added", By: "Mara"}}}
	}
	taken := work("w_1", "Checkout page with VAT in every price", core.WorkTaken, "a1", "Muse")
	taken.UsedUSD, taken.Here, taken.About = 3.4, .12, "Prices are in euros. A test order has to go through."
	taken.Last = "The form works. Next are the totals."
	taken.Story = append(taken.Story, daemon.WorkStep{TS: ts(2 * h), What: "took", By: "Muse"}, daemon.WorkStep{TS: ts(20 * m), What: "says", By: "Muse", Note: taken.Last, UsedUSD: 3.4})
	asks := work("w_2", "Product photos", core.WorkAsks, "a1", "Muse")
	asks.Last = "Which of the two sets do you want? Both are in photos/."
	look := work("w_3", "Text for the start page", core.WorkLook, "a1", "Muse")
	look.Last = "Done, in site/start.md. 180 words."
	free := work("w_4", "A page about sending costs", core.WorkOpen, "", "")
	free.Free = true
	quiet := work("w_5", "Search in the shop", core.WorkTaken, "a3", "Old trial")
	quiet.Free, quiet.Quiet = true, true
	done := work("w_6", "Price list as CSV", core.WorkDone, "a1", "Muse")
	done.Last = "It is in prices.csv, 214 rows."
	p.Groups = []daemon.WorkGroup{{Name: "Garden shop", Taken: []daemon.WorkRow{taken}, Free: []daemon.WorkRow{free, quiet}}}
	p.Ended = []daemon.WorkRow{done}
	for i, it := range items[:2] {
		c := daemon.AgentCard{AgentItem: it, Next: "Send it its link", You: true}
		if i == 0 {
			c.Place, c.Next, c.You = "Garden shop", "It works", false
			c.Credit = &daemon.CreditLeft{DayUSD: 75, UsedUSD: 21.4, LeftUSD: 53.6}
			c.Has = []daemon.WorkRow{taken}
		}
		p.Agents = append(p.Agents, c)
	}
	if state == "busy" || state == "hostile" {
		p.Waits, p.NeedsWork = []daemon.WorkRow{asks, look}, 2
		p.Agents[0].Next, p.Agents[0].You = "Answer it", true
	}
	p.Steps = []daemon.WorkStep{{TS: ts(20 * m), Work: "w_1", Title: taken.Title, What: "says", By: "Muse", Note: taken.Last, UsedUSD: 3.4},
		{TS: ts(40 * m), Work: "t_70", Title: "Run the shop's tests", What: "had the task end, done", By: "Muse"}, {TS: ts(2 * h), Work: "w_1", Title: taken.Title, What: "took", By: "Muse"}}
	if state == "hostile" {
		bad := "<script>alert(1)</script>" + rtl + strings.Repeat("averyverylongword", 30)
		for _, x := range []*daemon.WorkRow{&p.Waits[0], &p.Groups[0].Taken[0], &p.Groups[0].Free[0]} {
			x.Title, x.Last, x.About, x.Held, x.Areas = bad, bad, bad, bad, []string{bad}
			x.Story = []daemon.WorkStep{{TS: ts(time.Minute), What: "says", By: bad, Note: bad}}
		}
		p.Steps[0].Title, p.Steps[0].Note, p.Steps[0].By = bad, bad, bad
	}
	return p
}
