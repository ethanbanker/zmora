package daemon

import (
	"errors"

	"zmora/internal/core"
)

// Several attempts at one brief each work on their own copy of the files. The first
// whose check passes is kept, so only one may be at that check at a time: otherwise
// two could pass together and both be kept.

func (e *Engine) rivals(t core.Task) (out []core.Task) {
	if t.Spec.Race == "" {
		return nil
	}
	for _, o := range e.Tasks() {
		if o.Spec.Race == t.Spec.Race && o.ID != t.ID {
			out = append(out, o)
		}
	}
	return out
}

// outrun reports whether another attempt is at the check now, and whether one was kept.
func (e *Engine) outrun(t core.Task) (wait, lost bool) {
	for _, o := range e.rivals(t) {
		at, done := core.Racing(o)
		wait, lost = wait || at, lost || done
	}
	return wait, lost
}

// startCheck starts a task's last check if no other attempt is at its own. It reports
// whether it did.
func (e *Engine) startCheck(t core.Task, start func() error) (bool, error) {
	e.racing.Lock()
	defer e.racing.Unlock()
	wait, lost := e.outrun(t)
	switch {
	case lost:
		return true, e.outran(t.ID)
	case wait:
		return false, nil
	}
	return true, start()
}

func (e *Engine) outran(id string) error {
	err := e.Kill(id, core.Killed{By: "zmora", Reason: core.Outran})
	var late rejected
	if errors.As(err, &late) {
		return nil // it had ended already
	}
	return err
}

// endRace stops the other attempts once one is done.
func (e *Engine) endRace(t core.Task) error {
	for _, o := range e.rivals(t) {
		if o.Terminal() {
			continue
		}
		if err := e.outran(o.ID); err != nil {
			return err
		}
	}
	return nil
}

// endRaces does the same after a restart, which may have come in between.
func (e *Engine) endRaces() error {
	won := map[string]bool{}
	all := e.Tasks()
	for _, t := range all {
		if t.Spec.Race != "" && t.State == core.StateDone {
			won[t.Spec.Race] = true
		}
	}
	for _, t := range all {
		if won[t.Spec.Race] && !t.Terminal() {
			if err := e.outran(t.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
