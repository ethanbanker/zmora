package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"zmora/internal/daemon"
	"zmora/internal/model"
	"zmora/internal/name"
	"zmora/internal/skill"
)

// Importing what people bring from elsewhere. Nothing is written without
// --write, and what is written is never in use by itself.

// importConfig reads the settings without making anything, as only --write may.
func importConfig(data, profile string) (model.Config, string, error) {
	c, err := model.Load(filepath.Join(data, "config.json"))
	if err != nil {
		return c, "", err
	}
	dir := cmp.Or(c.SkillsDir, filepath.Join(data, "skills"))
	if profile == "" {
		return c, dir, nil
	}
	if _, ok := c.Person(profile); !ok {
		return c, "", fmt.Errorf("there is nobody called %s here", profile)
	}
	return c, filepath.Join(dir, daemon.PeopleSkills, profile), nil
}

// skillPlan is what an import does with skills.
type skillPlan struct {
	take, same []skill.Brought // to write, and there already
	refused    []skill.Brought
	to         string
}

func planSkills(found []skill.Brought, to string) skillPlan {
	p := skillPlan{to: filepath.Join(to, "imported")}
	for _, b := range found {
		if b.Why != "" {
			p.refused = append(p.refused, b)
			continue
		}
		switch now, err := os.ReadFile(p.file(b)); {
		case err == nil && string(now) == b.Text:
			p.same = append(p.same, b)
		case err == nil:
			b.Why = "a different " + p.file(b) + " is there already, and is left as it is"
			p.refused = append(p.refused, b)
		case errors.Is(err, os.ErrNotExist):
			p.take = append(p.take, b)
		default:
			b.Why = err.Error()
			p.refused = append(p.refused, b)
		}
	}
	return p
}

func (p skillPlan) file(b skill.Brought) string { return filepath.Join(p.to, b.Name+".md") }

func (p skillPlan) show(w io.Writer, write bool) {
	if len(p.take) > 0 {
		verb := "Would bring in"
		if write {
			verb = "Brought in"
		}
		fmt.Fprintf(w, "%s %s, as drafts:\n", verb, plural(len(p.take), "skill"))
		for _, b := range p.take {
			fmt.Fprintf(w, "  %s, from %s, to %s\n", b.Name, b.Path, p.file(b))
			for _, n := range b.Notes {
				fmt.Fprintf(w, "      %s\n", n)
			}
		}
	}
	if len(p.same) > 0 {
		fmt.Fprintf(w, "Here already, unchanged: %s\n", plural(len(p.same), "skill"))
		for _, b := range p.same {
			fmt.Fprintf(w, "  %s\n", b.Name)
		}
	}
	if len(p.refused) > 0 {
		fmt.Fprintf(w, "Not brought in: %s\n", plural(len(p.refused), "file"))
		for _, b := range p.refused {
			fmt.Fprintf(w, "  %s: %s\n", b.Path, b.Why)
		}
	}
}

// write makes the files. One that is there already is never replaced.
func (p skillPlan) write() error {
	if len(p.take) == 0 {
		return nil
	}
	if err := os.MkdirAll(p.to, 0o700); err != nil {
		return err
	}
	for _, b := range p.take {
		f, err := os.OpenFile(p.file(b), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = io.WriteString(f, b.Text)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}

const draftsHelp = `Imported skills are drafts, and no task gets a draft. To use one, read it,
change "status: draft" to "status: active" and raise its version, such as to
1.0.1. Skills are read when ` + name.Command + ` starts, or on the Skills page with
Read the folder again.
`

func importSkills(w io.Writer, data, dir string, up skill.Upstream, noticeFile, profile string, write bool) error {
	if up.Source == "" || up.Licence == "" {
		return errors.New("say where the skills come from with --source URL, and under which licence with --licence NAME, such as MIT")
	}
	if noticeFile != "" {
		b, err := os.ReadFile(noticeFile)
		if err != nil {
			return err
		}
		up.Notice = strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n"))
	}
	_, to, err := importConfig(data, profile)
	if err != nil {
		return err
	}
	found, err := skill.Bring(dir, skill.Origin{Up: up})
	if err != nil {
		return err
	}
	p := planSkills(found, to)
	return settle(w, write, len(p.take), p.show, p.write, draftsHelp)
}

// settle writes and then says what was done, or says what would be.
func settle(w io.Writer, write bool, changes int, show func(io.Writer, bool), do func() error, after string) error {
	write = write && changes > 0
	if write {
		if err := do(); err != nil {
			return err
		}
	}
	show(w, write)
	switch {
	case changes == 0:
		fmt.Fprintln(w, "Nothing to change: all that can be brought in is here already.")
	case !write:
		fmt.Fprintln(w, "Nothing was written. To do the above, run this again with --write.")
	default:
		fmt.Fprint(w, after)
	}
	return nil
}
