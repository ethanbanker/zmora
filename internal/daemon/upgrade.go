package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"zmora/internal/core"
	"zmora/internal/learn"
	"zmora/internal/memory"
	"zmora/internal/model"
	"zmora/internal/name"
	"zmora/internal/skill"
	"zmora/internal/store"
)

// known holds every type of event this version writes or ever wrote. A log with
// another one was written by a newer version, and what that event meant is lost
// if it is skipped, so such a log is not used at all. known_test.go checks that
// nothing is left out.
var known = map[string]bool{}

func init() {
	for _, t := range []string{
		core.EvTaskCreated, core.EvTaskDispatched, core.EvModelRequested, core.EvModelResponded, core.EvModelFailed,
		core.EvToolRequested, core.EvToolStarted, core.EvToolFinished, core.EvToolLost, core.EvGateChecked, core.EvGateRefused,
		core.EvTaskResolved, core.EvTaskMarked, core.EvTaskAdjusted, core.EvTaskBlocked, core.EvTaskCompleted, core.EvTaskFailed, core.EvTaskEscalated,
		core.EvTaskDelegated, core.EvTaskReturned, core.EvAttemptFailed, core.EvBudgetExceeded, core.EvBriefRefused,
		core.EvAuthChecked, core.EvAuthFailed, core.EvLoginRested, core.EvAuthExpiring, core.EvFallback, core.EvEngineMode,
		core.EvSettings, core.EvModelUsed, core.EvModelTried, core.EvSignedIn, core.EvAccount, core.EvSpendStopped, core.EvSpendNear, core.EvScheduleSaved,
		core.EvScheduleRemoved, core.EvScheduleRan, core.EvWork, core.EvCredit, core.EvHeartbeat, core.EvTaskHeld, core.EvTaskUnheld, core.EvTaskCompacted,
		core.EvTaskClaimed, core.EvTaskProgress, core.EvTaskReleased,
		core.EvLogTidied, core.EvBackedUp, core.EvJobApplied, core.EvApprovalRequested, core.EvApprovalDecided, core.EvTaskKilled,
		core.EvNoticeSent, core.EvSystemStarted, core.EvSystemRecovered, core.EvSystemStopped, core.EvSystemHalted,
		core.EvSystemResumed, core.EvSystemVersion, core.EvGrantMade, core.EvGrantRevoked, core.EvGrantUsed, core.EvAsideRequested, core.EvAsideAnswered, core.EvBrowserTaken, core.EvBrowserGiven,
		learn.EvFinding, learn.EvJudged, learn.EvProposed, learn.EvRefused, learn.EvCaseAdded, learn.EvStarted, learn.EvAttempt, learn.EvRejected,
		memory.EvEpisode, memory.EvChunk, memory.EvFact, memory.EvSettled, memory.EvConsolidated, memory.EvNoteWritten, memory.EvJoined, memory.EvForgotten, memory.EvRestored,
		skill.EvRecorded, skill.EvPinned, skill.EvRetired, skill.EvAttached, skill.EvReused,
	} {
		known[t] = true
	}
}

// eventFormat is the highest format of a record this version reads.
const eventFormat = 1

// CheckLog fails if the log holds a record this version does not know.
func CheckLog(st *store.Store) error {
	kinds, err := st.Kinds()
	if err != nil {
		return err
	}
	for _, k := range kinds {
		switch {
		case !known[k.Type]:
			return &model.Newer{What: fmt.Sprintf("The log holds records of a kind this version does not know (%q, first at record %d)", k.Type, k.First)}
		case k.V > eventFormat:
			return &model.Newer{What: fmt.Sprintf("The log holds %q records of a newer format (%d; this version reads up to %d)", k.Type, k.V, eventFormat)}
		}
	}
	return nil
}

// recordBuild notes in the log which version writes from now on, if it changed.
func (e *Engine) recordBuild() error {
	if e.cfg.Build.Version == "" {
		return nil
	}
	last, err := lastBuild(e.store)
	if err != nil || last != nil && *last == e.cfg.Build {
		return err
	}
	return e.commit(core.EvSystemVersion, "system", "", e.cfg.Build)
}

func lastBuild(st *store.Store) (*core.Build, error) {
	ev, err := st.LastOf(core.EvSystemVersion)
	if err != nil || ev == nil {
		return nil, err
	}
	var b core.Build
	return &b, json.Unmarshal(ev.Payload, &b)
}

// Upgraded says what happened before a version started on a data folder that
// another one used last.
type Upgraded struct {
	From core.Build // empty: a version from before versions were recorded
	File string     // the backup; empty if none was made
}

// Upgrade makes a backup before this version changes a data folder that another
// one used last. It changes nothing in the folder itself. A fresh folder needs
// none, nor does one this version used last. skip leaves the backup out.
func Upgrade(data, dir string, b core.Build, skip bool) (*Upgraded, error) {
	db := filepath.Join(data, "zmora.db")
	if _, err := os.Stat(db); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	lock, err := Lock(data)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	st, err := store.Peek(db)
	if err != nil {
		return nil, err
	}
	last, err := lastBuild(st)
	if err == nil {
		err = CheckLog(st)
	}
	st.Close()
	if err != nil || last != nil && *last == b {
		return nil, err
	}
	u := &Upgraded{}
	if last != nil {
		u.From = *last
	}
	if skip {
		return u, nil
	}
	file := filepath.Join(dir, name.Command+"-"+time.Now().Format("20060102-150405")+"-before-upgrade.tgz")
	if u.File, err = Backup(data, file); err != nil {
		return u, err
	}
	return u, nil
}
