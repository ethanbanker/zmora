// Package examples holds briefs, a tools file and a schedule to copy from. This
// test reads each the way the program does, so an example that would be refused
// fails here first.
package examples

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/cron"
	"zmora/internal/skill"
)

// brief reads a file as task create and the daemon do.
func brief(t *testing.T, file string) core.Spec {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(b) {
		t.Fatalf("%s: not valid JSON", file)
	}
	sp, bad := core.ParseBrief(b)
	if len(bad) > 0 {
		t.Fatalf("%s: %s", file, strings.Join(bad, "; "))
	}
	return core.Normalize(sp)
}

func TestBriefsAreAccepted(t *testing.T) {
	top, _ := filepath.Glob("briefs/*.json")
	delegated, _ := filepath.Glob("delegated/*.json")
	var all []core.Spec
	for _, f := range top {
		sp := brief(t, f)
		if bad := core.Validate(sp, true); len(bad) > 0 {
			t.Errorf("%s: %s", f, strings.Join(bad, "; "))
		}
		all = append(all, sp)
	}
	// These are what an orchestrator hands to delegate. A person cannot start them.
	for _, f := range delegated {
		sp := brief(t, f)
		if bad := core.Validate(sp, false); len(bad) > 0 {
			t.Errorf("%s: %s", f, strings.Join(bad, "; "))
		}
		if bad := core.Validate(sp, true); !slices.Contains(bad, "attempts: is for work that is delegated") {
			t.Errorf("%s: a person could start it: %v", f, bad)
		}
		all = append(all, sp)
	}
	if len(all) < 6 {
		t.Fatalf("%d briefs; the guide promises at least six", len(all))
	}
	// The guide points at an example of each of these.
	want := map[string]func(core.Spec) bool{
		"a read-only question":        func(sp core.Spec) bool { return sp.Output == core.ReadOnly },
		"a file checked by a command": func(sp core.Spec) bool { return sp.Output != core.ReadOnly && core.VerifyCommand(sp) != "" },
		"reading the web":             func(sp core.Spec) bool { return slices.Contains(sp.Capabilities, "web-read") },
		"an orchestrator":             func(sp core.Spec) bool { return sp.Tier == core.TierOrchestrator },
		"several attempts":            func(sp core.Spec) bool { return sp.Attempts > 1 },
		"something that needs a yes":  func(sp core.Spec) bool { return slices.Contains(sp.Capabilities, core.ClassExternalWrite) },
	}
	for what, is := range want {
		if !slices.ContainsFunc(all, is) {
			t.Errorf("no example of %s", what)
		}
	}
}

func TestToolsFileIsAccepted(t *testing.T) {
	b, err := os.ReadFile("tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var tools []core.Tool // as zmora hand --tools reads it
	if err := json.Unmarshal(b, &tools); err != nil {
		t.Fatal(err)
	}
	if err := core.CheckTools(tools); err != nil {
		t.Fatal(err)
	}
	for _, x := range tools {
		if !filepath.IsAbs(x.Command[0]) { // the hand refuses anything else
			t.Errorf("%s: %s is not an absolute path", x.Name, x.Command[0])
		}
	}
}

func TestSkillsAreAccepted(t *testing.T) {
	paths, _ := filepath.Glob("skills/*.md")
	if len(paths) == 0 {
		t.Fatal("no example skills")
	}
	var files []skill.File
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, skill.File{Path: p, Text: string(b)})
	}
	lib := skill.NewLibrary()
	evs, bad := lib.Sync(skill.Shared, files) // as the skills folder is read
	if len(bad) > 0 {
		t.Fatalf("%+v", bad)
	}
	for _, ev := range evs {
		if err := lib.Apply(ev); err != nil {
			t.Fatal(err)
		}
	}
	// Each goes with a worker brief that grants the defaults.
	for _, f := range files {
		s, _ := skill.Parse(f.Text)
		cur, ok := lib.Current("someone", s.Name)
		if !ok {
			t.Fatalf("%s is not in use", s.Name)
		}
		sp := core.Normalize(core.Spec{Goal: "g", Brief: "b", Tier: core.TierOrchestrator, Scope: []string{"."}, Output: core.ReadOnly, Verification: "by eye", Skills: []string{s.Name}})
		b := skill.Brief{Profile: "someone", Spec: sp, Evidence: lib.EvidenceFor("someone", []string{cur.Ref()})}
		if why := lib.Check(b, []string{cur.Ref()}); len(why) > 0 {
			t.Errorf("%s: %s", f.Path, strings.Join(why, "; "))
		}
	}
}

func TestScheduleIsAccepted(t *testing.T) {
	b, err := os.ReadFile("schedule.json")
	if err != nil {
		t.Fatal(err)
	}
	var s core.Schedule // as zmora schedule FILE reads it
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if _, err := cron.Parse(s.Cron, s.Zone); err != nil {
		t.Fatal(err)
	}
	if !s.Enabled || s.Kind != core.RunsTask {
		t.Fatalf("enabled %v, kind %q", s.Enabled, s.Kind)
	}
	sp, bad := core.ParseBrief(s.Brief)
	sp.Lifetime = core.Board // what the daemon does with a scheduled brief
	if bad = append(bad, core.Validate(core.Normalize(sp), true)...); len(bad) > 0 {
		t.Fatal(strings.Join(bad, "; "))
	}
}
