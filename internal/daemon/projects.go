package daemon

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/memory"
	"zmora/internal/model"
)

// Projects: the spaces of a person. What is in one is not kept in a second place. Its
// chats, tasks, files, memory and costs are those of the tasks whose brief names it.

// intoProject makes the project's folder the whole world of a task, and tells it what
// its person says about the project. Neither can come from the brief.
func (e *Engine) intoProject(person model.Person, sp *core.Spec) []string {
	p, ok := findProject(person.Projects, sp.Project)
	if !ok {
		return []string{"project: there is no project " + sp.Project}
	}
	sp.Folder, sp.ProjectSays = path.Join(person.Folder(), p.Folder), p.Name
	if p.About != "" {
		sp.ProjectSays += ". " + p.About
	}
	return nil
}

func findProject(all []model.Project, id string) (model.Project, bool) {
	if i := slices.IndexFunc(all, func(p model.Project) bool { return p.ID == id }); i >= 0 {
		return all[i], true
	}
	return model.Project{}, false
}

// closed: nothing new starts in a closed project. What is under way there goes on.
func (e *Engine) closed(person string, sp core.Spec) []string {
	if p, ok := e.cfg.Settings.Project(person, sp.Project); ok && p.Closed != "" {
		return []string{"project: " + p.Name + " is closed. Open it again to go on there"}
	}
	return nil
}

// projectOf is where an agent was placed. It works there and nowhere else.
func (e *Engine) projectOf(k APIKey) (model.Project, bool) {
	for _, p := range e.cfg.Settings.Projects(k.Person) {
		if slices.Contains(p.Agents, k.ID) {
			return p, true
		}
	}
	return model.Project{}, false
}

// placed puts what an agent asks for where its person placed it. It cannot name another
// project, nor go on with work from a place it no longer has.
func (e *Engine) placed(k APIKey, sp *core.Spec) []string {
	at, ok := e.projectOf(k)
	switch {
	case ok && sp.Project == "" && sp.Follows == "":
		sp.Project = at.ID
	case sp.Project == at.ID, sp.Project != "" && !ok && k.Agent.all().Whole:
	case ok:
		return []string{"project: this agent works in " + at.Name + " only"}
	default:
		return []string{"project: this agent was not placed in a project"}
	}
	return nil
}

// placeOf is the name of the project an agent was placed in, or "".
func (e *Engine) placeOf(k APIKey) string {
	p, _ := e.projectOf(k)
	return p.Name
}

// ownOf is the folder an agent works in, inside its person's.
func (e *Engine) ownOf(k APIKey) string {
	if p, ok := e.projectOf(k); ok {
		return p.Folder
	}
	return k.own()
}

// The pages.

var projectPage = regexp.MustCompile(`^/projects/[a-z0-9-]{1,32}$`)

type ProjectRef struct{ ID, Name string }

type ProjectItem struct {
	model.Project
	Running, Open, Needs int
	Tasks                int // that somebody asked for, and turns of chats
	Cost                 float64
	Estimated            bool   // some usage behind Cost was estimated, not measured
	Last                 string // when something last happened
}

type ProjectForm struct{ Name, About, Folder string }

type ProjectsPage struct {
	Shell
	Items, Closed []ProjectItem
	Yours         bool // not those of somebody else, looked at by an owner
	Form          ProjectForm
	Problem       string
}

type ProjectFile struct{ Name, Href, When string }

type ProjectPage struct {
	Shell
	P                      ProjectItem
	Yours                  bool
	Say                    ChatPage // for the form that starts a chat in it
	Folder                 string   // the whole path, where it is known
	Chats                  []ChatItem
	Pending, Decide        []core.Task
	Queued, Running, Ended []Row
	Files                  []ProjectFile
	Agents, Others         []AgentItem // here, and those that could be
	Memory                 []MemoryItem
	TodayUSD, MonthUSD     float64
	TodayEstimated         bool
	MonthEstimated         bool
	Saved                  Saved
}

const (
	projectFiles  = 40
	projectMemory = 12
)

func projectRefs(all []model.Project) (out []ProjectRef) {
	for _, p := range all {
		if p.Closed == "" {
			out = append(out, ProjectRef{p.ID, p.Name})
		}
	}
	return out
}

func (s *web) projectRef(t core.Task) (r ProjectRef) {
	if p, ok := s.e.cfg.Settings.Project(t.Profile, t.Spec.Project); ok {
		r = ProjectRef{p.ID, p.Name}
	}
	return r
}

func (s *web) projectItem(who string, p model.Project) ProjectItem {
	it := ProjectItem{Project: p, Last: p.Added}
	for _, t := range s.e.Tasks() {
		if t.Profile != who || t.Spec.Project != p.ID {
			continue
		}
		it.Cost += t.Usage.CostUSD // each its own, so that nothing is counted twice
		it.Estimated = it.Estimated || t.Usage.Estimated
		it.Last = max(it.Last, t.UpdatedAt)
		if t.State == core.StateWaiting || s.e.needsPerson(t) {
			it.Needs++
		} else if !t.Terminal() && t.Spec.ParentID == "" {
			it.Open++
			if t.State == core.StateRunning {
				it.Running++
			}
		}
		if t.Spec.ParentID == "" {
			it.Tasks++
		}
	}
	return it
}

func (s *web) projects(sc scope) ProjectsPage {
	p := ProjectsPage{Shell: s.shell(sc, "Projects"), Yours: sc.who() == sc.me.Name}
	for _, x := range s.e.cfg.Settings.Projects(sc.who()) {
		if it := s.projectItem(sc.who(), x); x.Closed == "" {
			p.Items = append(p.Items, it)
		} else {
			p.Closed = append(p.Closed, it)
		}
	}
	newest := func(a, b ProjectItem) int { return cmp.Compare(b.Last, a.Last) }
	slices.SortStableFunc(p.Items, newest)
	slices.SortStableFunc(p.Closed, newest)
	return p
}

func (s *web) project(sc scope, id string) (ProjectPage, bool) {
	who := sc.who()
	x, ok := s.e.cfg.Settings.Project(who, id)
	if !ok {
		return ProjectPage{}, false
	}
	p := ProjectPage{Shell: s.shell(sc, x.Name), P: s.projectItem(who, x), Yours: who == sc.me.Name}
	p.Say = ChatPage{Shell: p.Shell, In: ProjectRef{x.ID, x.Name}, May: allMay, Accounts: s.accountNames(sc.me.Name)}
	for _, h := range s.e.handViews(sc.me) {
		if person, _ := s.e.cfg.Settings.Config().Person(who); h.First {
			p.Folder = path.Join(h.Dir, person.Folder(), x.Folder)
		}
	}
	by, in := map[string]core.Task{}, map[string]bool{}
	var here, work []core.Task
	all := s.e.Tasks()
	for _, t := range all {
		by[t.ID] = t
	}
	day, month := today(), time.Now().Format("2006-01")
	seen := map[string]bool{}
	for _, t := range all {
		if t.Profile != who || t.Spec.Project != id {
			continue
		}
		in[t.ID], here = true, append(here, t)
		when := at(t.UpdatedAt).Local().Format("2006-01-02")
		if when == day {
			p.TodayUSD += t.Usage.CostUSD
			p.TodayEstimated = p.TodayEstimated || t.Usage.Estimated
		}
		if strings.HasPrefix(when, month) {
			p.MonthUSD += t.Usage.CostUSD
			p.MonthEstimated = p.MonthEstimated || t.Usage.Estimated
		}
		if t.State == core.StateWaiting {
			p.Pending = append(p.Pending, t)
		} else if s.e.needsPerson(t) {
			p.Decide = append(p.Decide, t)
		}
		top := t
		for range len(all) {
			up, ok := by[top.Spec.ParentID]
			if !ok {
				break
			}
			top = up
		}
		if !top.Spec.Chat {
			work = append(work, t)
		}
	}
	p.Chats, _, _, _ = s.chats(who, here, by) // hidden/archived stay off here too
	for i := range p.Chats {
		p.Chats[i].In = ProjectRef{} // it would say the same beside each
	}
	p.Queued, p.Running, p.Ended = rows(work)
	for _, list := range [][]Row{p.Queued, p.Running} {
		for i := range list {
			if list[i].T.Spec.External && !list[i].T.Terminal() {
				list[i].Reason = liveStatus(list[i].T, s.e.liveFactsOf(list[i].T, all, p.Shell.Halted != nil))
			}
		}
	}
	p.Ended = p.Ended[:min(len(p.Ended), 100)]
	slices.SortStableFunc(here, func(a, b core.Task) int { return cmp.Compare(b.UpdatedAt, a.UpdatedAt) })
	for _, t := range here {
		if t.Result == nil {
			continue
		}
		for i, f := range t.Result.Artifacts {
			if c := path.Clean(f); !seen[c] && len(p.Files) < projectFiles {
				seen[c] = true
				p.Files = append(p.Files, ProjectFile{Name: f, Href: fmt.Sprintf("/tasks/%s/files/%d", t.ID, i), When: t.UpdatedAt})
			}
		}
	}
	for _, k := range s.keys.list(func(k APIKey) bool { return k.Agent != nil && k.Person == who }) {
		if it := s.agentItem(sc.me.Name, k); slices.Contains(x.Agents, k.ID) {
			p.Agents = append(p.Agents, it)
		} else {
			p.Others = append(p.Others, it)
		}
	}
	err := s.e.memory.Read(func(st *memory.State) error {
		for _, r := range st.List(memory.Grant{Profile: who}) {
			if in[r.Task] && r.Superseded == "" && len(p.Memory) < projectMemory {
				p.Memory = append(p.Memory, MemoryItem{ID: r.ID, Profile: r.Profile, Kind: r.Kind, Text: r.Text, TaskID: r.Task, TS: r.TS, Confidence: r.Confidence})
			}
		}
		return nil
	})
	if err == nil {
		p.Saved, err = s.e.saved(func(t core.Task) bool { return in[t.ID] })
	}
	if err != nil {
		p.Error = err.Error()
	}
	return p, true
}

// project makes a new one of what was filled in. Its id and folder come from its name.
func (f ProjectForm) project(all []model.Project) model.Project {
	p := model.Project{Name: strings.Join(strings.Fields(f.Name), " "), About: strings.TrimSpace(f.About), Added: stamp(time.Now())}
	base := strings.Trim(slug(p.Name)[:min(len(slug(p.Name)), 28)], "-")
	base = cmp.Or(base, "project")
	p.ID = base
	for n := 2; ; n++ {
		if _, taken := findProject(all, p.ID); !taken {
			break
		}
		p.ID = fmt.Sprintf("%s-%d", base, n)
	}
	p.Folder = "projects/" + p.ID
	if d := strings.TrimSpace(f.Folder); d != "" {
		p.Folder = path.Clean(strings.TrimSuffix(d, "/"))
	}
	return p
}

func (s *web) projectRoutes() {
	set := s.e.cfg.Settings
	s.get("/projects", func(r *http.Request, sc scope) any { return s.projects(sc) })
	s.mux.HandleFunc("GET /projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.project(s.scope(r), r.PathValue("id"))
		if !ok {
			s.message(w, r, 404, "Not found", "There is no such project.")
			return
		}
		put(w, 200, p)
	})
	s.mux.HandleFunc("POST /projects", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		me := viewer(r).Name
		if me == "" {
			s.message(w, r, 409, "Not done", "Finish setting up first.")
			return
		}
		f := ProjectForm{Name: r.PostForm.Get("name"), About: r.PostForm.Get("about"), Folder: r.PostForm.Get("folder")}
		x := f.project(set.Projects(me))
		err := noKeys(x.Name, x.About, x.Folder)
		if err == nil {
			err = set.AddProject(me, x)
		}
		if err == nil {
			err = s.e.noteChange(me, "made the project %s, in the folder %s", x.Name, x.Folder)
		}
		if err != nil {
			p := s.projects(s.scope(r))
			p.Form, p.Problem = f, err.Error()
			put(w, 409, p)
			return
		}
		http.Redirect(w, r, "/projects/"+x.ID, http.StatusSeeOther)
	})
	// on runs do for a project of whoever is asking, and notes what it says was done.
	on := func(path string, do func(r *http.Request, me string, x model.Project) (string, error)) {
		s.post("/projects/{id}"+path, func(r *http.Request) (string, error) {
			me := viewer(r).Name
			x, ok := set.Project(me, r.PathValue("id"))
			if !ok {
				return "", errors.New("there is no such project")
			}
			did, err := do(r, me, x)
			if errors.Is(err, errSure) {
				return "/sure?to=/projects/" + x.ID, nil
			}
			if err != nil {
				return "", err
			}
			return "/projects/" + x.ID, s.e.noteChange(me, "%s", did)
		})
	}
	on("", func(r *http.Request, me string, x model.Project) (string, error) {
		name, about := strings.Join(strings.Fields(r.PostForm.Get("name")), " "), strings.TrimSpace(r.PostForm.Get("about"))
		if err := noKeys(name, about); err != nil {
			return "", err
		}
		return "changed what is said about the project " + name, set.ChangeProject(me, x.ID, func(p *model.Project) { p.Name, p.About = name, about })
	})
	on("/close", func(r *http.Request, me string, x model.Project) (string, error) {
		return "closed the project " + x.Name, set.ChangeProject(me, x.ID, func(p *model.Project) { p.Closed = stamp(time.Now()) })
	})
	on("/open", func(r *http.Request, me string, x model.Project) (string, error) {
		return "opened the project " + x.Name + " again", set.ChangeProject(me, x.ID, func(p *model.Project) { p.Closed = "" })
	})
	on("/agents", func(r *http.Request, me string, x model.Project) (string, error) {
		id := r.PostForm.Get("agent")
		ks := s.keys.list(func(k APIKey) bool { return k.ID == id && k.Agent != nil && k.Person == me })
		if len(ks) == 0 {
			return "", errors.New("there is no such agent")
		}
		if r.PostForm.Get("out") != "" {
			if !slices.Contains(x.Agents, id) {
				return "", errors.New("this agent is not in this project")
			}
			return "took the agent " + ks[0].Name + " out of the project " + x.Name, set.PlaceAgent(me, id, "")
		}
		if err := s.sure(r); err != nil { // it can reach these files from now on
			return "", err
		}
		return "placed the agent " + ks[0].Name + " in the project " + x.Name, set.PlaceAgent(me, id, x.ID)
	})
}
