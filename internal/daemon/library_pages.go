package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"zmora/internal/core"
	"zmora/internal/learn"
	"zmora/internal/memory"
	"zmora/internal/model"
	"zmora/internal/skill"
)

func skillItem(lib *skill.Library, profile string, x skill.Entry) SkillItem {
	tally := lib.Runs(profile, x.Hash)
	return SkillItem{Name: x.Name, Kind: x.Kind, Version: x.Version, Hash: x.Hash, Description: x.Description, Author: x.Author,
		Authoring: x.Authoring.Plain(),
		Source:    x.Source, Tier: x.Tier, Needs: x.Needs, Status: x.Status, Runs: tally.Runs, Passed: tally.Passed}
}

func (s *web) skills(sc scope) SkillsPage {
	p := SkillsPage{Shell: s.shell(sc, "Skills"), Folder: s.e.skillsDir()}
	e, who := s.e, sc.who()
	e.mu.Lock()
	defer e.mu.Unlock()
	lib := e.learned.Skills()
	p.Findings = e.learned.Findings(who)
	for _, x := range lib.List(who) {
		p.Items = append(p.Items, skillItem(lib, who, x))
	}
	if sc.me.Owner {
		for _, b := range e.skillProblems {
			p.Unread = append(p.Unread, b.Path+": "+b.Why)
		}
	}
	for _, x := range e.learned.Proposals(who) {
		it := ProposalItem{ID: x.ID, Hash: x.Hash, Skill: x.Skill, From: x.From, To: x.To, Why: x.Why, Status: x.Status, TS: x.TS,
			Authoring: x.Authoring.Plain()}
		it.Diff, _ = e.learned.Diff(who, x.ID)
		if r, err := e.learned.Report(who, x.ID); err == nil && x.Evaluation != "" {
			it.Gate = r.Kill.String()
			if r.Left == 0 {
				it.OldPass, it.NewPass = fmt.Sprintf("%d/%d", r.Old.Passed, r.Old.Runs), fmt.Sprintf("%d/%d", r.New.Passed, r.New.Runs)
			}
		}
		p.Proposals = append(p.Proposals, it)
	}
	return p
}

// who is the one person whose library is on screen.
func (s scope) who() string {
	if s.showing != "" {
		return s.showing
	}
	return s.me.Name
}

func (s *web) remembered(ctx context.Context, sc scope, query string) MemoryPage {
	p := MemoryPage{Shell: s.shell(sc, "Memory"), Query: query, Counts: map[string]int{}}
	g := memory.Grant{Profile: sc.who(), ReadShared: true}
	var recs []memory.Record
	var open []memory.Conflict
	var gone []memory.Record
	err := s.e.memory.Read(func(st *memory.State) error {
		recs, open, gone = st.List(g), st.Conflicts(g, false), st.Retracted(g)
		return nil
	})
	for _, r := range gone {
		if len(p.Retracted) == 200 {
			break
		}
		p.Retracted = append(p.Retracted, MemoryItem{ID: r.ID, Profile: r.Profile, Kind: r.Kind,
			Text: r.Text, TaskID: r.Task, TS: r.TS, Confidence: r.Confidence,
			RetractedBy: r.RetractedBy, RetractedReason: r.RetractedReason, RetractedVia: r.RetractedVia})
	}
	for _, r := range recs {
		p.Counts[r.Kind]++
	}
	if query != "" && err == nil {
		var hits []memory.Hit
		if hits, err = s.e.search(ctx, sc.who(), query, g, 100); err == nil {
			recs = recs[:0]
			for _, h := range hits {
				recs = append(recs, h.Record)
			}
		}
	}
	if err != nil {
		p.Error = err.Error()
		return p
	}
	for _, r := range recs {
		if r.Superseded != "" {
			continue
		}
		if len(p.Items) == 200 {
			break
		}
		it := MemoryItem{ID: r.ID, Profile: r.Profile, Kind: r.Kind, Text: r.Text, TaskID: r.Task, Evidence: strings.TrimPrefix(r.Evidence, "task:"+r.Task), TS: r.TS, Confidence: r.Confidence}
		for _, c := range open {
			if c.A == r.ID {
				it.Conflicts, it.Open = append(it.Conflicts, c.B), append(it.Open, c.ID)
			} else if c.B == r.ID {
				it.Conflicts, it.Open = append(it.Conflicts, c.A), append(it.Open, c.ID)
			}
		}
		p.Items = append(p.Items, it)
	}
	return p
}

func (s *web) libraryRoutes() {
	e := s.e
	s.get("/skills", func(r *http.Request, sc scope) any { return s.skills(sc) })
	s.get("/memory", func(r *http.Request, sc scope) any {
		return s.remembered(r.Context(), sc, strings.TrimSpace(r.URL.Query().Get("q")))
	})
	s.post("/skills/read", func(r *http.Request) (string, error) {
		if err := owner(r); err != nil {
			return "", err
		}
		return "/skills", e.syncSkills()
	})
	s.post("/skills/proposals/{id}", func(r *http.Request) (string, error) {
		if err := owner(r); err != nil {
			return "", err
		}
		f, id, by := r.PostForm, r.PathValue("id"), viewer(r).Name
		return "/skills", e.record(func() ([]core.Event, error) {
			for _, p := range e.cfg.Settings.Config().People {
				if !slices.ContainsFunc(e.learned.Proposals(p.Name), func(x learn.Proposal) bool { return x.ID == id }) {
					continue
				}
				switch f.Get("decision") {
				case "approve":
					// The person saw the diff and clicked: that is the
					// decision. A blind trial, if one was started, still
					// decides (AdoptUntried refuses then).
					return one(e.learned.AdoptUntried(p.Name, id, f.Get("shown"), by, f.Get("reason")))
				case "reject":
					return one(e.learned.Reject(p.Name, id, f.Get("shown"), by, f.Get("reason")))
				case "rollback":
					return one(e.learned.Rollback(p.Name, id, by, f.Get("reason")))
				}
				return nil, errors.New("say approve, reject or rollback")
			}
			return nil, errors.New("there is no such proposal")
		})
	})
	// A finding is advice about a person's own tasks, so they may answer it, or an
	// owner who can see them. Nothing here changes a rule by itself.
	s.post("/findings/{id}", func(r *http.Request) (string, error) {
		f, me := r.PostForm, viewer(r)
		for _, p := range e.cfg.Settings.Config().People {
			if (scope{me: me}).sees(p.Name) && slices.ContainsFunc(e.Findings(p.Name), func(x learn.Found) bool { return x.ID == r.PathValue("id") }) {
				return "/skills", e.Judge(p.Name, learn.Judged{Finding: r.PathValue("id"), Status: f.Get("status"), By: me.Name, Why: strings.TrimSpace(f.Get("why")), Enforcer: strings.TrimSpace(f.Get("enforcer"))})
			}
		}
		return "", errors.New("there is no such finding")
	})
	mine := func(r *http.Request) (memory.Grant, string) {
		me := viewer(r)
		g := memory.Grant{Profile: me.Name, ReadShared: true, WriteShared: me.Owner}
		if x := r.PostForm.Get("profile"); x != "" && x != memory.Shared && (scope{me: me}).sees(x) {
			g.Profile = x
		}
		return g, me.Name
	}
	s.post("/memory/forget", func(r *http.Request) (string, error) {
		g, by := mine(r)
		return "/memory", e.record(func() ([]core.Event, error) {
			var ev core.Event
			err := e.memory.Read(func(st *memory.State) (err error) {
				ev, err = st.Forget(g, r.PostForm.Get("id"), by)
				return err
			})
			return one(ev, err)
		})
	})
	// Undoing a forget is the same person's call, audited the same way.
	s.post("/memory/restore", func(r *http.Request) (string, error) {
		g, by := mine(r)
		return "/memory", e.record(func() ([]core.Event, error) {
			var ev core.Event
			err := e.memory.Read(func(st *memory.State) (err error) {
				ev, err = st.Restore(g, r.PostForm.Get("id"), by, r.PostForm.Get("reason"))
				return err
			})
			return one(ev, err)
		})
	})
	s.post("/memory/settle", func(r *http.Request) (string, error) {
		f := r.PostForm
		g, by := mine(r)
		return "/memory", e.record(func() ([]core.Event, error) {
			var ev core.Event
			err := e.memory.Read(func(st *memory.State) (err error) {
				ev, err = st.Settle(g, f.Get("conflict"), f.Get("keep"), by, "")
				return err
			})
			return one(ev, err)
		})
	})
	s.onTask("adjust", func(r *http.Request, t core.Task, by string) error {
		a := core.Adjusted{By: by}
		if r.PostForm.Get("up") != "" {
			now, _ := core.TierFor(t)
			a.Tier = core.NextTier(now)
			if a.Tier == "" {
				return errors.New("there is no tier above this one")
			}
		} else {
			n, ok := map[string]int{"first": 1, "normal": 0, "later": -1}[r.PostForm.Get("when")]
			if !ok {
				return errors.New("say first, normal or later")
			}
			a.Priority = &n
		}
		return e.Adjust(t.ID, a)
	})
	// How to be worked for and where to be told are a person's own to set.
	me := func(r *http.Request) (string, error) {
		if name := viewer(r).Name; name != "" && name == r.PathValue("name") {
			return name, nil
		}
		return "", errors.New("only they can change that")
	}
	s.post("/people/{name}/persona", func(r *http.Request) (string, error) {
		name, err := me(r)
		if err != nil {
			return "", err
		}
		text := strings.TrimSpace(strings.ReplaceAll(r.PostForm.Get("persona"), "\r\n", "\n"))
		return "/people", s.change(r, nil, func(c *model.Config) error {
			i := slices.IndexFunc(c.People, func(p model.Person) bool { return p.Name == name })
			c.People = slices.Clone(c.People)
			c.People[i].Persona = text
			return nil
		}, "changed how %s wants to be worked for", name)
	})
	s.post("/people/{name}/discord", func(r *http.Request) (string, error) {
		name, err := me(r)
		if err != nil {
			return "", err
		}
		set := e.cfg.Settings
		address, did := strings.TrimSpace(r.PostForm.Get("webhook")), ""
		switch {
		case r.PostForm.Get("op") == "off":
			address, did = "", "stopped sending notices of %s to Discord"
		case address == "" && set.Discord(name) == "":
			return "", errors.New("paste the webhook address first")
		case address == "": // try the saved one
			return "/people", postDiscord(r.Context(), set.Discord(name), discordTest)
		case !model.Webhook.MatchString(address):
			return "", set.SetDiscord(name, address) // says what is wrong with it
		default:
			if err := postDiscord(r.Context(), address, discordHello); err != nil {
				return "", err
			}
			did = "sends notices of %s to Discord"
		}
		if err := set.SetDiscord(name, address); err != nil {
			return "", err
		}
		return "/people", e.noteChange(name, did, name)
	})
	// Where a person's notes are is a path on this machine, so an owner sets it.
	s.post("/people/{name}/notes", func(r *http.Request) (string, error) {
		if err := owner(r); err != nil {
			return "", err
		}
		f, name := r.PostForm, r.PathValue("name")
		var n *model.Notes
		if dir := strings.TrimSpace(f.Get("folder")); dir != "" {
			n = &model.Notes{Folder: filepath.Clean(dir), Changelog: strings.TrimSpace(f.Get("changelog"))}
			given := f.Get("private")
			if !f.Has("private") { // what the form would have shown; empty is none
				given = strings.Join(privateNow(e.cfg.Settings.Config(), name), "\n")
			}
			for _, l := range strings.Split(given, "\n") {
				if l = strings.Trim(strings.TrimSpace(l), "/"); l != "" {
					n.Private = append(n.Private, l)
				}
			}
			if n.Changelog != "" && private(n.Changelog, n.Private) {
				return "", errors.New("the changelog is in a private folder")
			}
			o, err := memory.OpenNotes(memory.NoteScope{Root: n.Folder, Include: []string{"."}, Exclude: n.Private, Changelog: n.Changelog})
			if err != nil {
				return "", err
			}
			o.Close()
		}
		return "/people", s.change(r, nil, func(c *model.Config) error {
			i := slices.IndexFunc(c.People, func(p model.Person) bool { return p.Name == name })
			if i < 0 {
				return errors.New("there is nobody by that name")
			}
			c.People = slices.Clone(c.People)
			c.People[i].Notes = n
			return nil
		}, "changed the notes folder of %s", name)
	})
}

// Adjust changes when a queued task runs, or on which tier.
func (e *Engine) Adjust(id string, a core.Adjusted) error {
	t, ok := e.Task(id)
	if !ok {
		return errors.New("unknown task")
	}
	if t.State != core.StateQueued {
		return errors.New("it has already started")
	}
	if err := e.commit(core.EvTaskAdjusted, t.Profile, id, a); err != nil {
		return err
	}
	e.wake()
	return nil
}
