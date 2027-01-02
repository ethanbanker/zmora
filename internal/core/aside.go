package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// An aside is a question the harness puts to a model about a task, beside the
// task's own steps: what is this called, which old records matter, what happened so
// far, is the result what was asked for. It is a Job like those on the board, but
// the task waits for it, and it is charged to the task.
//
// The log has the question's key and what came of it, not the material: that is in
// the log already.
type Aside struct {
	Role     string
	Attempts int
	Open     bool
	Done     bool
	Error    string // why there is no answer
	Pass     bool   // judge only
	Used     string // what the harness made of the answer
	Model    string // the model that answered, when one did
}

// MaxAsides is how often one question is tried.
const MaxAsides = 3

type AsideRequested struct {
	Key string `json:"key"`
	ModelRequested
}

type AsideAnswered struct {
	Key     string `json:"key"`
	Role    string `json:"role"`
	Attempt int    `json:"attempt,omitempty"` // 0: nothing could be asked
	Model   string `json:"model,omitempty"`
	Usage   Usage  `json:"usage"`
	Error   string `json:"error,omitempty"`
	Final   bool   `json:"final,omitempty"` // with an error: do not try again
	Pass    bool   `json:"pass,omitempty"`
	Used    string `json:"used,omitempty"`
}

const (
	EvAsideRequested = "aside.requested"
	EvAsideAnswered  = "aside.answered"

	AsideTitle  = "title"
	AsideRecall = "recall"
	AsideSize   = "size"
)

func AsideJudge(step int) string            { return fmt.Sprintf("judge/%d", step) }
func AsideHistory(attempt, upto int) string { return fmt.Sprintf("history/%d/%d", attempt, upto) }

// AskJudge: the result is complete as far as code can tell, and someone is to read it.
type AskJudge struct{ Step int }

func (t Task) Aside(key string) Aside { return t.Asides[key] }

// Judge verdicts as a parent or a person sees them.
const (
	JudgedPass     = "pass"
	JudgedFail     = "fail"
	JudgedCouldNot = "could-not-check"
)

// JudgeVerdict is the latest finished judge answer on this task: pass,
// fail, or could-not-check, with the judge's reasons and model. Empty
// verdict when no judge was asked or none has finished. The latest one
// counts: a result sent back and rewritten is judged again, and an old
// fail must not brand the rewrite — nor hide behind it if it fails too.
func (t Task) JudgeVerdict() (verdict, why, model string) {
	best := -1
	for k, a := range t.Asides {
		if !a.Done || !strings.HasPrefix(k, "judge/") {
			continue
		}
		var n int
		if _, err := fmt.Sscanf(k, "judge/%d", &n); err != nil || n <= best {
			continue
		}
		best = n
		switch {
		case a.Error != "":
			verdict, why = JudgedCouldNot, a.Error
		case a.Pass:
			verdict, why = JudgedPass, a.Used
		default:
			verdict, why = JudgedFail, a.Used
		}
		model = a.Model
	}
	return verdict, why, model
}

// Shortened is the last step that notes stand in for in this attempt, and the notes.
func Shortened(t Task) (upto int, notes string) {
	for k, a := range t.Asides {
		var from, n int
		if a.Done && a.Error == "" && strings.HasPrefix(k, "history/") {
			if _, err := fmt.Sscanf(k, "history/%d/%d", &from, &n); err == nil && from == t.AttemptStart && n > upto {
				upto, notes = n, a.Used
			}
		}
	}
	return upto, notes
}

// Unshortened is how many summaries of this attempt came to nothing.
func Unshortened(t Task) (n int) {
	for k, a := range t.Asides {
		if a.Done && a.Error != "" && strings.HasPrefix(k, fmt.Sprintf("history/%d/", t.AttemptStart)) {
			n++
		}
	}
	return n
}

// Reminder is what a task gets from memory: what was picked for it, or else what the
// search found; then what fitted it of its notes. A local model sees it only if the
// brief grants memory: there the brief is meant to be complete.
func Reminder(t Task) string {
	if t.Tier == TierHelpers && !in("memory", t.Spec.Capabilities) {
		return ""
	}
	s := t.Spec.Remembered
	if a := t.Asides[AsideRecall]; a.Done && a.Error == "" {
		s = a.Used
	}
	if s != "" && t.Spec.Noted != "" {
		s += "\n"
	}
	return s + t.Spec.Noted
}

func applyAside(t *Task, ev Event, replay bool) error {
	all := make(map[string]Aside, len(t.Asides)+1)
	for k, v := range t.Asides {
		all[k] = v
	}
	t.Asides = all
	if ev.Type == EvAsideRequested {
		p, err := decode[AsideRequested](ev)
		if err != nil {
			return err
		}
		a := all[p.Key]
		if t.State != StateRunning || p.Key == "" || !replay && !IsRole(p.Tier) || a.Done || p.Attempt != a.Attempts+1 {
			return errors.New("not a question to ask now")
		}
		a.Role, a.Attempts, a.Open = p.Tier, p.Attempt, true
		all[p.Key] = a
		return nil
	}
	p, err := decode[AsideAnswered](ev)
	if err != nil {
		return err
	}
	a := all[p.Key]
	if t.State != StateRunning || p.Key == "" || a.Done || a.Open != (p.Attempt > 0) || p.Attempt > 0 && p.Attempt != a.Attempts {
		return errors.New("answer without an open question")
	}
	a.Role, a.Open = p.Role, false
	a.Error, a.Pass, a.Used, a.Model = p.Error, p.Pass, p.Used, p.Model
	a.Done = p.Error == "" || p.Final || a.Attempts >= MaxAsides
	all[p.Key] = a
	if p.Key == AsideTitle && a.Done {
		t.Spec.Untitled = false
		if a.Error == "" {
			t.Spec.Goal = a.Used
		}
	}
	t.Usage.add(p.Usage)
	return nil
}

// Answers of asides.

type TitleAnswer struct {
	Title string `json:"title"`
}

type RecallAnswer struct {
	Keep []string `json:"keep"`
}

type SummaryAnswer struct {
	Notes []string `json:"notes"`
}

type JudgeAnswer struct {
	Reasons []string `json:"reasons"`
	Verdict string   `json:"verdict"`
}

type SizeAnswer struct {
	Size string `json:"size"`
}

type MergeAnswer struct {
	Same [][]string `json:"same"`
}

const (
	MaxTitle = 80
	MaxKeep  = 5
	// MaxNotes bounds what shortened history carries into every later
	// call: 24 notes of 600 bytes is at most ~14KB, where 40 was ~24KB.
	MaxNotes  = 24
	JudgePass = "pass"
	JudgeFail = "fail"
	SizeSmall = "small"
	SizeBig   = "big"
)

// metaTitleWords are words about the titling itself. In a title they are
// only right when the person used them ("fix the task list").
var metaTitleWords = []string{"record", "records", "title", "untitled", "task", "chat"}

// metaTitleWord returns the first meta word in a title that the brief does
// not itself contain, or "".
func metaTitleWord(title, brief string) string {
	words := func(s string) map[string]bool {
		out := map[string]bool{}
		for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return r < 'a' || r > 'z'
		}) {
			out[w] = true
		}
		return out
	}
	inBrief := words(brief)
	for w := range words(title) {
		if in(w, metaTitleWords) && !inBrief[w] {
			return w
		}
	}
	return ""
}

// DisplayGoal is the title a person sees. Titles the tiny side model gave
// one-word chats before the meta gate ("Record Title" for "hello") are
// shown as what was actually said; the log itself is never rewritten.
func DisplayGoal(sp Spec) string {
	if metaTitleWord(sp.Goal, Said(sp)) == "" {
		return sp.Goal
	}
	said := strings.TrimSpace(Said(sp))
	switch strings.Trim(strings.ToLower(said), "!. ") {
	case "hello", "hi", "hey", "hiya", "yo":
		return "Say hello"
	case "thanks", "thank you", "thx":
		return "Say thanks"
	}
	if line, _, _ := strings.Cut(said, "\n"); strings.TrimSpace(line) != "" {
		return strings.TrimSpace(line)
	}
	return sp.Goal
}

// moreProblems is the gate for the answers above.
func (j Job) moreProblems(evidence json.RawMessage) (bad []string) {
	add := func(f string, a ...any) { bad = append(bad, "evidence: "+fmt.Sprintf(f, a...)) }
	known := func(ids []string) {
		for _, id := range ids {
			if _, ok := j.item(id); !ok {
				add("%q is not a record here", id)
			}
		}
	}
	read := func(to any) bool {
		if err := json.Unmarshal(evidence, to); err != nil {
			add("not in the form that was asked for: %v", err)
			return false
		}
		return true
	}
	switch j.Kind {
	case JobTitle:
		var a TitleAnswer
		if read(&a) {
			if s := strings.TrimSpace(a.Title); s == "" || len(s) > MaxTitle || strings.Contains(s, "\n") {
				add("the title must be one line of 1 to %d characters", MaxTitle)
			} else if w := metaTitleWord(s, j.Items[0].Text); w != "" {
				// A tiny model given a one-word brief ("hello") titles the
				// framing instead of the ask: "Record Title", "Give the
				// task in the record a title" (live, Jan 1 2027). Refusing
				// makes it try again with this said plainly; after the last
				// try the brief's own first line stays as the title.
				add("the title is about what the person wants, not about the %s: do not use the word %q, it is not in what they said", w, w)
			} else if x := invented(s, j.Items[0].Text); x != "" {
				add("%q is in the title but not in the task", x)
			}
		}
	case JobRecall:
		var a RecallAnswer
		if read(&a) {
			known(a.Keep)
			if len(a.Keep) > MaxKeep {
				add("at most %d records", MaxKeep)
			}
		}
	case JobSummary:
		var a SummaryAnswer
		if read(&a) {
			if good, _ := j.Notes(a); len(good) == 0 {
				add("no usable note in it")
			}
		}
	case JobJudge:
		var a JudgeAnswer
		if read(&a) {
			switch {
			case a.Verdict != JudgePass && a.Verdict != JudgeFail:
				add("the verdict must be pass or fail")
			case a.Verdict == JudgeFail && strings.TrimSpace(strings.Join(a.Reasons, "")) == "":
				add("fail needs a reason")
			}
		}
	case JobSize:
		var a SizeAnswer
		if read(&a) && a.Size != SizeSmall && a.Size != SizeBig {
			add("the size must be small or big")
		}
	case JobMerge:
		var a MergeAnswer
		if read(&a) {
			seen := map[string]bool{}
			for _, g := range a.Same {
				known(g)
				if len(g) < 2 {
					add("a group has at least two records")
				}
				for _, id := range g {
					if seen[id] {
						add("%s is in two groups", id)
					}
					seen[id] = true
				}
			}
		}
	default:
		add("this kind of job is unknown: %q", j.Kind)
	}
	return bad
}

// itemLabel is the name we gave a step, which some models put before the note on it.
var itemLabel, inBrackets, sentenceEnd = regexp.MustCompile(`(?i)^\[?step ?\d+\]?[:.)] *`), regexp.MustCompile(` ?\([^()]*\)`), regexp.MustCompile(`[.!?]["')]? +["'(]?\p{Lu}`)

func holdsUp(note, source string) string {
	if invented(note, source) == "" {
		return note
	}
	note = inBrackets.ReplaceAllStringFunc(note, func(s string) string {
		if invented(s, source) != "" {
			return ""
		}
		return s
	})
	var kept []string
	for note != "" {
		s := note
		if at := sentenceEnd.FindStringIndex(note); at != nil {
			s = note[:at[0]+1+strings.Index(note[at[0]+1:], " ")]
		}
		if note = strings.TrimSpace(note[len(s):]); invented(s, source) == "" {
			kept = append(kept, s)
		}
	}
	return strings.Join(kept, " ")
}

// shorter cuts a note that is too long where a sentence ends, or else a part of one.
// The larger models write few and long notes; thrown away whole, they took 16 of 120
// things with them that the task needed.
func shorter(n string, most int) (out []string) {
	for len(n) > most {
		at := -1
		for _, end := range []string{". ", "; ", ", "} {
			if at = strings.LastIndex(n[:most], end); at > 0 {
				break
			}
		}
		if at <= 0 {
			break
		}
		out, n = append(out, n[:at+1]), n[at+2:]
	}
	return append(out, n)
}

// Notes are the lines of a summary that hold up. What names a number, path or name
// that is not in what it sums up is cut out: the remark in brackets, else the
// sentence, else the note. The rest of a note is often what the task needs.
func (j Job) Notes(a SummaryAnswer) (good []string, dropped int) {
	var all strings.Builder
	for _, it := range j.Items {
		all.WriteString(it.Text + "\n")
	}
	var notes []string
	for _, n := range a.Notes {
		notes = append(notes, shorter(itemLabel.ReplaceAllString(strings.Join(strings.Fields(n), " "), ""), 600)...)
	}
	for _, n := range notes {
		if len(n) <= 600 {
			n = holdsUp(n, all.String())
		}
		if n == "" || len(n) > 600 || len(good) == MaxNotes {
			dropped++
			continue
		}
		good = append(good, n)
	}
	return good, dropped
}
