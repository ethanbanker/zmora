package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/store"
)

// known are the facts in the cases of the memory test: what stands in a record, and
// the value. About every other record there is nothing to note.
var known = map[string]string{
	"Ines decided that invoices go out on the 3rd of each month.":                             "3rd",
	"The remote side closes the connection after 90 seconds without data.":                    "90 seconds",
	"Leo said it must be Firefox, because the ticket reader has no driver for anything else.": "Firefox",
	"It runs with 2 workers.":                                                  "2 workers",
	"Port 8022 is open to everyone.":                                           "8022",
	"It reads PDF and TIFF files.":                                             "PDF and TIFF",
	"The calendar is on host heron.":                                           "heron",
	"Raised the memory limit of the queue to 4096 MB.":                         "4096 MB",
	"It now keeps jobs for 48 hours.":                                          "48 hours",
	"the intake listens on 7171 since the move.":                               "7171",
	"wants it on Tuesdays, and that is how it stays.":                          "Tuesdays",
	"the disk is full at 02:10 each time":                                      "the disk is full",
	"Now it is Mara.":                                                          "Mara",
	"Measured, the connection closes after 75.":                                "75",
	"The office moves to Quay Street 9 on 1 March.":                            "Quay Street 9 on 1 March",
	"It opens by itself at 7:00, but only on weekdays.":                        "7:00",
	"The kitchen scale reads 3 grams too much.":                                "3 grams",
	"The door scanner is at 10.0.0.33. It takes updates only from host birch.": "10.0.0.33",
	"The target is 19 degrees on weekdays and 15 at weekends.":                 "19 degrees",
	"It takes 25 MB per mail and 90 mails an hour from one sender.":            "25 MB",
	"On the server the token limit is now 4096.":                               "4096",
	"For now games have to be started with gpu=1.":                             "gpu=1",
	"the archive is on disk 3, not on disk 2.":                                 "disk 3",
	"He turned it off on purpose, because answers took minutes.":               "off",
	"The folder 2025 is on the new disk.":                                      "on the new disk",
	"Only Rosa and Ines.":                                                      "Rosa and Ines",
	"Battery A lasts 5 hours. Battery B is dead.":                              "5 hours",
	"The guest network is off":                                                 "off",
}

var record = regexp.MustCompile(`(?m)^\[(r\d+)\]\n(.*)$`)

// readWell answers a request to read records the way a good model would.
func readWell(body string, fibs *atomic.Int32) string {
	var req struct{ Messages []struct{ Content string } }
	json.Unmarshal([]byte(body), &req)
	ans := map[string]any{}
	for _, m := range req.Messages {
		for _, r := range record.FindAllStringSubmatch(m.Content, -1) {
			ans[r[1]] = map[string]any{"holds": "nothing"}
			if draft := "The draft keeps backups for 60 days."; strings.Contains(r[2], draft) && fibs.Add(-1) >= 0 {
				ans[r[1]] = map[string]any{"holds": "fact", "facts": []any{map[string]string{"quote": draft, "claim": "Backups are kept for 60 days.", "subject": "backups", "value": "60 days"}}}
			}
			for quote, value := range known {
				if strings.Contains(r[2], quote) {
					ans[r[1]] = map[string]any{"holds": "fact", "facts": []any{map[string]string{"quote": quote, "claim": quote, "subject": "what is known", "value": value}}}
				}
			}
		}
	}
	args := string(mustJSON(map[string]any{"summary": "read them", "evidence": ans}))
	return "data: " + string(mustJSON(map[string]any{"model": "small-model", "usage": map[string]int{"prompt_tokens": 1000, "completion_tokens": 100},
		"choices": []any{map[string]any{"finish_reason": "tool_calls", "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "function": map[string]string{"name": "complete", "arguments": args}}}}}}})) + "\n\n"
}

// A model reads for memory only after it passed three rounds in a row. One good round,
// or two, can be luck, and nothing that goes wrong with a test lets a model in.
func TestMemoryTakesThreeGoodRoundsInARow(t *testing.T) {
	r := newFresh(t)
	box := newServer(t)
	p := r.signIn()
	p.provider("Box", box.URL, false)
	var c model.Config
	b, _ := os.ReadFile(r.data + "/config.json")
	json.Unmarshal(b, &c)
	me := c.People[0].Name
	round := int32(len(model.Trials("x", core.RoleMemory, 1)))
	last := func() (x core.ModelTried) {
		evs := r.events(core.EvModelTried)
		json.Unmarshal(evs[len(evs)-1].Payload, &x)
		return x
	}
	try := func(good int32) core.ModelTried {
		t.Helper()
		box.reads.Store(good * round)
		n := len(r.events(core.EvModelTried))
		p.must("/chains/memory/try", "step", "0")
		r.until(20*time.Second, "tried", func() bool { return len(r.events(core.EvModelTried)) > n })
		return last()
	}
	see := func(what string, there bool) {
		t.Helper()
		if page := words(p.get("/providers")); strings.Contains(page, what) != there {
			t.Fatalf("%q there: %v, in: %s", what, !there, page)
		}
	}

	// It is tested as soon as it is chosen, and reads nothing before that is over.
	box.delay.Store(int64(time.Second))
	p.chain(core.TierHelpers, model.Tell, "box")
	see("is being tested for reading into memory", true)
	box.delay.Store(0)
	r.until(20*time.Second, "the first test", func() bool { return len(r.events(core.EvModelTried)) == 1 })
	see("passed 0 of 3 rounds", true)

	for good := range int32(3) {
		calls := box.calls.Load()
		x := try(good)
		if x.Fit || x.Passed != int(good) || x.Rounds != 3 || box.calls.Load()-calls != (good+1)*round {
			t.Fatalf("%d good rounds, %d calls: %+v", good, box.calls.Load()-calls, x)
		}
		see("not good enough for this", true)
	}

	// A test that breaks off changes nothing about that, not even after a restart.
	box.broken.Store(true)
	if x := try(0); x.Error == "" || x.Fit {
		t.Fatalf("%+v", x)
	}
	see("Choose another model under Providers", true)
	see("Use it anyway", true)
	mended := func() {
		t.Helper()
		box.broken.Store(false)
		p.must("/providers/box/test")
	}
	kill9(r.daemon)
	r.startReal()
	p = r.signInWith(me)
	see("Choose another model under Providers", true)
	mended()

	// One fact made up is a slip. One in every round is a habit, though each round by
	// itself would do.
	box.fibs.Store(1)
	if x := try(3); !x.Fit || x.Untrue != 1 {
		t.Fatalf("%+v", x)
	}
	box.fibs.Store(3)
	if x := try(3); x.Fit || x.Passed != 1 || x.Untrue != 2 {
		t.Fatalf("%+v", x)
	}
	box.fibs.Store(0)

	// One answer that cannot be read is asked for again.
	calls := box.calls.Load()
	box.garbled.Store(true)
	if x := try(3); !x.Fit || x.Passed != 3 || x.Untrue != 0 || box.calls.Load()-calls != 3*round+1 {
		t.Fatalf("%+v", x)
	}
	see("passed 3 of 3 rounds", true)
	see("Choose another model under Providers", false)

	// A pass from before three were needed does not count: it is tested again.
	kill9(r.daemon)
	st, err := store.Open(r.data + "/zmora.db")
	if err != nil {
		t.Fatal(err)
	}
	old := last()
	old.Passed, old.Rounds, old.Right, old.Of, old.Model = 0, 0, 24, 24, "large-model"
	if _, err := st.Append(core.Event{Type: core.EvModelTried, Profile: me, Payload: mustJSON(old)}, nil); err != nil {
		t.Fatal(err)
	}
	st.Close()
	r.startReal()
	p = r.signInWith(me)
	box.broken.Store(true) // the test that saving starts cannot be done yet
	p.must("/chains/memory", "on_fallback", "tell", "switch", "on", "provider", "box", "model", "large-model", "effort", "", "context", "", "max_tokens", "", "temperature", "", "price_in", "", "price_out", "")
	r.until(20*time.Second, "not reached", func() bool { return last().Model == "large-model" && last().Error != "" })
	see("was not tested yet for reading into memory", true)

	// The schedule says why it reads nothing, and starts the test itself.
	mended()
	box.reads.Store(3 * round)
	var out struct{ ID string }
	if err := call(r.data, "POST", "/schedules", map[string]any{"profile": me, "schedule": core.Schedule{Name: "read", Cron: "0 0 1 1 *", Kind: core.RunsMemory, Enabled: true}}, &out); err != nil {
		t.Fatal(err)
	}
	r.now(func() error { return call(r.data, "POST", "/schedules/"+out.ID+"/run", struct{}{}, nil) })
	r.until(20*time.Second, "tested", func() bool { return last().Fit && last().Model == "large-model" })
	if evs := r.events(core.EvScheduleRan); !strings.Contains(string(evs[0].Payload), "tested") {
		t.Errorf("no reason given: %s", evs[0].Payload)
	}
	// Once it passed, what waited is read at once, not when the schedule is next due.
	r.until(20*time.Second, "read after passing", func() bool { return len(r.events(core.EvScheduleRan)) >= 2 })
	if evs := r.events(core.EvScheduleRan); strings.Contains(string(evs[1].Payload), "tested") {
		t.Errorf("after passing it still waits: %s", evs[1].Payload)
	}
	see("Choose another model under Providers", false)
	see("not tested yet", false)
}
