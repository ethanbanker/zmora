package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"zmora/internal/daemon"
	"zmora/internal/model"
	"zmora/internal/name"
)

// Providers, chains, budgets and rules from the command line. Each change is sent
// to the daemon as the values the browser's form posts, and checked there by the
// same code. A key is read from a file descriptor, never from an argument.

var subcommands = map[string][]string{
	"providers": {"add", "remove", "signin"},
	"chain":     {"show", "set"},
	"rules":     {"show", "set", "common"},
	"hands":     {"join", "rename", "off", "on", "allow", "deny", "remove"},
}

// help is what --help says about each command, before its options.
var help = map[string]string{
	"providers":        "{me} providers [--check] [--json]\n\nLists every provider here and how it is doing.",
	"providers add":    "{me} providers add KIND --name NAME [options]\n\nAdds a provider of yours and tests it; the test costs nothing. KIND is one of:\n  " + kindList() + "\nA key is read from a file descriptor: --key-fd 0 reads it from standard input,\nsuch as: {me} providers add openai --name OpenAI --key-fd 0 < keyfile",
	"providers signin": "{me} providers signin\n\nSigns in to a Claude subscription from a terminal: it shows a link to open on any\ndevice, and asks for the code that page shows. The sign-in is then offered on the\nsetup page and under Providers. Run it as the user the service runs as.",
	"providers remove": "{me} providers remove ID\n\nRemoves a provider of yours, and takes it out of every order it is in.",
	"chain show":       "{me} chain show [--json]\n\nShows what each kind of work runs on, in the order it is tried.",
	"chain set":        "{me} chain set TIER --step PROVIDER/MODEL[,option=value...] ... [options]\n\nSets what one kind of work runs on, first choice first. What is not given stays as\nit is; --empty takes every step away. TIER is one of: " + strings.Join(workIDs(), ", ") + ".\nOptions of a step: max_tokens, temperature, effort, context, price_in, price_out;\nprices are dollars per million tokens. A provider that charges by use is only\nused with prices and a daily budget.",
	"budget":           "{me} budget [DOLLARS | none] [--json]\n\nShows or sets what may be spent a day on providers that charge by use. With none,\nnothing that charges by use runs.",
	"rules show":       "{me} rules show [--for NAME] [--json]\n\nShows the limits and questions for tasks: everyone's, or with --for a person's.",
	"rules set":        "{me} rules set [--for NAME] [options]\n\nChanges the limits and questions for tasks: everyone's, which only an owner can,\nor with --for a person's own, which can only be stricter. What is not given stays.",
	"rules common":     "{me} rules common --for NAME\n\nA person's tasks follow everyone's rules again.",
}

func kindList() string {
	var out []string
	for _, k := range model.Kinds {
		out = append(out, k.ID)
	}
	return strings.Join(out, ", ")
}

func workIDs() []string {
	out := slices.Clone(model.Tiers)
	for _, r := range model.Roles {
		out = append(out, r.ID)
	}
	return out
}

func describe(fs *flag.FlagSet, cmd string) {
	text, ok := help[cmd]
	if !ok {
		return
	}
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "%s\n\nOptions:\n", strings.ReplaceAll(text, "{me}", name.Command))
		fs.PrintDefaults()
	}
}

// change sends a change as a person and reads the answer into out.
func change(data, as, path string, form url.Values, out any) error {
	return call(data, "POST", path, daemon.SettingsChange{As: as, Form: form}, out)
}

func settingsOf(data, as string) (v daemon.SettingsView, err error) {
	err = call(data, "GET", "/settings?as="+url.QueryEscape(as), nil, &v)
	return v, err
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err == nil {
		fmt.Println(string(b))
	}
	return err
}

// steps is --step, given once for each step.
type steps []string

func (s *steps) String() string     { return strings.Join(*s, " ") }
func (s *steps) Set(v string) error { *s = append(*s, v); return nil }

var stepOptions = []string{"max_tokens", "temperature", "effort", "context", "price_in", "price_out"}

// stepForm puts steps into the form as the browser posts them: every field once
// for every step, in the same order.
func stepForm(f url.Values, given []string) error {
	for _, s := range given {
		head, opts, _ := strings.Cut(s, ",")
		provider, model, ok := strings.Cut(head, "/")
		if !ok {
			return fmt.Errorf("%q: a step is PROVIDER/MODEL, such as box/small-model", s)
		}
		v := map[string]string{}
		for _, o := range strings.Split(opts, ",") {
			if o == "" {
				continue
			}
			k, x, ok := strings.Cut(o, "=")
			if !ok || !slices.Contains(stepOptions, k) {
				return fmt.Errorf("%q: options of a step are %s, each as option=value", o, strings.Join(stepOptions, ", "))
			}
			v[k] = x
		}
		f.Add("provider", provider)
		f.Add("model", model)
		for _, k := range stepOptions {
			f.Add(k, v[k])
		}
	}
	return nil
}

// keepStep puts a step that is saved already into the form.
func keepStep(f url.Values, s model.Step) {
	whole := func(n int) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	number := func(x *float64) string {
		if x == nil {
			return ""
		}
		return strconv.FormatFloat(*x, 'f', -1, 64)
	}
	for k, v := range map[string]string{"provider": s.Provider, "model": s.Model, "max_tokens": whole(s.MaxTokens), "temperature": number(s.Temperature),
		"effort": s.Effort, "context": whole(s.Context), "price_in": number(s.PriceIn), "price_out": number(s.PriceOut)} {
		f.Add(k, v)
	}
}

// readSecret reads one line from a file descriptor. On a terminal what is typed
// is not shown.
func readSecret(fd int, what string) (string, error) {
	f := os.NewFile(uintptr(fd), what)
	if f == nil {
		return "", fmt.Errorf("there is no file descriptor %d", fd)
	}
	var b []byte
	var err error
	if t, terr := unix.IoctlGetTermios(fd, unix.TCGETS); terr == nil {
		quiet := *t
		quiet.Lflag &^= unix.ECHO
		fmt.Fprintf(os.Stderr, "%s (not shown as you type): ", what)
		// Stopped at the prompt, the terminal must show what is typed again.
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt, unix.SIGTERM, unix.SIGHUP)
		defer signal.Stop(stop)
		go func() {
			<-stop
			unix.IoctlSetTermios(fd, unix.TCSETS, t)
			fmt.Fprintln(os.Stderr)
			os.Exit(130)
		}()
		unix.IoctlSetTermios(fd, unix.TCSETS, &quiet)
		line, rerr := bufio.NewReader(io.LimitReader(f, 64<<10)).ReadString('\n')
		unix.IoctlSetTermios(fd, unix.TCSETS, t)
		fmt.Fprintln(os.Stderr)
		b, err = []byte(line), rerr
		if err == io.EOF {
			err = nil
		}
	} else {
		b, err = io.ReadAll(io.LimitReader(f, 64<<10))
	}
	if err != nil {
		return "", fmt.Errorf("the %s could not be read: %w", what, err)
	}
	s := strings.TrimSpace(string(b))
	switch {
	case s == "":
		return "", fmt.Errorf("no %s came on file descriptor %d", what, fd)
	case strings.ContainsAny(s, "\r\n"):
		return "", fmt.Errorf("the %s is one line", what)
	}
	return s, nil
}

// settings runs the commands that show and change settings.
func settings(cmd string, pos, args []string, fs *flag.FlagSet, data *string) error {
	as := fs.String("as", os.Getenv("ZMORA_PROFILE"), "who makes the change (default $ZMORA_PROFILE, or the only person here)")
	asJSON := fs.Bool("json", false, "show it as JSON")
	switch cmd {
	case "providers add":
		return addProvider(pos, args, fs, data, as)
	case "chain set":
		return setChain(pos, args, fs, data, as)
	case "rules set", "rules common":
		return setRules(cmd, pos, args, fs, data, as)
	}
	forWho := ""
	if cmd == "rules show" {
		fs.StringVar(&forWho, "for", "", "a person, whose own rules to show")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos = append(pos, fs.Args()...)
	who, err := whose(*data, *as)
	if err != nil {
		return err
	}
	switch cmd {
	case "providers remove":
		if len(pos) != 1 {
			return errors.New("providers remove needs the id of a provider; " + name.Command + " providers lists them")
		}
		if err := change(*data, who, "/settings/providers/"+url.PathEscape(pos[0])+"/remove", nil, nil); err != nil {
			return err
		}
		fmt.Println("removed", pos[0])
		return nil
	case "budget":
		if len(pos) > 1 {
			return errors.New("budget takes one amount, or none")
		}
		if len(pos) == 1 {
			v := pos[0]
			if v == "none" {
				v = ""
			}
			if err := change(*data, who, "/settings/budget", url.Values{"daily_usd": {v}}, nil); err != nil {
				return err
			}
		}
	}
	if forWho != "" {
		who = forWho
	}
	v, err := settingsOf(*data, who)
	if err != nil {
		return err
	}
	switch {
	case *asJSON && cmd == "chain show":
		return printJSON(v.Chains)
	case *asJSON && cmd == "budget":
		return printJSON(struct {
			DailyUSD *float64 `json:"daily_usd"`
			SpentUSD float64  `json:"spent_today_usd"`
		}{v.DailyUSD, v.SpentUSD})
	case *asJSON:
		return printJSON(v)
	case cmd == "chain show":
		printChains(v)
	case cmd == "budget":
		printBudget(v)
	case cmd == "rules show":
		printRules(v, forWho != "")
	}
	return nil
}

func addProvider(pos, args []string, fs *flag.FlagSet, data, as *string) error {
	f := url.Values{}
	text := func(flagName, field, usage string) {
		fs.Func(flagName, usage, func(v string) error { f.Set("field:"+field, v); return nil })
	}
	text("name", "name", "what to call it")
	text("url", "url", "its address, such as http://127.0.0.1:8080/v1; for local and compatible")
	text("slots", "slots", "tasks at the same time, 1 to 64 (default 2)")
	text("timeout-s", "timeout_s", "longest wait for one answer, in seconds")
	text("login-dir", "login_dir", "Claude Code settings folder, for claude-code (default ~/.claude)")
	text("status-url", "status_url", "address that answers with JSON about what the server is doing")
	text("status-field", "status_field", "field to read there, such as engine.mode")
	text("busy-when", "busy_when", "comma-separated words of that field that mean it is in use elsewhere")
	text("asleep-when", "asleep_when", "comma-separated words of that field that mean it is asleep")
	billing := fs.String("billing", "", "metered or free; for compatible, where the kind does not say")
	sleeps := fs.Bool("sleeps", false, "it unloads the model when idle, so it is never asked just to see whether it is there")
	keyFD := fs.Int("key-fd", -1, "file descriptor to read the API key from; 0 is standard input")
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos = append(pos, fs.Args()...)
	if len(pos) != 1 {
		return errors.New("providers add needs a kind: " + kindList())
	}
	f.Set("kind", pos[0])
	if f.Get("field:slots") == "" {
		f.Set("field:slots", "2")
	}
	switch *billing {
	case "":
	case model.Metered:
		f.Set("field:billing", "It charges by use")
	case model.Free:
		f.Set("field:billing", "It is free to use")
	default:
		return errors.New("--billing is metered or free")
	}
	f.Set("field:sleeps", map[bool]string{true: "Yes", false: "No"}[*sleeps])
	if *keyFD >= 0 {
		key, err := readSecret(*keyFD, "API key")
		if err != nil {
			return err
		}
		f.Set("field:key", key)
	}
	who, err := whose(*data, *as)
	if err != nil {
		return err
	}
	var out daemon.ProviderAdded
	if err := change(*data, who, "/settings/providers", f, &out); err != nil {
		return err
	}
	fmt.Printf("added %s\n", out.ID)
	if t := out.Test; t != nil && t.OK {
		fmt.Printf("it works; models: %s\n", strings.Join(t.Models, ", "))
	} else if t != nil {
		fmt.Printf("it does not work yet: %s\n", t.Detail)
	}
	return nil
}

func setChain(pos, args []string, fs *flag.FlagSet, data, as *string) error {
	var given steps
	fs.Var(&given, "step", "PROVIDER/MODEL[,option=value...]; once for each step, first choice first")
	empty := fs.Bool("empty", false, "take every step away, so that it runs on nothing")
	how := fs.String("on-fallback", "", "when the first choice cannot be used: tell, ask or stop (default: as it is, else tell)")
	daily := fs.String("daily-usd", "", "most this work alone may spend a day, inside your budget; none for no limit of its own")
	on := fs.String("switch", "", "on or off; for the harness's own work only")
	history := fs.String("history-kb", "", "for summary: how long a task's steps may get before earlier ones are shortened")
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos = append(pos, fs.Args()...)
	if len(pos) != 1 {
		return errors.New("chain set needs a kind of work: " + strings.Join(workIDs(), ", "))
	}
	if *empty && len(given) > 0 {
		return errors.New("--empty and --step do not go together")
	}
	who, err := whose(*data, *as)
	if err != nil {
		return err
	}
	v, err := settingsOf(*data, who)
	if err != nil {
		return err
	}
	// What is not given stays as it is, as the browser's form would post it.
	was := v.Chains[pos[0]]
	f := url.Values{"on_fallback": {first(*how, was.OnFallback, model.Tell)}}
	if was.DailyUSD > 0 {
		f.Set("daily_usd", strconv.FormatFloat(was.DailyUSD, 'f', -1, 64))
	}
	if *daily == "none" {
		f.Del("daily_usd")
	} else if *daily != "" {
		f.Set("daily_usd", *daily)
	}
	if s := first(*on, was.Switch); s != "" {
		f.Set("switch", s)
	}
	if was.HistoryKB > 0 {
		f.Set("history_kb", strconv.Itoa(was.HistoryKB))
	}
	if *history != "" {
		f.Set("history_kb", *history)
	}
	if len(given) == 0 && !*empty {
		for _, s := range was.Steps {
			given = append(given, s.Provider+"/"+s.Model)
			keepStep(f, s)
		}
	} else if err := stepForm(f, given); err != nil {
		return err
	}
	if err := change(*data, who, "/settings/chains/"+url.PathEscape(pos[0]), f, nil); err != nil {
		return err
	}
	fmt.Printf("%s runs on %s\n", pos[0], cmpList(given))
	return nil
}

func first(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

func cmpList(s []string) string {
	if len(s) == 0 {
		return "nothing"
	}
	return strings.Join(s, ", then ")
}

func setRules(cmd string, pos, args []string, fs *flag.FlagSet, data, as *string) error {
	forWho := fs.String("for", "", "a person; without it, everyone's rules")
	depth := fs.Int("depth", 0, "levels a task can be split into")
	helpers := fs.Int("helpers", 0, "helpers a task can have at once")
	tokens := fs.Int("tokens", 0, "tokens a task may use")
	minutes := fs.Int("minutes", 0, "minutes a task may take")
	smallSteps := fs.Int("small-steps", 0, "steps a small model gets before the worker model takes over")
	smallTokens := fs.Int("small-tokens", 0, "tokens a small model may write before the worker model takes over")
	usd := fs.Float64("usd", 0, "dollars a task may cost at list price")
	helperWait := fs.Int("helper-wait-minutes", 0, "how long a helper's question waits for an answer")
	waitH := fs.Int("wait-hours", 0, "how long other questions wait for an answer")
	askWork := fs.Bool("ask-work", false, "ask before every command that changes files")
	askWeb := fs.Bool("ask-web", false, "ask before every page read from the web")
	askNew := fs.Bool("ask-new-address", true, "ask before a web address that is not in the brief or in a page read before; =false opens it without asking")
	skills := fs.String("skills-dir", "", "folder of the skill files; everyone's rules only")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(pos)+fs.NArg() > 0 {
		return fmt.Errorf("%s takes no arguments besides its options", cmd)
	}
	who, err := whose(*data, *as)
	if err != nil {
		return err
	}
	f := url.Values{"for": {*forWho}}
	if cmd == "rules common" {
		if *forWho == "" {
			return errors.New("say whose with --for NAME")
		}
		f.Set("op", "common")
		return change(*data, who, "/settings/rules", f, nil)
	}
	v, err := settingsOf(*data, first(*forWho, who))
	if err != nil {
		return err
	}
	now := v.Common
	if *forWho != "" {
		now = v.Rules
	}
	set := map[string]bool{}
	fs.Visit(func(x *flag.Flag) { set[x.Name] = true })
	pick := func(flag string, given, was int) string {
		if set[flag] {
			return strconv.Itoa(given)
		}
		return strconv.Itoa(was)
	}
	f.Set("depth", pick("depth", *depth, now.Depth))
	f.Set("children", pick("helpers", *helpers, now.Helpers))
	f.Set("tokens", pick("tokens", *tokens, now.Tokens))
	f.Set("minutes", pick("minutes", *minutes, now.Minutes))
	if now.SmallSteps > 0 { // the daemon knows them
		f.Set("small_steps", pick("small-steps", *smallSteps, now.SmallSteps))
		f.Set("small_tokens", pick("small-tokens", *smallTokens, now.SmallTokens))
	}
	f.Set("helper_wait", pick("helper-wait-minutes", *helperWait, now.HelperWaitM))
	f.Set("board_wait", pick("wait-hours", *waitH, now.WaitH))
	f.Set("usd", strconv.FormatFloat(now.USD, 'f', -1, 64))
	if set["usd"] {
		f.Set("usd", strconv.FormatFloat(*usd, 'f', -1, 64))
	}
	if set["ask-work"] && *askWork || !set["ask-work"] && now.AskWork {
		f.Set("ask_work", "on")
	}
	if set["ask-web"] && *askWeb || !set["ask-web"] && now.AskWeb {
		f.Set("ask_web", "on")
	}
	f.Set("made_up", "auto")
	if set["ask-new-address"] && *askNew || !set["ask-new-address"] && now.AskMadeUp {
		f.Set("made_up", "ask")
	}
	if *forWho == "" {
		f.Set("skills_dir", v.SkillsDir)
		if set["skills-dir"] {
			f.Set("skills_dir", *skills)
		}
	} else if set["skills-dir"] {
		return errors.New("the skills folder is everyone's; leave out --for")
	}
	return change(*data, who, "/settings/rules", f, nil)
}

func printChains(v daemon.SettingsView) {
	for _, tier := range workIDs() {
		ch, ok := v.Chains[tier]
		if !ok {
			continue
		}
		var s []string
		for _, st := range ch.Steps {
			x := st.Provider + "/" + st.Model
			if st.PriceIn != nil && st.PriceOut != nil {
				x += fmt.Sprintf(" ($%g in, $%g out)", *st.PriceIn, *st.PriceOut)
			}
			s = append(s, x)
		}
		line := fmt.Sprintf("%-13s %s; when the first cannot be used: %s", tier, cmpList(s), ch.OnFallback)
		if ch.DailyUSD > 0 {
			line += fmt.Sprintf("; at most $%g a day", ch.DailyUSD)
		}
		if ch.Switch != "" {
			line += "; " + ch.Switch
		}
		fmt.Println(line)
	}
}

func printBudget(v daemon.SettingsView) {
	if v.DailyUSD == nil {
		fmt.Printf("%s has no daily budget, so nothing that charges by use runs. Spent today: $%.2f\n", v.Person, v.SpentUSD)
		return
	}
	fmt.Printf("%s may spend $%g a day. Spent today: $%.2f\n", v.Person, *v.DailyUSD, v.SpentUSD)
}

func printRules(v daemon.SettingsView, own bool) {
	r, whose := v.Common, "everyone"
	if own {
		r, whose = v.Rules, v.Person
		if !v.OwnRules {
			whose += ", the same as everyone's"
		}
	}
	yes := map[bool]string{true: "yes", false: "no"}
	rows := [][2]string{{"levels of splitting", strconv.Itoa(r.Depth)}, {"helpers at once", strconv.Itoa(r.Helpers)},
		{"tokens a task", strconv.Itoa(r.Tokens)}, {"minutes a task", strconv.Itoa(r.Minutes)}, {"dollars a task", strconv.FormatFloat(r.USD, 'f', -1, 64)},
		{"steps of a small model before it hands over", strconv.Itoa(r.SmallSteps)}, {"tokens of a small model before it hands over", strconv.Itoa(r.SmallTokens)},
		{"a helper's question waits, minutes", strconv.Itoa(r.HelperWaitM)}, {"other questions wait, hours", strconv.Itoa(r.WaitH)},
		{"ask before changing files", yes[r.AskWork]}, {"ask before reading the web", yes[r.AskWeb]},
		{"ask before a web address it was not given", yes[r.AskMadeUp]}}
	if !own && v.SkillsDir != "" {
		rows = append(rows, [2]string{"skills folder", v.SkillsDir})
	}
	fmt.Printf("Rules for tasks of %s:\n", whose)
	for _, x := range rows {
		fmt.Printf("  %-36s %s\n", x[0], x[1])
	}
}
