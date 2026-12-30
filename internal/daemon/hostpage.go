package daemon

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
)

// Looking after this machine from the page, not only from a chat: the Health page shows
// which version this is and, for an owner, buttons to check for an update and to take
// it (and to restart, or go back). The work itself is the same helper job a chat asks
// for; what is new is that the job is written down before it starts, so an update that
// restarts Zmora halfway still shows how it went when the page comes back.

type hostJob struct {
	Call     string    `json:"call"`
	Action   string    `json:"action"` // update_check, update_apply, restart, rollback
	By       string    `json:"by"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitempty"` // when it ended; the checked-at time, not when it was asked
	State    string    `json:"state"`              // running, done, failed
	RC       int       `json:"rc,omitempty"`
	Out      string    `json:"out,omitempty"`
	Noted    bool      `json:"noted,omitempty"` // the log already says how it went
}

func (e *Engine) hostJobPath() string { return filepath.Join(e.cfg.DataDir, "host-job.json") }

func (e *Engine) readHostJob() (hostJob, bool) {
	b, err := os.ReadFile(e.hostJobPath())
	if err != nil {
		return hostJob{}, false
	}
	var j hostJob
	if json.Unmarshal(b, &j) != nil || j.Call == "" {
		return hostJob{}, false
	}
	return j, true
}

func (e *Engine) saveHostJob(j hostJob) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	tmp := e.hostJobPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, e.hostJobPath())
}

// hostJobMu keeps one watcher per job, however often the page is drawn.
var hostJobMu sync.Mutex
var hostJobWatching = map[string]bool{}

// startHostJob begins one helper job for the page. One at a time: a second press while
// one runs says so instead of starting another.
func (e *Engine) startHostJob(by, action string) error {
	if !HostHere() {
		return errors.New("the helper that looks after this machine is not installed here, so updates are done by running the install command again")
	}
	if j, ok := e.readHostJob(); ok && j.State == "running" {
		return errors.New("already " + hostJobDoing(j.Action) + "; wait for that to finish")
	}
	b := make([]byte, 8)
	rand.Read(b)
	j := hostJob{Call: "ui-" + hex.EncodeToString(b), Action: action, By: by, Started: time.Now(), State: "running"}
	if err := e.saveHostJob(j); err != nil {
		return err
	}
	e.noteChange(by, "asked this machine to %s", hostJobDoing(action))
	e.watchHostJob(j)
	return nil
}

func hostJobDoing(action string) string {
	return map[string]string{
		"update_check": "check for an update",
		"update_apply": "update Zmora",
		"restart":      "restart Zmora",
		"rollback":     "go back to the version before",
	}[action]
}

// watchHostJob follows a job to its end in the background, writing down how it went.
// An update restarts this program on the way; resumeHostJob picks the job up again
// after that, and asking the helper about the same call never runs it twice.
func (e *Engine) watchHostJob(j hostJob) {
	hostJobMu.Lock()
	if hostJobWatching[j.Call] {
		hostJobMu.Unlock()
		return
	}
	hostJobWatching[j.Call] = true
	hostJobMu.Unlock()
	go func() {
		defer func() {
			hostJobMu.Lock()
			delete(hostJobWatching, j.Call)
			hostJobMu.Unlock()
		}()
		for range 900 { // half an hour of asking, then the page still shows it running
			a, err := hostAsk(context.Background(), j.Call, j.Action, "")
			if err == nil && a.State != "running" {
				e.finishHostJob(j, a)
				return
			}
			time.Sleep(2 * time.Second)
		}
	}()
}

// resumeHostJob is for a job an update interrupted by restarting Zmora itself.
func (e *Engine) resumeHostJob(ctx context.Context) error {
	if j, ok := e.readHostJob(); ok && j.State == "running" && HostHere() {
		e.watchHostJob(j)
	}
	return nil
}

func (e *Engine) finishHostJob(j hostJob, a hostAnswer) {
	j.State, j.RC, j.Out, j.Finished = a.State, a.RC, core.Ends(a.Out, 4000), time.Now()
	if cur, ok := e.readHostJob(); ok && cur.Call == j.Call && cur.Noted {
		j.Noted = true
	}
	e.saveHostJob(j)
	if !j.Noted {
		j.Noted = true
		e.saveHostJob(j)
		how := "finished"
		if a.State == "failed" && !(j.Action == "update_check" && a.RC == 10) {
			how = "did not work"
		}
		e.noteChange(j.By, "%s %s", hostJobDoing(j.Action), how)
	}
}

// UpdateView is the version and update buttons on the Health page.
type UpdateView struct {
	Version   string
	Commit    string
	Helper    bool   // the helper is here, so the buttons can work
	Running   string // what is running now, in words; empty when nothing is
	Available bool   // the last check found a newer release
	When      string // when that job was asked for, in words: a stored result is never shown as current
	Text      string // how the last job went, as the helper said it
	Failed    bool
}

// updateView fills the Health page's version section. Owners also see the last job;
// asking the helper about it here is what lets a finished update show its result on
// the first page drawn after the restart.
func (e *Engine) updateView(ctx context.Context, owner bool) UpdateView {
	v := UpdateView{Version: cmp.Or(e.cfg.Build.Version, "dev"), Commit: e.cfg.Build.Commit, Helper: HostHere()}
	j, ok := e.readHostJob()
	if !ok || !owner {
		return v
	}
	if j.State == "running" && v.Helper {
		if a, err := hostAsk(ctx, j.Call, j.Action, ""); err == nil && a.State != "running" {
			e.finishHostJob(j, a)
			j, _ = e.readHostJob()
		} else {
			e.watchHostJob(j)
		}
	}
	// A finished job's time is when it finished (a check that was
	// asked yesterday and answered today was checked today); a running
	// one, or an old stored job with no finish time, falls back to
	// when it was asked.
	when := j.Finished
	if when.IsZero() || j.State == "running" {
		when = j.Started
	}
	if !when.IsZero() {
		verb := "asked at"
		if j.Action == "update_check" && j.State != "running" {
			verb = "checked at"
		}
		at, now := when.Local(), time.Now()
		switch {
		case at.Format(time.DateOnly) == now.Format(time.DateOnly):
			v.When = verb + " " + at.Format("15:04")
		case at.Year() == now.Year():
			v.When = verb + " " + at.Format("Jan 2 15:04")
		default:
			v.When = verb + " " + at.Format("Jan 2 2006 15:04")
		}
	}
	if j.State == "running" {
		v.Running = hostJobDoing(j.Action)
		return v
	}
	v.Available = j.Action == "update_check" && j.RC == 10
	v.Failed = j.State == "failed" && !v.Available
	v.Text = strings.TrimSpace(j.Out)
	if v.Failed {
		// The reason is at the end of the installer's output; the page
		// shows the head of Text, so a failure leads with its tail or
		// the owner only ever sees "That did not work".
		v.Text = tailLines(j.Out, 1200)
	}
	return v
}

// tailLines is the last whole lines of s that fit in n bytes.
func tailLines(s string, n int) string {
	s = strings.TrimSpace(s)
	for len(s) > n {
		_, rest, ok := strings.Cut(s, "\n")
		if !ok {
			return core.Ends(s, n)
		}
		s = strings.TrimSpace(rest)
	}
	return s
}

// hostRoutes are the Health page's update buttons. Cookie page only, owner only;
// taking an update (or restarting, or going back) also asks for a fresh passkey
// where the site is open, like removing a person does.
func (s *web) hostRoutes() {
	s.post("/health/update/check", func(r *http.Request) (string, error) {
		if err := owner(r); err != nil {
			return "", err
		}
		return "/health#update", s.e.startHostJob(viewer(r).Name, "update_check")
	})
	for path, action := range map[string]string{
		"/health/update/apply":    "update_apply",
		"/health/update/rollback": "rollback",
		"/health/restart":         "restart",
	} {
		s.sured(path, "/health", func(r *http.Request) (string, error) {
			if err := owner(r); err != nil {
				return "", err
			}
			return "/health#update", s.e.startHostJob(viewer(r).Name, action)
		})
	}
}
