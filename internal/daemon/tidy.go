package daemon

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"zmora/internal/core"
	"zmora/internal/store"
)

// The log keeps every step of a task for a while. Then the steps go to an archive
// and one event with the outcome, costs and noted problems takes their place.
// Order matters: the archive is on disk and has been read back before the log
// changes, so a crash at any point leaves at worst a copy too many.

const (
	archiveDir = "archive"
	tidyBatch  = 50 // tasks per transaction
	tidyEvery  = 24 * time.Hour
)

func (e *Engine) archivePath(file string) string {
	return filepath.Join(e.cfg.DataDir, archiveDir, filepath.Base(file))
}

func pack(evs []core.Event) ([]byte, error) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	enc := json.NewEncoder(z)
	for _, ev := range evs {
		if err := enc.Encode(ev); err != nil {
			return nil, err
		}
	}
	err := z.Close()
	return b.Bytes(), err
}

// pressed moves the full output of a command into the archive folder.
func (e *Engine) pressed(call, path string) error {
	in, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	defer in.Close()
	to := filepath.Join(e.cfg.DataDir, archiveDir, "outputs", filepath.Base(call)+".gz")
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(to+".part", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	z := gzip.NewWriter(out)
	_, err = io.Copy(z, in)
	if err = errors.Join(err, z.Close(), out.Sync(), out.Close()); err != nil {
		os.Remove(to + ".part")
		return err
	}
	if err := os.Rename(to+".part", to); err != nil {
		return err
	}
	return os.Remove(path)
}

// unarchive reads one packed part of an archive.
func (e *Engine) unarchive(a core.Archive) ([]core.Event, error) {
	f, err := os.Open(e.archivePath(a.File))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(io.NewSectionReader(f, a.Offset, a.Size))
	if err != nil {
		return nil, err
	}
	out := []core.Event{}
	dec := json.NewDecoder(bufio.NewReader(z))
	for {
		var ev core.Event
		if err := dec.Decode(&ev); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	if len(out) != a.Events {
		return nil, fmt.Errorf("the archive %s has %d of %d events", a.File, len(out), a.Events)
	}
	return out, nil
}

// EventsOf returns a task's own events, from the archive if they were moved.
func (e *Engine) EventsOf(t core.Task) ([]core.Event, error) {
	evs, err := e.store.Events(t.ID, 0, 0)
	if err != nil || t.Archive == nil {
		return evs, err
	}
	old, err := e.unarchive(*t.Archive)
	if err != nil {
		return evs, fmt.Errorf("the steps of this task were archived and cannot be read: %w", err)
	}
	return old, nil
}

// old returns the tasks that ended before a time, with everything they delegated
// or were part of, and that nobody still has to be told about.
func (e *Engine) old(before string) (out []core.Task) {
	ts := e.Tasks()
	keep := map[string]bool{} // root
	by := map[string]core.Task{}
	for _, t := range ts {
		by[t.ID] = t
	}
	root := func(t core.Task) string {
		for range ts {
			up, ok := by[t.Spec.ParentID]
			if !ok {
				break
			}
			t = up
		}
		return t.ID
	}
	untold := map[string]bool{}
	for _, n := range e.Notices() {
		if !n.Done && n.TaskID != "" {
			untold[n.TaskID] = true
		}
	}
	e.mu.Lock()
	for id := range e.answers {
		untold[id] = true
	}
	e.mu.Unlock()
	for _, t := range ts {
		if !t.Terminal() || core.Active(t) || t.UpdatedAt >= before || untold[t.ID] {
			keep[root(t)] = true
		}
	}
	for _, t := range ts {
		if t.Archive == nil && !keep[root(t)] {
			out = append(out, t)
		}
	}
	return out
}

// Tidy archives the details of everything that ended before a time.
func (e *Engine) Tidy(before time.Time) (core.Tidied, error) {
	e.tidying.Lock()
	defer e.tidying.Unlock()
	r := core.Tidied{Before: e.logBytes()}
	cut := stamp(before)
	tasks := e.old(cut)
	small, err := e.routine(cut)
	if err != nil {
		return r, err
	}
	if len(tasks)+len(small) > 0 {
		if err := e.archive(&r, tasks, small); err != nil {
			return r, err
		}
		if small, err = e.spentNotices(cut); err == nil && len(small) > 0 {
			err = e.store.Compact(nil, seqs(small)) // says only that something now archived was sent
			r.Events, r.Small = r.Events+len(small), r.Small+len(small)
		}
		if err == nil {
			err = e.store.Shrink()
		}
		if err != nil {
			return r, err
		}
	}
	r.After = e.logBytes()
	return r, e.commit(core.EvLogTidied, "system", "", r)
}

func seqs(evs []core.Event) []int64 {
	out := make([]int64, len(evs))
	for i, ev := range evs {
		out[i] = ev.Seq
	}
	return out
}

func (e *Engine) archive(r *core.Tidied, tasks []core.Task, small []core.Event) error {
	if err := os.MkdirAll(filepath.Join(e.cfg.DataDir, archiveDir), 0o700); err != nil {
		return err
	}
	r.File = "log-" + time.Now().UTC().Format("20060102T150405.000000Z") + ".jsonl.gz"
	f, err := os.OpenFile(e.archivePath(r.File), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	var end int64
	put := func(evs []core.Event) (core.Archive, error) {
		b, err := pack(evs)
		if err != nil {
			return core.Archive{}, err
		}
		a := core.Archive{File: r.File, Offset: end, Size: int64(len(b)), Events: len(evs)}
		_, err = f.Write(b)
		end += a.Size
		return a, err
	}
	for from := 0; from < len(tasks) || from == 0; from += tidyBatch {
		batch := tasks[from:min(len(tasks), from+tidyBatch)]
		var swaps []store.Swap
		var parts []core.Archive
		outputs := map[string]string{} // call, file
		for _, t := range batch {
			evs, err := e.store.Events(t.ID, 0, 0)
			if err != nil {
				return err
			}
			if len(evs) == 0 {
				return fmt.Errorf("task %s has no events", t.ID)
			}
			for _, s := range t.Steps {
				for _, c := range s.Calls() {
					if c != nil && c.Result != nil && c.Result.Artifact != "" {
						outputs[c.CallID] = filepath.Join(e.cfg.DataDir, "artifacts", filepath.Base(c.Result.Artifact))
					}
				}
			}
			a, err := put(evs)
			if err != nil {
				return err
			}
			w, err := e.summary(t, a, evs[0].Seq)
			if err != nil {
				return err
			}
			swaps, parts = append(swaps, w), append(parts, a)
			r.Tasks++
			r.Events += len(evs)
		}
		var drop []int64
		if from == 0 && len(small) > 0 {
			a, err := put(small)
			if err != nil {
				return err
			}
			drop, parts = seqs(small), append(parts, a)
			r.Small, r.Events = len(small), r.Events+len(small)
		}
		if err := f.Sync(); err != nil {
			return err
		}
		if from == 0 { // the name has to last too
			if d, err := os.Open(filepath.Join(e.cfg.DataDir, archiveDir)); err == nil {
				d.Sync()
				d.Close()
			}
		}
		for _, a := range parts {
			if _, err := e.unarchive(a); err != nil {
				return fmt.Errorf("nothing was removed: %w", err)
			}
		}
		for call, path := range outputs {
			if err := e.pressed(call, path); err != nil {
				return err
			}
		}
		if err := e.swap(swaps, drop); err != nil {
			return err
		}
		r.Outputs += len(outputs)
	}
	return nil
}

// summary makes the event that replaces a task's own, and checks that it gives
// the same task.
func (e *Engine) summary(t core.Task, a core.Archive, seq int64) (store.Swap, error) {
	short, ok := core.Compact(t, a)
	if !ok {
		return store.Swap{}, fmt.Errorf("task %s has not ended", t.ID)
	}
	calls, err := e.store.CallSums(t.ID)
	if err != nil {
		return store.Swap{}, err
	}
	e.mu.Lock()
	noted, outcome := e.learned.Noted(t.ID), e.learned.Skills().Outcome(t.ID)
	var reused []core.SkillPin
	for _, pin := range e.learned.Skills().ReusedPins(t.ID) {
		reused = append(reused, core.SkillPin{Name: pin.Name, Version: pin.Version, Hash: pin.Hash})
	}
	e.mu.Unlock()
	b, err := json.Marshal(core.Compacted{Task: short, Calls: calls, Signals: noted, Outcome: outcome, Reused: reused})
	if err != nil {
		return store.Swap{}, err
	}
	ev := core.Event{Seq: seq, TS: t.UpdatedAt, Profile: t.Profile, TaskID: t.ID, Type: core.EvTaskCompacted, Payload: b}
	back, err := core.Apply(core.Task{}, ev)
	if err != nil {
		return store.Swap{}, err
	}
	if !core.Same(back, short) {
		return store.Swap{}, fmt.Errorf("the summary of task %s does not give the same task", t.ID)
	}
	return store.Swap{Event: ev, Task: back, Events: a.Events}, nil
}

func (e *Engine) swap(swaps []store.Swap, drop []int64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.store.Compact(swaps, drop); err != nil {
		return err
	}
	for _, w := range swaps {
		e.tasks[w.Task.ID] = w.Task
	}
	e.testKill()
	return nil
}

// routine returns old records of no task that say nothing any more: earlier
// starts and stops, heartbeats that were delivered, and runs of a schedule before
// its last ones.
func (e *Engine) routine(before string) (out []core.Event, err error) {
	untold := map[int64]bool{}
	for _, n := range e.Notices() {
		if !n.Done {
			untold[n.Seq] = true
		}
	}
	for _, typ := range []string{core.EvSystemStarted, core.EvSystemRecovered, core.EvSystemStopped, core.EvBackedUp} {
		evs, err := e.store.Old(typ, before)
		if err != nil {
			return nil, err
		}
		last, err := e.store.LastOf(typ)
		if err != nil {
			return nil, err
		}
		for _, ev := range evs {
			if ev.Seq != last.Seq && !untold[ev.Seq] {
				out = append(out, ev)
			}
		}
	}
	beats, err := e.store.Old(core.EvHeartbeat, before)
	if err != nil {
		return nil, err
	}
	for _, ev := range beats {
		if !untold[ev.Seq] {
			out = append(out, ev)
		}
	}
	runs, err := e.store.OfType(core.EvScheduleRan)
	if err != nil {
		return nil, err
	}
	last := map[string]int64{} // schedule, and schedule with a task
	id := func(ev core.Event) (string, bool) {
		var p core.ScheduleRan
		json.Unmarshal(ev.Payload, &p)
		return p.ID, p.TaskID != ""
	}
	for _, ev := range runs {
		s, task := id(ev)
		if last[s] = ev.Seq; task {
			last[s+"/task"] = ev.Seq
		}
	}
	for _, ev := range runs {
		if s, _ := id(ev); ev.TS < before && !untold[ev.Seq] && last[s] != ev.Seq && last[s+"/task"] != ev.Seq {
			out = append(out, ev)
		}
	}
	return out, nil
}

// spentNotices returns records that a notice was sent whose cause is archived.
// While the cause is in the log they have to stay, or it would be sent again.
func (e *Engine) spentNotices(before string) (out []core.Event, err error) {
	evs, err := e.store.Old(core.EvNoticeSent, before)
	if err != nil {
		return nil, err
	}
	for _, ev := range evs {
		var p core.NoticeSent
		if json.Unmarshal(ev.Payload, &p) != nil {
			continue
		}
		there, err := e.store.Has(p.Notice)
		if err != nil {
			return nil, err
		}
		if !there {
			out = append(out, ev)
		}
	}
	return out, nil
}

// LastTidied is the report of the last round, or nil.
func (e *Engine) LastTidied() (r *core.Tidied, when string) {
	ev, err := e.store.LastOf(core.EvLogTidied)
	if err != nil || ev == nil {
		return nil, ""
	}
	r = &core.Tidied{}
	json.Unmarshal(ev.Payload, r)
	return r, ev.TS
}

func (e *Engine) tidyDaily(ctx context.Context) error {
	return every(ctx, 10*time.Minute, func(context.Context) error {
		if time.Since(e.born) < 10*time.Minute || e.Halted() != nil {
			return nil
		}
		if _, when := e.LastTidied(); when != "" && time.Since(at(when)) < tidyEvery {
			return nil
		}
		// A full disk or the like must not stop the work; it is told instead.
		if _, err := e.Tidy(time.Now().AddDate(0, 0, -e.cfg.Settings.Config().Keep())); err != nil {
			return e.commit(core.EvLogTidied, "system", "", core.Tidied{Error: err.Error()})
		}
		e.sweepGiven()
		return nil
	})
}

// archiveBytes is the size of all archives and of command outputs kept as files.
func (e *Engine) archiveBytes() (n int64) {
	for _, dir := range []string{archiveDir, archiveDir + "/outputs", "artifacts"} {
		es, _ := os.ReadDir(filepath.Join(e.cfg.DataDir, dir))
		for _, x := range es {
			if fi, err := x.Info(); err == nil && fi.Mode().IsRegular() {
				n += fi.Size()
			}
		}
	}
	return n
}
