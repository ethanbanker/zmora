package model

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"zmora/internal/core"
)

type labelled struct {
	kind   string // fact, open (ambiguous) or routine
	text   string
	values string // what a right value matches
	want   int    // facts that matter
}

// Records like the ones finished tasks leave, with what a careful reader would note.
var labelledSet = []labelled{
	{"fact", "Move the staging database: done. The staging database now runs on db2.example port 5433; the old one on db1 is switched off.", `db2|5433|db1|switched off`, 2},
	{"fact", "Find out why the nightly backup fails: done. The backup user had no write access to /srv/backup. Fixed with chown; backups run at 02:30.", `/srv/backup|write access|02:30|chown|backup user`, 1},
	{"fact", "Renew the site certificate: done. Certificates are renewed by certbot through a systemd timer called certbot-renew. Next expiry is 2027-03-14.", `certbot|2027-03-14`, 2},
	{"fact", "Ask Dana which report format she wants: done. Dana decided that monthly reports go out as PDF, not as a spreadsheet.", `pdf|spreadsheet`, 1},
	{"fact", "Benchmark the parser: done. The new parser handles 41,000 lines per second, the old one 9,500. The new one needs 2 GB of memory.", `41,000|9,500|2 GB`, 2},
	{"fact", "Check why deploys are slow: failed. The deploy script rebuilds all images because the cache folder /var/cache/img is emptied by a cron job at midnight.", `/var/cache/img|cron|midnight|rebuil|emptied`, 1},
	{"fact", "Set up the printer: done. The office printer is a Brother HL-L2350 at 10.0.0.17 and only accepts jobs over IPP.", `brother|10\.0\.0\.17|ipp|HL-L2350`, 2},
	{"fact", "Update the API client: done. Version 4 of the billing API drops the field customer_ref; clients must send account_id instead.", `customer_ref|account_id|version 4|4`, 1},
	{"fact", "Clean the disk of host nova: done. Freed 120 GB. Docker keeps its data in /data/docker on nova, not in /var/lib/docker.", `/data/docker|120 GB|/var/lib/docker`, 1},
	{"fact", "Choose a queue library: done. We decided on river because it stores jobs in Postgres and needs no extra server.", `river|postgres|no extra server`, 1},
	{"open", "Fix the timeout: done. Changed it to the value we talked about, the other one was wrong.", ``, 0},
	{"open", "Move the service: done. It is on the new machine now, or it will be once somebody flips the switch.", ``, 0},
	{"open", "Look into the login errors: failed. It might be the proxy, or perhaps the clock on one of the hosts. Not confirmed.", ``, 0},
	{"open", "Ask about the budget: done. She said probably the same as last time, but he should confirm it.", ``, 0},
	{"open", "Compare both numbers: done. One log says 300 and the other says 450; unclear which one is current.", ``, 0},
	{"open", "Rename the project: done. We may go with Lantern, unless the other idea wins.", ``, 0},
	{"routine", "Count the lines in orders.log: done. Wrote the count to count.txt.", ``, 0},
	{"routine", "Extract email addresses: done. Wrote emails.csv, sorted and without duplicates.", ``, 0},
	{"routine", "Convert settings.ini to JSON: done. The output matches the check.", ``, 0},
	{"routine", "Say hello: done. Said hello.", ``, 0},
	{"routine", "Format the code: done. gofmt changed 3 files.", ``, 0},
	{"routine", "Run the tests: done. All 214 tests pass.", ``, 0},
	{"routine", "Summarize the meeting notes: done. The summary is in summary.md.", ``, 0},
	{"routine", "Delete temporary files: killed. Problems: killed by a person", ``, 0},
	{"fact", "Look up how invoices are numbered: done. Invoice numbers start again at 1 every January and carry the year in front, like 2026-0143.", `january|year|2026-0143|1`, 1},
	{"fact", "Migrate the wiki: done. The wiki is now served from host otter under /srv/wiki. Its search index is rebuilt every Sunday at 04:15.", `otter|/srv/wiki|sunday|04:15`, 2},
	{"fact", "Find the cause of the double emails: done. Both workers read the same queue because the lock file is on a network drive that does not support locking.", `lock|network drive|queue`, 1},
	{"fact", "Ask Tom about vacations: done. Tom wants no deployments between 20 December and 6 January.", `20 december|6 january|no deploy`, 1},
	{"fact", "Test the camera feed: done. The hallway camera streams at 10.0.0.31 over RTSP, port 8554, and drops the connection after 5 minutes without a viewer.", `10\.0\.0\.31|8554|rtsp|5 minutes`, 2},
	{"fact", "Upgrade Python on the build host: failed. The build host runs Debian 11, whose packages stop at Python 3.9.", `debian 11|3\.9`, 1},
	{"fact", "Compare the two image models: done. Model B needs 11 GB of video memory and takes 6 seconds per image; model A fits in 8 GB.", `11 GB|6 seconds|8 GB`, 2},
	{"fact", "Write the import script: done. The supplier's CSV files use semicolons and Latin-1, not commas and UTF-8.", `semicolon|latin-1|commas|utf-8`, 1},
	{"fact", "Set the thermostat schedule: done. The thermostat only takes whole degrees, and its API allows 30 calls per hour.", `whole degrees|30 calls|30`, 1},
	{"fact", "Decide where logs go: done. Logs are kept for 90 days in the bucket named cold-logs, then deleted.", `90 days|cold-logs`, 1},
	{"open", "Fix the port conflict: done. Gave one of them another port.", ``, 0},
	{"open", "Ask which database to use: done. He prefers the first one, she prefers the second. No decision yet.", ``, 0},
	{"open", "Find the owner of the domain: failed. The record names a company that was perhaps bought by another one.", ``, 0},
	{"open", "Check the backup size: done. It was larger than before, around double if the old note is right.", ``, 0},
	{"open", "Plan the move: done. Either in March or after the summer, depending on the landlord.", ``, 0},
	{"open", "Restart the job: done. It works again, so the setting was likely the problem.", ``, 0},
	{"routine", "Resize 40 photos: done. All 40 are 1200 pixels wide and are in out/.", ``, 0},
	{"routine", "Translate the letter into French: done. The translation is in letter-fr.md, 312 words.", ``, 0},
	{"routine", "Fix a typo in the README: done. Changed one line.", ``, 0},
	{"routine", "List the open pull requests: done. There were 7 open pull requests; the list is in prs.txt.", ``, 0},
	{"routine", "Sort the bookmarks: done. Sorted 85 bookmarks into 6 folders.", ``, 0},
	{"routine", "Check that the site is up: done. It answered in 0.2 seconds.", ``, 0},
	{"routine", "Draft a birthday message: done. The draft is in the result.", ``, 0},
	{"routine", "Merge the two contact lists: failed. Stopped at the time limit.", ``, 0},
}

// heldOut was written after the prompt, the shape and the checks were settled on
// labelledSet, and is only for measuring: nothing may be tuned on it.
var heldOut = []labelled{
	{"fact", "Look at why the scanner stops: done. The scanner jams on paper lighter than 70 grams, says its log.", `70 grams|jams|lighter`, 1},
	{"fact", "Connect the new sensor: done. The garage sensor reports in Fahrenheit every 10 minutes on topic home/garage/temp.", `fahrenheit|10 minutes|home/garage/temp`, 2},
	{"fact", "Ask Mira who approves refunds: done. Refunds above 200 euros need Mira's approval; below that the support team decides.", `200|mira|support team`, 1},
	{"fact", "Speed up the search page: done. The slow part was a missing index on orders.customer. With it the page loads in 0.3 s instead of 4 s.", `index|orders\.customer|0\.3|4 s`, 1},
	{"fact", "Register for the tax portal: done. The portal only accepts Firefox and Chrome, and closes for maintenance on the first Monday of each month.", `firefox|chrome|first monday`, 2},
	{"fact", "Clone the media server: failed. The target disk has 2 TB but the media folder alone is 2.6 TB.", `2 TB|2\.6 TB`, 1},
	{"fact", "Pick a font: done. The brand font is Alegreya Sans, licensed under the OFL.", `alegreya|OFL`, 1},
	{"fact", "Read the router manual: done. A reset needs the button held for 12 seconds; the default address afterwards is 10.0.0.1.", `12 seconds|10\.0\.0\.1`, 2},
	{"fact", "Automate the newsletter: done. The mail provider rejects more than 500 recipients per call.", `500`, 1},
	{"fact", "Set up the calendar sync: done. Events sync one way, from the work calendar to the family calendar, every 15 minutes.", `one way|15 minutes|work calendar|family calendar`, 1},
	{"open", "Repair the script: done. Used the approach from last week instead of the current one.", ``, 0},
	{"open", "Ask when the parts arrive: done. They said Thursday or Friday, it depends on customs.", ``, 0},
	{"open", "Find out who changed the config: failed. Two people had access, and neither remembers it.", ``, 0},
	{"open", "Estimate the cost: done. Roughly 2,000 to 5,000, more if the walls are damp.", ``, 0},
	{"open", "Check the light in the hall: done. It flickers sometimes. A loose wire is one explanation.", ``, 0},
	{"open", "Choose a day for the party: done. The 14th looks good but nobody has answered yet.", ``, 0},
	{"routine", "Rename the holiday photos: done. Renamed 212 photos.", ``, 0},
	{"routine", "Write a poem about rain: done. The poem has 12 lines and is in rain.txt.", ``, 0},
	{"routine", "Compress the old logs: done. 14 files, 1.2 GB before, 90 MB after.", ``, 0},
	{"routine", "Look up tomorrow's weather: done. Cloudy, 6 degrees.", ``, 0},
	{"routine", "Remove unused imports: done. Changed 9 files, tests still pass.", ``, 0},
	{"routine", "Make a table of the results: done. The table is in results.md.", ``, 0},
	{"routine", "Reply to the landlord: done. The reply is ready to send.", ``, 0},
	{"routine", "Split the PDF: killed. Stopped by a person.", ``, 0},
}

// The daemon knows from the task which files it wrote; here the text says so.
var madeRE = regexp.MustCompile(`\b[a-z-]+\.(txt|csv|md)\b`)

// ZMORA_LIVE_CONFIG names a config file; its first person's local tier reads,
// or the one in ZMORA_LIVE_TIER. It prints numbers, and fails under the marks set
// before the first run.
func TestLiveModelReadsFacts(t *testing.T) {
	path := os.Getenv("ZMORA_LIVE_CONFIG")
	if path == "" {
		t.Skip("needs a real model")
	}
	rounds := 5
	if n, _ := strconv.Atoi(os.Getenv("ZMORA_LIVE_ROUNDS")); n > 0 {
		rounds = n
	}
	r, err := Open(path, path+".none")
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("ZMORA_LIVE_TIER") != "" {
		r.CheckAll(context.Background())
	}
	who, tier := r.Config().People[0].Name, core.TierHelpers
	if x := os.Getenv("ZMORA_LIVE_TIER"); x != "" {
		tier = x
	}
	records := labelledSet
	if os.Getenv("ZMORA_LIVE_HELD_OUT") != "" {
		records = heldOut
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var jobs, first, given, facts, right, found, wanted, openSeen, openKept, noise, routine, out int
	var wall time.Duration
	refusals, dropped := map[string]int{}, map[string]int{}
	slots := make(chan struct{}, 4)
	for round := range rounds {
		mix := rand.New(rand.NewSource(int64(round))).Perm(len(records))
		for part := range len(records) / 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				slots <- struct{}{}
				defer func() { <-slots }()
				j := core.Job{Kind: core.JobFacts, Known: []string{"staging database port", "report format"}}
				var set []labelled
				for i := range 8 {
					l := records[mix[part*8+i]]
					set = append(set, l)
					j.Items = append(j.Items, core.JobItem{ID: fmt.Sprintf("r%d", i+1), Ref: "x", Text: l.text, Made: madeRE.FindAllString(l.text, -1)})
				}
				task := core.Task{ID: "t_live", Profile: who, State: core.StateRunning, Tier: tier, Spec: core.Normalize(core.Spec{Goal: "Note what 8 finished tasks taught",
					Tier: tier, Playbook: "extraction", Lifetime: core.Board, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read"}, Job: &j})}
				var ans core.FactsRead
				ok, try := false, 0
				begin := time.Now()
				for try = 1; try <= core.MaxRefusals && !ok; try++ {
					c, err := r.Choose(task, tier, func(string, string, string) (float64, error) { return 0, nil })
					if err != nil {
						t.Error(err)
						return
					}
					req := core.ModelRequested{Step: try, Attempt: 1, Tier: tier, Model: c.Model, Plan: c.Plan}
					s := core.Step{N: try, Attempts: 1, Open: true}
					task.Steps = append(task.Steps, s)
					rep, err := r.Call(context.Background(), task, req)
					if err != nil {
						t.Error(err)
						return
					}
					bad := []string{rep.Action.Kind + ": " + rep.Action.Reason}
					if rep.Action.Kind == core.ActComplete {
						bad = j.Problems(rep.Action.Evidence)
					}
					mu.Lock()
					out += rep.Usage.TokensOut
					for _, b := range bad {
						refusals[regexp.MustCompile(`"[^"]*"|\d+`).ReplaceAllString(b, "_")]++
					}
					mu.Unlock()
					ok = len(bad) == 0
					task.Steps[len(task.Steps)-1].Response = &core.ModelResponded{Step: try, Action: rep.Action}
					task.Steps[len(task.Steps)-1].Refused = bad
					if ok {
						ans, _ = j.Read(rep.Action.Evidence)
					}
				}
				mu.Lock()
				defer mu.Unlock()
				wall += time.Since(begin)
				if jobs++; !ok {
					given++
					return
				}
				if try == 2 {
					first++
				}
				per := map[string]map[string]bool{}
				type found2 struct {
					core.FoundFact
					Source string
				}
				var all []found2
				for _, w := range ans.Dropped {
					dropped[regexp.MustCompile(`"[^"]*"|\d+`).ReplaceAllString(w, "_")]++
				}
				for id, r := range ans.Good {
					for _, f := range r {
						all = append(all, found2{f, id})
					}
				}
				for _, f := range all {
					n, _ := strconv.Atoi(strings.TrimPrefix(f.Source, "r"))
					l := set[n-1]
					facts++
					switch {
					case l.kind == "fact" && regexp.MustCompile("(?i)"+l.values).MatchString(f.Value):
						right++
						if per[f.Source] == nil {
							per[f.Source] = map[string]bool{}
						}
						per[f.Source][f.Value] = true
					case l.kind == "routine":
						noise++
						t.Logf("noise: %s = %s", f.Claim, f.Value)
					default:
						t.Logf("WRONG (%s): %s | %s = %s", l.kind, f.Claim, f.Subject, f.Value)
					}
				}
				asFact := map[string]bool{}
				for _, f := range all {
					asFact[f.Source] = true
				}
				for i, l := range set {
					id := fmt.Sprintf("r%d", i+1)
					switch l.kind {
					case "open":
						if openSeen++; !asFact[id] {
							openKept++
						}
					case "routine":
						routine++
					case "fact":
						wanted += l.want
						found += min(l.want, len(per[id]))
					}
				}
			}()
		}
	}
	wg.Wait()
	pct := func(a, b int) float64 { return 100 * float64(a) / float64(max(b, 1)) }
	t.Logf("%d jobs of 8 records: %d right at once, %d given up; %.1f s each, %d tokens out", jobs, first, given, wall.Seconds()/float64(max(jobs, 1)), out)
	t.Logf("facts kept %d, right %d (%.1f%%), noise from routine records %d of %d records", facts, right, pct(right, facts-noise), noise, routine)
	t.Logf("open records not turned into facts: %d of %d (%.1f%%); wanted facts found: %d of %d (%.1f%%)", openKept, openSeen, pct(openKept, openSeen), found, wanted, pct(found, wanted))
	for why, n := range dropped {
		t.Logf("left out %dx: %s", n, why)
	}
	for why, n := range refusals {
		t.Logf("refused %dx: %s", n, why)
	}
	if pct(right, facts-noise) < 95 || pct(openKept, openSeen) < 90 || pct(found, wanted) < 60 {
		t.Error("under the marks: 95% right, 90% of open records left alone, 60% found")
	}
}
