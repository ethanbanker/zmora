package daemon

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func TestAreasOverlap(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"site/shop", "site/shop", true}, {"site/shop/", "/site/shop/cart.js", true}, {"site", "site/shop", true}, {"Site/Shop", "site/shop", true},
		{"site/shop", "site/shopping", false}, {"site/**", "site/a.css", true}, {"./", "anything", true}, {"a/../b", "b/c", true}, {"docs", "site", false},
	} {
		a, err := areas([]string{c.a})
		b, err2 := areas([]string{c.b})
		if err != nil || err2 != nil {
			t.Fatal(c, err, err2)
		}
		if got := overlap(a, b) != "" && overlap(b, a) != ""; got != c.want {
			t.Errorf("%s and %s: %v", c.a, c.b, got)
		}
	}
	for _, bad := range []string{"a*b", "a\nb", "x[1]"} {
		if _, err := areas([]string{bad}); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

func TestAHoldEndsWhenItsAgentGoesQuiet(t *testing.T) {
	now := time.Now()
	held := core.Work{ID: "w_a", State: core.WorkTaken, Holder: "a", Held: "Muse", Areas: []string{"site"}, Until: stamp(now.Add(time.Minute))}
	next := core.Work{ID: "w_b", State: core.WorkOpen, Areas: []string{"site/shop"}}
	all := []workKept{{Work: held}, {Work: next}}
	if free(held, now) || clash(next, all, "b", now) == nil {
		t.Error("another could take what is held")
	}
	if clash(next, all, "a", now) != nil {
		t.Error("it is in its own way")
	}
	later := now.Add(2 * time.Minute)
	if !free(held, later) || clash(next, all, "b", later) != nil {
		t.Error("it is held for ever")
	}
	// Waiting for the person is no silence.
	held.State, held.Until = core.WorkAsks, ""
	if all[0].Work = held; free(held, later) || clash(next, all, "b", later) == nil {
		t.Error("it was lost while its agent waits for an answer")
	}
	next.Project = "other"
	if clash(next, all, "b", later) != nil {
		t.Error("projects are in each other's way")
	}
}

func TestAPersonHearsOnceADayThatCreditIsLeft(t *testing.T) {
	r, _ := settings(t)
	e := &Engine{cfg: Config{Settings: r}}
	k := APIKey{ID: "a", Person: "ada", Name: "Duet", Hash: "x", Agent: &Rights{}}
	put := func(kind string, v any, ts time.Time) {
		b, _ := json.Marshal(v)
		e.shared.observe(core.Event{Type: kind, Profile: "ada", TS: stamp(ts), Payload: b})
	}
	day := time.Date(2027, 1, 4, 0, 0, 0, 0, time.Local)
	noon, six := day.Add(12*time.Hour), day.Add(18*time.Hour)
	is := func(what string, now time.Time, want bool) core.Credit {
		t.Helper()
		c, due := e.nudge(k, now)
		if due != want {
			t.Errorf("%s: %v", what, due)
		}
		return c
	}
	put(core.EvWork, core.WorkChanged{Work: core.Work{ID: "w1", State: core.WorkOpen, SizeUSD: 90}}, noon)
	is("it has none", six, false)
	put(core.EvCredit, core.Credit{Agent: "a", DayUSD: 75, Ends: stamp(day.AddDate(0, 0, 5))}, noon)
	is("too early", noon, false)
	if c := is("nothing fits", six, true); c.Unused != 75 || c.Free != 0 {
		t.Errorf("%+v", c)
	}
	put(core.EvWork, core.WorkChanged{Work: core.Work{ID: "w2", State: core.WorkOpen, SizeUSD: 10}}, noon)
	put(core.EvWork, core.WorkChanged{Agent: "a", UsedUSD: 30, Work: core.Work{ID: "w3", State: core.WorkDone}}, noon)
	c := is("one fits", six, true)
	if c.Unused != 45 || c.Free != 1 {
		t.Errorf("%+v", c)
	}
	n, ok := core.NoticeFor(core.Event{Type: core.EvCredit, Profile: "ada", Payload: json.RawMessage(`{"agent":"a","name":"Duet","unused":45,"free":1}`)}, core.Task{})
	if !ok || !strings.Contains(n.Text, "Duet can still use $45") {
		t.Errorf("%v %q", ok, n.Text)
	}
	if _, ok := core.NoticeFor(core.Event{Type: core.EvCredit, Payload: json.RawMessage(`{"agent":"a","day_usd":75}`)}, core.Task{}); ok {
		t.Error("told of what they set themselves")
	}
	at := core.Work{ID: "w2", State: core.WorkTaken, Holder: "a", Until: stamp(six.Add(time.Hour))}
	put(core.EvWork, core.WorkChanged{Agent: "a", Work: at}, noon)
	is("it works", six, false)
	is("it went quiet", six.Add(2*time.Hour), true)
	put(core.EvCredit, c, six.Add(2*time.Hour))
	is("told already", six.Add(3*time.Hour), false)
	if x := e.creditOf("a", six); x == nil || x.DayUSD != 75 {
		t.Errorf("being told changed the credit: %+v", x)
	}
	is("the next day", six.AddDate(0, 0, 1), true)
	put(core.EvWork, core.WorkChanged{Agent: "a", UsedUSD: 65, Work: core.Work{ID: "w4", State: core.WorkDone}}, six.AddDate(0, 0, 1))
	is("nearly used up", six.AddDate(0, 0, 1), false)
	is("it ended", six.AddDate(0, 0, 9), false)
	k.Hash = ""
	is("not connected", six.AddDate(0, 0, 2), false)
	if n := note(1, core.EvCredit, "", stamp(time.Now().AddDate(0, 0, -1))); !e.settled(n) {
		t.Error("yesterday's credit is told today")
	}
}
