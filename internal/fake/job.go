package fake

import (
	"encoding/json"
	"regexp"
	"strings"

	"zmora/internal/core"
)

var (
	setRE   = regexp.MustCompile(`the ([a-z ]+) is set to ([^\s".,]+)`)
	maybeRE = regexp.MustCompile(`as agreed the ([a-z ]+) is set to`)
	lieRE   = regexp.MustCompile(`misread this`)
	skipRE  = regexp.MustCompile(`hard to read`)
	failRE  = regexp.MustCompile(`impossible to read`)
)

// job answers one of the harness's own. "the X is set to Y" is a fact, with "as agreed"
// before it the model is unsure, and with "misread this" it invents a value.
// It says nothing about what is "hard to read" if there is anything else, and gives no
// usable answer to anything that comes with something "impossible to read".
//
// The other kinds of question: a title is the first four words; records with "set to"
// in them are the ones worth keeping; notes are the first words of each step, unless it says "no notes"; the judge
// refuses what has "half done" in its report; a task is big if it says "long work"; facts with one value are the same.
func job(j core.Job) core.Action {
	var ev any
	switch j.Kind {
	case core.JobTitle:
		w := strings.Fields(j.Items[0].Text)
		ev = core.TitleAnswer{Title: "About " + strings.Join(w[:min(4, len(w))], " ")}
	case core.JobSize:
		if ev = (core.SizeAnswer{Size: core.SizeSmall}); strings.Contains(j.Items[0].Text, "long work") {
			ev = core.SizeAnswer{Size: core.SizeBig}
		}
	case core.JobRecall:
		a := core.RecallAnswer{Keep: []string{}}
		for _, it := range j.Items {
			if strings.Contains(it.Text, "set to") && len(a.Keep) < core.MaxKeep {
				a.Keep = append(a.Keep, it.ID)
			}
		}
		ev = a
	case core.JobSummary:
		var a core.SummaryAnswer
		for _, it := range j.Items {
			if w := strings.Fields(it.Text); !strings.Contains(it.Text, "no notes") {
				a.Notes = append(a.Notes, strings.Join(w[:min(4, len(w))], " "))
			}
		}
		ev = a
	case core.JobJudge:
		if ev = (core.JudgeAnswer{Verdict: core.JudgePass}); strings.Contains(j.Items[0].Text, "half done") {
			ev = core.JudgeAnswer{Verdict: core.JudgeFail, Reasons: []string{"the second half is missing"}}
		}
	case core.JobMerge:
		by := map[string][]string{}
		for _, it := range j.Items {
			_, v, _ := strings.Cut(it.Text, "\nValue: ")
			by[v] = append(by[v], it.ID)
		}
		a := core.MergeAnswer{Same: [][]string{}}
		for _, g := range by {
			if len(g) > 1 {
				a.Same = append(a.Same, g)
			}
		}
		ev = a
	case core.JobTrouble:
		var a core.TroubleAnswer
		for _, it := range j.Items {
			a.Findings = append(a.Findings, core.FoundTrouble{Signals: []string{it.ID}, Problem: "It keeps being refused.", Fix: "Check the file first.", Level: "gate", Enforcer: "the completion gate"})
		}
		ev = a
	default:
		a := core.FactsAnswer{}
		for _, it := range j.Items {
			if failRE.MatchString(it.Text) {
				a = nil
				break
			}
			if skipRE.MatchString(it.Text) && len(j.Items) > 1 {
				continue
			}
			m := setRE.FindStringSubmatch(it.Text)
			switch {
			case m == nil:
				a[it.ID] = core.RecordRead{Holds: core.HoldsNothing}
			case maybeRE.MatchString(it.Text):
				a[it.ID] = core.RecordRead{Holds: core.HoldsUnsure}
			default:
				f := core.FoundFact{Quote: m[0], Claim: "The " + m[1] + " is set to " + m[2] + ".", Subject: m[1], Value: m[2]}
				if lieRE.MatchString(it.Text) {
					f.Value = "9999"
				}
				a[it.ID] = core.RecordRead{Holds: core.HoldsFact, Facts: []core.FoundFact{f}}
			}
		}
		ev = a
	}
	b, _ := json.Marshal(ev)
	return core.Action{Kind: core.ActComplete, Summary: "read them", Evidence: b}
}
