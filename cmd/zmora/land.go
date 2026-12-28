package main

// zmora land: what an agent hands in on the board goes live without anybody carrying it.
//
// For a piece of work made with --lands there is a recipe in the repository, land/*.json,
// that says which files the agent makes, how to check them, where they go and how to test
// the program with them. When the agent says it is done, this
//
//  1. copies those files, and only those, out of the agent's own folder;
//  2. checks them; what is wrong goes back to the agent, word for word, and it tries again;
//  3. builds them into a copy of what runs now, on a branch of its own, and commits;
//  4. runs the recipe's tests, which also take the pictures, then every test there is;
//  5. puts it on each target in turn, dev first, and checks each, and goes back if a check fails;
//  6. tells the person it is live, with the address, the commit and how to undo it.
//
// Only a "look" recipe goes live by itself, and only if it changes nothing but files under
// the paths the configuration allows for that. Anything else waits, tested, for
// `zmora land --yes WORK`. What fails that is not the agent's to fix goes to the person.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"zmora/internal/daemon"
)

type landConfig struct {
	Repo      string       `json:"repo"`       // the git repository; recipes are in its land/ folder
	Board     string       `json:"board"`      // the data folder of the zmora whose board it is
	Person    string       `json:"person"`     // whose board
	Work      string       `json:"work"`       // that zmora's work folder, where agents keep their files
	Base      string       `json:"base"`       // what to build on: a commit, or "live", the commit the first... last target runs
	Full      []string     `json:"full"`       // every test; it writes {result}, as accept/full.sh does
	Targets   []landTarget `json:"targets"`    // in order
	LookPaths []string     `json:"look_paths"` // what a "look" recipe may change by itself
	Pictures  string       `json:"pictures"`   // the pictures are put here, a folder for each round
	Rounds    int          `json:"rounds"`     // how often it goes back to the agent before the person is asked
	Every     string       `json:"every"`      // how often the board is looked at
	state     string
}

type landTarget struct {
	Name    string   `json:"name"`
	URL     string   `json:"url"`
	Version []string `json:"version"` // prints the commit it runs
	Put     []string `json:"put"`     // puts {result}'s commit on it; prints "back: COMMAND"
}

type landRecipe struct {
	Work  string            `json:"work"`  // the id on the board
	From  string            `json:"from"`  // the folder in the agent's own folder
	Files map[string]string `json:"files"` // name there: path in the repository
	Kind  string            `json:"kind"`  // "look", or anything else, which waits for a yes
	Check []landStep        `json:"check"` // on the handed-in files, in {in}
	Tests []landStep        `json:"tests"` // in the copy with them built in; pictures go to {shots}
	Smoke []landStep        `json:"smoke"` // after each target, with {url}
	name  string
}

type landStep struct {
	Run    []string `json:"run"`
	Theirs bool     `json:"theirs"` // when it fails, the agent can fix it
	Say    string   `json:"say"`    // what it checks, in words
}

// landRound is what became of one hand-in, kept so that a restart neither repeats nor loses it.
type landRound struct {
	Work, Hash, Step, Commit, Branch, Result, Pictures, Back, Ended string
	N                                                               int
	Tries                                                           int // of the agent, in a row
	Waits                                                           bool
}

const landMostBytes = 256 << 10

func landMain(args []string) error {
	fs := flag.NewFlagSet("land", flag.ContinueOnError)
	conf := fs.String("config", filepath.Join(os.Getenv("HOME"), ".zmora-land", "land.json"), "what to land, from where to where")
	once := fs.Bool("once", false, "look at the board once, then end")
	yes := fs.String("yes", "", "put WORK live, which was tested and waits for a yes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := os.ReadFile(*conf)
	if err != nil {
		return err
	}
	var c landConfig
	if err := json.Unmarshal(b, &c); err != nil {
		return fmt.Errorf("%s: %w", *conf, err)
	}
	c.state = filepath.Dir(*conf)
	if c.Rounds == 0 {
		c.Rounds = 3
	}
	if len(c.Full) == 0 {
		c.Full = []string{"accept/full.sh", "{result}"}
	}
	every, err := time.ParseDuration(cmpOr(c.Every, "30s"))
	if err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(c.state, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("another zmora land runs with this configuration")
	}
	if *yes != "" {
		return c.yes(*yes)
	}
	for {
		if err := c.look(); err != nil {
			fmt.Fprintln(os.Stderr, "land:", err)
		}
		if *once {
			return nil
		}
		time.Sleep(every)
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// look goes through the board once.
func (c *landConfig) look() error {
	rs, err := c.recipes()
	if err != nil {
		return err
	}
	var m daemon.WorkMade
	if err := call(c.Board, "POST", "/work", daemon.WorkAsk{For: c.Person, List: true}, &m); err != nil {
		return err
	}
	for _, w := range m.Work {
		r, ok := rs[w.ID]
		if !ok || !w.Lands || w.State != "look" {
			continue
		}
		if err := c.land(w, r); err != nil {
			fmt.Fprintf(os.Stderr, "land %s: %v\n", w.ID, err)
		}
	}
	return nil
}

func (c *landConfig) recipes() (map[string]landRecipe, error) {
	all, _ := filepath.Glob(filepath.Join(c.Repo, "land", "*.json"))
	rs := map[string]landRecipe{}
	for _, f := range all {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var r landRecipe
		if err = json.Unmarshal(b, &r); err == nil {
			err = r.sane(c.LookPaths)
		}
		if err != nil { // the others still land
			fmt.Fprintf(os.Stderr, "land: %s is not used: %v\n", f, err)
			continue
		}
		r.name = filepath.Base(f)
		rs[r.Work] = r
	}
	return rs, nil
}

var plainName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,80}$`)

// sane: a recipe names plain files, puts them inside the repository, and a "look" one
// only where looks are allowed.
func (r landRecipe) sane(look []string) error {
	if r.Work == "" || len(r.Files) == 0 {
		return errors.New("work and files are needed")
	}
	if r.From != "" && (!filepath.IsLocal(r.From) || strings.Contains(r.From, "\\")) {
		return fmt.Errorf("from: %q is not a folder inside the agent's own", r.From)
	}
	for from, to := range r.Files {
		if !plainName.MatchString(from) {
			return fmt.Errorf("files: %q is not a plain file name", from)
		}
		if !filepath.IsLocal(to) || strings.HasPrefix(filepath.Clean(to), ".git") {
			return fmt.Errorf("files: %q is not inside the repository", to)
		}
		if r.Kind == "look" && !slices.ContainsFunc(look, func(p string) bool { return strings.HasPrefix(filepath.Clean(to), p) }) {
			return fmt.Errorf("files: %s is not a place a look may change by itself", to)
		}
	}
	return nil
}

func (c *landConfig) roundFile(work string) string { return filepath.Join(c.state, work+".json") }

func (c *landConfig) round(work string) landRound {
	var r landRound
	if b, err := os.ReadFile(c.roundFile(work)); err == nil {
		json.Unmarshal(b, &r)
	}
	return r
}

func (c *landConfig) keep(r landRound) error {
	b, _ := json.MarshalIndent(r, "", " ")
	f := c.roundFile(r.Work)
	if err := os.WriteFile(f+".next", b, 0o600); err != nil {
		return err
	}
	return os.Rename(f+".next", f)
}

// failed: a step did not pass.
type failed struct {
	step   string
	theirs bool
	out    string
}

func (f *failed) Error() string { return f.step + ": " + tail(f.out, 30) }

func tail(s string, lines int) string {
	ls := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(ls[max(0, len(ls)-lines):], "\n")
}

// land takes one hand-in as far as it goes.
func (c *landConfig) land(w daemon.WorkLine, r landRecipe) error {
	if w.Folder == "" && r.From == "" {
		return c.tell(w.ID, "stuck", "Nobody has it, so there are no files of an agent to take.")
	}
	in, hash, err := c.collect(w, r)
	before := c.round(w.ID)
	if err == nil && hash == before.Hash && before.Ended != "" {
		return nil // this hand-in was dealt with; it waits for the agent or the person
	}
	n := before.N + 1
	rd := landRound{Work: w.ID, Hash: hash, N: n, Tries: before.Tries, Step: "collect"}
	run := filepath.Join(c.state, "runs", fmt.Sprintf("%s-%d", w.ID, n))
	if err == nil {
		err = os.MkdirAll(run, 0o700)
	}
	if err == nil {
		err = os.Rename(in, filepath.Join(run, "in"))
		in = filepath.Join(run, "in")
	}
	if err == nil {
		err = c.keep(rd)
	}
	if err == nil {
		err = c.through(&rd, r, w, run, in)
	}
	var f *failed
	switch {
	case err == nil:
		return nil
	case errors.As(err, &f) && f.theirs && rd.Tries+1 < c.Rounds:
		rd.Tries++
		rd.Ended = "sent back"
		c.keep(rd)
		files := make([]string, 0, len(r.Files))
		for name := range r.Files {
			files = append(files, filepath.Join(r.From, name))
		}
		slices.Sort(files)
		return c.tell(w.ID, "answered", fmt.Sprintf("Not live yet: %s did not pass. What it said:\n\n%s\n\nChange only %s to fix that, then say done again. Try %d of %d.",
			f.step, tail(f.out, 40), strings.Join(files, " and "), rd.Tries, c.Rounds-1))
	default:
		rd.Ended = "stuck"
		c.keep(rd)
		msg := err.Error()
		if errors.As(err, &f) && f.theirs {
			msg = fmt.Sprintf("%s still fails after %d tries of the agent: %s", f.step, rd.Tries+1, tail(f.out, 12))
		}
		return c.tell(w.ID, "stuck", fmt.Sprintf("%s\nAll it did is in %s. Nothing that runs was changed%s.", clipLand(msg, 2500), run, map[bool]string{true: ", or what was changed was put back"}[rd.Back != ""]))
	}
}

func clipLand(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// collect copies what the recipe names out of the agent's folder into a new empty one.
// Only regular files, none bigger than landMostBytes; the hash is of all of them.
func (c *landConfig) collect(w daemon.WorkLine, r landRecipe) (string, string, error) {
	dir, err := os.MkdirTemp(c.state, "in-")
	if err != nil {
		return "", "", err
	}
	root, err := os.OpenRoot(filepath.Join(c.Work, w.Folder))
	if err != nil {
		return "", "", &failed{"taking the files", false, err.Error()}
	}
	defer root.Close()
	names := slices.Sorted(func(yield func(string) bool) {
		for k := range r.Files {
			if !yield(k) {
				return
			}
		}
	})
	h := sha256.New()
	for _, name := range names {
		at := filepath.Join(r.From, name)
		st, err := root.Lstat(at)
		if err != nil || !st.Mode().IsRegular() || st.Size() > landMostBytes {
			why := "it is not there"
			if err == nil {
				why = fmt.Sprintf("it is not a plain file of at most %d bytes", landMostBytes)
			}
			return "", "", &failed{"taking the files", true, fmt.Sprintf("%s: %s", at, why)}
		}
		f, err := root.Open(at)
		if err != nil {
			return "", "", err
		}
		b, err := io.ReadAll(io.LimitReader(f, landMostBytes+1))
		f.Close()
		if err != nil {
			return "", "", err
		}
		fmt.Fprintf(h, "%s %d\n", name, len(b))
		h.Write(b)
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			return "", "", err
		}
	}
	return dir, hex.EncodeToString(h.Sum(nil))[:16], nil
}

// through runs the steps after collecting.
func (c *landConfig) through(rd *landRound, r landRecipe, w daemon.WorkLine, run, in string) error {
	base, err := c.base()
	if err != nil {
		return &failed{"finding what runs now", false, err.Error()}
	}
	copyAt := filepath.Join(run, "repo")
	rd.Branch = fmt.Sprintf("land/%s-%d", w.ID, rd.N)
	if out, err := c.git(c.Repo, "worktree", "add", "-q", "-b", rd.Branch, copyAt, base); err != nil {
		return &failed{"making a copy of what runs now", false, out}
	}
	shots, result := filepath.Join(run, "shots"), filepath.Join(run, "full.txt")
	os.MkdirAll(shots, 0o700)
	fill := func(s string) string {
		return strings.NewReplacer("{in}", in, "{shots}", shots, "{result}", result).Replace(s)
	}
	step := func(name string, s landStep, at string, f func(string) string) error {
		rd.Step = name
		c.keep(*rd)
		out, err := runIn(at, 70*time.Minute, s.Run, f)
		os.WriteFile(filepath.Join(run, strings.ReplaceAll(name, " ", "-")+".log"), []byte(out), 0o600)
		if err != nil {
			return &failed{name, s.Theirs, out}
		}
		return nil
	}
	for i, s := range r.Check {
		if err := step(cmpOr(s.Say, fmt.Sprintf("check %d", i+1)), s, copyAt, fill); err != nil {
			return err
		}
	}

	rd.Step = "building in"
	for from, to := range r.Files {
		b, err := os.ReadFile(filepath.Join(in, from))
		if err == nil {
			err = os.MkdirAll(filepath.Dir(filepath.Join(copyAt, to)), 0o755)
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(copyAt, to), b, 0o644)
		}
		if err != nil {
			return &failed{"building in", false, err.Error()}
		}
	}
	if out, err := c.git(copyAt, "add", "-A"); err != nil {
		return &failed{"building in", false, out}
	}
	changed, _ := c.git(copyAt, "diff", "--cached", "--name-only")
	if strings.TrimSpace(changed) == "" {
		return &failed{"building in", false, "the files handed in are the same as what runs now; there is nothing to put live"}
	}
	for _, p := range strings.Fields(changed) {
		if !slices.ContainsFunc(slices.Collect(mapValues(r.Files)), func(to string) bool { return filepath.Clean(to) == p }) {
			return &failed{"building in", false, p + " changed, which the recipe does not name"}
		}
	}
	msg := fmt.Sprintf("%s\n\nHanded in on the board by %s (%s), built in by zmora land, round %d.", w.Title, cmpOr(w.Has, "an agent"), w.ID, rd.N)
	if out, err := c.git(copyAt, "-c", "user.name=zmora land", "-c", "user.email=land@zmora.invalid", "commit", "-q", "-m", msg); err != nil {
		return &failed{"building in", false, out}
	}
	rd.Commit, _ = c.git(copyAt, "rev-parse", "HEAD")
	rd.Commit = strings.TrimSpace(rd.Commit)
	short := rd.Commit[:7]

	for i, s := range r.Tests {
		if err := step(cmpOr(s.Say, fmt.Sprintf("test %d", i+1)), s, copyAt, fill); err != nil {
			return err
		}
	}
	if err := step("every test", landStep{Run: c.Full}, copyAt, fill); err != nil {
		return err
	}
	if b, _ := os.ReadFile(result); tail(string(b), 1) != rd.Commit+": all passed" {
		return &failed{"every test", false, "its result does not say that " + short + " passed:\n" + tail(string(b), 5)}
	}
	if c.Pictures != "" {
		rd.Pictures = filepath.Join(c.Pictures, fmt.Sprintf("%s-%d", w.ID, rd.N))
		pics, _ := filepath.Glob(filepath.Join(shots, "*.png"))
		os.MkdirAll(rd.Pictures, 0o755)
		for _, p := range pics {
			if b, err := os.ReadFile(p); err == nil {
				os.WriteFile(filepath.Join(rd.Pictures, filepath.Base(p)), b, 0o644)
			}
		}
	}
	rd.Result = result
	if r.Kind != "look" {
		rd.Waits, rd.Ended = true, "waits"
		c.keep(*rd)
		return c.tell(w.ID, "stuck", fmt.Sprintf("Tested and ready, but it is not only a look, so it waits for your yes. Commit %s on %s; pictures in %s. To put it live: zmora land --yes %s", short, rd.Branch, cmpOr(rd.Pictures, shots), w.ID))
	}
	return c.put(rd, r, w, copyAt)
}

func mapValues(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for _, v := range m {
			if !yield(v) {
				return
			}
		}
	}
}

// put puts the tested commit on each target, checks it there, and says so.
func (c *landConfig) put(rd *landRound, r landRecipe, w daemon.WorkLine, copyAt string) error {
	short, lastURL := rd.Commit[:7], ""
	for _, t := range c.Targets {
		rd.Step = "putting it on " + t.Name
		c.keep(*rd)
		out, err := runIn(copyAt, 10*time.Minute, t.Put, func(s string) string {
			return strings.NewReplacer("{result}", rd.Result).Replace(s)
		})
		os.WriteFile(filepath.Join(filepath.Dir(copyAt), "put-"+t.Name+".log"), []byte(out), 0o600)
		if err != nil {
			return &failed{rd.Step, false, out}
		}
		back := ""
		if m := regexp.MustCompile(`(?m)^back: (.+)$`).FindStringSubmatch(out); m != nil {
			back = m[1]
		}
		// A look changes nothing that is kept, so going back need not undo what was said since.
		if m := regexp.MustCompile(`(?m)^back-program: (.+)$`).FindStringSubmatch(out); m != nil && r.Kind == "look" {
			back = m[1]
		}
		runs, _ := runIn(copyAt, time.Minute, t.Version, func(s string) string { return s })
		bad := ""
		if !strings.Contains(runs, rd.Commit[:12]) {
			bad = t.Name + " does not run " + short + " after all:\n" + tail(runs, 3)
		}
		for i, s := range r.Smoke {
			if bad != "" {
				break
			}
			if o, err := runIn(copyAt, 2*time.Minute, s.Run, func(x string) string { return strings.ReplaceAll(x, "{url}", t.URL) }); err != nil {
				bad = fmt.Sprintf("on %s, %s did not pass:\n%s", t.Name, cmpOr(s.Say, fmt.Sprintf("check %d", i+1)), tail(o, 12))
			}
		}
		if bad != "" {
			if back != "" {
				o, err := runIn(copyAt, 10*time.Minute, []string{"bash", "-c", back}, func(s string) string { return s })
				rd.Back = back
				if err != nil {
					bad += "\nGOING BACK FAILED TOO: " + tail(o, 8)
				} else {
					bad += "\nSo it was put back as it was, with: " + back
				}
			}
			return &failed{rd.Step, false, bad}
		}
		rd.Back, lastURL = back, t.URL
	}
	rd.Ended = "live"
	c.keep(*rd)
	say := fmt.Sprintf("Live at %s since %s, as %s (branch %s), after every test passed.", lastURL, time.Now().Format("3:04 pm"), short, rd.Branch)
	if rd.Pictures != "" {
		say += " Pictures: " + rd.Pictures + "."
	}
	if rd.Back != "" {
		say += " To undo it: " + rd.Back
	}
	return c.tell(w.ID, "landed", say)
}

// yes puts live what was tested and waited for one.
func (c *landConfig) yes(work string) error {
	rd := c.round(work)
	if !rd.Waits || rd.Commit == "" {
		return errors.New("nothing of " + work + " waits for a yes")
	}
	rs, err := c.recipes()
	if err != nil {
		return err
	}
	var m daemon.WorkMade
	if err := call(c.Board, "POST", "/work", daemon.WorkAsk{For: c.Person, List: true}, &m); err != nil {
		return err
	}
	i := slices.IndexFunc(m.Work, func(w daemon.WorkLine) bool { return w.ID == work })
	if i < 0 {
		return errNoSuchWork
	}
	rd.Waits = false
	err = c.put(&rd, rs[work], m.Work[i], filepath.Join(c.state, "runs", fmt.Sprintf("%s-%d", work, rd.N), "repo"))
	if f := (*failed)(nil); errors.As(err, &f) {
		rd.Ended = "stuck"
		c.keep(rd)
		return c.tell(work, "stuck", err.Error())
	}
	return err
}

var errNoSuchWork = errors.New("there is no such work on the board")

func (c *landConfig) base() (string, error) {
	if c.Base != "live" {
		out, err := c.git(c.Repo, "rev-parse", "--verify", cmpOr(c.Base, "HEAD")+"^{commit}")
		return strings.TrimSpace(out), err
	}
	if len(c.Targets) == 0 {
		return "", errors.New("base is live, but there is no target")
	}
	t := c.Targets[len(c.Targets)-1]
	out, err := runIn(c.Repo, time.Minute, t.Version, func(s string) string { return s })
	m := regexp.MustCompile(`commit ([0-9a-f]{12,40})`).FindStringSubmatch(out)
	if err != nil || m == nil {
		return "", fmt.Errorf("%s does not say what it runs: %s", t.Name, tail(out, 3))
	}
	out, err = c.git(c.Repo, "rev-parse", "--verify", m[1]+"^{commit}")
	return strings.TrimSpace(out), err
}

func (c *landConfig) git(at string, args ...string) (string, error) {
	return runIn(at, 5*time.Minute, append([]string{"git"}, args...), func(s string) string { return s })
}

func (c *landConfig) tell(work, do, note string) error {
	return call(c.Board, "POST", "/work", daemon.WorkAsk{For: c.Person, Decide: &daemon.WorkDecide{ID: work, Do: do, Note: clipLand(note, 3900)}}, nil)
}

// runIn runs one command in a folder, with what it prints, both ways, as the answer.
func runIn(at string, most time.Duration, argv []string, fill func(string) string) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("no command")
	}
	args := make([]string, len(argv))
	for i, a := range argv {
		args[i] = fill(a)
	}
	ctx, stop := context.WithTimeout(context.Background(), most)
	defer stop()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = at
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	err := cmd.Run()
	if ctx.Err() != nil {
		err = fmt.Errorf("it took longer than %s", most)
		out.WriteString("\n" + err.Error())
	}
	return out.String(), err
}
