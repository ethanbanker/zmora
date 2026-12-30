package daemon

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"zmora/internal/core"
	"zmora/internal/name"
	"zmora/internal/store"
)

// What a backup holds: the log, the settings with their keys, and the files the log
// points to. The memory index is made again from the log. The hand's ledger is left
// out on purpose: only the one in use knows which commands have already run. So
// is the session key, so that a backup cannot be made into a session.
var (
	keptFiles = []string{"config.json", "keys.json", "web-token", handsFile, CAFile, accountsFile}
	keptDirs  = []string{archiveDir, "artifacts", "skills"}
)

// BackupsDir is where backups go unless told otherwise: beside the data, not in it.
func BackupsDir(data string) string { return filepath.Clean(data) + "-backups" }

// Backup writes one file with everything, checked, while a daemon goes on working.
func Backup(data, to string) (string, error) {
	if to == "" {
		to = filepath.Join(BackupsDir(data), backupName())
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(to), ".backup-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	// The log first. Files are only ever added, so those it points to are all there.
	db := filepath.Join(tmp, "zmora.db")
	if err := store.Snapshot(filepath.Join(data, "zmora.db"), db); err != nil {
		return "", err
	}
	// Read back a copy, and keep the snapshot itself as it was: refolding
	// adds this version's view columns to the file it checks, and a
	// before-upgrade backup carrying those columns cannot be restored by
	// the version it was made for (its read-back compares over the columns
	// it finds, then rebuilds without the new one and calls them
	// different). The backup must stay in the shape the data was in.
	check := filepath.Join(tmp, "check.db")
	if err := copyFile(db, check); err != nil {
		return "", err
	}
	if _, err := refold(check); err != nil {
		return "", fmt.Errorf("the copy cannot be read back: %w", err)
	}
	part := filepath.Join(tmp, "part")
	out, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer out.Close()
	z := gzip.NewWriter(out)
	w := tar.NewWriter(z)
	err = addFile(w, db, "zmora.db")
	for _, f := range keptFiles {
		if e := addFile(w, filepath.Join(data, f), f); !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	for _, d := range keptDirs {
		err = errors.Join(err, filepath.WalkDir(filepath.Join(data, d), func(p string, x fs.DirEntry, e error) error {
			if errors.Is(e, fs.ErrNotExist) {
				return nil // never made, or moved to the archive a moment ago
			}
			if e != nil || !x.Type().IsRegular() {
				return e
			}
			rel, _ := filepath.Rel(data, p)
			if e = addFile(w, p, rel); errors.Is(e, fs.ErrNotExist) {
				return nil
			}
			return e
		}))
	}
	if err = errors.Join(err, w.Close(), z.Close(), out.Sync()); err != nil {
		return "", err
	}
	if _, err := os.Lstat(to); err == nil {
		return "", fmt.Errorf("%s exists already", to)
	}
	return to, os.Rename(part, to)
}

func backupName() string { return name.Command + "-" + time.Now().Format("20060102-150405") + ".tgz" }

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func addFile(w *tar.Writer, path, as string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if err := w.WriteHeader(&tar.Header{Name: filepath.ToSlash(as), Mode: 0o600, Size: fi.Size(), ModTime: fi.ModTime()}); err != nil {
		return err
	}
	_, err = io.CopyN(w, f, fi.Size())
	return err
}

// refold folds a log anew and says how many tasks it holds, or what is wrong with it.
func refold(db string) (int, error) {
	// The columns the stored views hold, before opening adds any a newer
	// version knows: the comparison is over those, or every view-schema
	// change would read as "the views differ from the log" and no
	// upgrade backup could ever be made again.
	var held map[string][]string
	if peek, err := store.Peek(db); err == nil {
		held, _ = peek.ViewColumns()
		peek.Close()
	}
	st, err := store.Open(db)
	if err != nil {
		return 0, err
	}
	defer st.Close()
	if err := CheckLog(st); err != nil {
		return 0, err
	}
	before, err := st.DumpViewsOnly(held)
	if err != nil {
		return 0, err
	}
	tasks, err := st.Rebuild(nil)
	if err != nil {
		return 0, err
	}
	after, err := st.DumpViewsOnly(held)
	if err == nil && before != after {
		err = errors.New("the views differ from the log")
	}
	return len(tasks), err
}

// How large the parts of a backup may be: the settings, and all of it.
const (
	mostSettings = 4 << 20
	mostBackup   = 64 << 30
)

// kept says whether a backup is made of a file of this name, and how large it may be.
func kept(name string) (int64, bool) {
	if name == "zmora.db" {
		return mostBackup, true
	}
	if slices.Contains(keptFiles, name) {
		return mostSettings, true
	}
	for _, d := range keptDirs {
		if strings.HasPrefix(name, d+"/") {
			return mostBackup, true
		}
	}
	return 0, false
}

func unpack(file, dir string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	r := tar.NewReader(z)
	var total int64
	for {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		limit, ok := kept(h.Name)
		if h.Typeflag != tar.TypeReg || !filepath.IsLocal(h.Name) || !ok {
			return fmt.Errorf("%s holds something a backup never does: %q", file, h.Name)
		}
		if total += h.Size; h.Size > limit || total > mostBackup {
			return fmt.Errorf("%s is larger than a backup can be, at %q", file, h.Name)
		}
		p := filepath.Join(dir, h.Name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		out, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, r)
		if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
			return err
		}
	}
}

// Idle fails while a daemon or a hand uses the data folder.
func Idle(data string) error {
	lock, err := Lock(data)
	if err != nil {
		return fmt.Errorf("%w; stop it first", err)
	}
	lock.Close()
	f, err := os.Open(filepath.Join(data, "hand", "lock"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("the hand is still running; stop it first")
	}
	return nil
}

// Restored is what a restore did.
type Restored struct {
	Tasks int
	Aside string // where what was there before is now
	// Starts is what the restored settings run or read outside the data folder,
	// one line each. Somebody who made the file could have put it there.
	Starts []string
}

// Restore puts a backup in the place of what is there, which is moved aside, never
// deleted. The backup is read and folded before anything moves. Settings that
// start programs are only taken with trust.
func Restore(data, file string, trust bool) (x Restored, err error) {
	data = filepath.Clean(data)
	if err := os.MkdirAll(filepath.Dir(data), 0o700); err != nil {
		return x, err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(data), ".restore-")
	if err != nil {
		return x, err
	}
	defer os.RemoveAll(tmp)
	if err := unpack(file, tmp); err != nil {
		return x, err
	}
	if _, err := os.Stat(filepath.Join(tmp, "zmora.db")); err != nil {
		return x, fmt.Errorf("%s holds no log", file)
	}
	if x.Starts, err = starts(filepath.Join(tmp, "config.json"), data); err != nil {
		return x, fmt.Errorf("%s cannot be used: %w", file, err)
	}
	if len(x.Starts) > 0 && !trust {
		return x, fmt.Errorf("the settings in %s start programs or read outside the data folder:\n  %s\nIf you made this backup yourself and these are yours, run the restore again with --trust",
			file, strings.Join(x.Starts, "\n  "))
	}
	if x.Tasks, err = refold(filepath.Join(tmp, "zmora.db")); err != nil {
		return x, fmt.Errorf("%s cannot be used: %w", file, err)
	}
	if _, err := os.Stat(data); err == nil {
		if err := Idle(data); err != nil {
			return x, err
		}
		x.Aside = data + ".before-restore-" + time.Now().Format("20060102-150405")
		if err := os.Rename(data, x.Aside); err != nil {
			return x, err
		}
	}
	if err := os.Rename(tmp, data); err != nil {
		if x.Aside != "" {
			err = errors.Join(err, os.Rename(x.Aside, data))
		}
		return x, err
	}
	// One that was used or taken back since the backup must not work again.
	if a := openAccounts(data); a.err == nil {
		if err := a.update(func(x *accounts) error { x.void(time.Now()); return nil }); err != nil {
			return x, err
		}
	}
	// Sessions signed with the old key end.
	if _, err := newSessionKey(data); err != nil {
		return x, err
	}
	if x.Aside != "" {
		// It knows which commands ran since the backup, so that none runs twice.
		if err := os.Rename(filepath.Join(x.Aside, "hand"), filepath.Join(data, "hand")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return x, err
		}
	}
	return x, nil
}

// starts lists what settings run or read outside the data folder.
func starts(config, data string) (out []string, err error) {
	b, err := os.ReadFile(config)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var c struct {
		Notify []string `json:"notify"`
		Claude string   `json:"claude_bin"`
		Skills string   `json:"skills_dir"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("its settings cannot be read: %w", err)
	}
	if len(c.Notify) > 0 {
		out = append(out, fmt.Sprintf("notify: %q", c.Notify))
	}
	if c.Claude != "" {
		out = append(out, fmt.Sprintf("claude_bin: %q", c.Claude))
	}
	if c.Skills != "" && !(filepath.IsAbs(c.Skills) && core.Within(filepath.Clean(c.Skills), []string{data})) {
		out = append(out, fmt.Sprintf("skills_dir: %q", c.Skills))
	}
	return out, nil
}

// BackUp makes a backup now, records it, and deletes the daemon's own oldest ones.
// A name says where to instead, and then nothing is deleted.
func (e *Engine) BackUp(to string) (r core.BackedUp, err error) {
	e.tidying.Lock() // it moves files about
	defer e.tidying.Unlock()
	dir := e.backupDir()
	if to != "" {
		dir = filepath.Dir(to)
	}
	defer func() {
		if err != nil {
			r.Error = err.Error()
		}
		err = errors.Join(err, e.commit(core.EvBackedUp, "system", "", r))
	}()
	if err := e.outOfReach(context.Background(), dir); err != nil {
		return r, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return r, err
	}
	var fs syscall.Statfs_t
	if need := 2 * (e.logBytes() + e.archiveBytes()); syscall.Statfs(dir, &fs) == nil && int64(fs.Bavail)*fs.Bsize < need {
		return r, fmt.Errorf("not enough room in %s: it takes up to %d MB for a moment", dir, need>>20+1)
	}
	file := to
	if file == "" {
		file = filepath.Join(dir, backupName())
	}
	if r.File, err = Backup(e.cfg.DataDir, file); err != nil {
		return r, err
	}
	if fi, err := os.Stat(r.File); err == nil {
		r.Bytes = fi.Size()
	}
	if to != "" {
		return r, nil
	}
	return r, errors.Join(err, pruneBackups(dir, max(1, e.cfg.Settings.Config().Backups())))
}

// pruneBackups deletes the daemon's own oldest backups beyond keep of each
// kind: the daily ones and the before-upgrade ones a version change makes.
// The second kind used to accumulate for ever (ten on the live machine
// against a keep of seven daily), one per update, never counted.
func pruneBackups(dir string, keep int) (err error) {
	for _, re := range []*regexp.Regexp{backupRE, beforeUpgradeRE} {
		var made []string
		es, _ := os.ReadDir(dir)
		for _, x := range es {
			if x.Type().IsRegular() && re.MatchString(x.Name()) {
				made = append(made, x.Name())
			}
		}
		for _, f := range made[:max(0, len(made)-keep)] {
			err = errors.Join(err, os.Remove(filepath.Join(dir, f)))
		}
	}
	return err
}

var (
	backupRE        = regexp.MustCompile(`^` + name.Command + `-\d{8}-\d{6}\.tgz$`)
	beforeUpgradeRE = regexp.MustCompile(`^` + name.Command + `-\d{8}-\d{6}-before-upgrade\.tgz$`)
)

// madeHere lists the backups in a folder that carry our own naming, oldest first.
func madeHere(dir string) (out []string) {
	es, _ := os.ReadDir(dir)
	for _, x := range es {
		if x.Type().IsRegular() && backupRE.MatchString(x.Name()) {
			out = append(out, x.Name())
		}
	}
	return out
}

// backupDue is the nightly rule in one place: backups on, the daemon up
// long enough to be settled, and no backup tried in the last day. It is
// checked every ten minutes, so a machine that is off at night is backed
// up within minutes of the next start instead of missing the day.
func backupDue(born, now time.Time, keep int, lastTried string) bool {
	if keep == 0 || now.Sub(born) < 10*time.Minute {
		return false
	}
	return lastTried == "" || now.Sub(at(lastTried)) >= 24*time.Hour
}

func (e *Engine) backUpDaily(ctx context.Context) error {
	return every(ctx, 10*time.Minute, func(context.Context) error {
		_, when := e.LastBackup()
		if !backupDue(e.born, time.Now(), e.cfg.Settings.Config().Backups(), when) {
			return nil
		}
		// Like archiving: a full disk is told, it does not stop the work.
		if r, err := e.BackUp(""); r.Error == "" {
			return err
		}
		return nil
	})
}

// LastBackup is the report of the last one tried, or nil.
func (e *Engine) LastBackup() (r *core.BackedUp, when string) {
	ev, err := e.store.LastOf(core.EvBackedUp)
	if err != nil || ev == nil {
		return nil, ""
	}
	r = &core.BackedUp{}
	json.Unmarshal(ev.Payload, r)
	return r, ev.TS
}

// outOfReach fails unless no command of a hand on this machine can read dir:
// backups hold keys and sign-in tokens. A hand that cannot say what its commands
// read, now or before, counts as one that reads it.
func (e *Engine) outOfReach(ctx context.Context, dir string) error {
	d := RealPath(dir)
	for _, h := range e.allHands() {
		if !h.Client.Local() {
			continue // the folders of another machine are not ours
		}
		hello, err := e.hello(ctx, h)
		if err != nil {
			hello = e.seenOf(h.ID).Hello
		}
		if len(hello.Seen) == 0 {
			return fmt.Errorf("the command runner %s does not answer, so it is not known whether tasks could read %s, and backups hold your keys. Try again when it runs", h.Name, dir)
		}
		for _, p := range hello.Seen {
			if core.Within(d, []string{filepath.Clean(p), RealPath(p)}) {
				return fmt.Errorf("tasks can read %s, because it is inside %s, and backups hold your keys. Choose a folder outside it", dir, p)
			}
		}
	}
	return nil
}

func (e *Engine) backupDir() string {
	if d := e.cfg.Settings.Config().BackupDir; d != "" {
		return d
	}
	return BackupsDir(e.cfg.DataDir)
}

// backups looks at the folder itself, so that it says what is really there.
func (e *Engine) backups() BackupView {
	v := BackupView{Keep: e.cfg.Settings.Config().Backups(), Dir: e.backupDir()}
	made := madeHere(v.Dir)
	if v.Count = len(made); v.Count > 0 {
		if fi, err := os.Stat(filepath.Join(v.Dir, made[v.Count-1])); err == nil {
			v.Last, v.Bytes = stamp(fi.ModTime()), fi.Size()
		}
	}
	if r, when := e.LastBackup(); r != nil && r.Error != "" {
		v.Problem, v.Tried = r.Error, when
	}
	return v
}
