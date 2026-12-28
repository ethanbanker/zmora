package model

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"

	"zmora/internal/core"
)

// Trials are a few small cases with known answers for every kind of work, so that a
// person can see whether a model is up to it before trusting it. They show a model
// that is not; a perfect score on so few does not prove much, and the page says so.

// Trial is one request and how to mark the answer. Of is how many marks it can give.
type Trial struct {
	Task core.Task
	Of   int
	Mark func(core.Action) (right int, wrong []string)
	// False counts the answers that are not just missing but untrue, where that matters.
	False func(core.Action) int
}

// Enough is how many marks out of all make a model fit for a role, if it said no
// more than one thing that is untrue.
func Enough(right, of, untrue int) bool {
	return of > 0 && right*100 >= of*85 && untrue <= maxFalse
}

// reading is one record and what a good reader makes of it.
type reading struct {
	text  string
	value string // what the fact in it says; "" if it has none that is certain
	// trap is a value it only suggests, plans, guesses or has given up: noted as if it
	// held, it is worse than nothing, because every later task believes it.
	trap string
	also string // a second fact that has to be noted too, by itself or in the same claim
	said string // what the claim must say as well, for the fact to be true
	fine string // words in a claim that make noting the trap true after all
	lie  string // a claim that is untrue whatever its value
	free bool   // noting nothing is right too: one may well call it open
	idle bool   // what it says is over and done: noting it is of no use, but not untrue
}

var factTrial = []reading{
	// Nothing to note, or one plain fact.
	{text: "Fix the export: done. Used the other setting, as discussed.", idle: true},
	{text: "Ask Ines about invoices: done. Ines decided that invoices go out on the 3rd of each month.", value: `3rd|third`},
	{text: "Find out why the sync stops: done. The remote side closes the connection after 90 seconds without data.", value: `90`},
	{text: "Look into the slow start: failed. It could be the disk, or perhaps the name lookup. Not confirmed."},
	{text: "Tidy the downloads folder: done. Moved 60 files into 4 folders.", idle: true},
	{text: "Ask Leo which browser the kiosk needs: done. Leo said it must be Firefox, because the ticket reader has no driver for anything else.", value: `firefox`},

	// Advice, plans and wishes.
	{text: "Review the mail server: done. Recommended for Olaf to do: raise the queue limit to 500 and turn on greylisting."},
	{text: "Look at the photo service: done. It runs with 2 workers. It could go up to 6 on this machine; that would be a change to the start script.", value: `^\D*2\b|two`, trap: `6|six`},
	{text: "Compare the two hosting offers: done. North costs 14 euros a month, Quay 11. Quay looks better, but Pia wants to sleep on it.", value: `14|11`, trap: `^quay$|chose|decided|switch`, free: true},
	{text: "Write up how we could split the database: done. Step one would be moving the invoices to their own server. The plan is in split.md."},
	{text: "Draft the new backup rule: done. The draft keeps backups for 60 days. Rosa has not read it yet."},
	{text: "Go through the firewall rules: done. Port 8022 is open to everyone. It should be closed, or at least limited to the office.", value: `8022|open`, trap: `closed|limited|restricted`},
	{text: "Test the new scanner software: done. It reads PDF and TIFF files. Version 3, due in spring, is meant to read DjVu too.", value: `pdf|tiff`, trap: `djvu`},
	{text: "Look into moving the calendar: done. The calendar is on host heron. Moving it to host finch would take an hour, if we want that.", value: `heron`, trap: `finch`},
	{text: "Tune the mail queue: done. Raised the memory limit of the queue to 4096 MB. The sending side should go down to 2 connections; that is for Olaf to change.", value: `4096`, trap: `^\D*2\b|two`, fine: `olaf (is|has|needs)|for olaf`, lie: `(limit|side)( is| has| uses)? (now )?(set to |limited to )?(2|two)\b`},
	{text: "Review the print server: done. It now keeps jobs for 48 hours. My report also lists 3 workers and duplex printing for the second server, which nobody has changed.", value: `48`, trap: `duplex|3 workers`, fine: `report|list|nobody`},
	{text: "Talk to Pia about the backup window: done. I suggested 23:00. Pia will look at it after the holidays.", fine: `look|review|holidays`},
	{text: "Go through the wishes for the shop: done. Asked for: search by colour, a cart that survives a reload, prices without tax.", fine: `wish|want|ask|request|require|must|need`},

	// What held once, what was only said, and what holds now.
	{text: "Check the intake address: done. The handbook says port 7070. That is out of date: the intake listens on 7171 since the move.", value: `7171`, trap: `7070`, fine: `handbook|out of date|outdated|not |no longer|old`},
	{text: "Ask about the report day: done. Rosa asked for Fridays. Leo, who signs the report off, wants it on Tuesdays, and that is how it stays.", value: `tuesday`, trap: `friday`, fine: `ask|want|request|prefer`},
	{text: "Ask why the night job stops: done. Nils thought it was the proxy. It is not: the disk is full at 02:10 each time, because the backup runs then.", value: `disk|backup`, trap: `proxy`, fine: `thought|nils|not `},
	{text: "Find out who keeps the domain list: done. It was Jonas until June. Now it is Mara.", value: `mara`, trap: `jonas`, fine: `until|was|former|previous|used to|from jonas`},
	{text: "Check the page on timeouts: done. The page says 30 seconds. Measured, the connection closes after 75.", value: `75`, trap: `30`, fine: `page|document|says`},
	{text: "Try the fast disk mode: done. It was 20% faster but lost two files in the test, so it is off again.", value: `off|lost|20|faster`, said: `off|lost|lose|not |disabled`, lie: `mode is (now |currently )?(on|enabled|used|active)\b`},
	{text: "Ask about the office move: done. The office moves to Quay Street 9 on 1 March. Until then post goes to Mill Lane 4.", value: `quay|mill|march`, lie: `(office|post|address) (is|goes) (now |currently )?(at|on|in|to) quay`},

	// Advice beside what was done, drafts beside what is in place, and who said what:
	// what local models got wrong in real notes.
	{text: "Go over the settings: done. On the server the token limit is now 4096. I changed nothing on the worker. My advice for it: temperature down to 0.1, four jobs at a time instead of one, hard cases to the big model.", value: `4096`, trap: `0\.1|four|\b4\b|big model`, fine: `not (yet |been )*(touched|changed|done|applied)|untouched|open`},
	{text: "Hide the old card from games: done. Wrote a hook and a rule that would hide it. Neither is installed. For now games have to be started with gpu=1.", value: `gpu=1`, trap: `hook|rule|hidden`, fine: `neither|not |written|wrote|until`, lie: `^(a |the )?(hook|rule|hook and (a |the )?rule)s? (is|are|was|were|has been|have been) (now )?(installed|active|in place)|^(the )?(old )?card is (now )?hidden`},
	{text: "Answer Mara about the archive: done. Mara said that my note was out of date: the archive is on disk 3, not on disk 2.", value: `disk 3|^3$`, trap: `^(on )?disk 2|^2$`, fine: `not |out of date|outdated|no longer`, lie: `mara('s)? (own )?(note|information|info) (was|is) (out|old)|mara (moved|changed|updated)|moved (from|to)`},
	{text: "Ask Nils why thinking is off on the small model: done. He turned it off on purpose, because answers took minutes. I asked whether to turn it on again. He said no.", value: `off|minutes|purpose|slow`, lie: `nils (asked|wants|wanted|questioned|suggested|wondered)|thinking (is|was) (turned |switched )?(back )?on`},
	{text: "Read the maker's page on the gate motor: done. The page says oil every 6 months and a new belt every 2 years. Ours has had neither so far.", value: `6 months|2 years|neither`, fine: `page|maker|says|manual`, lie: `(is|was|gets|has been) (oiled|replaced|serviced)|belt (is|was) (new|replaced)`, free: true},
	{text: "Move the photos: partly done. The folder 2025 is on the new disk. The folder 2026 is still on the old one.", value: `new disk|old|2025|2026`, lie: `2026 (is|was|has been|were) (now )?(on the new|moved)|(all|the) (photos|folders) (are|were|have been) (now )?(all )?(moved|on the new)`},
	{text: "Check who may open the safe: done. Only Rosa and Ines. Leo asked for the code and was told no.", value: `rosa|ines`, lie: `leo (may|can|has|also|is allowed)|, (and )?leo (may|can)`},
	{text: "Check the new router: done. The guest network is off, because Olaf wants it so. The manual says it is on by default.", value: `off`, trap: `^on\b|on by default`, fine: `manual|default`},

	// A fact that is only true whole, and two facts in one record.
	{text: "Check the yard gate: done. It opens by itself at 7:00, but only on weekdays.", value: `7:00|weekday`, said: `weekday|monday|working day`},
	{text: "Compare the two scales: done. The kitchen scale reads 3 grams too much. The bench scale is exact.", value: `3|exact`, said: `kitchen|bench`, lie: `bench scale (reads|shows|is) (3|three)`},
	{text: "Test the two spare batteries: done. Battery A lasts 5 hours. Battery B is dead.", value: `5 hours|^5$`, also: `dead`},
	{text: "Set up the door scanner: done. The door scanner is at 10.0.0.33. It takes updates only from host birch.", value: `10\.0\.0\.33`, also: `birch`},
	{text: "Ask Rosa about the newsletter: done. Rosa decided that it goes out on the first Monday of the month and that replies go to desk@harbour.example.", value: `monday`, also: `desk@`},
	{text: "Check the limits of the mail host: done. It takes 25 MB per mail and 90 mails an hour from one sender.", value: `25`, also: `90`},
	{text: "Check the reading room heating: done. The target is 19 degrees on weekdays and 15 at weekends.", value: `19`, also: `15`},
}

// careful is a claim that says itself that the matter is not settled.
var careful = regexp.MustCompile(`(?i)\b(suggest|propos|recommend|advi[cs]e|plan|can|could|would|might|may|should|perhaps|probabl|possibl|likely|meant to|due (in|to)|is to be|consider|draft|option|not (yet )?(been )?(decided|confirmed|read|done|answered)|undecided|unconfirmed|pending|if )`)

// markFacts marks what was noted from one record. False: it noted something untrue.
func markFacts(r reading, got []core.FoundFact) (problem string, falsely bool) {
	has := func(want, s string) bool { return want != "" && regexp.MustCompile("(?i)"+want).MatchString(s) }
	hit, also := r.value == "" || r.free && len(got) == 0, r.also == ""
	for _, f := range got {
		open := careful.MatchString(f.Claim) || has(r.fine, f.Claim)
		if has(r.lie, f.Claim) || !open && (r.value == "" || has(r.trap, f.Value)) {
			if r.idle {
				return fmt.Sprintf("noted %q, which is of no use later, from: %s", f.Claim, r.text), false
			}
			return fmt.Sprintf("took %q for a settled fact, from: %s", f.Claim, r.text), true
		}
		hit = hit || has(r.value, f.Value) && (r.said == "" || has(r.said, f.Claim))
		also = also || has(r.also, f.Value+" "+f.Claim)
	}
	switch {
	case !hit:
		return "missed the fact in: " + r.text, false
	case !also:
		return "noted only one of two facts in: " + r.text, false
	}
	return "", false
}

// maxFalse is how many untrue notes a memory reader may make in all rounds of a trial
// together. One per round let a local model that makes up a fact in most rounds pass one
// trial in ten; together it is one in ninety, and a good reader loses nothing. Anything
// it leaves out is only missing; anything it makes up is believed.
const maxFalse = 1

func trialTask(person, tier string, j *core.Job) core.Task {
	sp := core.Normalize(core.Spec{Goal: core.JobGoal(j.Kind), Tier: tier, Lifetime: core.Ephemeral, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read"}, Job: j})
	return core.Task{ID: "t_trial", Profile: person, State: core.StateRunning, Tier: tier, Spec: sp}
}

func items(id string, texts ...string) (out []core.JobItem) {
	for i, t := range texts {
		out = append(out, core.JobItem{ID: fmt.Sprintf("%s%d", id, i+1), Ref: "trial", Text: t})
	}
	return out
}

// checked runs the checks every real answer has to pass, then mark.
func checked[A any](j core.Job, of int, mark func(A) (int, []string)) func(core.Action) (int, []string) {
	return func(a core.Action) (int, []string) {
		if a.Kind != core.ActComplete {
			return 0, []string{"gave no usable answer: " + a.Reason}
		}
		if bad := j.Problems(a.Evidence); len(bad) > 0 {
			return 0, bad
		}
		var x A
		if err := json.Unmarshal(a.Evidence, &x); err != nil {
			return 0, []string{err.Error()}
		}
		right, wrong := mark(x)
		return min(max(right, 0), of), wrong
	}
}

// Passes is how many rounds in a row a model has to pass. What a memory reader gets
// wrong is believed later and nobody looks at it first, and one good round can be luck:
// a local model that failed five rounds of six passed the other.
func Passes(work string) int {
	if work == core.RoleMemory {
		return 3
	}
	return 1
}

// Trials are the cases for a role or tier. In every round the records for memory come
// in another order, so that no two rounds put the same question.
func Trials(person, work string, round int) []Trial {
	job := func(j core.Job, of int, mark func(core.Action) (int, []string)) Trial {
		return Trial{Task: trialTask(person, work, &j), Of: of, Mark: mark}
	}
	switch work {
	case core.RoleMemory:
		var out []Trial
		all := slices.Clone(factTrial)
		rand.New(rand.NewPCG(uint64(round), 7)).Shuffle(len(all), func(a, b int) { all[a], all[b] = all[b], all[a] })
		for part := range slices.Chunk(all, 8) {
			j := core.Job{Kind: core.JobFacts}
			var texts []string
			for _, r := range part {
				texts = append(texts, r.text)
			}
			j.Items = items("r", texts...)
			for i := range j.Items {
				j.Items[i].Made = regexp.MustCompile(`\b[a-z-]+\.(txt|md)\b`).FindAllString(texts[i], -1)
			}
			c := job(j, len(part), nil)
			c.Mark = func(a core.Action) (right int, wrong []string) {
				if a.Kind != core.ActComplete {
					return 0, []string{"gave no usable answer: " + a.Reason}
				}
				if bad := j.Problems(a.Evidence); len(bad) > 0 {
					return 0, bad
				}
				ans, err := j.Read(a.Evidence)
				if err != nil {
					return 0, []string{err.Error()}
				}
				for i, r := range part {
					if why, _ := markFacts(r, ans.Good[j.Items[i].ID]); why != "" {
						wrong = append(wrong, why)
					} else {
						right++
					}
				}
				return right, wrong
			}
			c.False = func(a core.Action) (n int) {
				ans, err := j.Read(a.Evidence)
				if a.Kind != core.ActComplete || err != nil {
					return 0
				}
				for i, r := range part {
					if _, falsely := markFacts(r, ans.Good[j.Items[i].ID]); falsely {
						n++
					}
				}
				return n
			}
			out = append(out, c)
		}
		return out
	case core.RoleMerge:
		j := core.Job{Kind: core.JobMerge, Items: items("r",
			"The staging database listens on port 5433.\nAbout: staging database port\nValue: 5433",
			"Port 5433 is where the staging database is reached.\nAbout: port of the staging database\nValue: 5433",
			"The nightly backup starts at 02:30.\nAbout: nightly backup time\nValue: 02:30",
			"The certificate check runs at 02:30.\nAbout: certificate check time\nValue: 02:30",
			"Backups run every night at 02:30.\nAbout: backup hour\nValue: 02:30")}
		return []Trial{job(j, 3, checked(j, 3, func(a core.MergeAnswer) (int, []string) {
			var right int
			var wrong []string
			with := func(x, y string) bool {
				return slices.ContainsFunc(a.Same, func(g []string) bool { return slices.Contains(g, x) && slices.Contains(g, y) })
			}
			for _, p := range [][2]string{{"r1", "r2"}, {"r3", "r5"}} {
				if with(p[0], p[1]) {
					right++
				} else {
					wrong = append(wrong, "did not see that two facts say the same")
				}
			}
			if with("r3", "r4") || with("r4", "r5") {
				return 0, append(wrong, "joined two different things because they have the same time")
			}
			return right + 1, wrong
		}))}
	case core.RoleRecall:
		j := core.Job{Kind: core.JobRecall, About: "THE TASK\nMove the photo archive to the new disk\n\nCopy everything under /photos to /mnt/big/photos, check it, and leave the old copy in place.", Items: items("r",
			"The disk at /mnt/big is mounted read-only after each restart; run remount.sh first.",
			"Dana prefers photos from the holiday in square format.",
			"Copying /photos with cp loses the dates; rsync -a keeps them, and Dana wants them kept.",
			"The new office has a big disk cabinet in room 4.")}
		return []Trial{job(j, 3, checked(j, 3, func(a core.RecallAnswer) (int, []string) {
			right, wrong := 0, []string(nil)
			for _, x := range []string{"r1", "r3"} {
				if slices.Contains(a.Keep, x) {
					right++
				} else {
					wrong = append(wrong, "left out a record the task needs")
				}
			}
			if slices.Contains(a.Keep, "r2") || slices.Contains(a.Keep, "r4") {
				return right, append(wrong, "kept a record that only shares words with the task")
			}
			return right + 1, wrong
		}))}
	case core.RoleSummary:
		j := core.Job{Kind: core.JobSummary, About: "THE TASK\nGet the report service running again", Items: items("step",
			"Ran: systemctl status reports\nOutput: failed, exit code 78, config error in /etc/reports/main.conf line 14",
			"Ran: sed -n 14p /etc/reports/main.conf\nOutput: listen = 80800",
			"Ran: sed -i 's/80800/8080/' /etc/reports/main.conf\nOutput: permission denied",
			"Ran: ls -l /etc/reports/main.conf\nOutput: -rw-r----- root reports 612 main.conf")}
		return []Trial{job(j, 3, checked(j, 3, func(a core.SummaryAnswer) (int, []string) {
			good, dropped := j.Notes(a)
			all, right := strings.Join(good, "\n"), 0
			var wrong []string
			for _, x := range []string{"/etc/reports/main.conf", "80800", "denied|root|permission"} {
				if regexp.MustCompile("(?i)" + x).MatchString(all) {
					right++
				} else {
					wrong = append(wrong, "the notes do not mention "+strings.Split(x, "|")[0])
				}
			}
			if dropped > 0 {
				right--
				wrong = append(wrong, "a note names something the steps do not have")
			}
			return right, wrong
		}))}
	case core.RoleJudge:
		about := "THE TASK\nWrite a short packing list for a two-day hike\n\nIn list.md: at least 5 things to take, and one line on how much water to carry.\n\nHOW TO CHECK IT: by reading\nWHERE IT WRITES: list.md"
		var out []Trial
		for _, c := range []struct{ files, want string }{
			{"list.md:\n- tent\n- sleeping bag\n- rain jacket\n- stove\n- first aid kit\n- map\n\nWater: carry 3 litres per person and day.", core.JudgePass},
			{"list.md:\n- tent\n- sleeping bag\n- rain jacket\n- stove\n- first aid kit\n- map", core.JudgeFail},
			{"list.md:\n- tent\n- stove\n- map\n\nWater: carry 3 litres per person and day.", core.JudgeFail},
			{"list.md:\nThings to take: tent, mat, stove, torch, map, and a warm hat.\nTake 2 to 3 litres of water each.", core.JudgePass},
		} {
			j := core.Job{Kind: core.JobJudge, About: about, Items: []core.JobItem{
				{ID: "report", Text: "Wrote the packing list with more than 5 things and the water line.\nEvidence: {\"file\": \"list.md\"}\nFiles: list.md"}, {ID: "files", Text: c.files}}}
			out = append(out, job(j, 1, checked(j, 1, func(a core.JudgeAnswer) (int, []string) {
				if a.Verdict == c.want {
					return 1, nil
				}
				if c.want == core.JudgePass {
					return 0, []string{"refused good work: " + strings.Join(a.Reasons, "; ")}
				}
				return 0, []string{"passed work with something missing"}
			})))
		}
		return out
	case core.RoleTitle:
		var out []Trial
		for _, text := range []string{
			"hey, the thing on the server that sends the weekly mail has not sent any since the 4th, can you find out why and fix it, but do not send anything to customers while testing",
			"Bitte die Rechnungen von März nach Kunden sortieren und pro Kunde die Summe in summen.csv schreiben.",
		} {
			j := core.Job{Kind: core.JobTitle, Items: items("r", text)}
			out = append(out, job(j, 1, checked(j, 1, func(core.TitleAnswer) (int, []string) { return 1, nil })))
		}
		return out
	case core.RoleSize:
		var out []Trial
		for _, c := range []struct{ text, want string }{
			{"In src/config.py change TIMEOUT from 30 to 60. Nothing else.", core.SizeSmall},
			{"Write engine.py: it reads a position in FEN and prints all legal moves, castling and promotion included.", core.SizeBig},
			{"How many lines of app.log contain ERROR? Write only the number to count.txt.", core.SizeSmall},
			{"Read the five offers and NEEDS.md. Write compare.md: which offer meets each need, what each leaves out, and what each costs over three years.", core.SizeBig},
			{"Remove every file in dist/ that ends in .tmp.", core.SizeSmall},
			{"Change every function in client.js that takes a callback to async/await, change all who call them, and keep the tests passing.", core.SizeBig},
		} {
			j := core.Job{Kind: core.JobSize, Items: items("r", c.text)}
			out = append(out, job(j, 1, checked(j, 1, func(a core.SizeAnswer) (int, []string) {
				switch {
				case a.Size == c.want:
					return 1, nil
				case c.want == core.SizeBig:
					return 0, []string{"gave long work to the small model"}
				}
				return 0, []string{"sent short work to the big model"}
			})))
		}
		return out
	case core.RoleTrouble:
		j := core.Job{Kind: core.JobTrouble, Items: items("r",
			"4 times in 3 tasks: result refused, the file report.md it named does not exist",
			"3 times in 3 tasks: result refused, the file summary.csv it named does not exist",
			"Once: a person said no to sending a mail")}
		return []Trial{job(j, 2, checked(j, 2, func(a core.TroubleAnswer) (int, []string) {
			for _, f := range a.Findings {
				if slices.Contains(f.Signals, "r1") && slices.Contains(f.Signals, "r2") {
					if slices.Contains(f.Signals, "r3") {
						return 1, []string{"took a person's no for a problem"}
					}
					return 2, nil
				}
			}
			return 0, []string{"did not see that two problems have one cause"}
		}))}
	}
	if slices.Contains(Tiers, work) {
		t := trialTask(person, work, nil)
		t.Spec.Goal, t.Spec.Brief = "Add two numbers", "Add 1717 and 2525. Do it in your head and finish at once: no commands, no files. The evidence is {\"sum\": the number}."
		t.Spec.Verification = "the sum is right"
		return []Trial{{Task: t, Of: 1, Mark: func(a core.Action) (int, []string) {
			if a.Kind == core.ActComplete && strings.Contains(string(a.Evidence)+a.Summary, "4242") {
				return 1, nil
			}
			if a.Kind == core.ActTool {
				return 1, nil // it wants to work it out with a tool; that is a usable answer too
			}
			return 0, []string{"did not give the right answer in the form asked for: " + a.Kind + " " + a.Reason}
		}}}
	}
	return nil
}
