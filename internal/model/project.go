package model

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"zmora/internal/core"
)

// Project is a space of one person: a folder, what every task in it is told, and the
// agents that work there. Its chats, tasks and costs are those whose brief names it.
type Project struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	About string `json:"about,omitempty"` // what every task in it is told, in the person's words
	// Folder is inside the person's own and all that a task of this project sees. It
	// stays as it is, because tasks that ended still point there.
	Folder string   `json:"folder"`
	Agents []string `json:"agents,omitempty"` // ids of the keys of agents that work here and nowhere else
	Added  string   `json:"added"`
	Closed string   `json:"closed,omitempty"` // nothing new starts in it since then
}

const (
	MostProjects = 100
	MaxAbout     = 4000 // characters; every step of every task in it reads them
	maxProject   = 60
)

var projectID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func (p Project) check() error {
	if !projectID.MatchString(p.ID) {
		return fmt.Errorf("project %q: give it a name with at least one plain letter or digit", p.Name)
	}
	if n := utf8.RuneCountInString(p.Name); n < 1 || n > maxProject || strings.ContainsFunc(p.Name, unicode.IsControl) {
		return fmt.Errorf("project %s: a name has 1 to %d characters, on one line", p.ID, maxProject)
	}
	if utf8.RuneCountInString(p.About) > MaxAbout {
		return fmt.Errorf("project %s: at most %d characters about it", p.ID, MaxAbout)
	}
	f := p.Folder
	if f == "" || f == "." || len(f) > 200 || !filepath.IsLocal(f) || path.Clean(f) != f || strings.Contains(f, "\\") || strings.ContainsFunc(f, unicode.IsControl) {
		return fmt.Errorf("project %s: its folder is a path inside the work folder, such as garden/shop", p.ID)
	}
	if top, _, _ := strings.Cut(f, "/"); slices.Contains([]string{"people", "agents", ".git"}, strings.ToLower(top)) {
		return fmt.Errorf("project %s: the folder %s is kept for something else", p.ID, top)
	}
	return nil
}

// checkProjects: no two share a name or files, and an agent is in one at most.
func checkProjects(all []Project) error {
	agents := map[string]bool{}
	for i, p := range all {
		if err := p.check(); err != nil {
			return err
		}
		for _, q := range all[:i] {
			if q.ID == p.ID || strings.EqualFold(q.Name, p.Name) {
				return fmt.Errorf("there is a project called %s already", q.Name)
			}
			if core.Overlap(q.Folder, p.Folder) {
				return fmt.Errorf("the folder %s belongs to the project %s; two projects cannot share files", p.Folder, q.Name)
			}
		}
		for _, a := range p.Agents {
			if agents[a] {
				return errors.New("an agent can be in one project only")
			}
			agents[a] = true
		}
	}
	if len(all) > MostProjects {
		return fmt.Errorf("%d projects are the most one person can have", MostProjects)
	}
	return nil
}

// Projects are those of one person, in the order they were made.
func (r *Router) Projects(person string) []Project {
	p, _ := r.Config().Person(person)
	return p.Projects
}

func (r *Router) Project(person, id string) (Project, bool) {
	all := r.Projects(person)
	if i := slices.IndexFunc(all, func(p Project) bool { return p.ID == id }); i >= 0 {
		return all[i], true
	}
	return Project{}, false
}

// changeProjects runs do on a copy, so that nobody sees it half done.
func (r *Router) changeProjects(person string, do func([]Project) ([]Project, error)) error {
	return r.Update(func(cfg *Config) error {
		i := slices.IndexFunc(cfg.People, func(p Person) bool { return p.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		all := slices.Clone(cfg.People[i].Projects)
		for j := range all {
			all[j].Agents = slices.Clone(all[j].Agents)
		}
		all, err := do(all)
		if err == nil {
			err = checkProjects(all)
		}
		if err != nil {
			return err
		}
		cfg.People = slices.Clone(cfg.People)
		cfg.People[i].Projects = all
		return nil
	}, nil)
}

func (r *Router) AddProject(person string, p Project) error {
	return r.changeProjects(person, func(all []Project) ([]Project, error) { return append(all, p), nil })
}

// ChangeProject changes what a person may change: never the id or the folder.
func (r *Router) ChangeProject(person, id string, do func(*Project)) error {
	return r.changeProjects(person, func(all []Project) ([]Project, error) {
		i := slices.IndexFunc(all, func(p Project) bool { return p.ID == id })
		if i < 0 {
			return nil, errors.New("there is no such project")
		}
		was := all[i]
		do(&all[i])
		all[i].ID, all[i].Folder, all[i].Added = was.ID, was.Folder, was.Added
		return all, nil
	})
}

// PlaceAgent puts an agent into a project, out of any other. With "" it is in none.
func (r *Router) PlaceAgent(person, agent, id string) error {
	return r.changeProjects(person, func(all []Project) ([]Project, error) {
		found := id == ""
		for i := range all {
			all[i].Agents = slices.DeleteFunc(all[i].Agents, func(a string) bool { return a == agent })
			if all[i].ID == id {
				if all[i].Closed != "" {
					return nil, errors.New("this project is closed")
				}
				found, all[i].Agents = true, append(all[i].Agents, agent)
			}
		}
		if !found {
			return nil, errors.New("there is no such project")
		}
		return all, nil
	})
}
