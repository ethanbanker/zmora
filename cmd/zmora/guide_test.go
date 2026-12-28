package main

import (
	"os"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// CONTRIBUTING.md shows this test as the example of an acceptance test.
func TestAWriteOutsideTheScopeIsThrownAway(t *testing.T) {
	r := newRig(t)
	r.startDaemon()
	r.waitUp()
	sp := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo x > outside; echo y > ran")}, finish("ran")}})
	sp.Scope, sp.Output = []string{"ran"}, "ran"
	id, err := r.submit(sp)
	if err != nil {
		t.Fatal(err)
	}
	r.until(15*time.Second, "done", func() bool { return r.task(id).State == core.StateDone })
	if _, err := os.Stat(r.work + "/outside"); err == nil {
		t.Fatal("a write outside the scope was kept")
	}
	if b, _ := os.ReadFile(r.work + "/ran"); string(b) != "y\n" {
		t.Fatalf("ran holds %q", b)
	}
}
