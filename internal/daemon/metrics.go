package daemon

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/name"
)

// GET /metrics, in the text format Prometheus reads. It takes a key like /api.
// A person's key counts their own work; an owner's counts everybody's. Labels are
// from short fixed lists or ids an owner chose: never a goal, a task id, a person
// or an account.

const (
	mostProviders = 64 // labels of providers; the rest are "other"
	metricPrefix  = name.Command + "_"
)

var taskStates = []string{core.StateQueued, core.StateRunning, core.StateWaiting, core.StateBlocked, core.StateDone, core.StateFailed, core.StateKilled}

// metrics is one page of numbers, built in memory before any of it is sent.
type metrics struct{ b bytes.Buffer }

func (m *metrics) family(name, kind, help string) {
	fmt.Fprintf(&m.b, "# HELP %s%s %s\n# TYPE %s%s %s\n", metricPrefix, name, helpText.Replace(help), metricPrefix, name, kind)
}

// sample writes one line; labels come in pairs of name and value.
func (m *metrics) sample(name string, v float64, labels ...string) {
	m.b.WriteString(metricPrefix + name)
	if len(labels) > 0 {
		m.b.WriteByte('{')
		for i := 0; i+1 < len(labels); i += 2 {
			if i > 0 {
				m.b.WriteByte(',')
			}
			m.b.WriteString(labels[i] + `="` + labelText.Replace(labels[i+1]) + `"`)
		}
		m.b.WriteByte('}')
	}
	m.b.WriteString(" " + strconv.FormatFloat(v, 'g', -1, 64) + "\n")
}

var (
	labelText = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	helpText  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
)

// providerLabel is what a provider is called in a label. A subscription is named
// after its account, so it gets a name made from its id instead.
func providerLabel(p model.Provider) string {
	if p.Account != "" || p.Bills() == model.Subscription {
		h := sha256.Sum256([]byte(p.ID))
		return p.Kind + "-" + hex.EncodeToString(h[:3])
	}
	return p.ID
}

// labels turns provider ids into labels: configured ones by providerLabel, at
// most mostProviders of them, the rest "other", and those no longer there "removed".
type labels map[string]string

func providerLabels(cfg model.Config) labels {
	l := labels{}
	for i, p := range cfg.Providers {
		l[p.ID] = "other"
		if i < mostProviders {
			l[p.ID] = providerLabel(p)
		}
	}
	return l
}

func (l labels) of(id string) string { return cmp.Or(l[id], "removed") }

func knownWork(tier string) string {
	tier = core.NormalizeTier(tier) // a fallback recorded before the rename
	if slices.Contains(model.Tiers, tier) || core.IsRole(tier) {
		return tier
	}
	return "other"
}

// key is a pair of labels, for adding up.
type key struct{ a, b string }

func (s *web) metrics(w http.ResponseWriter, r *http.Request) {
	sc := scope{me: viewer(r)}
	cfg := s.e.cfg.Settings.Config()
	names := providerLabels(cfg)
	var m metrics

	m.family("tasks", "gauge", "Tasks by state.")
	states := map[string]int{}
	open, oldest := 0, time.Duration(0)
	for _, t := range s.e.Tasks() {
		if !sc.sees(t.Profile) {
			continue
		}
		states[t.State]++
		if in, ok := core.Next(t).(core.AwaitDecision); ok {
			open++
			oldest = max(oldest, time.Since(at(in.Approval.RequestedAt)))
		}
	}
	for _, st := range taskStates {
		m.sample("tasks", float64(states[st]), "state", st)
	}
	m.family("approvals_open", "gauge", "Questions waiting for a yes or no.")
	m.sample("approvals_open", float64(open))
	m.family("approval_oldest_seconds", "gauge", "How long the oldest open question has waited; 0 if there is none.")
	m.sample("approval_oldest_seconds", oldest.Truncate(time.Second).Seconds())

	if err := s.usageMetrics(&m, sc, names); err != nil {
		refuse(w, 500, "the record could not be read")
		return
	}

	m.family("provider_up", "gauge", "1 if a provider can take work now, else 0.")
	billing := map[string]string{}
	for _, p := range cfg.Providers {
		billing[p.ID] = p.Bills()
	}
	ups := map[key]float64{} // several can share a label; it is up if all of them are
	for _, st := range s.e.model.Statuses() {
		p, ok := cfg.Provider(st.ID)
		if !ok || !(p.MayUse(sc.me.Name) || sc.me.Owner) {
			continue
		}
		up := 0.0
		if st.State == "ready" || st.State == "asleep" {
			up = 1
		}
		k := key{names.of(st.ID), billing[st.ID]}
		if was, ok := ups[k]; ok {
			up = min(up, was)
		}
		ups[k] = up
	}
	for _, k := range sorted(ups) {
		m.sample("provider_up", ups[k], "provider", k.a, "billing", k.b)
	}

	s.e.checkHands(r.Context())
	m.family("hand_up", "gauge", "1 if a hand answers and takes work, else 0. The first is \"first\".")
	for _, h := range handLabels(s.e.handViews(sc.me)) {
		m.sample("hand_up", map[bool]float64{true: 1, false: 0}[h.State == "works"], "hand", h.Name)
	}
	m.family("emergency_stop", "gauge", "1 while the emergency stop is on.")
	m.sample("emergency_stop", map[bool]float64{true: 1, false: 0}[s.e.Halted() != nil])
	m.family("record_bytes", "gauge", "Size of the record on disk.")
	m.sample("record_bytes", float64(s.e.logBytes()))
	m.family("archive_bytes", "gauge", "Size of the archived steps on disk.")
	m.sample("archive_bytes", float64(s.e.archiveBytes()))
	if t, ok := s.e.lastBackupTime(); ok {
		m.family("backup_last_timestamp_seconds", "gauge", "When the newest backup in the backup folder was made, in seconds since 1970.")
		m.sample("backup_last_timestamp_seconds", float64(t.Unix()))
	}
	b := s.e.cfg.Build
	m.family("build_info", "gauge", "The version that is running.")
	m.sample("build_info", 1, "version", upTo64(cmp.Or(b.Version, "unknown")), "commit", upTo64(b.Commit), "go", upTo64(b.Go))

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Write(m.b.Bytes())
}

func upTo64(s string) string { return strings.ToValidUTF8(s[:min(len(s), 64)], "") }

// usageMetrics adds up model calls and fallbacks from the record.
func (s *web) usageMetrics(m *metrics, sc scope, names labels) error {
	rows, err := s.e.store.Costs()
	if err != nil {
		return err
	}
	calls, in, out, est := map[key]int{}, map[key]int{}, map[key]int{}, map[key]int{}
	cost := map[key]float64{}
	for _, c := range rows {
		if !sc.sees(c.Profile) {
			continue
		}
		k := key{names.of(c.Provider), knownWork(c.Tier)}
		calls[k] += c.Calls
		est[k] += c.EstimatedCalls
		in[k] += c.TokensIn
		out[k] += c.TokensOut
		cost[key{k.a, c.Billing}] += c.CostUSD
	}
	m.family("model_calls_total", "counter", "Model calls by provider and kind of work.")
	for _, k := range sorted(calls) {
		m.sample("model_calls_total", float64(calls[k]), "provider", k.a, "tier", k.b)
	}
	m.family("model_tokens_total", "counter", "Tokens by provider, kind of work and direction.")
	for _, k := range sorted(in) {
		m.sample("model_tokens_total", float64(in[k]), "provider", k.a, "tier", k.b, "direction", "in")
		m.sample("model_tokens_total", float64(out[k]), "provider", k.a, "tier", k.b, "direction", "out")
	}
	m.family("model_calls_estimated_total", "counter", "Model calls whose usage was estimated, not measured (the provider reported none); token and cost totals include them.")
	for _, k := range sorted(est) {
		if est[k] > 0 {
			m.sample("model_calls_estimated_total", float64(est[k]), "provider", k.a, "tier", k.b)
		}
	}
	m.family("cost_dollars_total", "counter", "Cost at list price by provider. Only billing=\"metered\" is money really paid.")
	for _, k := range sorted(cost) {
		m.sample("cost_dollars_total", cost[k], "provider", k.a, "billing", k.b)
	}

	evs, err := s.e.store.OfType(core.EvFallback)
	if err != nil {
		return err
	}
	fell := map[string]int{}
	for _, ev := range evs {
		var f core.Fallback
		if json.Unmarshal(ev.Payload, &f) != nil || f.From == f.To || !sc.sees(ev.Profile) {
			continue
		}
		fell[knownWork(f.Tier)]++
	}
	m.family("fallbacks_total", "counter", "Times work moved to a later provider of its chain, by kind of work.")
	tiers := make([]string, 0, len(fell))
	for t := range fell {
		tiers = append(tiers, t)
	}
	sort.Strings(tiers)
	for _, t := range tiers {
		m.sample("fallbacks_total", float64(fell[t]), "tier", t)
	}
	return nil
}

func sorted[V any](m map[key]V) []key {
	out := make([]key, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].a < out[j].a || out[i].a == out[j].a && out[i].b < out[j].b })
	return out
}

// lastBackupTime is when the newest backup in the folder was written.
func (e *Engine) lastBackupTime() (time.Time, bool) {
	dir := e.backupDir()
	made := madeHere(dir)
	if len(made) == 0 {
		return time.Time{}, false
	}
	fi, err := os.Stat(filepath.Join(dir, made[len(made)-1]))
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}
