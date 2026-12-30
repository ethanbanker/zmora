package main

import (
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
)

func said(id, text, state string, ago time.Duration) core.Task {
	t := task(id, strings.SplitN(text, "\n", 2)[0], core.TierOrchestrator, state, ago)
	t.Spec.Chat, t.Spec.Brief, t.Spec.Output = true, text, "."
	t.Spec.Capabilities = []string{"read", "work", "web-read", core.ClassExternalWrite}
	return t
}

func answered(t core.Task, took time.Duration, text string, files ...string) core.Task {
	t = ended(t, 0, took, core.StateDone, text)
	t.Result.Artifacts = files
	return t
}

const tableAnswer = "**No, you do not need a permit** for a shed of this size, as long as three things hold:\n\n1. It is under 12 square metres\n2. It stands at least 1 metre from the fence\n3. It has no foundation\n\n### What it would cost\n\n| Part | Price |\n|---|---|\n| Kit, 3 by 3 m | 1,240 |\n| Gravel base | 180 |\n\nThe rule is on [the town's page](https://example.com/sheds). It was last changed in March, so check it again if you build next year."

// chat is the front page, or a conversation for any id.
func chat(state, id string) daemon.ChatPage {
	p := daemon.ChatPage{Shell: shell(state, "Chat"), May: daemon.May{Files: true, Web: true, Send: true}, Folder: "/home/you/work"}
	if id != "" {
		p.LockLine, p.Locked = "Locked to Home box / small-9b · local only", true
	}
	if state == "fresh" || state == "new" {
		return p
	}
	first := answered(said("t-201", "Do I need a permit for a 3 by 3 metre garden shed?", "", 40*m), 38*time.Second, tableAnswer)
	second := answered(said("t-202", "Good. Write me a shopping list for it and save it", "", 20*m), 52*time.Second, "The list has 14 things and comes to about 1,440. I left out tools you are likely to own.\n\n```chart\nWhat it goes on\nKit | 1,240 euros\nGravel | 180 euros\nWeed cloth | 22 euros\n```\n\n```facts\nDelivery\nWhen | Saturday 9 January, before noon\nWhere | The back gate, because the van does not fit the drive\nOrder | [8841-C](https://example.com/o/8841)\n```", "shed/shopping-list.md")
	now := said("t-203", "Now compare the two kits and tell me which one lasts longer", core.StateRunning, 70*time.Second)
	ask := pending()[0]
	ask.Spec.Chat = true
	switch state {
	case "quiet":
		p.Recent = []daemon.ChatItem{{ID: "t-201", Title: first.Spec.Goal, Last: second}}
	case "hostile":
		first = answered(said("t-201", "<script>alert(1)</script> "+rtl+strings.Repeat("averyveryverylongword", 30), "", h), m, "<img src=x onerror=alert(1)> [your bank](https://evil.example/login) "+rtl+"\n\n```\n</pre><script>alert(2)</script>\n```\n"+strings.Repeat("x", 900), "a/<b>.txt")
		p.Recent = []daemon.ChatItem{{ID: "t-201", Title: first.Spec.Goal, Last: first}}
	default:
		p.Recent = []daemon.ChatItem{{ID: "t-201", Title: first.Spec.Goal, Last: now}, {ID: "t-190", Title: "Send the club its new opening hours", Last: ask, Needs: true},
			{ID: "t-180", Title: "Why is the heating bill higher this winter?", Last: ended(said("t-180", "x", "", 30*h), 26*h, m, core.StateDone, "Two cold weeks")},
			{ID: "t-170", Title: "Turn the scanned recipes into one book", Last: ended(said("t-170", "x", "", 50*h), 49*h, m, core.StateFailed, "the scans could not be read")}}
	}
	open, _ := projectItems(state)
	in := daemon.ProjectRef{ID: open[0].ID, Name: open[0].Name}
	p.Recent[0].In = in
	if id == "" {
		p.Projects = []daemon.ProjectRef{in, {ID: open[1].ID, Name: open[1].Name}}
		if state != "quiet" && state != "hostile" {
			p.Pending, p.Decide = pending()[:1], nil
		}
		return p
	}
	p.ID, p.Title, p.In = "t-201", first.Spec.Goal, in
	add := func(t core.Task, evs ...core.Event) {
		p.Turns = append(p.Turns, daemon.ChatTurn{T: t, Chat: p.ID, Events: evs})
	}
	add(first)
	switch state {
	case "hostile":
	case "quiet":
		add(second)
		third := answered(said("t-203", "Remind me on the first of every month to oil the lock", "", 5*m), 6*time.Second, "I will remind you to oil the lock on the first of every month at 9:00.")
		third.Steps = []core.Step{{Call: &core.Call{ToolRequested: core.ToolRequested{Tool: "remind", Input: []byte(`{"text":"Oil the lock of the shed"}`)},
			Result: &core.ToolFinished{State: "done", Output: "set: On the first of every month at 09:00. The first comes on Friday 1 January, 09:00 CET"}}}}
		add(third)
	case "trouble":
		add(ended(said("t-202", "Order the kit", "", h), 40*m, m, core.StateFailed, "the shop's page did not answer"))
	case "halted":
		add(second)
		q := said("t-203", "Book the van for Saturday", core.StateBlocked, 5*m)
		q.Reason, q.Detail = core.ReasonWorker, "Morning or afternoon? The van is free at 9 and at 14."
		q.Choices = core.Choices{{Label: "Morning, at 9", About: "Back by noon. The hall opens at 10."}, {Label: "Afternoon, at 14", About: "Leaves time to pack, but the shop closes at 17."}, {Label: "Not on Saturday"}}
		add(q)
	case "member":
		add(second)
		ask.Spec.Brief = "Tell the club about the new opening hours"
		add(ask)
		p.Pending = []core.Task{ask}
	default:
		add(second)
		add(now, timeline()...)
	}
	p.Turns[len(p.Turns)-1].Last = true
	return p
}

func file(state string) daemon.FilePage {
	return daemon.FilePage{Shell: shell(state, "shopping-list.md"), Chat: "t-201", T: said("t-202", "x", core.StateDone, 20*m), Name: "shopping-list.md", Size: 212,
		Text: "# Shed\n\n- Kit, 3 by 3 m\n- Gravel, 1.2 cubic metres\n- Weed cloth, 10 square metres\n\n## Not needed\n\nTools you own."}
}

func browserPage(state string) daemon.BrowserPage {
	p := daemon.BrowserPage{Shell: shell(state, "Browser"), Chat: "t-201", T: said("t-202", "Order the gravel for the shed", core.StateRunning, 20*m)}
	if state == "trouble" {
		p.Question = "The shop wants you to sign in. Please do that in the browser."
	}
	return p
}
