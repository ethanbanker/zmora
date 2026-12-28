package core

import (
	"strings"
	"testing"
)

// A path of the machine always exists, so a claim about one would pass the check
// for files without anything having been made.
func TestAClaimedFileMustBeTheTasksOwn(t *testing.T) {
	sp := brief()
	sp.Scope, sp.Output = []string{"src"}, "src/out"
	done := func(files ...string) Action {
		return Action{Kind: ActComplete, Summary: "done", Evidence: raw(`"x"`), Artifacts: files}
	}
	for _, file := range []string{"/etc/hostname", "../other", "src/../../x", "elsewhere/a", ""} {
		task := answer(t, begin(t, sp), done(file))
		if len(task.Steps) != 1 || task.Steps[0].Refused == nil || !strings.Contains(strings.Join(lastRefusal(task), " "), "not a file of this task") {
			t.Errorf("%q was accepted as something the task made: %+v", file, Next(task))
		}
	}
	for _, files := range [][]string{nil, {"src/out"}, {"src/a", "src/b/c"}} {
		if task := answer(t, begin(t, sp), done(files...)); lastRefusal(task) != nil {
			t.Errorf("%v: %v", files, lastRefusal(task))
		}
	}
}
