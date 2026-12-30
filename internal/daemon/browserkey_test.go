package daemon

import (
	"testing"

	"zmora/internal/core"
)

func TestBrowserKeyIsPerPerson(t *testing.T) {
	e := &Engine{}
	a := core.Task{ID: "t1", Profile: "ethan"}
	a.Spec.Hand = "h1"
	b := core.Task{ID: "t2", Profile: "ethan"}
	b.Spec.Hand = "h1"
	c := core.Task{ID: "t3", Profile: "elisjah"}
	c.Spec.Hand = "h1"
	d := core.Task{ID: "t4", Profile: "ethan"}
	d.Spec.Hand, d.Spec.ByKey = "h1", "duet"
	if e.browserKey(a) != e.browserKey(b) {
		t.Error("same person, different tasks: sign-ins must persist")
	}
	if e.browserKey(a) == e.browserKey(c) || e.browserKey(a) == e.browserKey(d) {
		t.Error("another person or seat must never share a browser profile")
	}
}
