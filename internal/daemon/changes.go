package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// Changes of settings that the web pages and the command line both make. Each
// takes the person who makes it and the values as the browser's form posts them,
// so that both are checked by the same code.

// saveSettings saves settings and puts who changed what in the log.
func (e *Engine) saveSettings(by string, keys map[string]string, do func(*model.Config) error, what string, args ...any) error {
	if err := e.cfg.Settings.Update(do, keys); err != nil {
		return err
	}
	return e.noteChange(by, what, args...)
}

func claudeHome() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// testProvider tests a provider with a request that costs nothing.
func (e *Engine) testProvider(ctx context.Context, id string) *TestResult {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	t0 := time.Now()
	before := map[string]model.Status{}
	for _, st := range e.model.Statuses() {
		before[st.ID] = st
	}
	st, err := e.cfg.Settings.Check(ctx, id)
	t := &TestResult{OK: err == nil && (st.State == "ready" || st.State == "asleep" || st.State == "busy"), Detail: st.Detail, TookMS: time.Since(t0).Milliseconds(), At: stamp(time.Now())}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Detail = "It did not answer within 20 seconds. Check the address, and that the machine is on."
	} else if err != nil {
		t.Detail = err.Error()
	} else if err := e.recordAccounts(before, []model.Status{st}); err != nil {
		t.Detail = err.Error()
	}
	for _, m := range st.Models {
		t.Models = append(t.Models, m.ID)
	}
	return t
}

// addProvider gives p an id of its own and saves it.
func (e *Engine) addProvider(by string, p *model.Provider, keys map[string]string) error {
	base, c := cmp.Or(slug(p.Name), "provider"), e.cfg.Settings.Config()
	base = strings.Trim(base[:min(len(base), 28)], "-")
	p.ID = base
	for n := 2; ; n++ {
		if _, taken := c.Provider(p.ID); !taken {
			break
		}
		p.ID = fmt.Sprintf("%s-%d", base, n)
	}
	if key, ok := keys[""]; ok {
		keys = map[string]string{p.ID: key}
	}
	return e.saveSettings(by, keys, func(c *model.Config) error { c.Providers = append(c.Providers, *p); return nil }, "added %s", p.Name)
}

var errKind = errors.New("This kind of provider cannot be added here.")

// saveProvider adds p, or changes it if it has an id, from its form. Problems
// are by field; with any, nothing is saved.
func (e *Engine) saveProvider(me model.Person, p model.Provider, form url.Values) (model.Provider, map[string]string, error) {
	k, ok := model.KindOf(p.Kind)
	if !ok || (k.Local && !me.Owner) {
		return p, nil, errKind
	}
	dir := p.LoginDir
	key, setKey, problems := fill(k, &p, form, claudeHome())
	if k.Key == "required" && !setKey && !e.cfg.Settings.HasKey(p.ID) {
		problems["key"] = "It needs a key."
	}
	if p.LoginDir != dir {
		p.Account = ""
		if fi, err := os.Stat(p.LoginDir); err != nil || !fi.IsDir() {
			problems["login_dir"] = "There is no such folder yet. Sign in with Claude Code first."
		}
		if !me.Owner {
			// Otherwise anyone could run work on somebody else's plan.
			problems["login_dir"] = "An owner has to set this up for you: it uses a sign-in on this machine."
		}
	}
	if len(problems) > 0 {
		return p, problems, nil
	}
	var keys map[string]string
	if p.ID == "" {
		if setKey {
			keys = map[string]string{"": key}
		}
		return p, nil, e.addProvider(me.Name, &p, keys)
	}
	if setKey {
		keys = map[string]string{p.ID: key}
	}
	return p, nil, e.saveSettings(me.Name, keys, func(c *model.Config) error {
		i := slices.IndexFunc(c.Providers, func(x model.Provider) bool { return x.ID == p.ID })
		if i < 0 {
			return errors.New("this provider was just removed")
		}
		c.Providers[i] = p
		return nil
	}, "changed %s", p.Name)
}

// editProvider changes a provider of this person's in place, from the same
// form the browser posts. Fields the form leaves out keep what the provider
// has, so a seat can send only what changes — the billing label, say — and
// the id, the owner, the kind and a stored key are preserved, so chains that
// name it keep working. Plain field names work as well as field:NAME.
func (e *Engine) editProvider(me model.Person, id string, form url.Values) (model.Provider, error) {
	p, err := e.ownProvider(me, id)
	if err != nil {
		return p, err
	}
	f := url.Values{}
	for k, v := range form {
		if !strings.HasPrefix(k, "field:") && k != "kind" {
			k = "field:" + k
		}
		f[k] = v
	}
	set := func(name, value string) {
		if _, ok := f["field:"+name]; !ok && value != "" {
			f.Set("field:"+name, value)
		}
	}
	set("name", p.Name)
	set("url", p.URL)
	set("slots", strconv.Itoa(p.Slots))
	set("model_slots", modelSlotsText(p.ModelSlots))
	if p.TimeoutS > 0 {
		set("timeout_s", strconv.Itoa(p.TimeoutS))
	}
	switch p.Billing {
	case model.Metered:
		set("billing", byUse)
	case model.Free:
		set("billing", forFree)
	}
	if p.SharedDailyUSD > 0 {
		set("shared_daily_usd", strconv.FormatFloat(p.SharedDailyUSD, 'f', -1, 64))
	}
	set("login_dir", p.LoginDir)
	if p.Sleeps {
		set("sleeps", "Yes")
	} else {
		set("sleeps", "No")
	}
	set("status_url", p.StatusURL)
	set("status_field", p.StatusField)
	set("busy_when", strings.Join(p.BusyWhen, ", "))
	set("asleep_when", strings.Join(p.AsleepWhen, ", "))
	p, problems, err := e.saveProvider(me, p, f)
	if err == nil && len(problems) > 0 {
		err = problemsError(problems)
	}
	return p, err
}

// ownProvider finds a provider this person may change.
func (e *Engine) ownProvider(me model.Person, id string) (model.Provider, error) {
	p, ok := e.cfg.Settings.Config().Provider(id)
	if !ok || p.Owner != me.Name {
		return p, errors.New("there is no such provider of yours")
	}
	return p, nil
}

func (e *Engine) removeProvider(me model.Person, id string) error {
	p, err := e.ownProvider(me, id)
	if err != nil {
		return err
	}
	return e.saveSettings(me.Name, nil, func(c *model.Config) error {
		c.Providers = slices.DeleteFunc(c.Providers, func(x model.Provider) bool { return x.ID == p.ID })
		dropSteps(c, p.ID, nil)
		return nil
	}, "removed %s", p.Name)
}

// work finds a tier or a role of the harness by its id.
func work(tier string) (model.Role, bool) {
	role, isRole := model.RoleOf(tier)
	return role, isRole || slices.Contains(model.Tiers, tier)
}

var errNoTier = errors.New("there is no such kind of work")

// badSteps says what is wrong with steps of a chain; each step says it too.
type badSteps []ChainStep

func (b badSteps) Error() string {
	var out []string
	for i, x := range b {
		if x.Problem != "" {
			out = append(out, fmt.Sprintf("step %d: %s", i+1, x.Problem))
		}
	}
	return strings.Join(out, " ")
}

// saveChain saves what a person's kind of work runs on. The steps come back as
// they were posted, each with its problem, if any.
func (e *Engine) saveChain(me model.Person, tier string, f url.Values) ([]ChainStep, error) {
	tier = core.NormalizeTier(tier) // a chain named by its old tier is the same chain
	role, ok := work(tier)
	if !ok {
		return nil, errNoTier
	}
	steps := postedSteps(f)
	field := func(name string) string { return strings.TrimSpace(f.Get(name)) }
	out, bad := []model.Step{}, false
	for i := range steps {
		st, problem := parseStep(steps[i])
		if p, ok := e.cfg.Settings.Config().Provider(st.Provider); ok && problem == "" {
			problem = model.LowTemperature(p, st)
		}
		if st.Context == 0 && problem == "" {
			st.Context = e.smallContext(st)
		}
		steps[i].Problem = problem
		bad = bad || problem != ""
		out = append(out, st)
	}
	next, err := parseChain(field, role)
	if err != nil {
		return steps, err
	}
	if bad {
		return steps, badSteps(steps)
	}
	next.Steps, next.OnFallback = out, cmp.Or(f.Get("on_fallback"), model.Tell)
	err = e.saveSettings(me.Name, nil, func(c *model.Config) error {
		if c.Chains[me.Name] == nil {
			c.Chains[me.Name] = map[string]model.Chain{}
		}
		c.Chains[me.Name][tier] = next
		return nil
	}, "changed what their %s runs on", core.WorkName(tier))
	if err == nil {
		e.tryFree(me.Name)
	}
	return steps, err
}

// smallContext is what a model can take in, if its provider says so and a long task
// needs more. Without it the server would refuse the call once a task gets long.
func (e *Engine) smallContext(st model.Step) int {
	for _, s := range e.model.Statuses() {
		if s.ID == st.Provider {
			if m, _ := model.FindModel(s.Models, st.Model); m.Context >= 8000 && m.Context < roomy {
				return m.Context
			}
		}
	}
	return 0
}

// setBudget sets what a person may spend a day; "" is no budget, so nothing paid runs.
func (e *Engine) setBudget(me model.Person, v string) error {
	v = strings.TrimSpace(v)
	usd, err := strconv.ParseFloat(v, 64)
	if v != "" && (err != nil || !(usd >= 0) || usd > 100000) {
		return errors.New("a daily budget is an amount in dollars, such as 5 or 2.50")
	}
	return e.saveSettings(me.Name, nil, func(c *model.Config) error {
		if delete(c.DailyUSD, me.Name); v != "" {
			c.DailyUSD[me.Name] = usd
		}
		return nil
	}, "set their daily budget to %s dollars", cmp.Or(v, "no"))
}

// saveRules saves the rules of the form: everyone's, with "for" empty, or one
// person's. It returns whose they were.
func (e *Engine) saveRules(ctx context.Context, me model.Person, f url.Values) (string, error) {
	var bad []error
	if !me.Owner && f.Get("for") != me.Name {
		return "", errOwner
	}
	who, c := f.Get("for"), e.cfg.Settings.Config()
	most, now := model.Limits{MaxDepth: model.MostDepth, MaxChildren: model.MostChildren}, c.RulesFor("")
	if who != "" {
		most = model.Limits{MaxDepth: now.Limits.Depth(), MaxChildren: now.Limits.Children()}
	}
	save := func(own *model.Rules) (string, error) {
		return who, e.saveSettings(me.Name, nil, func(c *model.Config) error {
			i := slices.IndexFunc(c.People, func(p model.Person) bool { return p.Name == who })
			if i < 0 {
				return errors.New("there is nobody by that name")
			}
			c.People = slices.Clone(c.People)
			c.People[i].Rules = own
			return nil
		}, "changed the rules for the tasks of %s", who)
	}
	if who != "" && f.Get("op") == "common" {
		return save(nil)
	}
	num := func(name, label string, lo, hi int) int {
		n, err := strconv.Atoi(strings.TrimSpace(f.Get(name)))
		if err != nil || n < lo || n > hi {
			bad = append(bad, fmt.Errorf("%s: a whole number from %d to %d", label, lo, hi))
		}
		return n
	}
	l := model.Limits{MaxDepth: num("depth", "Levels", 1, most.MaxDepth), MaxChildren: num("children", "Helpers at once", 1, most.MaxChildren)}
	b := core.Budget{MaxTokens: num("tokens", "Tokens", model.MinTokens, 10_000_000), MaxWallSeconds: 60 * num("minutes", "Minutes", 1, 7*24*60)}
	h := now.HandOver
	if who != "" {
		h = c.RulesFor(who).HandOver
	}
	if f.Has("small_steps") || f.Has("small_tokens") { // an older command line does not send them
		h = core.HandOver{Steps: num("small_steps", "Steps of a small model", model.LeastSmallSteps, core.MaxSteps), Tokens: num("small_tokens", "Tokens of a small model", model.LeastSmallTokens, model.MostSmallTokens)}
	}
	usd, err := strconv.ParseFloat(strings.TrimSpace(f.Get("usd")), 64)
	if err != nil || math.IsNaN(usd) || usd <= 0 || usd > 1000 {
		bad = append(bad, errors.New("Dollars: an amount above 0, up to 1000"))
	}
	b.MaxCostUSD = usd
	helper, board := 60*num("helper_wait", "Wait for a helper's question", 1, model.MostWaitS/60), 3600*num("board_wait", "Wait for other questions", 1, model.MostWaitS/3600)
	madeUp := f.Get("made_up")
	if madeUp != "" && madeUp != "ask" && madeUp != "auto" {
		bad = append(bad, errors.New("Web addresses a task made up: ask or auto"))
	}
	asks := func(old map[string]string) map[string]string {
		how := map[string]string{}
		for class, x := range old {
			how[class] = x
		}
		for class, on := range map[string]bool{core.ClassWork: f.Get("ask_work") != "", core.ClassExternalRead: f.Get("ask_web") != ""} {
			if delete(how, class); on {
				how[class] = "ask"
			}
		}
		if madeUp != "" { // an older command line does not send it
			how[core.AskMadeUp] = madeUp
		}
		return how
	}
	if who != "" {
		// A person's own rules can only be stricter. Times are in the form's units,
		// rounded up, and kept within the common ones.
		all := now.InForce()
		over := func(label string, common any, more bool) {
			if more {
				bad = append(bad, fmt.Errorf("%s: at most %v, as in the rules for everyone; a person's own rules can only be stricter", label, common))
			}
		}
		up := func(s, unit int) int { return (s + unit - 1) / unit }
		over("Tokens", all.TaskBudget.MaxTokens, b.MaxTokens > all.TaskBudget.MaxTokens)
		over("Minutes", up(all.TaskBudget.MaxWallSeconds, 60), b.MaxWallSeconds > 60*up(all.TaskBudget.MaxWallSeconds, 60))
		over("Dollars", all.TaskBudget.MaxCostUSD, usd > all.TaskBudget.MaxCostUSD)
		over("Wait for a helper's question", up(all.ApprovalWaitS, 60), helper > 60*up(all.ApprovalWaitS, 60))
		over("Wait for other questions", up(all.BoardApprovalWaitS, 3600), board > 3600*up(all.BoardApprovalWaitS, 3600))
		over("Steps of a small model", all.HandOver.Steps, h.Steps > all.HandOver.Steps)
		over("Tokens of a small model", all.HandOver.Tokens, h.Tokens > all.HandOver.Tokens)
		b.MaxWallSeconds = min(b.MaxWallSeconds, all.TaskBudget.MaxWallSeconds)
		helper, board = min(helper, all.ApprovalWaitS), min(board, all.BoardApprovalWaitS)
		if err := errors.Join(bad...); err != nil {
			return "", err
		}
		return save(&model.Rules{Limits: l, TaskBudget: b, Approvals: asks(nil), ApprovalWaitS: helper, BoardApprovalWaitS: board, HandOver: h})
	}
	dir := strings.TrimSpace(f.Get("skills_dir"))
	if dir != "" {
		dir = filepath.Clean(dir)
	}
	if dir == filepath.Join(e.cfg.DataDir, "skills") {
		dir = ""
	}
	if dir != "" && filepath.IsAbs(dir) && dir != e.skillsDir() {
		// A skill file is in use once it is read, so no task may write there.
		h, err := e.hand.Hello(ctx)
		if err != nil {
			bad = append(bad, errors.New("the skills folder can only be changed while the command runner answers"))
		} else if x, y := RealPath(dir), RealPath(h.Dir); core.Within(x, []string{y}) || core.Within(y, []string{x}) {
			bad = append(bad, errors.New("the skills folder and the work folder must be apart, or a task could change its own skills"))
		}
	}
	if err := errors.Join(bad...); err != nil {
		return "", err
	}
	return "", e.saveSettings(me.Name, nil, func(c *model.Config) error {
		c.Limits, c.TaskBudget, c.ApprovalWaitS, c.BoardApprovalWaitS, c.SkillsDir, c.HandOver = l, b, helper, board, dir, h
		c.Approvals = asks(c.Approvals)
		return nil
	}, "changed the rules for tasks")
}
