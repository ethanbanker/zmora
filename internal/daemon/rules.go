package daemon

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"zmora/internal/core"
	"zmora/internal/model"
)

// The rules page: limits and approvals for every task here.

var FixedRules = []FixedRule{
	{"Sending out, spending, and tools marked as deleting", "a person says yes, every time", "No task, skill or agent can turn this off. Only an owner can, with YOLO, for 12 hours at most, and every page says so while it is on."},
	{"An owner's own work", "trusted on this machine", "An owner's tasks, their helpers and schedules, and tasks of an owner's full-access agent seat run on the machine itself, with the network and the real filesystem, unless a task asks to be sandboxed. The daemon's private files and other people's folders are masked where the environment allows it; where it cannot, the command still runs and the step says it ran unmasked. Everybody else, and sandboxed tasks, run shut in as before."},
	{"Root", "a person says yes, every time", "root_command runs one command as root through the host helper, for provisioning. Approve-all lifts that card in your own chat and orchestrator work, and YOLO lifts the rest there; in a local/light helper, root and broad shell commands (rm * and its kin) always ask a person, whatever the mode. Every root command is written in the record."},
	{"Refused reports", strconv.Itoa(core.MaxRefusals), "A task that keeps calling unfinished work done stops and asks."},
	{"Failures of one model", strconv.Itoa(core.MaxFailures), "Then a stronger one takes over."},
	{"The same call with the same result", strconv.Itoa(core.MaxRepeats), "After that it is not run again."},
	{"Steps in one task", strconv.Itoa(core.MaxSteps), "Work that needs more should be split."},
	{"Files a small model may delete", "those the task names", "Or that it made itself. If it tries to delete others, nothing is deleted and a stronger model takes over."},
	{"One command", "30 minutes", "Then it is ended. The task's own time limit holds as well."},
	{"No from you in one task", strconv.Itoa(core.MaxDenials), "Then it stops asking and waits."},
	{"Room for an answer", fmt.Sprintf("at least %d tokens", model.MinTokens), "Thinking counts too, and with less some models answer nothing."},
	{"Facts from one record", fmt.Sprintf("at most %d", core.MaxFacts), "Most have one or two. A list of rules can hold more."},
	{"Checking that accounts still work", fmt.Sprintf("every %d minutes", int(accountCheck.Minutes())), "A sign-in that stopped working is told at once, not when a task needs it."},
	{"Warning before a sign-in ends", fmt.Sprintf("%d days, then 3 days, a day, and once it has ended", int(expiryWarning.Hours())/24), "Each stage is told once. A sign-in that may be shared with another program is told once too. If the account does not say when it ends, that is told once."},
	{"Waiting for a busy provider", fmt.Sprintf("up to %d minute", int(model.WorthWaiting.Minutes())), "If it takes longer, the next one in the tier takes over, and you are told."},
	{"Memories a task is given", fmt.Sprintf("at most %d", remindOf), "Each is marked as an old record, not an instruction."},
}

func (s *web) rules(r *http.Request, sc scope) RulesPage {
	c := s.e.cfg.Settings.Config()
	who := whose(r.URL.Query().Get("for"), sc.me)
	own, _ := c.Person(who)
	x, all := c.RulesFor(who), c.RulesFor("")
	b := x.TaskBudget
	p := RulesPage{Shell: s.shell(sc, "Rules"), For: who, Differs: own.Rules != nil, MostDepth: model.MostDepth, MostChildren: model.MostChildren, Depth: x.Limits.Depth(), Children: x.Limits.Children(),
		MaxTokens: cmp.Or(b.MaxTokens, core.DefaultTokens), MaxMinutes: cmp.Or(b.MaxWallSeconds, core.DefaultWallS) / 60, MaxUSD: cmp.Or(b.MaxCostUSD, core.DefaultCostUSD),
		HelperWaitM: cmp.Or(x.ApprovalWaitS, model.DefaultWaitS) / 60, BoardWaitH: cmp.Or(x.BoardApprovalWaitS, model.DefaultBoardWaitS) / 3600,
		SmallSteps: cmp.Or(x.HandOver.Steps, model.DefaultSmallSteps), SmallTokens: cmp.Or(x.HandOver.Tokens, model.DefaultSmallTokens),
		KeepDays: c.Keep(), Backups: c.Backups(), Fixed: FixedRules, Grants: s.e.grantRows(who)}
	p.AskWork, p.AskWeb = slices.Contains(x.Ask(), core.ClassWork), slices.Contains(x.Ask(), core.ClassExternalRead)
	p.AskMadeUp = slices.Contains(x.Ask(), core.AskMadeUp)
	if who != "" {
		p.MostDepth, p.MostChildren = all.Limits.Depth(), all.Limits.Children()
		p.AllAskWork, p.AllAskWeb = slices.Contains(all.Ask(), core.ClassWork), slices.Contains(all.Ask(), core.ClassExternalRead)
		p.AllAskMadeUp = slices.Contains(all.Ask(), core.AskMadeUp)
	}
	h, err := s.e.hello(r.Context(), s.e.firstHand())
	p.Hands = s.e.handViews(sc.me)
	if err == nil {
		p.Tools, p.ToolProblems = toolRules(h.Tools), h.Problems
	} else {
		p.ToolsUnknown = "The command runner does not answer just now, so what it can do is not known."
	}
	if sc.me.Owner {
		for _, o := range c.People {
			p.People = append(p.People, o.Name)
		}
		p.WebNames, p.Always = c.WebNames, s.listen
		p.SkillsDir = s.e.skillsDir()
		work := "unknown while the command runner does not answer"
		if err == nil {
			work = h.Dir
		}
		p.Machine = []FixedRule{{"Work folder", work, "Start with `--work FOLDER`"},
			{"Program that gets every notice", strings.Join(s.e.cfg.Notify, " "), "`notify` in config.json. For Discord, see People."},
			{"Claude Code program", cmp.Or(c.Claude, "claude"), "`claude_bin` in config.json"}}
	}
	return p
}

// whose rules a request is about: an owner's can be about anyone or, with "",
// everyone, and the others' only about themselves.
func whose(name string, me model.Person) string {
	if !me.Owner {
		return me.Name
	}
	return name
}

func (s *web) rulesRoutes() {
	s.get("/rules", func(r *http.Request, sc scope) any { return s.rules(r, sc) })
	// How a person is asked: theirs only; YOLO needs a fresh passkey from a
	// non-owner where one is used. An owner is not asked again (see sure).
	s.post("/mode", func(r *http.Request) (string, error) {
		mode := r.PostForm.Get("mode")
		if mode == core.ModeYolo && s.sure(r) != nil {
			return "/sure?to=/rules%23mode", nil
		}
		me := viewer(r).Name
		_, err := s.e.SetMode(me, me, mode)
		return cmp.Or(samePath(r.Referer()), "/rules#mode"), err
	})
	s.post("/rules/names", func(r *http.Request) (string, error) {
		if err := owner(r); err != nil {
			return "", err
		}
		var names []string
		for _, n := range strings.Fields(strings.ReplaceAll(r.PostForm.Get("names"), ",", " ")) {
			n = strings.TrimSuffix(strings.ToLower(n), ".")
			if !model.WebName(n) {
				return "", fmt.Errorf("%q is not a name; write it like mybox or mybox.example.ts.net, without http:// or a port", n)
			}
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		if len(names) > model.MostWebNames {
			return "", fmt.Errorf("up to %d names", model.MostWebNames)
		}
		return "/rules#names", s.change(r, nil, func(c *model.Config) error { c.WebNames = names; return nil },
			"set the names of the web page to %s", cmp.Or(strings.Join(names, ", "), "none"))
	})
	s.post("/grants/{id}/revoke", func(r *http.Request) (string, error) {
		back := "/rules#always"
		if f := r.PostForm.Get("from"); strings.HasPrefix(f, "/c/") || strings.HasPrefix(f, "/tasks/") {
			back = f // only a page of this site
		}
		return back, s.e.RevokeGrant(r.PathValue("id"), viewer(r).Name)
	})
	s.post("/rules", func(r *http.Request) (string, error) {
		who, err := s.e.saveRules(r.Context(), viewer(r), r.PostForm)
		if who == "" {
			return "/rules", err
		}
		return "/rules?for=" + url.QueryEscape(who), err
	})
}
