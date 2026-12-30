package main

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/learn"
	"zmora/internal/model"
	"zmora/internal/name"
	"zmora/internal/store"
)

// Everything in this file is made up.

// states are the situations the pages must look right in.
var states = []string{"busy", "fresh", "new", "quiet", "halted", "resting", "trouble", "hostile", "many", "member"}

func ts(ago time.Duration) string { return time.Now().Add(-ago).UTC().Format(time.RFC3339) }

func js(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

const m, h = time.Minute, time.Hour

func shell(state, title string) daemon.Shell {
	s := daemon.Shell{App: name.App, Title: title, Viewer: daemon.Viewer{Name: "Mara", Profile: "mara", Owner: true},
		Profiles: []string{"mara", "tobias"}, Seq: "4812", SetUp: true, Needs: 3,
		Local: daemon.LocalEngine{Mode: "ready", Name: "Workshop PC", Model: "qwen3.6-35b", Since: ts(5 * h)}}
	switch state {
	case "fresh":
		return daemon.Shell{App: name.App, Title: title, Viewer: daemon.Viewer{Name: "Mara", Profile: "mara", Owner: true}, Profiles: []string{"mara"}, Local: daemon.LocalEngine{Mode: "none"}}
	case "quiet":
		s.Needs, s.Local.Mode = 0, "asleep"
	case "halted":
		s.Halted = &core.Halted{By: "mara", Reason: "It is mailing the wrong list", At: ts(4 * m)}
	case "resting":
		s.Local.Mode, s.Local.Label, s.Local.Detail = "busy", "gaming", "Started 40 minutes ago. Local work starts again when the game closes."
	case "trouble":
		s.Local.Mode, s.Local.Detail = "down", "Connection refused. Is the machine turned on?"
		s.Error = "That approval had already been answered, so nothing was done."
	case "member":
		s.Viewer, s.Profiles, s.Needs = daemon.Viewer{Name: "Tobias", Profile: "tobias"}, []string{"tobias"}, 1
	}
	return s
}

func task(id, goal, tier, state string, ago time.Duration) core.Task {
	return core.Task{ID: id, Profile: "mara", State: state, Tier: tier, CreatedAt: ts(ago + 2*m), StartedAt: ts(ago), UpdatedAt: ts(ago / 9),
		TierReason: "a command can check the result, so the local tier is enough",
		Spec: core.Spec{Goal: goal, Brief: "The site lives in ./site. Leave the blog alone.", Tier: core.TierAuto, Lifetime: core.Board, Scope: []string{"site", "reports"},
			Output: "reports/links.md", Verification: "$ ./check.sh reports/links.md", Capabilities: []string{"read", "work", "web-read"}, Budget: core.Budget{MaxTokens: 40000, MaxWallSeconds: 1800, MaxCostUSD: 2}},
		Usage: core.Usage{TokensIn: 84210, TokensOut: 6120, CostUSD: 0.31}}
}

func asking(t core.Task, tool, class string, in any, left time.Duration, command ...string) core.Task {
	t.State = core.StateWaiting
	a := &core.Approval{CallID: "c-" + t.ID, Tool: tool, Class: class, Command: command, Input: js(in), Hash: "7c1f09e2ab34d5", RequestedAt: ts(6 * m), ExpiresAt: ts(-left)}
	t.Steps = []core.Step{{N: 1, Call: &core.Call{ToolRequested: core.ToolRequested{CallID: a.CallID, Tool: tool, Class: class, Input: a.Input, Command: command}, State: core.CallRequested, Approval: a}}}
	return t
}

func pending() []core.Task {
	mail := asking(task("t-91", "Tell the newsletter readers about the new opening hours", "worker", "", 12*m), "send_mail", core.ClassExternalWrite, map[string]any{
		"to": "readers@lists.example.org (1,204 people)", "subject": "New opening hours from January 6",
		"body":     "Hello,\n\nFrom Monday January 6 the workshop is open from 9:00 to 17:30, and until 20:00 on Thursdays.\n\nBookings you already have stay as they are. If a time no longer works for you, reply to this message and we will move it.\n\nSee you soon,\nThe workshop",
		"reply_to": "desk@example.org"}, 23*h, "/opt/hands/mail", "--send")
	mail.Tools = []core.Tool{{Name: "send_mail", Class: core.ClassExternalWrite, Description: "Send this email?"}}
	push := asking(task("t-94", "Publish the corrected price list", "worker", "", 5*m), "network_shell", core.ClassExternalWrite, map[string]any{
		"command": "sh tools/publish.sh ./site/public/"}, 9*m)
	push.Steps[0].Call.Approval.Files = []core.File{{Path: "tools/publish.sh", Sum: "5b1e", Size: 118, Text: "#!/bin/sh\nset -e\n# Sends the folder to the web server.\nrsync -av --delete \"$1\" deploy@web.example.org:/srv/www/\n"}}
	return []core.Task{mail, push}
}

func stuck() []core.Task {
	q := task("t-88", "Merge the two customer spreadsheets into one", "worker", core.StateBlocked, 40*m)
	q.Reason, q.Detail = core.ReasonWorker, "Forty-one customers are in both files with different phone numbers. Which file should win: the one from the till (newer) or the one from the accountant (cleaner)?"
	return []core.Task{q}
}

func row(t core.Task, depth int, reason string) daemon.Row {
	return daemon.Row{T: t, Depth: depth, Cost: t.Usage.CostUSD, Reason: reason, TokIn: t.Usage.TokensIn, TokOut: t.Usage.TokensOut}
}

func ended(t core.Task, ago, took time.Duration, state, note string) core.Task {
	t.State, t.UpdatedAt, t.StartedAt = state, ts(ago), ts(ago+took)
	if state == core.StateDone {
		t.Result = &core.Completed{Summary: note, Evidence: js(map[string]any{"command": "./check.sh reports/links.md", "exit_code": 0}), Artifacts: []string{"reports/links.md", "reports/links.csv"}}
	} else {
		t.Reason = note
	}
	return t
}

func rows(state string) (run, queue, done []daemon.Row) {
	top := task("t-70", "Find and fix every broken link on the site, and write down which ones could not be fixed and why", "worker", core.StateRunning, 48*m)
	top.Usage.CostUSD = 1.84
	top.Usage.TokensIn, top.Usage.TokensOut = 61300, 4800
	run = []daemon.Row{row(top, 0, ""),
		row(ended(task("t-71", "List every link on the site with its status code", "local", "", h), 30*m, 9*m, core.StateDone, "2,318 links checked, 41 broken"), 1, ""),
		row(task("t-72", "Fix the 41 broken links", "local", core.StateRunning, 21*m), 1, ""),
		row(task("t-73", "Fix the 12 in the shop pages", "local", core.StateRunning, 4*m), 2, ""),
		row(task("t-74", "Fix the 9 in the archive", "local", core.StateRunning, 48*time.Second), 2, ""),
		row(task("t-75", "Work out why the November invoices do not add up to the bank statement", "deep", core.StateRunning, 2*h+13*m), 0, "")}
	run[0].Below = daemon.Below{Working: 3, Done: 1}
	why := ""
	if state == "resting" {
		why = "Waiting for Workshop PC, which is gaming"
	}
	q := func(id, goal, tier, why string) daemon.Row {
		t := task(id, goal, tier, core.StateQueued, 11*m)
		t.StartedAt, t.Usage = "", core.Usage{}
		return row(t, 0, why)
	}
	queue = []daemon.Row{q("t-80", "Rename the 640 product photos to match their article numbers", "local", why), q("t-81", "Draft replies to the open support questions", "worker", "All 2 places at Personal plan are taken")}
	done = []daemon.Row{
		row(ended(task("t-60", "Weekly backup check", "local", "", h), 2*h, 50*time.Second, core.StateDone, "All 14 backups restore. The oldest is from November 27."), 0, ""),
		row(ended(task("t-61", "Translate the care instructions into Dutch and Danish", "worker", "", h), 3*h, 14*m, core.StateDone, "Both files written. Two terms are marked for a native speaker to check."), 0, ""),
		row(ended(task("t-62", "Update the calendar plugin", "worker", "", h), 5*h, 22*m, core.StateFailed, "the plugin needs a newer version of the shop software than the one installed"), 0, ""),
		row(ended(task("t-63", "Collect competitor prices", "local", "", h), 25*h, 6*m, core.StateKilled, "ended by mara"), 0, ""),
		row(ended(task("t-64", "Make the contact form work with a keyboard", "worker", "", h), 27*h, 31*m, core.StateDone, "Every field can be reached and sent without a mouse"), 0, "")}
	return
}

const rtl = "\u202egnp.exe\u202c"

func board(state string) daemon.BoardPage {
	p := daemon.BoardPage{Shell: shell(state, "Board"), Hand: "ready on this machine, 3 commands running"}
	if state == "fresh" {
		p.Recovery, p.RecoveredAt = &daemon.Recovery{CleanStop: true}, ts(3*m)
		return p
	}
	p.Slots, p.Logins, p.Paid = slots(state), logins(state), paid(state)
	p.TodayUSD, p.LocalShare, p.CallsToday = 6.42, 78, 412
	p.Notices = notices()
	p.Recovery, p.RecoveredAt = &daemon.Recovery{Items: []daemon.RecoveryItem{{TaskID: "t-75", Goal: "Work out why the November invoices do not add up", Found: "a model call was cut off", Action: "asked again"}}}, ts(7*h)
	p.Running, p.Queued, p.Ended = rows(state)
	p.HandDown = state == "trouble"
	switch state {
	case "quiet":
		p.Running, p.Queued = nil, nil
		return p
	case "member":
		p.Pending, p.Running, p.Queued = pending()[:1], p.Running[:3], nil
		return p
	case "hostile":
		bad := asking(task("t-66", "<script>alert(1)</script> open "+rtl+" "+strings.Repeat("averyveryverylongwordwithoutanybreak", 9), "local", "", 3*m), "shell", core.ClassDestructive,
			map[string]any{"command": "rm -rf ./old\u200b-site && echo '" + rtl + "' # </textarea><script>alert(2)</script>", "note": strings.Repeat("0123456789abcdef", 625)}, 40*time.Second)
		pay := asking(task("t-67", "Order more filters", "worker", "", 3*m), "buy", core.ClassSpend, map[string]any{"amount": 48.5, "account": "Supplies", "item": "Filter 12 pack"}, -10*time.Second)
		pay.Tools = []core.Tool{{Name: "buy", Class: core.ClassSpend, Description: "Place this order?"}}
		p.Pending = []core.Task{bad, pay}
		lost := task("t-68", "Restart the print server", "local", core.StateBlocked, h)
		lost.Reason, lost.Detail = core.ReasonMayHaveRun, "the runner restarted while the command was going"
		lost.Steps = []core.Step{{Call: &core.Call{ToolRequested: core.ToolRequested{Tool: "shell", Input: js(map[string]string{"command": "systemctl restart cups"})}, State: core.CallLost}}}
		p.Decide = []core.Task{lost}
		p.Running[0].T = bad
		p.Running[0].T.State = core.StateRunning
		return p
	case "many":
		p.Running, p.Queued, p.Ended = nil, nil, nil
		for i := range 200 {
			t := task(fmt.Sprintf("t-%d", 1000+i), fmt.Sprintf("Check supplier %d and update its contact details", i), []string{"local", "worker", "deep"}[i%3], core.StateRunning, time.Duration(i)*m)
			switch {
			case i < 14:
				p.Running = append(p.Running, row(t, 0, ""))
			case i < 60:
				t.State = core.StateQueued
				p.Queued = append(p.Queued, row(t, 0, ""))
			default:
				p.Ended = append(p.Ended, row(ended(t, time.Duration(i-59)*h, 5*m, core.StateDone, "Contact details are up to date"), 0, ""))
			}
		}
	}
	p.Pending, p.Decide = pending(), stuck()
	return p
}

func slots(state string) []daemon.SlotUse {
	local := daemon.SlotUse{Provider: "Workshop PC", Local: true, Model: "qwen3.6-35b", Used: 3, Total: 8, Queued: 1}
	if state == "resting" {
		local.Used, local.Queued, local.WaitingReason = 0, 4, "the machine is gaming"
	}
	if state == "quiet" {
		local.Used, local.Queued = 0, 0
	}
	return []daemon.SlotUse{local, {Provider: "Personal plan", Model: "claude-opus-5", Used: 2, Total: 2, Queued: 1}, {Provider: "Hosted API", Model: "gpt-5.2", Used: 0, Total: 4}}
}

func logins(state string) []model.Status {
	a := model.Status{ID: "personal", Name: "Personal plan", Owner: "mara", Billing: model.Subscription, State: "ready", Expires: ts(-31 * 24 * h)}
	b := model.Status{ID: "studio", Name: "Studio plan", Owner: "tobias", Billing: model.Subscription, State: "ready", Expires: ts(-40 * h)}
	if state == "trouble" {
		a.State, a.Detail, a.Expires = "signed-out", "logged out", ts(3*h)
	}
	if state == "resting" {
		a.State, a.Until, a.Detail = "resting", time.Now().Add(2*h+20*m), "the plan's five-hour limit is reached"
	}
	return []model.Status{a, b}
}

func paid(state string) []daemon.Paid {
	p := []daemon.Paid{{Profile: "mara", SpentUSD: 1.12, CapUSD: 5, Routes: []string{"Hosted API"}}, {Profile: "tobias"}}
	if state == "trouble" {
		p[0].SpentUSD, p[0].Blocked = 5, true
	}
	return p
}

func notices() []daemon.NoticeItem {
	n := func(ago time.Duration, text, id, err string) daemon.NoticeItem {
		return daemon.NoticeItem{TS: ts(ago), Notice: core.Notice{Text: text, TaskID: id}, Done: true, Error: err}
	}
	return []daemon.NoticeItem{n(6*m, "Needs a yes: publish the corrected price list", "t-94", ""), n(38*m, "Has a question: merge the two customer spreadsheets", "t-88", "the chat service did not answer"), n(5*h, "Failed: update the calendar plugin", "t-62", "")}
}

func event(ago time.Duration, kind string, p any) core.Event {
	return core.Event{Seq: int64(9000 - ago/time.Second), TS: ts(ago), Type: kind, Profile: "mara", TaskID: "t-70", Payload: js(p)}
}

func taskPage(state, id string) daemon.TaskPage {
	p := daemon.TaskPage{Shell: shell(state, "Task")}
	for _, t := range append(pending(), stuck()...) {
		if t.ID == id {
			p.T, p.Title = t, t.Spec.Goal
			p.Events = timeline()[:6]
			return p
		}
	}
	if state == "hostile" {
		b := board(state)
		p.T, p.Title = b.Pending[0], b.Pending[0].Spec.Goal
		p.Events = append(timeline(), event(m, core.EvToolRequested, core.ToolRequested{Tool: "shell", Input: js(map[string]string{"command": "cat " + rtl})}),
			event(m, core.EvToolStarted, core.ToolStarted{}), event(50*time.Second, core.EvToolFinished, core.ToolFinished{State: "failed", ExitCode: 2, Output: strings.Repeat("<b>line</b>\u0007 "+rtl+" "+strings.Repeat("x", 90)+"\n", 90), OutputSize: 1 << 21}))
		return p
	}
	run, _, _ := rows(state)
	p.T = run[0].T
	p.T.Escalations, p.T.ChildCost = 1, 0.22
	p.T.Refused = []string{"write site/blog/index.html: outside its folder"}
	p.Children = []daemon.Row{{T: run[1].T}, {T: run[2].T}, {T: run[3].T, Depth: 1}, {T: run[4].T, Depth: 1}}
	p.Events, p.Skills = timeline(), []daemon.SkillItem{{Name: "link-check", Version: "3"}}
	if id == "t-60" {
		_, _, done := rows(state)
		p.T, p.Children = done[0].T, nil
		p.T.Steps = append(p.T.Steps, core.Step{N: len(p.T.Steps) + 1, Call: &core.Call{Tool: "shell", State: core.CallFinished,
			Input: json.RawMessage(`{"command":"./check.sh reports/links.md"}`), Result: &core.ToolFinished{State: core.CallFinished}}})
		p.Parent = &run[0].T
		p.Saved = daemon.Saved{Tasks: 1, In: 61200, Out: 4200, Yard: 0.164, Cost: 0.05, USD: 0.114}
		p.Events = append(p.Events, event(5*time.Second, core.EvTaskCompleted, core.Completed{Summary: "All 14 backups restore."}))
	}
	p.Title = p.T.Spec.Goal
	return p
}

func timeline() []core.Event {
	u := core.Usage{TokensIn: 12040, TokensOut: 380, CostUSD: 0.04, LatencyMS: 5200}
	return []core.Event{
		event(50*m, core.EvTaskCreated, map[string]any{"goal": "Find and fix every broken link"}),
		event(48*m, core.EvTaskDispatched, core.Dispatched{Tier: "worker", Reason: "it has to judge which page a link should point to"}),
		event(48*m, core.EvModelRequested, core.ModelRequested{Model: "claude-opus-5"}), event(47*m, core.EvModelResponded, core.ModelResponded{Model: "claude-opus-5", Usage: u, Action: core.Action{Kind: core.ActTool}}),
		event(47*m, core.EvToolRequested, core.ToolRequested{Tool: "shell", Input: js(map[string]string{"command": "grep -rhoE 'href=\"[^\"]+\"' site --include='*.html' | sort -u | wc -l"})}),
		event(47*m, core.EvToolStarted, core.ToolStarted{Hand: "runner"}), event(47*m-3*time.Second, core.EvToolFinished, core.ToolFinished{State: "done", Output: "2318\n", OutputSize: 5}),
		event(46*m, core.EvModelRequested, core.ModelRequested{Model: "claude-opus-5"}), event(45*m, core.EvModelResponded, core.ModelResponded{Model: "claude-opus-5", Usage: u, Action: core.Action{Kind: core.ActTool}}),
		event(45*m, core.EvTaskDelegated, core.Delegated{Children: []core.Child{{ID: "t-71", Goal: "List every link on the site with its status code"}, {ID: "t-72", Goal: "Fix the 41 broken links"}, {Goal: "Rewrite the blog", Refused: []string{"the blog is outside this task's folder"}}}}),
		event(20*m, core.EvModelFailed, core.ModelFailed{Error: "overloaded, try again later"}),
		event(19*m, core.EvToolRequested, core.ToolRequested{Tool: "network_shell", Class: core.ClassExternalWrite, Input: js(map[string]string{"command": "curl -X POST https://web.example.org/purge -d path=/"})}),
		event(19*m, core.EvApprovalRequested, core.Approval{}),
		event(16*m, core.EvApprovalDecided, core.Decided{Decision: core.Approve, By: "mara", WaitedMS: 180000, Input: js(map[string]string{"command": "curl -X POST https://web.example.org/purge -d path=/shop"})}),
		event(16*m, core.EvToolStarted, core.ToolStarted{}), event(16*m-2*time.Second, core.EvToolFinished, core.ToolFinished{State: "failed", ExitCode: 22, Output: "curl: (22) The requested URL returned error: 403", OutputSize: 48}),
		event(9*m, core.EvAttemptFailed, core.AttemptFailed{Detail: "$ ./check.sh reports/links.md\n3 links still broken:\n  /shop/filters-old\n  /shop/kits\n  /about/team-2019"}),
		event(8*m, core.EvTaskEscalated, core.Escalated{From: "local", To: "worker", Reason: "its work failed the check twice"}),
		event(30*time.Second, core.EvModelRequested, core.ModelRequested{Model: "claude-opus-5"}),
	}
}

func costs(state string) daemon.CostsPage {
	p := daemon.CostsPage{Shell: shell(state, "Costs"), Paid: paid(state)}
	if state == "fresh" {
		p.Paid = nil
		return p
	}
	r := rand.New(rand.NewSource(5))
	for i := 27; i >= 0; i-- {
		d := daemon.CostDay{Day: time.Now().AddDate(0, 0, -i).Format("2006-01-02"), LocalCalls: 120 + r.Intn(320), CloudCalls: 30 + r.Intn(110)}
		if i == 12 || i == 13 {
			continue
		}
		if i == 6 {
			d.LocalCalls = 0
		}
		d.LocalTokens, d.CloudTokens, d.ListUSD, d.PaidUSD = d.LocalCalls*5200, d.CloudCalls*7400, float64(d.CloudCalls)*.06, float64(d.CloudCalls)*.004
		p.Days = append(p.Days, d)
	}
	p.Saved = daemon.Saved{Tasks: 212, In: 31200400, Out: 2510300, Local: 61.2, Yard: 87.5, Cost: 34.1, USD: 53.4}
	p.Work = daemon.SharedWork{Widths: []daemon.ByWidth{{To: 1, Tasks: 6, Helpers: 1.3, Rounds: 4.2, PerHelp: 3.2, WallS: 95, LocalPct: 41}, {From: 2, To: 4, Tasks: 11, Helpers: 3.4, Rounds: 4.6, PerHelp: 1.4, WallS: 72, LocalPct: 66}, {From: 5, Tasks: 4, Helpers: 8, Rounds: 3.5, PerHelp: .4, WallS: 48, LocalPct: 83}},
		Tasks: []daemon.Shared{{ID: "t-70", Goal: "Check every page of the shop for broken links", Helpers: 8, Width: 8, Rounds: 3, WallS: 44, LocalTokens: 91000, CloudTokens: 14000}, {ID: "t-71", Goal: "Compare three hosting offers", Helpers: 3, Width: 3, Rounds: 5, WallS: 131, LocalTokens: 0, CloudTokens: 88000}}}
	day := time.Now().Format("2006-01-02")
	p.Rows = []store.CostRow{{Day: day, Profile: "mara", Tier: "local", Model: "qwen3.6-35b", Billing: "free", Calls: 5210, TokensIn: 24100200, TokensOut: 2100400},
		{Day: day, Profile: "mara", Tier: "worker", Model: "claude-opus-5", Billing: "subscription", Provider: "Personal plan", Calls: 1180, TokensIn: 9100200, TokensOut: 640100, CostUSD: 61.2},
		{Day: day, Profile: "mara", Tier: "deep", Model: "gpt-5.2", Billing: "metered", Calls: 74, TokensIn: 812000, TokensOut: 91000, CostUSD: 6.94},
		{Day: day, Profile: "tobias", Tier: "worker", Model: "claude-opus-5", Billing: "subscription", Provider: "Studio plan", Calls: 212, TokensIn: 1300200, TokensOut: 98000, CostUSD: 9.1}}
	return p
}

func health(state string) daemon.HealthPage {
	p := daemon.HealthPage{Shell: shell(state, "Health"), Hand: "ready on this machine, 3 commands running", Uptime: "7 hours"}
	if state == "fresh" {
		p.Uptime, p.LogBytes, p.Record.Days = "3 minutes", 41000, 30
		return p
	}
	p.Logins, p.Slots, p.Paid, p.Notices, p.LogBytes = logins(state), slots(state), paid(state), notices(), 64<<20
	p.Record = daemon.Record{Days: 30, Archives: 41 << 20, Tasks: 9120, Archived: 7480, Last: ts(9 * h)}
	p.Backup = daemon.BackupView{Keep: 7, Dir: "/mnt/backup/zmora", Last: ts(5 * h), Bytes: 38 << 20, Count: 7}
	p.Used = daemon.Used{Days: 7, Samples: 168, Memory: 61 << 20, MostEver: 94 << 20, PerYear: 88 << 20, LogYear: 31 << 20, DiskFree: 212 << 30}
	if state == "trouble" {
		p.Backup.Problem, p.Backup.Tried = "open /mnt/backup/zmora: no such file or directory", ts(2*h)
	}
	if state == "trouble" {
		p.HandDown, p.Hand = true, "no answer for 4 minutes. Commands already running there may still be running"
	}
	if state != "quiet" {
		p.Fallbacks = []daemon.FallbackItem{{TS: ts(20 * m), TaskID: "t-70", Goal: "Find and fix every broken link on the site", From: "Personal plan", To: "Hosted API", Cause: "The plan's five-hour limit was reached", Paid: true},
			{TS: ts(9 * h), TaskID: "t-60", Goal: "Weekly backup check", From: "Workshop PC", To: "Personal plan", Cause: "The machine did not answer within 10 seconds"}}
	}
	return p
}

func schedules(state string) daemon.SchedulesPage {
	p := daemon.SchedulesPage{Shell: shell(state, "Schedules")}
	if state == "fresh" {
		return p
	}
	p.Items = []daemon.ScheduleItem{
		{ID: "s1", Profile: "mara", Name: "Backup check", Cron: "30 6 * * 1", Zone: "Europe/Amsterdam", Goal: "Restore last week's backups into a scratch folder and compare them", Enabled: true, Kind: "task", Next: ts(-20 * h), Last: ts(6 * 24 * h), LastTask: "t-60", LastOutcome: "all 14 backups restore"},
		{ID: "s6", Profile: "mara", Name: "Call the dentist about Thursday", Once: true, Zone: "Europe/Amsterdam", Enabled: true, Kind: "reminder", Next: ts(-3 * h)},
		{ID: "s7", Profile: "mara", Name: "Put the bins out", Cron: "30 19 * * 4", Zone: "Europe/Amsterdam", Enabled: true, Kind: "reminder", Next: ts(-50 * h), Last: ts(5 * 24 * h)},
		{ID: "s2", Profile: "mara", Name: "Anything that needs me", Cron: "*/30 * * * *", Goal: "Look at mail and calendar, and speak up only if something cannot wait", Enabled: true, Kind: "heartbeat", Next: ts(-11 * m), Last: ts(19 * m), LastOutcome: "nothing to report"},
		{ID: "s3", Profile: "tobias", Name: "Competitor prices", Cron: "0 9,15 * * 1-5", Goal: "Collect prices from four shops into prices.csv", Kind: "task", Last: ts(25 * h), LastTask: "t-63", LastOutcome: "ended early"},
		{ID: "s5", Profile: "mara", Name: "Memory", Cron: "0 3 * * *", Enabled: true, Kind: "memory", Next: ts(-9 * h), Last: ts(15 * h), LastTask: "t-60", LastOutcome: "done"},
		{ID: "s4", Profile: "mara", Name: "Quarter end", Cron: "15 7 1 1,4,7,10 *", Goal: "Prepare the figures for the accountant", Enabled: true, Kind: "task", Next: ts(-7 * 24 * h)}}
	return p
}

func skills(state string) daemon.SkillsPage {
	p := daemon.SkillsPage{Shell: shell(state, "Skills")}
	if state == "fresh" {
		return p
	}
	p.Items = []daemon.SkillItem{
		{Name: "link-check", Kind: "skill", Version: "3", Hash: "a81fc09d22ee41", Description: "Find broken links and decide which page each one should point to", Author: "mara", Tier: "local", Needs: []string{"read", "web-read"}, Status: "active", Runs: 41, Passed: 38},
		{Name: "link-check", Kind: "skill", Version: "4", Hash: "f00d11aa9921bc", Status: "draft", Tier: "local"},
		{Name: "link-check", Kind: "skill", Version: "2", Hash: "0c9d8e7f6a5b4c", Status: "retired", Tier: "local", Runs: 19, Passed: 12},
		{Name: "plain-writing", Kind: "skill", Version: "1", Hash: "5512ab90ff01cd", Description: "Write so that someone without the background understands it the first time", Source: "github.com/example/writing-skills, MIT", Tier: "worker", Status: "active", Runs: 12, Passed: 12},
		{Name: "invoice-match", Kind: "playbook", Version: "1", Hash: "99aa7711dd0e3f", Description: "Match invoices to bank lines and list what is left over", Tier: "deep", Needs: []string{"read", "work"}, Status: "active", Problem: "It needs the tool bank_export, which no command runner offers"}}
	p.Findings = []learn.Found{
		{ID: "f1", Status: learn.FindingOpen, Since: 9, SinceTasks: []string{"t-70", "t-71", "t-72"}, Finding: learn.Finding{Task: "t-62", Level: "gate", Problem: "Tasks say a report was written, but the file is empty.", Fix: "Refuse a finished task whose output file has no content.", Enforcer: "the completion gate"}},
		{ID: "f2", Status: learn.FindingOpen, Since: 3, SinceTasks: []string{"t-75", "t-72"}, Finding: learn.Finding{Task: "t-62", Level: "skill", Problem: "Dates are read as month first in letters from Germany.", Fix: "Say in the invoice skill that the day comes first."}},
		{ID: "f3", Status: learn.FindingDone, Finding: learn.Finding{Task: "t-62", Level: "gate", Problem: "x", Fix: "A brief for the small model names the file it writes.", Enforcer: "the brief check"}},
		{ID: "f4", Status: learn.FindingDone, Since: 2, Finding: learn.Finding{Task: "t-62", Level: "persona", Problem: "x", Fix: "Ask before changing a page that is live."}}}
	p.Proposals = []daemon.ProposalItem{
		{ID: "p1", Skill: "link-check", From: "3", To: "4", TS: ts(3 * h), Status: "evaluated", OldPass: "14/20", NewPass: "18/20", Gate: "Reject unless it passes at least 3 more of the 20 tasks and none that passed before now fail",
			Why:  "Three tasks failed the same way: the page had moved and the old address answered with a redirect to the home page. The skill counted that as working.",
			Diff: "@@ Deciding whether a link works @@\n A link works if the page answers with 200.\n-Follow redirects and use the last answer.\n+Follow redirects. If one ends at the home page, the link is broken,\n+even when the answer is 200.\n Write the old and the new address in the report."},
		{ID: "p2", Skill: "invoice-match", To: "1", TS: ts(20 * m), Status: "draft", Why: "The same matching steps were worked out from scratch in five tasks.", Diff: "+Start with exact amounts, then allow three days of difference."},
		{ID: "p3", Skill: "plain-writing", From: "1", To: "2", TS: ts(50 * h), Status: "rejected", OldPass: "12/12", NewPass: "11/12", Gate: "Reject if any task gets worse", Why: "Shorter examples."}}
	return p
}

func memory(state, q string) daemon.MemoryPage {
	p := daemon.MemoryPage{Shell: shell(state, "Memory"), Query: q}
	if state == "fresh" || q == "nothing" {
		return p
	}
	p.Counts = map[string]int{"fact": 212, "episode": 1048}
	p.Items = []daemon.MemoryItem{
		{ID: "m1", Profile: "mara", Kind: "fact", Text: "The shop pages are built from site/shop/*.yaml. Editing the HTML directly is lost at the next build.", TaskID: "t-72", Evidence: "the build overwrote an edit", TS: ts(21 * m), Confidence: .94},
		{ID: "m2", Profile: "mara", Kind: "fact", Text: "The accountant wants amounts without VAT.", TaskID: "t-75", TS: ts(30 * h), Confidence: .7, Conflicts: []string{"m3"}},
		{ID: "m3", Profile: "mara", Kind: "fact", Text: "The accountant wants amounts including VAT, with VAT in its own column.", TaskID: "t-75", Evidence: "email of October 3", TS: ts(80 * 24 * h), Confidence: .45, Conflicts: []string{"m2", "m-gone"}},
		{ID: "m4", Profile: "mara", Kind: "episode", Text: "Updating the calendar plugin failed because the shop software was too old.", TaskID: "t-62", TS: ts(5 * h), Confidence: 1}}
	return p
}

func kinds() []daemon.ProviderKind {
	return []daemon.ProviderKind{
		{ID: "claude-plan", Name: "Claude subscription", Description: "Use the Claude plan you already have, signed in through Claude Code on this machine.", Billing: "subscription",
			Note:   "You sign in through Claude Code itself, not here. On this machine, run `claude auth login`, finish in the browser, then come back and press Add it.",
			Fields: []daemon.SetupField{{Name: "name", Label: "What to call it", Type: "text", Value: "Personal plan", Required: true, Help: "Only for you, to tell providers apart."}}},
		{ID: "local", Name: "Model on your own machine", Description: "Any server that speaks the OpenAI format, such as Ollama, llama.cpp or LM Studio.", Billing: "free", OwnerOnly: true, Note: "The model server must already be running.",
			Fields: []daemon.SetupField{{Name: "name", Label: "What to call it", Type: "text", Required: true, Placeholder: "Workshop PC"},
				{Name: "url", Label: "Address", Type: "url", Required: true, Placeholder: "http://localhost:11434/v1", Help: "Usually ends in `/v1`."},
				{Name: "slots", Label: "Calls at once", Type: "number", Value: "1", Help: "How many answers the machine can work on at the same time. If you are not sure, leave it at 1."}}},
		{ID: "openai", Name: "OpenAI", Description: "Models from OpenAI, billed to your API account.", Billing: "metered", KeyURL: "https://example.com/keys",
			Fields: []daemon.SetupField{{Name: "name", Label: "What to call it", Type: "text", Value: "OpenAI", Required: true}, {Name: "key", Label: "API key", Type: "secret", Required: true, Placeholder: "Paste the key", Help: "Stored on this machine. It is never shown again."},
				{Name: "region", Label: "Where data is handled", Type: "select", Options: []string{"Anywhere", "Europe", "United States"}, Value: "Anywhere"}}},
		{ID: "compatible", Name: "Another service", Description: "Any hosted service that speaks the OpenAI format.", Billing: "metered", Fields: []daemon.SetupField{{Name: "url", Label: "Address", Type: "url", Required: true}, {Name: "key", Label: "API key", Type: "secret", Required: true}}}}
}

func providers(state string) []daemon.ProviderItem {
	a := daemon.ProviderItem{ID: "plan", Name: "Personal plan", Kind: "claude-plan", KindName: "Claude subscription", Owner: "mara", Billing: "subscription", Mine: true, Enabled: true, Status: "ready", Checked: ts(9 * m), Expires: ts(-31 * 24 * h), Slots: 2, UsedBy: []string{"orchestrator", "worker", "deep"}, Asked: ts(20 * m), Models: []daemon.ModelRow{{ID: "claude-opus-5", Name: "Claude-opus-5", Facts: "takes in 200k tokens · tools"}, {ID: "claude-sonnet-5", Name: "Claude-sonnet-5", Facts: "takes in 200k tokens · tools"}}}
	b := daemon.ProviderItem{ID: "pc", Name: "Workshop PC", Kind: "local", KindName: "Model on your own machine", Owner: "mara", Billing: "free", Shared: true, Mine: true, Enabled: true, Status: "ready", Checked: ts(m), Slots: 8, UsedBy: []string{"local"}, Asked: ts(20 * m), Models: []daemon.ModelRow{{ID: "qwen3.6-35b", Name: "Qwen3.6-35b", Facts: "takes in 200k tokens · tools"}, {ID: "gemma-4-12b", Name: "Gemma-4-12b", Facts: "takes in 200k tokens · tools"}}}
	c := daemon.ProviderItem{ID: "api", Name: "Hosted API", Kind: "openai", KindName: "OpenAI", Owner: "mara", Billing: "metered", Shared: true, Mine: true, Enabled: true, Status: "ready", Checked: ts(2 * h), Slots: 4, UsedBy: []string{"worker", "deep"}, Asked: ts(20 * m), Models: []daemon.ModelRow{{ID: "gpt-5.2", Name: "Gpt-5.2", Facts: "takes in 200k tokens · tools"}, {ID: "gpt-5.2-mini", Name: "Gpt-5.2-mini", Facts: "takes in 200k tokens · tools"}}}
	d := daemon.ProviderItem{ID: "old", Name: "Studio server", Kind: "local", KindName: "Model on your own machine", Owner: "tobias", Billing: "free", Shared: true, Enabled: false, Status: "ready"}
	switch state {
	case "trouble":
		a.Status, a.Expires, a.Detail = "signed-out", "", "Claude Code is signed out on this machine. Run `claude auth login`, then press Test."
		b.Status, b.Detail = "down", "Connection refused. Is the machine turned on?"
		c.Status, c.Detail = "no-price", "Add a price per million tokens for gpt-5.2, or it cannot run within a budget."
	case "resting":
		a.Status, a.Until, a.Detail = "resting", ts(-2*h-20*m), "The plan's five-hour limit is reached."
		b.Status, b.Detail = "busy", "The machine is gaming."
	}
	return []daemon.ProviderItem{a, b, c, d}
}

func chains(state string) []daemon.Chain {
	ps := map[string]daemon.ProviderItem{}
	for _, p := range providers(state) {
		ps[p.ID] = p
	}
	st := func(id, model string) daemon.ChainStep {
		p := ps[id]
		s := daemon.ChainStep{Provider: id, ProviderName: p.Name, Model: model, Billing: p.Billing, Status: p.Status, Detail: strings.ReplaceAll(p.Detail, "`", "")}
		if p.Billing == "metered" {
			s.PriceIn, s.PriceOut = "1.25", "10"
			if p.Status == "no-price" {
				s.PriceIn, s.PriceOut, s.Problem = "", "", "Needs a price before it can run"
			}
		}
		return s
	}
	cs := []daemon.Chain{
		{Tier: "orchestrator", Name: "Planning", Purpose: "Plans, splits work up and checks what comes back", OnFallback: "ask", Steps: []daemon.ChainStep{st("plan", "claude-opus-5")}},
		{Tier: "local", Name: "Local", Purpose: "Simple work that a command can check", OnFallback: "stop", Steps: []daemon.ChainStep{st("pc", "qwen3.6-35b"), st("plan", "claude-sonnet-5")}},
		{Tier: "light", Name: "Light", Purpose: "Small questions that need a little judgment", OnFallback: "tell", Steps: []daemon.ChainStep{st("pc", "qwen3.6-35b"), st("plan", "claude-haiku-4-5")}},
		{Tier: "worker", Name: "Worker", Purpose: "Most work: writing, code, anything needing judgment", OnFallback: "tell", Steps: []daemon.ChainStep{st("plan", "claude-opus-5"), st("pc", "qwen3.6-35b"), st("api", "gpt-5.2")}},
		{Tier: "deep", Name: "Deep", Purpose: "Hard problems where a wrong answer is expensive", OnFallback: "ask", Steps: []daemon.ChainStep{st("plan", "claude-opus-5"), st("api", "gpt-5.2")}}}
	for i := range cs {
		cs[i].Using = -1
		for j, s := range cs[i].Steps {
			if s.Status == "ready" && s.Problem == "" && cs[i].Using < 0 && (j == 0 || cs[i].OnFallback != "stop") {
				cs[i].Using = j
			}
		}
		if cs[i].Using < 0 {
			cs[i].Problem = "None of these can be used now, so its tasks wait."
		}
	}
	return append(cs, roles(cs, st)...)
}

// roles are the harness's own work in about every state it can be in.
func roles(tiers []daemon.Chain, st func(id, model string) daemon.ChainStep) (out []daemon.Chain) {
	tried := func(s daemon.ChainStep, t core.ModelTried) daemon.ChainStep {
		t.At = ts(50 * time.Minute)
		s.Trial = &daemon.StepTrial{ModelTried: t}
		return s
	}
	for _, r := range model.Roles {
		c := daemon.Chain{Tier: r.ID, Name: r.Name, Purpose: r.Purpose, OnFallback: "tell", Using: -1,
			Role: &daemon.RoleInfo{On: !r.Extra, Extra: r.Extra, Inline: r.Inline, Advice: r.Advice, Without: r.Without, HasHistory: r.ID == core.RoleSummary}}
		for _, t := range tiers {
			if t.Tier == r.Follows {
				c.Steps, c.Using, c.Problem, c.OnFallback = slices.Clone(t.Steps), t.Using, t.Problem, t.OnFallback
				c.Role.Follows = t.Name
			}
		}
		switch r.ID {
		case core.RoleMemory:
			c.Steps = []daemon.ChainStep{tried(st("pc", "qwen3.6-35b"), core.ModelTried{Right: 11, Of: 12, Fit: true}),
				tried(st("plan", "claude-haiku-4-5"), core.ModelTried{Right: 12, Of: 12, Fit: true})}
			c.Role.Follows, c.DailyUSD, c.Using = "", "0.50", 0
			if c.Steps[0].Status != "ready" {
				c.Using = 1
			}
		case core.RoleJudge:
			c.Role.On, c.Role.Follows = true, ""
			c.Steps = []daemon.ChainStep{tried(st("pc", "qwen3.6-35b"), core.ModelTried{Right: 5, Of: 8, Wrong: []string{"passed a report that left out one of the three things asked for", "refused a correct answer because it was short"}}), st("plan", "claude-opus-5")}
			c.Steps[1].Trial = &daemon.StepTrial{Running: true}
			c.Using = 0
		case core.RoleEmbed:
			c.Role.Embeds = true
		}
		if !c.Role.On {
			c.Problem, c.Using = "", -1
		}
		for i := range c.Steps {
			if c.Steps[i].Trial == nil {
				c.Steps[i].Trial = &daemon.StepTrial{}
			}
		}
		out = append(out, c)
	}
	return out
}

func emptyChains() []daemon.Chain {
	cs := chains("busy")
	for i := range cs {
		cs[i].Steps, cs[i].Using, cs[i].OnFallback, cs[i].Problem = nil, -1, "tell", ""
	}
	return cs
}

func budget(state string) daemon.Budget {
	switch state {
	case "fresh":
		return daemon.Budget{Profile: "mara"}
	case "trouble":
		return daemon.Budget{Profile: "mara", DailyUSD: "5", SpentUSD: 5, Problem: "Today's budget is used up. Paid providers start again at midnight, or when you raise it."}
	}
	return daemon.Budget{Profile: "mara", DailyUSD: "5", SpentUSD: 1.12}
}

func found() []daemon.FoundLogin {
	return []daemon.FoundLogin{{ID: "f1", Kind: "Claude subscription", Account: "mara@example.org", Expires: ts(-31 * 24 * h)}}
}

func providersPage(state string) daemon.ProvidersPage {
	p := daemon.ProvidersPage{Shell: shell(state, "Providers"), Kinds: kinds(), Budget: budget(state)}
	if state == "fresh" {
		p.Found, p.Chains = found(), emptyChains()
		return p
	}
	p.Items, p.Chains = providers(state), chains(state)
	return p
}

func providerPage(state, id, kind string) daemon.ProviderPage {
	p := daemon.ProviderPage{Shell: shell(state, "Provider")}
	for _, x := range providers(state) {
		if x.ID == id {
			p.Item, kind, p.Title = x, x.Kind, x.Name
		}
	}
	for _, k := range kinds() {
		if k.ID == kind {
			p.Kind, p.Fields = k, k.Fields
		}
	}
	if p.Item.ID == "" {
		p.Title = "Add " + p.Kind.Name
		return p
	}
	for i := range p.Fields {
		p.Fields[i].Saved = p.Fields[i].Type == "secret"
		if p.Fields[i].Name == "name" {
			p.Fields[i].Value = p.Item.Name
		}
	}
	p.Test = &daemon.TestResult{OK: true, Detail: "Signed in, and the model list came back.", TookMS: 412, At: ts(20 * time.Second)}
	if state == "trouble" {
		p.Test = &daemon.TestResult{Detail: p.Item.Detail, TookMS: 10, At: ts(5 * time.Second)}
		p.Fields[len(p.Fields)-1].Problem = "This was not accepted."
	}
	return p
}

func people(state string) daemon.PeoplePage {
	p := daemon.PeoplePage{Shell: shell(state, "People"), Items: []daemon.PersonItem{{Name: "Mara", Owner: true, Ready: state != "fresh", LastSeen: ts(10 * time.Second), You: true, Discord: state != "fresh", Persona: "Short answers. Tell me when I am wrong."}}}
	if state != "fresh" {
		p.Items = append(p.Items, daemon.PersonItem{Name: "Tobias", Ready: true, LastSeen: ts(26 * h)}, daemon.PersonItem{Name: "Ines"})
		p.Connector = "https://zmora.example.com/api/mcp"
		p.Agents = []daemon.AgentItem{
			{ID: "a1", Name: "Muse", Yours: true, State: "on", Running: 2, Used: ts(2 * time.Minute), Made: ts(50 * h), Today: 0.42, Held: 1.6, Can: []string{"Changes files in its own folder, agents/muse-3f09ac", "Reads the web"}, Rights: daemon.Rights{Files: true, Web: true, TaskUSD: 1, DayUSD: 5}, Apps: []daemon.SignIn{{ID: "s1", App: "Muse for the web", Back: "app.example.com", Made: ts(3 * h)}}},
			{ID: "a2", Name: "Build helper", Yours: true, State: "waiting", Made: ts(5 * time.Minute), Can: []string{"Reads files in its own folder, agents/build-helper-77b1e0"}, Rights: daemon.Rights{TaskUSD: 0.5, DayUSD: 2}},
			{ID: "a3", Name: "Old trial", Person: "Tobias", State: "over", Used: ts(80 * h), Made: ts(300 * h), Can: []string{"Reads files in its own folder, agents/old-trial-c01d2e"}, Rights: daemon.Rights{TaskUSD: 0.5, DayUSD: 2, Ends: ts(20 * h)}},
		}
		if state == "trouble" {
			p.LinkName, p.Link = "Muse", "http://mybox:7780/api/v1/connect/za_EXAMPLEexampleEXAMPLEexampleEXAMPLEexample12"
		}
	}
	p.AgentForm.Rights = daemon.Rights{Files: true, Web: true, TaskUSD: 1, DayUSD: 5}
	return p
}

func setup(step string) daemon.SetupPage {
	names := []daemon.SetupStep{{ID: "account", Name: "Account", Needed: true}, {ID: "provider", Name: "Provider", Needed: true}, {ID: "models", Name: "Models", Needed: true}, {ID: "budget", Name: "Budget"}, {ID: "done", Name: "Done"}}
	p := daemon.SetupPage{Shell: shell("fresh", "Set up"), Current: step, Kinds: kinds(), Budget: budget("fresh")}
	for i := range names {
		if names[i].ID == step {
			break
		}
		names[i].Done = true
	}
	p.Steps = names
	switch step {
	case "account":
		p.Viewer.Name = ""
	case "provider":
		p.Found = found()
	default:
		p.Providers = providers("busy")[:2]
		p.Chains = emptyChains()
		if step == "models" {
			for _, x := range [][3]string{{"most", "For most work", "Questions, writing, files, looking things up."}, {"hard", "For hard problems", "Used when you ask it to think harder, or when the first did not manage."},
				{"small", "For small jobs", "Fast and cheap: naming things, sorting, remembering."}, {"then", "If the first cannot be used", "It tells you when it changes over."}} {
				q := daemon.QuickPick{Name: x[0], Label: x[1], Help: x[2], None: "The same one", Needed: x[0] == "most"}
				for _, it := range p.Providers {
					g := daemon.QuickGroup{Name: it.Name, Billing: it.Billing}
					for _, m := range it.Models {
						g.Models = append(g.Models, daemon.QuickModel{Value: it.ID + "|" + m.ID, Name: m.Name})
					}
					q.Groups = append(q.Groups, g)
				}
				if q.Needed {
					q.None = ""
				}
				if x[0] == "then" {
					q.None = "Wait until it can"
				}
				p.Quick = append(p.Quick, q)
			}
		}
		w := chains("busy")
		p.Chains[0], p.Chains[3] = w[0], w[3]
		p.Chains[3].Steps = p.Chains[3].Steps[:2]
		p.Chains[3].OnFallback = "tell"
	}
	return p
}

func phone(state string) daemon.PhonePage {
	p := daemon.PhonePage{Shell: shell(state, "Phone and notices"), Zone: "Europe/Warsaw", Kinds: daemon.KindChoices(nil),
		Guide: daemon.Guide{Weak: true, Secure: state == "quiet", Own: true, Address: "https://192.0.2.10:7780", Plain: "http://192.0.2.10:7780", CertName: "Zmora on homeserver", Fingerprint: strings.Repeat("A7 ", 31) + "A7"}}
	if state == "fresh" {
		p.Code = "K7QM-2XRA"
	}
	if state == "busy" || state == "hostile" {
		p.Tell = model.Notices{From: "22:30", To: "07:00", Zone: "Europe/Warsaw", AsksAnyway: true, Ntfy: "ntfy.sh"}
		p.Discord = true
		p.Kinds = daemon.KindChoices(&p.Tell)
		p.Devices = []daemon.DeviceItem{{Device: model.Device{ID: "a", Name: "iPhone", Added: ts(50 * time.Hour)}, Mark: "a"}, {Device: model.Device{ID: "b", Name: "Firefox on Windows", Added: ts(2 * time.Hour)}, Mark: "b"}}
	}
	return p
}

func rules(state string) daemon.RulesPage {
	return daemon.RulesPage{Shell: shell(state, "Rules"), Depth: 2, Children: 8, MaxTokens: 32768, MaxMinutes: 30, MaxUSD: 0.5, AskWeb: state == "trouble", AskMadeUp: true,
		MostDepth: 5, MostChildren: 32, People: []string{"ada", "ben"}, HelperWaitM: 30, BoardWaitH: 12, SkillsDir: "/home/you/.zmora/skills", KeepDays: 30, Backups: 7, Machine: []daemon.FixedRule{{Name: "Work folder", Value: "/home/you/zmora-work", Why: "Start with `--work FOLDER`"}, {Name: "Program that gets every notice", Why: "`notify` in config.json. For Discord, see People."}}, Fixed: daemon.FixedRules}
}
