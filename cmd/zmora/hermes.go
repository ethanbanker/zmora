package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/cron"
	"zmora/internal/daemon"
	"zmora/internal/model"
	"zmora/internal/name"
	"zmora/internal/skill"
)

// Bringing over what another agent harness, Hermes, keeps in its folder. Only
// three things are opened: SOUL.md, the skills, and cron/jobs.json. Everything
// else is looked at by name, so a key or a sign-in is never read, let alone
// copied or printed. The shapes are as Hermes documents them; fields this does
// not know are passed over.

const (
	soulFile = "SOUL.md"
	jobsFile = "cron/jobs.json"
)

// notCarried names what such a folder may have that does not come along, and why.
var notCarried = []struct{ name, why string }{
	{".env", "keys are never read or copied: add your providers again on the Providers page"},
	{"auth.json", "sign-ins are never read or copied: sign in again on the Providers page"},
	{"config.yaml", "its settings, such as which models it uses, are not read, as they can hold keys: set up providers and their order here"},
	{"memories", "its memory notes: memory here is made from finished tasks; copy what matters into a note of yours"},
	{"sessions", "past conversations"},
	{"state.db", "past conversations"},
	{"logs", "its logs"},
	{"hooks", "hooks run programs: give programs of yours to tasks through a tools file"},
	{"plugins", "plugins run programs: give programs of yours to tasks through a tools file"},
	{"cron/output", "what its scheduled jobs answered before"},
	{"profiles", "it has profiles of its own: bring each over by itself, with the profile's folder as DIR"},
}

// openRegular reads a file of the folder, but only a plain file, never through a
// link: a link could lead to a key.
func openRegular(root *os.Root, p string, limit int64) ([]byte, error) {
	fi, err := root.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a plain file, so it is not read", p)
	}
	if fi.Size() > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", p, limit)
	}
	f, err := root.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit+1))
}

type hermesJob struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Prompt   string          `json:"prompt"`
	Schedule json.RawMessage `json:"schedule"`
	Deliver  json.RawMessage `json:"deliver"`
	Skills   []string        `json:"skills"`
	Skill    string          `json:"skill"`
	Model    json.RawMessage `json:"model"`
}

// readJobs takes the list of jobs as it is or under "jobs".
func readJobs(b []byte) ([]hermesJob, error) {
	var jobs []hermesJob
	if err := json.Unmarshal(b, &jobs); err == nil {
		return jobs, nil
	}
	var wrapped struct{ Jobs []hermesJob }
	if err := json.Unmarshal(b, &wrapped); err != nil {
		return nil, fmt.Errorf("%s cannot be read: %w", jobsFile, err)
	}
	return wrapped.Jobs, nil
}

var everyRE = regexp.MustCompile(`^(?:every\s+)?(\d+)\s*(m|min|mins|minutes?|h|hours?|d|days?)$`)

// cronOf turns a job's schedule into a cron line here, or says why it cannot.
func cronOf(raw json.RawMessage) (expr, note string, err error) {
	var s struct {
		Kind    string `json:"kind"`
		Expr    string `json:"expr"`
		Cron    string `json:"cron"`
		Minutes int    `json:"minutes"`
		RunAt   string `json:"run_at"`
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		s.Expr = text
	} else if json.Unmarshal(raw, &s) != nil {
		return "", "", errors.New("its schedule cannot be read")
	}
	s.Expr = strings.TrimSpace(strings.ToLower(s.Expr + s.Cron))
	minutes := s.Minutes
	if m := everyRE.FindStringSubmatch(s.Expr); m != nil {
		n, _ := strconv.Atoi(m[1])
		minutes = n * map[byte]int{'m': 1, 'h': 60, 'd': 24 * 60}[m[2][0]]
	}
	switch {
	case s.Kind == "once" || s.RunAt != "" || isTime(s.Expr):
		return "", "", errors.New("it was to run only once, and schedules here repeat")
	case minutes > 0:
		expr = everyMinutes(minutes)
		if expr == "" {
			return "", "", fmt.Errorf("it runs every %d minutes, which a schedule here cannot say", minutes)
		}
		return expr, "it ran at a distance from when it was made; here it runs at fixed times: " + expr, nil
	case s.Expr != "":
		if _, err := cron.Parse(s.Expr, ""); err != nil {
			return "", "", fmt.Errorf("its schedule %q cannot be read here: %v", s.Expr, err)
		}
		return s.Expr, "", nil
	}
	return "", "", errors.New("it has no schedule")
}

func isTime(s string) bool {
	_, err := time.Parse(time.RFC3339, s)
	return err == nil || regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`).MatchString(s)
}

func everyMinutes(m int) string {
	switch {
	case m == 1:
		return "* * * * *"
	case m < 60 && 60%m == 0:
		return fmt.Sprintf("*/%d * * * *", m)
	case m%60 == 0 && m/60 < 24 && 24%(m/60) == 0:
		if m == 60 {
			return "0 * * * *"
		}
		return fmt.Sprintf("0 */%d * * *", m/60)
	case m == 24*60:
		return "0 0 * * *"
	}
	return ""
}

// carried is a job as a schedule here, with what did not come along.
type carried struct {
	from     string
	schedule core.Schedule
	notes    []string
	why      string
}

func scheduleOf(j hermesJob) carried {
	c := carried{from: cmpStr(j.Name, j.ID)}
	prompt := strings.TrimSpace(j.Prompt)
	if prompt == "" {
		c.why = "it has nothing to do: its prompt is empty"
		return c
	}
	name := strings.Join(strings.Fields(cmpStr(j.Name, prompt)), " ")
	if r := []rune(name); len(r) > 60 {
		name = strings.TrimSpace(string(r[:59])) + "…"
	}
	c.from = name
	expr, note, err := cronOf(j.Schedule)
	if err != nil {
		c.why = err.Error()
		return c
	}
	if note != "" {
		c.notes = append(c.notes, note)
	}
	var deliver string
	if json.Unmarshal(j.Deliver, &deliver) == nil && deliver != "" && deliver != "local" {
		where, _, _ := strings.Cut(deliver, ":")
		c.notes = append(c.notes, "it sent its answer to "+where+"; here the answer is on the board, and notices go where you set them")
	} else if len(j.Deliver) > 0 && string(j.Deliver) != "null" && deliver == "" {
		c.notes = append(c.notes, "where it sent its answer is not carried over; here the answer is on the board")
	}
	if skills := slices.DeleteFunc(append(slices.Clone(j.Skills), j.Skill), func(s string) bool { return s == "" }); len(skills) > 0 {
		c.notes = append(c.notes, "it used the skills "+strings.Join(skills, ", ")+"; attach them once you made them active")
	}
	if len(j.Model) > 0 && string(j.Model) != "null" {
		c.notes = append(c.notes, "its own choice of model is not carried over; the work picks one by its tier")
	}
	sp := core.Spec{Goal: name, Brief: prompt, Tier: core.TierAuto, Lifetime: core.Board, Scope: []string{"."}, Output: core.ReadOnly,
		Verification: "I will look at the result myself", Capabilities: []string{core.ClassRead, core.ClassWork}}
	brief, _ := json.Marshal(sp)
	c.schedule = core.Schedule{Name: name, Cron: expr, Kind: core.RunsTask, Brief: brief, Enabled: false}
	return c
}

func cmpStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// same is whether a schedule here is the one a job would make.
func same(a, b core.Schedule) bool {
	var x, y struct{ Goal, Brief string }
	json.Unmarshal(a.Brief, &x)
	json.Unmarshal(b.Brief, &y)
	return a.Name == b.Name && a.Cron == b.Cron && a.Zone == b.Zone && x == y
}

type hermesPlan struct {
	persona, was   string // to set, and what is set now
	personaNote    string
	skills         skillPlan
	jobs, jobsHere []carried
	jobsRefused    []carried
	others         []string
	daemonDown     error
}

func (p hermesPlan) changes() int {
	n := len(p.skills.take) + len(p.jobs)
	if p.persona != "" {
		n++
	}
	return n
}

func planHermes(data, dir, profile string) (hermesPlan, error) {
	var p hermesPlan
	if profile == "" {
		return p, errors.New("say whose it is with --profile NAME")
	}
	c, to, err := importConfig(data, profile)
	if err != nil {
		return p, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return p, err
	}
	defer root.Close()

	person, _ := c.Person(profile)
	switch b, err := openRegular(root, soulFile, 1<<20); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		p.personaNote = err.Error()
	default:
		text := strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n"))
		switch {
		case text == "":
		case len(text) > model.MaxPersona:
			p.personaNote = fmt.Sprintf("%s is %d bytes, and how you want to be worked for can be at most %d here: shorten it and paste it on the People page", soulFile, len(text), model.MaxPersona)
		case text == person.Persona:
			p.personaNote = "here already, unchanged"
		case person.Persona != "":
			p.personaNote = "how you want to be worked for is set here already, and differs; it is left as it is. To use " + soulFile + " instead, paste it on the People page"
		default:
			p.persona, p.was = text, person.Persona
		}
	}

	if fi, err := root.Lstat("skills"); err == nil && fi.IsDir() {
		found, err := skill.Bring(filepath.Join(dir, "skills"), skill.Origin{Own: profile + ", from Hermes", About: "a Hermes folder"})
		if err != nil {
			return p, err
		}
		p.skills = planSkills(found, to)
	}
	p.skills.to = filepath.Join(to, "imported")

	var here []core.Schedule
	p.daemonDown = call(data, "GET", "/people/"+url.PathEscape(profile)+"/schedules", nil, &here)
	switch b, err := openRegular(root, jobsFile, 4<<20); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		p.jobsRefused = append(p.jobsRefused, carried{from: jobsFile, why: err.Error()})
	default:
		jobs, err := readJobs(b)
		if err != nil {
			p.jobsRefused = append(p.jobsRefused, carried{from: jobsFile, why: err.Error()})
		}
		for _, j := range jobs {
			c := scheduleOf(j)
			switch {
			case c.why != "":
				p.jobsRefused = append(p.jobsRefused, c)
			case slices.ContainsFunc(here, func(s core.Schedule) bool { return same(s, c.schedule) }):
				p.jobsHere = append(p.jobsHere, c)
			default:
				p.jobs = append(p.jobs, c)
			}
		}
	}

	for _, x := range notCarried {
		if _, err := root.Lstat(x.name); err == nil {
			p.others = append(p.others, x.name+": "+x.why)
		}
	}
	return p, nil
}

func (p hermesPlan) show(w io.Writer, write bool) {
	switch {
	case p.persona != "" && write:
		fmt.Fprintf(w, "How you want to be worked for: taken from %s.\n", soulFile)
	case p.persona != "":
		fmt.Fprintf(w, "How you want to be worked for: would be taken from %s (%d characters).\n", soulFile, len(p.persona))
	case p.personaNote != "":
		fmt.Fprintf(w, "How you want to be worked for (%s): %s.\n", soulFile, p.personaNote)
	}
	p.skills.show(w, write)
	if len(p.jobs) > 0 {
		verb := "Would add"
		if write {
			verb = "Added"
		}
		fmt.Fprintf(w, "%s %s, switched off:\n", verb, plural(len(p.jobs), "schedule"))
		for _, c := range p.jobs {
			fmt.Fprintf(w, "  %s, at %s\n", c.from, c.schedule.Cron)
			for _, n := range c.notes {
				fmt.Fprintf(w, "      %s\n", n)
			}
		}
	}
	if len(p.jobsHere) > 0 {
		fmt.Fprintf(w, "Here already, unchanged: %s\n", plural(len(p.jobsHere), "schedule"))
	}
	if len(p.jobsRefused) > 0 {
		fmt.Fprintf(w, "Scheduled jobs not carried over: %d\n", len(p.jobsRefused))
		for _, c := range p.jobsRefused {
			fmt.Fprintf(w, "  %s: %s\n", c.from, c.why)
		}
	}
	if len(p.others) > 0 {
		fmt.Fprintln(w, "Not carried over:")
		for _, o := range p.others {
			fmt.Fprintf(w, "  %s\n", o)
		}
	}
	if p.daemonDown != nil && len(p.jobs) > 0 {
		fmt.Fprintf(w, "%s is not running, so it cannot tell which schedules are here already.\n", name.App)
	}
}

func (p hermesPlan) write(data, profile string) error {
	if (p.persona != "" || len(p.jobs) > 0) && p.daemonDown != nil {
		return fmt.Errorf("start %s first: how you want to be worked for and schedules are kept by it (%v)", name.Command, p.daemonDown)
	}
	if err := p.skills.write(); err != nil {
		return err
	}
	if p.persona != "" {
		if err := call(data, "POST", "/people/"+url.PathEscape(profile)+"/persona", daemon.Persona{Text: p.persona, Was: p.was}, nil); err != nil {
			return err
		}
	}
	for _, c := range p.jobs {
		in := struct {
			Profile  string
			Schedule core.Schedule
		}{profile, c.schedule}
		if err := call(data, "POST", "/schedules", in, &struct{ ID string }{}); err != nil {
			return fmt.Errorf("schedule %s: %w", c.from, err)
		}
	}
	return nil
}

const hermesHelp = `The schedules are switched off. Look at each on the Schedules page and switch
it on there when it is right.
` + draftsHelp

func importHermes(w io.Writer, data, dir, profile string, write bool) error {
	p, err := planHermes(data, dir, profile)
	if err != nil {
		return err
	}
	return settle(w, write, p.changes(), p.show, func() error { return p.write(data, profile) }, hermesHelp)
}
