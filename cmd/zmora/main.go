package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // quiet hours and schedules need it, also in a bare container

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
	"zmora/internal/hand"
	"zmora/internal/model"
	"zmora/internal/name"
	"zmora/internal/skill"
	"zmora/internal/store"
)

var usage = strings.ReplaceAll(`{me} - runs AI agents on your own machine

  {me} up        starts everything here and prints where to sign in
                  [--work DIR] [--web 127.0.0.1:7780 [--cert FILE --key FILE]]
                  [--show PATHS] [--credentials PATHS] [--hand 127.0.0.1:7711]
                  [--tools FILE] [--browser PATH|auto|none] [--skip-upgrade-backup]
                  [--max-processes N] [--max-memory-mb N] [--max-file-mb N]
                  [--max-tmp-mb N]   limits of each command
                  On an address of your network it answers over http and https, with a
                  certificate it makes itself; --cert and --key use one of yours.

  Or each part by itself, such as for a hand on another machine:
  {me} hand      --dir DIR --work DIR [--addr 127.0.0.1:7711] [--name NAME] [--tls]
                  [--tools FILE] [--browser PATH|auto] [--show PATHS]
                  [--credentials PATHS] [--private PATHS]
                  On any address but this machine's own it serves TLS only, and prints
                  a line to join it with, which works once, for ten minutes.
  {me} daemon    --data DIR --hand-token-file FILE [--hand URL] [--web ADDR [--cert FILE --key FILE]]
                  [--config FILE | --fake-model]
  {me} stop      EMERGENCY STOP: ends running commands, starts nothing until resume
  {me} resume
  {me} approvals what is waiting for a yes or no
  {me} approve ID HASH      HASH is shown by approvals; the first 8 characters are enough
  {me} deny ID [--reason TEXT]
  {me} task create FILE [--profile NAME] [--wait]     FILE is a brief as JSON; - reads stdin
  {me} task list
  {me} task show ID
  {me} task kill ID [--reason TEXT]
  {me} task resolve ID rerun|ran|retry|raise|fail [--note TEXT]
  {me} events    [--task ID]
  {me} watch     ID  follows a task: its steps, and what a running command prints
  {me} recovery
  {me} allow     NUMBER [--as NAME] [--look|--no]  lets in the device that shows this number; --look only says which it is, --no turns it away
  {me} code      [NAME]  makes a short code to sign in with, such as on a phone; it lasts 15 minutes
  {me} token     [NAME]  makes a new sign-in token for somebody who lost theirs
  {me} site      [ADDRESS] [--open | --close]  the address people sign in at with a passkey, such as
                  https://zmora.example.com; --open lets anybody on the internet reach its sign-in
                  page, and ends codes and tokens; --close takes that back; "none" removes it
  {me} start     [on|off]  the guided setup page at /start/; a new data folder starts with it on
  {me} claim     [--for NAME]  makes the link with which the owner of an open site gets in first
  {me} invite    [--owner] [--email ADDRESS] [--with apple|discord|google] [--days N]
                  makes a link for one new person; nobody gets an account without one
  {me} invite    --for NAME  makes a link that gives somebody who is here a new passkey
  {me} invite    list | revoke ID
  {me} agent     NAME [--files] [--web] [--task-usd N] [--day-usd N]  makes a link that connects an agent, such as Muse
  {me} agent     link NAME | remove NAME | list [--for NAME] [--json]
  {me} agent     credit NAME DOLLARS [--until DAY]  what its own plan gives it each day, to use up
  {me} work      list | add TITLE [--about TEXT] [--agent NAME] [--project NAME] [--files A,B] [--size N] [--look] [--lands]
                  the list agents take work from; --about - reads it from standard input
  {me} land      [--config FILE] [--once] [--yes WORK]  what agents hand in, built in, tested, put live and
                  told, by the recipes in land/ of a repository; see cmd/zmora/land.go
  {me} providers which accounts and servers work, and which are resting [--check] [--json]
  {me} providers add KIND --name NAME [--key-fd N] ...   adds a provider of yours; the key is read
                  from a file descriptor, such as --key-fd 0 for standard input
  {me} providers remove ID
  {me} chain     show | set TIER --step PROVIDER/MODEL ...  what each kind of work runs on
  {me} budget    [DOLLARS | none]  what may be spent a day on providers that charge by use
  {me} rules     show | set | common [--for NAME]  limits and questions for tasks
                  These take --as NAME: who makes the change, as on the web page (default
                  $ZMORA_PROFILE, or the only person). Each has --help.
  {me} hands     [--json]  the machines commands run on, and how each is
  {me} hands join [--name NAME]  joins a hand on another machine; paste the line it printed
  {me} hands rename|off|on|remove HAND [NAME]   HAND is its name or id
  {me} hands allow|deny HAND PERSON             lets somebody who is not an owner use it, or not
  {me} schedule  FILE | list | run ID  add a schedule from JSON, list them, or run one now
  {me} import skills DIR --source URL --licence NAME [--notice FILE] [--profile NAME] [--write]
                  brings in skills from elsewhere as drafts; without --write it only says what it would do
  {me} import hermes DIR --profile NAME [--write]
                  brings over persona, skills and scheduled jobs (switched off) of another agent's folder
  {me} costs     tokens and list-price dollars by day, profile and tier
  {me} tidy      [--days N]  moves the steps of tasks that ended N days ago or more to the archive;
                  this also happens by itself once a day
  {me} backup    [--to FILE]  makes a backup now; this also happens by itself once a day
  {me} restore   FILE [--trust]  daemon must be stopped; what is there now is moved aside, not deleted.
                  A backup whose settings start programs needs --trust
  {me} service   install | remove  starts "up" with the machine; install takes the options of up
  {me} rebuild   daemon must be stopped; drops the views and refolds the log
  {me} version   which version this is; also --version
  {me} doctor    [--web ADDR] [--hand ADDR]  checks this machine and says how to fix what is wrong
  {me} refusal-test --model NAME [--model BASELINE] [--url ADDR] [--followup] [--json]
                  asks benign-but-often-refused questions straight at a model
                  server and scores refuse/hedge/comply; /refusal-test in chat
                  adds the helper and chat layers

Client commands take --data DIR (default $ZMORA_DATA, then ~/.zmora).
`, "{me}", name.Command)

// The Makefile sets these. Without them the build says what Go recorded.
var version, commit string

func build() core.Build {
	b := core.Build{Version: version, Commit: commit, Go: runtime.Version()}
	if info, ok := debug.ReadBuildInfo(); ok {
		b.Version = cmp.Or(b.Version, info.Main.Version)
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && b.Commit == "" {
				b.Commit = s.Value[:min(12, len(s.Value))]
			}
		}
	}
	b.Version = cmp.Or(b.Version, "unknown")
	return b
}

func printVersion() {
	b := build()
	fmt.Printf("%s %s\ncommit %s\nbuilt with %s\n", name.Command, b.Version, cmp.Or(b.Commit, "unknown"), b.Go)
}

func defaultData() string {
	if d := os.Getenv("ZMORA_DATA"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	if u, err := user.Current(); home == "" && err == nil {
		home = u.HomeDir // such as from sudo or a timer, which may not set HOME
	}
	return filepath.Join(home, ".zmora")
}

func main() {
	hand.Init()
	if err := run(os.Args[1:]); errors.Is(err, flag.ErrHelp) {
		return
	} else if err != nil {
		fmt.Fprintln(os.Stderr, name.Command+":", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	cmd, args := args[0], args[1:]
	if cmd == "version" || cmd == "--version" {
		printVersion()
		return nil
	}
	if cmd == "land" {
		return landMain(args)
	}
	if cmd == "task" {
		if len(args) == 0 {
			return errors.New("task create|list|show|kill|resolve")
		}
		cmd, args = "task "+args[0], args[1:]
	}
	if cmd == "import" {
		if len(args) == 0 {
			return errors.New("import skills|hermes")
		}
		cmd, args = "import "+args[0], args[1:]
	}
	if subs, ok := subcommands[cmd]; ok {
		if len(args) > 0 && slices.Contains(subs, args[0]) {
			cmd, args = cmd+" "+args[0], args[1:]
		} else if cmd != "providers" && cmd != "hands" {
			return fmt.Errorf("%s %s", cmd, strings.Join(subs, "|"))
		}
	}
	// Positional arguments may come before flags.
	var pos []string
	for len(args) > 0 && !(strings.HasPrefix(args[0], "-") && args[0] != "-") {
		pos, args = append(pos, args[0]), args[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	data := fs.String("data", defaultData(), "data directory")
	describe(fs, cmd)
	need := func(n int, what string) error {
		if len(pos) != n {
			return fmt.Errorf("%s needs %s", cmd, what)
		}
		return nil
	}

	switch cmd {
	case "hand":
		dir := fs.String("dir", "", "ledger directory")
		work := fs.String("work", "", "directory commands run in")
		addr := fs.String("addr", "127.0.0.1:7711", "listen address")
		host, _ := os.Hostname()
		name := fs.String("name", host, "name")
		tools := fs.String("tools", "", "JSON file listing this hand's own tools")
		browser := fs.String("browser", "", "Chrome or Chromium for tasks to use shut in: its path, or auto to look for one; none by default")
		show := fs.String("show", "", "comma-separated paths commands may read besides the system and the workspace")
		creds := fs.String("credentials", "", "comma-separated paths only approved network commands may read")
		private := fs.String("private", "", "comma-separated paths no command may see; checked at start")
		useTLS := fs.Bool("tls", false, "serve TLS on this machine's own address too; on any other it always does")
		trusted := fs.String("trusted", "auto", "honour trusted execution (the owner's own work on the host, private paths masked): auto is yes on this machine only, yes also from other machines, no never")
		limits := limitFlags(fs)
		tlimits := trustedLimitFlags(fs)
		if err := fs.Parse(args); err != nil {
			return err
		}
		if *dir == "" || *work == "" {
			return errors.New("hand needs --dir and --work")
		}
		o := hand.Options{Name: *name, State: *dir, Work: *work, Show: list(*show), Credentials: list(*creds), Private: list(*private), Limits: *limits, TrustedLimits: *tlimits}
		switch *trusted {
		case "auto":
			o.AllowTrusted = hand.Loopback(*addr) && !*useTLS
		case "yes":
			o.AllowTrusted = true
		case "no":
		default:
			return errors.New("--trusted has to be auto, yes or no")
		}
		var err error
		if o.Browser, err = browserFlag(*browser); err != nil {
			return err
		}
		if *tools != "" {
			if err := readTools(*tools, &o); err != nil {
				return err
			}
		}
		return runHand(o, *addr, *useTLS)

	case "daemon":
		handURL := fs.String("hand", "http://127.0.0.1:7711", "hand URL")
		tokenFile := fs.String("hand-token-file", "", "file holding the hand's token")
		config := fs.String("config", "", "people, providers and budgets (default DIR/config.json); keys are kept in keys.json next to it")
		fakeModel := fs.Bool("fake-model", false, "scripted model, for tests")
		web := webFlags(fs, "", "address for the web UI, such as 127.0.0.1:7780; none by default")
		wait := fs.Duration("approval-wait", 0, "how long approvals stay open (default 30m if a task waits for it, else 12h)")
		notify := fs.String("notify", "", "program that gets each notice as JSON on stdin")
		grace := fs.Duration("hand-grace", time.Minute, "how long to wait for an unreachable hand")
		skip := fs.Bool(skipBackup, false, "start without the backup made when another version used the data last")
		if err := errors.Join(fs.Parse(args), web.check()); err != nil {
			return err
		}
		token, err := os.ReadFile(*tokenFile)
		if err != nil {
			return fmt.Errorf("hand token: %w", err)
		}
		cfg, m, err := configured(*data, *config)
		if err == nil {
			err = upgrade(cfg, *skip)
		}
		if err != nil {
			return err
		}
		cfg.HandGrace = *grace
		if *fakeModel {
			m = fake.Model{}
		}
		if *wait > 0 {
			cfg.ApprovalWait = *wait
		}
		if *notify != "" {
			cfg.Notify = []string{*notify}
		}
		return runDaemon(cfg, *web, m, hand.NewClient(*handURL, strings.TrimSpace(string(token))))

	case "task create":
		profile := fs.String("profile", os.Getenv("ZMORA_PROFILE"), "whose task it is (default $ZMORA_PROFILE, or the only person here)")
		wait := fs.Bool("wait", false, "wait until the task stops running")
		if err := fs.Parse(args); err != nil {
			return err
		}
		pos = append(pos, fs.Args()...) // the file may come after the flags too
		if err := need(1, "a brief file"); err != nil {
			return err
		}
		var b []byte
		var err error
		if pos[0] == "-" {
			b, err = io.ReadAll(os.Stdin)
		} else {
			b, err = os.ReadFile(pos[0])
		}
		if err != nil {
			return err
		}
		if !json.Valid(b) {
			return errors.New("the brief is not valid JSON")
		}
		if *profile, err = whose(*data, *profile); err != nil {
			return err
		}
		var out struct{ ID string }
		if err := call(*data, "POST", "/tasks", daemon.CreateRequest{Profile: *profile, Spec: b}, &out); err != nil {
			return err
		}
		fmt.Println(out.ID)
		for *wait {
			var t core.Task
			if err := call(*data, "GET", "/tasks/"+out.ID, nil, &t); err != nil {
				return err
			}
			if core.Settled(t) {
				printTask(t)
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		return nil

	case "task list":
		if err := fs.Parse(args); err != nil {
			return err
		}
		var ts []core.Task
		if err := call(*data, "GET", "/tasks", nil, &ts); err != nil {
			return err
		}
		for _, t := range ts {
			printTask(t)
		}
		return nil

	case "task show":
		if err := errors.Join(need(1, "a task id"), fs.Parse(args)); err != nil {
			return err
		}
		var t json.RawMessage
		if err := call(*data, "GET", "/tasks/"+url.PathEscape(pos[0]), nil, &t); err != nil {
			return err
		}
		return pretty(t)

	case "task resolve":
		note := fs.String("note", "", "note for the task")
		by := fs.String("by", os.Getenv("USER"), "who decided")
		if err := errors.Join(need(2, "a task id and rerun|ran|retry|fail"), fs.Parse(args)); err != nil {
			return err
		}
		var out json.RawMessage
		return call(*data, "POST", "/tasks/"+url.PathEscape(pos[0])+"/resolve", core.Resolved{Decision: pos[1], By: *by, Note: *note}, &out)

	case "task kill", "deny", "approve", "stop", "resume", "approvals":
		return control(cmd, pos, args, fs, data)

	case "events":
		task := fs.String("task", "", "only this task")
		if err := fs.Parse(args); err != nil {
			return err
		}
		var evs []core.Event
		if err := call(*data, "GET", "/events?task="+url.QueryEscape(*task), nil, &evs); err != nil {
			return err
		}
		for _, ev := range evs {
			fmt.Printf("%d %s %s %s %s\n", ev.Seq, ev.TS, ev.TaskID, ev.Type, ev.Payload)
		}
		return nil

	case "watch":
		if err := errors.Join(need(1, "a task id"), fs.Parse(args)); err != nil {
			return err
		}
		return watch(os.Stdout, *data, pos[0], time.Second)

	case "recovery":
		if err := fs.Parse(args); err != nil {
			return err
		}
		var ev core.Event
		if err := call(*data, "GET", "/recovery", nil, &ev); err != nil {
			return err
		}
		return pretty(ev.Payload)

	case "token":
		name := ""
		if len(pos) > 0 {
			name = pos[0]
		}
		if err := fs.Parse(args); err != nil {
			return err
		}
		name, err := whose(*data, name)
		if err != nil {
			return err
		}
		var out struct{ Token string }
		if err := call(*data, "POST", "/people/"+url.PathEscape(name)+"/token", struct{}{}, &out); err != nil {
			return err
		}
		fmt.Printf("%s signs in with: %s\n", name, out.Token)
		return nil

	case "allow":
		who, no, look := fs.String("as", "", ""), fs.Bool("no", false, ""), fs.Bool("look", false, "")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if len(pos) == 0 {
			return errors.New("allow NUMBER [--as NAME]; the number is on the device that asks to sign in")
		}
		in := map[string]any{"number": strings.Join(pos, ""), "person": *who, "look": true}
		var x daemon.Asked
		if *who == "" {
			var names []string
			if err := call(*data, "GET", "/people", nil, &names); err != nil {
				return err
			}
			if len(names) > 0 {
				name, err := whose(*data, "")
				if err != nil {
					return err
				}
				in["person"], *who = name, name
			}
		}
		if *look || !*no && terminal(os.Stdin) {
			if err := call(*data, "POST", "/let-in", in, &x); err != nil {
				return err
			}
			if *look {
				fmt.Printf("%s at %s shows %s.\n", x.Device, x.From, x.Number)
				return nil
			}
			fmt.Printf("%s at %s wants to sign in%s. Let it in? [y/N] ", x.Device, x.From, map[bool]string{true: " to set this up", false: " as " + *who}[*who == ""])
			var yes string
			if fmt.Scanln(&yes); !strings.EqualFold(yes, "y") && !strings.EqualFold(yes, "yes") {
				return errors.New("nothing was done")
			}
		}
		in["look"], in["refuse"] = false, *no
		if err := call(*data, "POST", "/let-in", in, &x); err != nil {
			return err
		}
		if *no {
			fmt.Printf("%s at %s was turned away.\n", x.Device, x.From)
		} else {
			fmt.Printf("%s at %s is signed in%s.\n", x.Device, x.From, map[bool]string{true: "", false: " as " + *who}[*who == ""])
		}
		return nil

	case "start":
		if err := fs.Parse(args); err != nil {
			return err
		}
		set := ""
		if len(pos) > 0 {
			set = pos[0]
		}
		if set != "" && set != "on" && set != "off" {
			return errors.New("say on or off, or nothing to see whether the setup page is on")
		}
		if set != "" {
			err := daemon.ChangeStart(*data, func(st *daemon.Start) error {
				st.On = set == "on"
				if st.On {
					st.Finished = ""
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		st, err := daemon.ReadStart(*data)
		if err != nil {
			return err
		}
		switch {
		case !st.On:
			fmt.Println("The setup page is off.")
		case st.Finished != "":
			fmt.Println("The setup page is on, and was finished at " + st.Finished + "; it is still at /start/ for the owner.")
		default:
			fmt.Println("The setup page is on, at /start/. Home goes there until it is finished.")
		}
		return nil

	case "site":
		open, shut := fs.Bool("open", false, "let anybody on the internet reach the sign-in page"), fs.Bool("close", false, "only devices on your network")
		agents := fs.String("agents", "", "from where agents and programs with a key can come in: home or internet")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if len(pos) > 1 || *open && *shut || !slices.Contains([]string{"", "home", "internet"}, *agents) {
			return errors.New("site [ADDRESS] [--open | --close] [--agents home|internet]")
		}
		var x model.Site
		if err := call(*data, "GET", "/site", nil, &x); err != nil {
			return err
		}
		if len(pos) == 1 || *open || *shut || *agents != "" {
			in := map[string]any{"address": x.Address, "open": (x.Open || *open) && !*shut}
			if *agents != "" {
				in["agents"] = *agents == "internet"
			}
			if len(pos) == 1 {
				if in["address"] = pos[0]; pos[0] == "none" {
					in["address"], in["open"] = "", false
				}
			}
			x = model.Site{} // empty fields are left out of the answer
			if err := call(*data, "POST", "/site", in, &x); err != nil {
				return err
			}
		}
		switch {
		case x.Address == "":
			fmt.Println("No address is set, so passkeys and invites are off.")
		case x.Open:
			fmt.Printf("%s, open to the internet. People sign in only with a passkey.\n", x.Address)
		default:
			fmt.Printf("%s, only for devices on your network.\n", x.Address)
		}
		if x.Open && x.Agents {
			fmt.Println("Agents and programs with a key can come in from the internet too.")
		} else if *agents != "" {
			fmt.Println("Agents and programs with a key come in only from your network.")
		}
		return nil

	case "claim":
		x := daemon.InviteAsk{Claim: true}
		fs.StringVar(&x.For, "for", "", "which owner, if there are several")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if len(pos) > 0 {
			return errors.New("claim [--for NAME]")
		}
		var made daemon.InviteMade
		if err := call(*data, "POST", "/invites", x, &made); err != nil {
			return err
		}
		fmt.Printf("%s\nOpen it in Safari or Chrome and make your passkey. It makes you the owner, works once, until %s.\nWhoever opens it first gets in, so do not send it around. An earlier one no longer works.\n", made.Link, made.Ends)
		return nil

	case "agent":
		x := daemon.AgentAsk{}
		fs.StringVar(&x.For, "for", "", "who it works for (default: the only person here)")
		fs.BoolVar(&x.Rights.Files, "files", false, "it may make and change files")
		fs.BoolVar(&x.Rights.Web, "web", false, "it may read the web")
		fs.BoolVar(&x.Rights.Send, "send", false, "it may ask to send things out; you say yes each time")
		fs.BoolVar(&x.Rights.Whole, "whole", false, "it works in your whole folder, not only in one of its own")
		fs.BoolVar(&x.Rights.Memory, "memory", false, "it knows what you had remembered, and adds to it")
		fs.BoolVar(&x.Rights.External, "external", false, "it lives outside: work handed to it waits in its inbox for it to claim and report")
		fs.StringVar(&x.Rights.Webhook, "webhook", "", "https address pinged when work lands in its inbox")
		fs.Float64Var(&x.Rights.TaskUSD, "task-usd", 1, "most for one task, at list price")
		fs.Float64Var(&x.Rights.DayUSD, "day-usd", 5, "most in a day, at list price")
		fs.IntVar(&x.Days, "days", 0, "how long the account lasts (default: until you remove it)")
		asJSON := fs.Bool("json", false, "with list: print it as JSON")
		until := fs.String("until", "", "with credit: the last day it has it")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if len(pos) == 1 && pos[0] == "list" {
			x.List = true
			var all daemon.AgentMade
			if err := call(*data, "POST", "/agents", x, &all); err != nil {
				return err
			}
			if *asJSON {
				if all.Agents == nil {
					all.Agents = []daemon.AgentLine{}
				}
				b, _ := json.Marshal(all.Agents)
				return pretty(b)
			}
			if len(all.Agents) == 0 {
				fmt.Println("There are no agents.")
			}
			for _, a := range all.Agents {
				fmt.Printf("%s  for %s  %s  %s  $%g a task, $%g a day\n", a.Name, a.Person, a.State, lastUsed(a.Used), a.TaskUSD, a.DayUSD)
			}
			return nil
		}
		if len(pos) == 3 && pos[0] == "credit" {
			c, err := strconv.ParseFloat(strings.TrimPrefix(pos[2], "$"), 64)
			if err != nil {
				return errors.New("agent credit NAME DOLLARS [--until 2027-01-08], with 0 for none")
			}
			x.Name, x.Credit = pos[1], &core.Credit{DayUSD: c}
			if *until != "" {
				d, err := time.ParseInLocation("2006-01-02", *until, time.Local)
				if err != nil {
					return fmt.Errorf("%s is not a day, such as 2027-01-08", *until)
				}
				x.Credit.Ends = d.AddDate(0, 0, 1).UTC().Format(time.RFC3339Nano) // through that day
			}
			if err := call(*data, "POST", "/agents", x, nil); err != nil {
				return err
			}
			fmt.Printf("Noted. %s has $%g of its own for each day.\n", x.Name, c)
			return nil
		}
		if len(pos) == 2 {
			x.Again, x.Remove = pos[0] == "link", pos[0] == "remove"
		}
		if len(pos) == 0 || len(pos) > 2 || len(pos) == 2 && !x.Again && !x.Remove {
			return errors.New("agent NAME [--files] [--web] [--send] [--whole] [--memory] [--task-usd N] [--day-usd N] [--days N], agent link NAME, agent remove NAME, agent credit NAME DOLLARS [--until DAY], or agent list [--for NAME] [--json]")
		}
		x.Name = pos[len(pos)-1]
		var made daemon.AgentMade
		if err := call(*data, "POST", "/agents", x, &made); err != nil {
			return err
		}
		if x.Remove {
			fmt.Printf("%s is turned away. Tasks stopped: %d.\n", x.Name, made.Stopped)
			return nil
		}
		fmt.Printf("%s\nGive this link to %s. It opens it and gets its key; the link works once, for a day.\nIt works for %s. %s.\n", made.Link, x.Name, made.Person, strings.Join(made.Can, ". "))
		return nil

	case "work":
		x := daemon.WorkAsk{}
		fs.StringVar(&x.For, "as", os.Getenv("ZMORA_PROFILE"), "whose list (default: the only person here)")
		fs.StringVar(&x.Work.About, "about", "", "what it is and how to tell that it is done; - reads standard input")
		fs.StringVar(&x.Agent, "agent", "", "only this agent may take it")
		fs.StringVar(&x.Work.Project, "project", "", "the project it belongs to, by name")
		files := fs.String("files", "", "files or folders it changes, with commas between")
		fs.Float64Var(&x.Work.SizeUSD, "size", 0, "roughly what it uses of the agent's own credit, in dollars")
		fs.BoolVar(&x.Work.Look, "look", false, "you want to look at it before it counts as done")
		fs.BoolVar(&x.Work.Lands, "lands", false, "zmora land builds it in, tests it and puts it live, by a recipe in land/, and tells you")
		asJSON := fs.Bool("json", false, "with list: print it as JSON")
		if err := fs.Parse(args); err != nil {
			return err
		}
		var made daemon.WorkMade
		switch {
		case len(pos) == 1 && pos[0] == "list":
			x.List = true
			if err := call(*data, "POST", "/work", x, &made); err != nil {
				return err
			}
			if *asJSON {
				b, _ := json.Marshal(append([]daemon.WorkLine{}, made.Work...))
				return pretty(b)
			}
			for _, w := range made.Work {
				fmt.Printf("%s  %-7s %s%s\n", w.ID, w.State, w.Title, map[bool]string{true: "  (" + w.Has + ")"}[w.Has != ""])
			}
			return nil
		case len(pos) == 2 && pos[0] == "add":
			if x.Work.About == "-" {
				b, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
				if err != nil {
					return err
				}
				x.Work.About = string(b)
			}
			x.Work.Title, x.Work.Areas = pos[1], strings.FieldsFunc(*files, func(c rune) bool { return c == ',' })
			if err := call(*data, "POST", "/work", x, &made); err != nil {
				return err
			}
			fmt.Println(made.ID)
			return nil
		}
		return errors.New("work list [--json], or work add TITLE [--about TEXT] [--agent NAME] [--project NAME] [--files A,B] [--size N] [--look] [--lands]")

	case "invite":
		x := daemon.InviteAsk{}
		fs.BoolVar(&x.Owner, "owner", false, "they see all work, and can invite and remove people")
		fs.StringVar(&x.For, "for", "", "somebody who is here and needs a new passkey")
		fs.StringVar(&x.Email, "email", "", "only for the person with this address")
		fs.StringVar(&x.Kind, "with", "", "they must say who they are with this: apple, discord or google")
		fs.IntVar(&x.Days, "days", 0, "how long it works (default 7)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		switch {
		case len(pos) == 1 && pos[0] == "list":
			var all []daemon.InviteItem
			if err := call(*data, "GET", "/invites", nil, &all); err != nil {
				return err
			}
			for _, i := range all {
				fmt.Printf("%s  %-8s until %s  %s\n", i.ID, map[string]string{"revoked": "taken back"}[i.State]+map[bool]string{true: i.State}[i.State != "revoked"], i.Ends, i.About)
			}
			return nil
		case len(pos) == 2 && pos[0] == "revoke":
			if err := call(*data, "POST", "/invites/"+url.PathEscape(pos[1])+"/revoke", struct{}{}, nil); err != nil {
				return err
			}
			fmt.Println("It no longer works.")
			return nil
		case len(pos) > 0:
			return errors.New("invite [--owner] [--for NAME] [--email ADDRESS] [--with SERVICE] [--days N], invite list, or invite revoke ID")
		}
		var made daemon.InviteMade
		if err := call(*data, "POST", "/invites", x, &made); err != nil {
			return err
		}
		fmt.Printf("%s\nIt works once, until %s. Whoever opens it first gets in, so send it privately.\n", made.Link, made.Ends)
		return nil

	case "code":
		name := ""
		if len(pos) > 0 {
			name = pos[0]
		}
		if err := fs.Parse(args); err != nil {
			return err
		}
		var out struct{ Code string }
		if name == "" {
			if err := call(*data, "POST", "/code", struct{}{}, &out); err != nil {
				return err
			}
			if out.Code != "" {
				fmt.Printf("To set this up, sign in with: %s\nIt works for 15 minutes.\n", out.Code)
				return nil
			}
		}
		name, err := whose(*data, name)
		if err != nil {
			return err
		}
		if err := call(*data, "POST", "/people/"+url.PathEscape(name)+"/code", struct{}{}, &out); err != nil {
			return err
		}
		fmt.Printf("%s signs in with: %s\nIt works three times, for 15 minutes.\n", name, out.Code)
		return nil

	case "providers":
		check := fs.Bool("check", false, "test each account now, such as after signing in again; costs nothing")
		asJSON := fs.Bool("json", false, "show it as JSON")
		if err := fs.Parse(args); err != nil {
			return err
		}
		var ls []model.Status
		method, path := "GET", "/providers"
		if *check {
			method, path = "POST", "/providers/check"
		}
		if err := call(*data, method, path, nil, &ls); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(ls)
		}
		for _, l := range ls {
			state := l.State
			if l.EndUnknown() {
				state += ", it is not known when the sign-in ends"
			} else if l.Expires != "" {
				state += ", signed in until " + l.Expires
			}
			if l.Detail != "" {
				state += ": " + l.Detail
			}
			fmt.Printf("%-24s %-10s %-12s %s\n", l.ID, l.Owner, l.Billing, state)
		}
		return nil

	case "providers signin":
		if err := fs.Parse(args); err != nil {
			return err
		}
		return terminalSignIn(os.Stdin, os.Stdout)

	case "providers add", "providers remove", "chain show", "chain set", "budget", "rules show", "rules set", "rules common":
		return settings(cmd, pos, args, fs, data)

	case "hands", "hands join", "hands rename", "hands off", "hands on", "hands allow", "hands deny", "hands remove":
		return hands(cmd, pos, args, fs, data)

	case "schedule":
		profile := fs.String("profile", os.Getenv("ZMORA_PROFILE"), "whose schedule it is")
		if err := errors.Join(need(1, "a file, list or run"), fs.Parse(args)); err != nil {
			return err
		}
		if pos[0] == "list" {
			var out json.RawMessage
			if err := call(*data, "GET", "/schedules", nil, &out); err != nil {
				return err
			}
			return pretty(out)
		}
		if pos[0] == "run" {
			if err := need(2, "the schedule's id"); err != nil {
				return err
			}
			return call(*data, "POST", "/schedules/"+url.PathEscape(pos[1])+"/run", struct{}{}, nil)
		}
		b, err := os.ReadFile(pos[0])
		if err != nil {
			return err
		}
		in := struct {
			Profile  string
			Schedule core.Schedule
		}{}
		if err := json.Unmarshal(b, &in.Schedule); err != nil {
			return err
		}
		if in.Profile, err = whose(*data, *profile); err != nil {
			return err
		}
		var out struct{ ID string }
		if err := call(*data, "POST", "/schedules", in, &out); err != nil {
			return err
		}
		fmt.Println(out.ID)
		return nil

	case "backup":
		to := fs.String("to", "", "file to write (default: the backup folder)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if *to != "" {
			p, err := filepath.Abs(*to)
			if err != nil {
				return err
			}
			*to = p
		}
		var r core.BackedUp
		if err := daemon.Idle(*data); err == nil { // nobody to ask
			if r.File, err = daemon.Backup(*data, *to); err != nil {
				return err
			}
		} else if err := call(*data, "POST", "/backup", struct{ To string }{*to}, &r); err != nil {
			return err
		}
		fmt.Println(r.File)
		return nil

	case "restore":
		trust := fs.Bool("trust", false, "take settings that start programs, such as notify and claude_bin, as they are in the backup")
		if err := errors.Join(need(1, "a backup file"), fs.Parse(args)); err != nil {
			return err
		}
		x, err := daemon.Restore(*data, pos[0], *trust)
		if err != nil {
			return err
		}
		for _, s := range x.Starts {
			fmt.Println("taken as you trusted it:", s)
		}
		fmt.Printf("%d tasks are back in %s\n", x.Tasks, *data)
		if x.Aside != "" {
			fmt.Printf("what was there before is in %s\n", x.Aside)
		}
		fmt.Println("everybody signs in to the web page again")
		return nil

	case "service":
		if err := need(1, "install or remove"); err != nil {
			return err
		}
		up, err := absTools(args)
		if err != nil {
			return err
		}
		return service(pos[0], up)

	case "up":
		home, _ := os.UserHomeDir()
		work := fs.String("work", filepath.Join(home, "zmora-work"), "folder that tasks work in")
		web := webFlags(fs, "127.0.0.1:7780", "address for the web UI; use this machine's own address to reach it from others. "+
			"It answers over https there too; plain http can be read by others on the network")
		addr := fs.String("hand", "127.0.0.1:7711", "address between the daemon and its hand; change it to run two on one machine")
		show := fs.String("show", "", "comma-separated paths commands may read besides the system and the work folder")
		creds := fs.String("credentials", "", "comma-separated paths only approved network commands may read")
		tools := fs.String("tools", "", "JSON file listing tools of your own for the hand; see the guide")
		browser := fs.String("browser", "auto", "Chrome or Chromium for tasks to use shut in: its path, auto to look for one, or none")
		skip := fs.Bool(skipBackup, false, "start without the backup made when another version used the data last")
		limits := limitFlags(fs)
		if err := errors.Join(fs.Parse(args), web.check()); err != nil {
			return err
		}
		file, err := toolsFlag(*tools)
		if err != nil {
			return err
		}
		return startUp(*data, *work, *web, *addr, *show, *creds, file, *browser, *skip, *limits)

	case "import skills":
		source := fs.String("source", "", "where the skills come from, such as the address of their repository")
		licence := fs.String("licence", "", "the licence they may be used under, such as MIT")
		notice := fs.String("notice", "", "file with the licence text (default: a LICENSE file in or above each skill's folder)")
		profile := fs.String("profile", "", "whose they are (default: everybody's)")
		write := fs.Bool("write", false, "write them; without it, only say what would be done")
		if err := errors.Join(need(1, "the folder of the skills"), fs.Parse(args)); err != nil {
			return err
		}
		return importSkills(os.Stdout, *data, pos[0], skill.Upstream{Source: *source, Licence: *licence}, *notice, *profile, *write)

	case "import hermes":
		profile := fs.String("profile", "", "whose it becomes")
		write := fs.Bool("write", false, "do it; without it, only say what would be done")
		if err := errors.Join(need(1, "the folder of the other program, such as ~/.hermes"), fs.Parse(args)); err != nil {
			return err
		}
		return importHermes(os.Stdout, *data, pos[0], *profile, *write)

	case "costs":
		if err := fs.Parse(args); err != nil {
			return err
		}
		var rows []store.CostRow
		if err := call(*data, "GET", "/costs", nil, &rows); err != nil {
			return err
		}
		printCosts(rows)
		var work daemon.SharedWork
		if err := call(*data, "GET", "/costs/shared", nil, &work); err != nil {
			return err
		}
		printShared(work)
		return nil

	case "tidy":
		days := fs.Int("days", model.DefaultKeepDays, "how long ago a task has to have ended")
		if err := fs.Parse(args); err != nil {
			return err
		}
		var r core.Tidied
		if err := call(*data, "POST", "/tidy", struct{ Days int }{*days}, &r); err != nil {
			return err
		}
		fmt.Printf("%d tasks and %d records archived; the log went from %d to %d KB\n", r.Tasks, r.Events, r.Before>>10, r.After>>10)
		return nil

	case "rebuild":
		if err := fs.Parse(args); err != nil {
			return err
		}
		return rebuild(*data)

	case "refusal-test":
		return refusalTest(args)

	case "doctor":
		web := fs.String("web", "127.0.0.1:7780", "address of the web UI, as given to up")
		addr := fs.String("hand", "127.0.0.1:7711", "address of the hand, as given to up")
		if err := fs.Parse(args); err != nil {
			return err
		}
		return checkUp(*data, *web, *addr)
	}
	if cmd == "help" || cmd == "--help" || cmd == "-h" {
		fmt.Println(usage)
		return nil
	}
	return fmt.Errorf("unknown command %q\n\n%s", cmd, usage)
}

// limitFlags are what one command may use, for hand and up alike.
func limitFlags(fs *flag.FlagSet) *hand.Limits {
	d, l := hand.DefaultLimits, &hand.Limits{}
	fs.IntVar(&l.Processes, "max-processes", d.Processes, "processes one command may have at once")
	fs.Int64Var(&l.MemoryMB, "max-memory-mb", d.MemoryMB, "memory one process of a command may write to, in MB")
	fs.Int64Var(&l.FileMB, "max-file-mb", d.FileMB, "largest file a command may write, in MB")
	fs.Int64Var(&l.TmpMB, "max-tmp-mb", d.TmpMB, "all of a task's /tmp, in MB; a command that grows it past this is stopped")
	return l
}

func trustedLimitFlags(fs *flag.FlagSet) *hand.Limits {
	d, l := hand.DefaultTrustedLimits, &hand.Limits{}
	fs.IntVar(&l.Processes, "trusted-max-processes", d.Processes, "processes a trusted command may have at once (counted for the whole user)")
	fs.Int64Var(&l.MemoryMB, "trusted-max-memory-mb", d.MemoryMB, "memory one process of a trusted command may write to, in MB")
	fs.Int64Var(&l.FileMB, "trusted-max-file-mb", d.FileMB, "largest file a trusted command may write, in MB")
	return l
}

// limitArgs gives limits back as flags.
func limitArgs(l hand.Limits) []string {
	return []string{"--max-processes", fmt.Sprint(l.Processes), "--max-memory-mb", fmt.Sprint(l.MemoryMB),
		"--max-file-mb", fmt.Sprint(l.FileMB), "--max-tmp-mb", fmt.Sprint(l.TmpMB)}
}

func list(s string) (out []string) {
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// control is what a person does to running work.
func control(cmd string, pos, args []string, fs *flag.FlagSet, data *string) error {
	by := fs.String("by", os.Getenv("USER"), "who decided")
	reason := fs.String("reason", "", "why")
	want := map[string]int{"task kill": 1, "deny": 1, "approve": 2}[cmd]
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(pos) != want {
		return fmt.Errorf("%s needs %d arguments\n\n%s", cmd, want, usage)
	}
	switch cmd {
	case "stop":
		var out struct{ Stopped int }
		if err := call(*data, "POST", "/halt", core.Halted{By: *by, Reason: *reason}, &out); err != nil {
			return err
		}
		fmt.Printf("stopped: %d running commands ended; nothing starts until: "+name.Command+" resume\n", out.Stopped)
		return nil
	case "resume":
		return call(*data, "POST", "/resume", core.Halted{By: *by}, nil)
	case "task kill":
		return call(*data, "POST", "/tasks/"+url.PathEscape(pos[0])+"/kill", core.Killed{By: *by, Reason: *reason}, nil)
	case "approvals":
		var ts []core.Task
		if err := call(*data, "GET", "/tasks", nil, &ts); err != nil {
			return err
		}
		for _, t := range ts {
			if in, ok := core.Next(t).(core.AwaitDecision); ok {
				a := in.Approval
				fmt.Printf("%s %s  %s %s  until %s  %s\n", t.ID, a.Hash[:8], a.Class, a.Tool, a.ExpiresAt, t.Spec.Goal)
				if len(a.Command) > 0 {
					fmt.Printf("  runs: %q\n", a.Command)
				}
				fmt.Printf("  input: %s\n", daemon.Visible(string(a.Input)))
				for _, f := range a.Files {
					fmt.Printf("  names: %s, %d bytes, sha256 %s\n", daemon.Visible(f.Path), f.Size, f.Sum)
				}
			}
		}
		return nil
	}
	var t core.Task
	if err := call(*data, "GET", "/tasks/"+url.PathEscape(pos[0]), nil, &t); err != nil {
		return err
	}
	in, ok := core.Next(t).(core.AwaitDecision)
	if !ok {
		return errors.New("this task is not waiting for an approval")
	}
	d := daemon.Decision{CallID: in.Approval.CallID, Decision: core.Deny, Shown: in.Approval.Hash, By: *by, Reason: *reason}
	if cmd == "approve" {
		if len(pos[1]) < 8 || !strings.HasPrefix(in.Approval.Hash, pos[1]) {
			return errors.New("the hash does not match what is waiting now; look again with: " + name.Command + " approvals")
		}
		d.Decision = core.Approve
	}
	return call(*data, "POST", "/tasks/"+t.ID+"/decide", d, nil)
}

func printCosts(rows []store.CostRow) {
	var calls, localCalls, out, localOut, estimated int
	var cost float64
	fmt.Printf("%-10s  %-8s %-12s %-18s %-12s %6s %9s %9s %9s\n", "day", "profile", "tier", "model", "billing", "calls", "in", "out", "list $")
	for _, r := range rows {
		fmt.Printf("%-10s  %-8s %-12s %-18s %-12s %6d %9d %9d %9.4f\n", r.Day, r.Profile, r.Tier, r.Model, r.Billing, r.Calls, r.TokensIn, r.TokensOut, r.CostUSD)
		calls, out, cost, estimated = calls+r.Calls, out+r.TokensOut, cost+r.CostUSD, estimated+r.EstimatedCalls
		if r.Billing == model.Free {
			localCalls, localOut = localCalls+r.Calls, localOut+r.TokensOut
		}
	}
	if calls > 0 && out > 0 {
		fmt.Printf("total: %d calls, %d tokens out, $%.4f at list price; local share: %d%% of calls, %d%% of tokens out\n",
			calls, out, cost, 100*localCalls/calls, 100*localOut/out)
		if estimated > 0 {
			fmt.Printf("%d of those calls had estimated usage (the provider reported none), so the totals are not exact\n", estimated)
		}
	}
}

func printShared(w daemon.SharedWork) {
	if len(w.Tasks) == 0 {
		return
	}
	fmt.Printf("\nwork split among helpers:\n%-8s %6s %8s %8s %18s %8s %6s\n", "at once", "tasks", "helpers", "rounds", "rounds per helper", "time", "local")
	for _, g := range w.Widths {
		at := fmt.Sprintf("%d-%d", max(1, g.From), g.To)
		if g.To == 0 {
			at = fmt.Sprintf("%d+", g.From)
		} else if g.To == 1 {
			at = "1"
		}
		fmt.Printf("%-8s %6d %8.1f %8.1f %18.2f %7.0fs %5d%%\n", at, g.Tasks, g.Helpers, g.Rounds, g.PerHelp, g.WallS, g.LocalPct)
	}
}

func printTask(t core.Task) {
	line := fmt.Sprintf("%s  %-8s %-12s %3d steps  $%.4f  %s", t.ID, t.State, t.Tier, core.StepCount(t), t.Usage.CostUSD, t.Spec.Goal)
	if t.Reason != "" {
		line += "  [" + t.Reason + ": " + t.Detail + "]"
	}
	fmt.Println(line)
}

func pretty(raw json.RawMessage) error {
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", "  "); err != nil {
		return err
	}
	fmt.Println(b.String())
	return nil
}

func rebuild(data string) error {
	if _, err := os.Stat(filepath.Join(data, "zmora.db")); err != nil {
		return err
	}
	lock, err := daemon.Lock(data)
	if err != nil {
		return err
	}
	defer lock.Close()
	// The columns the stored views hold, before opening adds any this
	// version knows: comparing over all of them would call every
	// view-schema change "the views differ from the log" — the v0.2.14
	// update crash-loop, in the very command meant to check a log.
	var held map[string][]string
	if peek, err := store.Peek(filepath.Join(data, "zmora.db")); err == nil {
		held, _ = peek.ViewColumns()
		peek.Close()
	}
	st, err := store.Open(filepath.Join(data, "zmora.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	before, err := st.DumpViewsOnly(held)
	if err != nil {
		return err
	}
	if err := daemon.CheckLog(st); err != nil {
		return err
	}
	tasks, err := st.Rebuild(nil)
	if err != nil {
		return err
	}
	after, err := st.DumpViewsOnly(held)
	if err != nil {
		return err
	}
	fmt.Printf("rebuilt %d tasks, %d view rows from the log\n", len(tasks), strings.Count(after, "\n"))
	if before != after {
		return errors.New("views DIFFERED from the log and were replaced")
	}
	fmt.Println("views identical before and after")
	return nil
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// webAt is where the web UI listens, and its certificate if it has one.
type webAt struct{ Addr, Cert, Key string }

func webFlags(fs *flag.FlagSet, addr, help string) *webAt {
	w := &webAt{}
	fs.StringVar(&w.Addr, "web", addr, help)
	fs.StringVar(&w.Cert, "cert", "", "certificate file for the web UI, in PEM; with --key it is served over HTTPS")
	fs.StringVar(&w.Key, "key", "", "private key file of --cert, in PEM")
	return w
}

func (w webAt) check() error {
	if (w.Cert == "") != (w.Key == "") {
		return errors.New("--cert and --key go together: give both, or neither")
	}
	if w.Cert != "" && w.Addr == "" {
		return errors.New("--cert and --key are for the web UI; give --web too")
	}
	return nil
}

func runDaemon(cfg daemon.Config, web webAt, m model.Models, h *hand.Client) error {
	e, err := daemon.Open(cfg, m, h)
	if err != nil {
		return err
	}
	defer e.Close()
	if e.IndexAside != "" {
		fmt.Println(name.Command + " daemon: " + e.IndexAside)
	}
	sock := filepath.Join(cfg.DataDir, "zmora.sock")
	if len(sock) > 107 {
		return fmt.Errorf("data directory path is too long for a unix socket (%d characters, limit 107): %s", len(sock), sock)
	}
	os.Remove(sock) // the lock is ours, so any socket here is stale
	old := syscall.Umask(0o177)
	ln, err := net.Listen("unix", sock)
	syscall.Umask(old)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: e.API(), ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	servers := []*http.Server{srv}
	if web.Addr != "" {
		tokenFile := filepath.Join(cfg.DataDir, "web-token")
		token, err := secret(tokenFile)
		if err != nil {
			return err
		}
		key, err := daemon.SessionKey(cfg.DataDir)
		if err != nil {
			return err
		}
		var tc *tls.Config
		var phone *daemon.Authority
		if web.Cert == "" {
			if phone, err = daemon.OpenAuthority(cfg.DataDir, append(slices.Clone(cfg.Settings.Config().WebNames), cfg.Settings.Config().Public().Names()...)); err != nil {
				return fmt.Errorf("the certificate for phones: %w", err)
			}
		} else {
			pair, err := tls.LoadX509KeyPair(web.Cert, web.Key)
			if err != nil {
				return fmt.Errorf("the certificate for the web UI: %w", err)
			}
			tc = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
		}
		wln, err := net.Listen("tcp", web.Addr)
		if err != nil {
			return err
		}
		handler, err := e.Web(name.App, daemon.WebOptions{Token: token, Key: key, Listen: wln.Addr().String(), TLS: tc != nil, Phone: phone})
		if err != nil {
			wln.Close()
			return err
		}
		scheme := "http"
		if tc != nil {
			wln, scheme = tls.NewListener(wln, tc), "https"
		} else {
			wln = daemon.Both(wln, &tls.Config{GetCertificate: phone.CertFor, MinVersion: tls.VersionTLS12})
		}
		ws := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
		go ws.Serve(wln)
		servers = append(servers, ws)
		fmt.Printf(name.Command+" daemon: web UI on %s://%s\n", scheme, wln.Addr())
		site := cfg.Settings.Config().Public()
		if site.Address != "" {
			fmt.Printf("  People sign in at %s\n", site.Address)
		}
		if nobody := len(cfg.Settings.Config().People) == 0; nobody && site.Open {
			fmt.Printf("\n  Nobody is here yet. Run \"%s claim\" for the link that makes you the owner.\n\n", name.Command)
		} else if nobody {
			// A log is read by more people, and later, than a terminal.
			how := "Run \"" + name.Command + " code\" for a code to sign in with"
			if st, err := os.Stdout.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
				how = "Sign in with this code: " + e.FirstCode() + "\n  It works for 15 minutes; \"" + name.Command + " code\" makes another"
			}
			fmt.Printf("\n  Open that address to set it up. %s.\n  The token in %s works too.\n\n", how, tokenFile)
		}
	}
	ctx, stop := signalContext()
	defer stop()
	fmt.Println(name.Command+" daemon: listening on", sock)
	err = e.Run(ctx)
	// Shut the HTTP servers down gracefully, in-flight requests first.
	// Close() (and process exit) tore down keep-alive connections mid-
	// request, which LAN clients saw as connection resets on every
	// restart/update (measured Dec 29). Shutdown stops accepting, lets
	// requests in flight finish, and closes idle connections cleanly;
	// anything still running after the grace is closed.
	shutdownServers(servers, 5*time.Second)
	return err
}

// shutdownServers gracefully shuts each server down within grace in total,
// then closes whatever is left. Split out so the restart behaviour is
// testable without a daemon.
func shutdownServers(servers []*http.Server, grace time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	for _, srv := range servers {
		if err := srv.Shutdown(ctx); err != nil {
			srv.Close()
		}
	}
}

// secret reads a token, making one the first time.
func secret(file string) (string, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		b = []byte(hex.EncodeToString(raw))
		err = os.WriteFile(file, b, 0o600)
	}
	if err == nil && len(strings.TrimSpace(string(b))) < 16 {
		err = fmt.Errorf("%s: too short for a token", file)
	}
	return strings.TrimSpace(string(b)), err
}

func runHand(o hand.Options, addr string, useTLS bool) error {
	if !hand.Loopback(addr) {
		if err := hand.CheckListen(addr); err != nil {
			return err
		}
	}
	dir := o.State
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("another hand is using %s", dir)
	}
	tokenFile := filepath.Join(dir, "token")
	o.Network = useTLS || !hand.Loopback(addr)
	if !o.Network {
		if o.Token, err = secret(tokenFile); err != nil {
			return err
		}
	}
	s, err := hand.NewServer(o)
	if err != nil {
		return err
	}
	ln, err := handListener(s, dir, addr, o.Network)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signalContext()
	defer stop()
	go func() { <-ctx.Done(); srv.Close() }()
	if !o.Network {
		fmt.Printf(name.Command+" hand: listening on http://%s, token in %s\n", ln.Addr(), tokenFile)
	}
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func call(data, method, path string, in, out any) error {
	wait := 30 * time.Second
	if path == "/tidy" || path == "/backup" {
		wait = 0 // a year of records takes minutes the first time
	}
	c := &http.Client{Timeout: wait, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(data, "zmora.sock"))
		}}}
	defer c.CloseIdleConnections()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "http://zmora"+path, body)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("daemon not reachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		var e struct{ Error string }
		json.NewDecoder(resp.Body).Decode(&e)
		return errors.New(e.Error)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// lastUsed shows a time as date and minutes, in local time.
func lastUsed(ts string) string {
	if ts == "" {
		return "never used"
	}
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return "used " + ts
	}
	return "used " + t.Local().Format("2006-01-02 15:04")
}
