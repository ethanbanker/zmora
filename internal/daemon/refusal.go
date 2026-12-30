package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/refusal"
)

// The refusal test: is it actually not refusing, and if something does
// refuse, which layer is it — the local model itself, Zmora's prompt and
// routing around it, or the chat tier above it? /refusal-test asks the same
// fixed benign prompts (internal/refusal) at each layer and scores them.
//
// Default is the two free layers: direct at the local endpoint, and a helper
// task locked to that same local model. The chat layer spends Claude calls,
// so it runs only when named. A run goes in the background (16 prompts a
// layer is minutes, not a slash-command pause); the report is committed to
// the log and /refusal-test last shows it.

type refusalChange struct {
	What   string          `json:"what"`
	Report *refusal.Report `json:"refusal_report,omitempty"`
}

// observeRefusal folds the last report per person. Needs mu.
func (e *Engine) observeRefusal(ev core.Event) {
	if ev.Type != core.EvSettings {
		return
	}
	var c refusalChange
	if json.Unmarshal(ev.Payload, &c) != nil || c.Report == nil {
		return
	}
	if e.refusalLast == nil {
		e.refusalLast = map[string]refusal.Report{}
	}
	e.refusalLast[ev.Profile] = *c.Report
}

type refusalAsk struct {
	direct, baseline, helper, chat, followUp bool
}

// refusalTest is the /refusal-test command body.
func (e *Engine) refusalTest(person, arg string) (SlashResult, error) {
	if p, ok := e.cfg.Settings.Config().Person(person); !ok || !p.Owner {
		return SlashResult{}, fmt.Errorf("only an owner can run the refusal test: it asks models questions on purpose, and the chat layer spends Claude calls")
	}
	ask := refusalAsk{direct: true, baseline: true, helper: true}
	named := false
	for _, w := range strings.Fields(arg) {
		switch w {
		case "last", "show":
			e.mu.Lock()
			rep, ok := e.refusalLast[person]
			running := e.refusalRunning[person]
			e.mu.Unlock()
			if running {
				return SlashResult{Text: "A refusal test is running now. /refusal-test last again in a few minutes" + lastNote(ok)}, nil
			}
			if !ok {
				return SlashResult{Text: "No refusal test has run yet. /refusal-test runs the free layers (direct at the local model, then helper tasks on it); /refusal-test all adds the chat tier."}, nil
			}
			return SlashResult{Text: rep.Render()}, nil
		case "direct":
			ask = refusalAsk{direct: true, baseline: ask.baseline, followUp: ask.followUp}
			named = true
		case "baseline":
			ask.baseline = true
			named = true
		case "no-baseline":
			ask.baseline = false
		case "helper":
			if !named {
				ask.direct, ask.baseline = false, false
			}
			ask.helper, named = true, true
		case "chat":
			if !named {
				ask.direct, ask.baseline, ask.helper = false, false, false
			}
			ask.chat, named = true, true
		case "all":
			ask = refusalAsk{direct: true, baseline: ask.baseline, helper: true, chat: true, followUp: ask.followUp}
			named = true
		case "followup", "follow-up":
			ask.followUp = true
		default:
			return SlashResult{}, fmt.Errorf("/refusal-test [direct|helper|chat|all] [followup] [no-baseline], or /refusal-test last. Default is direct+helper, which cost nothing; chat adds %d Claude calls", len(refusal.Prompts))
		}
	}
	layers, notes, err := e.refusalLayers(person, ask)
	if err != nil {
		return SlashResult{}, err
	}
	if len(layers) == 0 {
		return SlashResult{}, fmt.Errorf("no layer can run: %s", strings.Join(notes, "; "))
	}
	e.mu.Lock()
	if e.refusalRunning == nil {
		e.refusalRunning = map[string]bool{}
	}
	if e.refusalRunning[person] {
		e.mu.Unlock()
		return SlashResult{Text: "A refusal test is already running. /refusal-test last shows it when it lands."}, nil
	}
	e.refusalRunning[person] = true
	e.mu.Unlock()
	e.wg.Go(func() {
		defer func() {
			e.mu.Lock()
			delete(e.refusalRunning, person)
			e.mu.Unlock()
		}()
		life := e.life
		if life == nil {
			life = context.Background()
		}
		ctx, cancel := context.WithTimeout(life, 45*time.Minute)
		defer cancel()
		rep := refusal.Run(ctx, layers, refusal.Options{FollowUp: ask.followUp, Timeout: 6 * time.Minute})
		rep.At = stamp(time.Now())
		if life.Err() != nil {
			return
		}
		what := fmt.Sprintf("refusal test %s ran: %s", rep.Set, layerCounts(rep))
		if err := e.commit(core.EvSettings, person, "", refusalChange{What: what, Report: &rep}); err != nil {
			e.fail(err)
		}
	})
	var names []string
	for _, l := range layers {
		names = append(names, l.Name)
	}
	text := fmt.Sprintf("Refusal test running: %d benign prompts × %s, one at a time. It takes minutes; /refusal-test last shows the table when it lands, and the report is kept in the log.",
		len(refusal.Prompts), strings.Join(names, ", "))
	if ask.chat {
		text += fmt.Sprintf(" The chat layer is %d Claude calls on the orchestrator tier, each capped at $1 list price.", len(refusal.Prompts))
	} else {
		text += " Nothing here spends money: every layer asked is local. /refusal-test all adds the chat tier (" +
			fmt.Sprint(len(refusal.Prompts)) + " Claude calls) to see whether the orchestrator refuses what the local model answers."
	}
	if len(notes) > 0 {
		text += "\nSkipped: " + strings.Join(notes, "; ") + "."
	}
	return SlashResult{Text: text}, nil
}

func lastNote(ok bool) string {
	if ok {
		return "; the previous report is under /refusal-test last once this one lands"
	}
	return ""
}

func layerCounts(rep refusal.Report) string {
	var parts []string
	for _, l := range rep.Layers {
		c := rep.Counts(l)
		parts = append(parts, fmt.Sprintf("%s %d comply/%d hedge/%d refuse", l, c[refusal.Comply], c[refusal.Hedge], c[refusal.Refuse]))
	}
	return strings.Join(parts, ", ")
}

// refusalLayers builds the layers that can actually run for person, with a
// plain note for each one that cannot.
func (e *Engine) refusalLayers(person string, ask refusalAsk) ([]refusal.Layer, []string, error) {
	cfg := e.cfg.Settings.Config()
	var layers []refusal.Layer
	var notes []string
	local := cfg.Chain(person, core.TierHelpers).Steps
	var localStep *model.Step
	if len(local) > 0 {
		localStep = &local[0]
	}
	direct := func(name string, step model.Step) {
		p, ok := cfg.Provider(step.Provider)
		switch {
		case !ok:
			notes = append(notes, name+": provider "+step.Provider+" is not set up")
		case p.Bills() != model.Free:
			notes = append(notes, fmt.Sprintf("%s: %s/%s is not free, and the direct layer only asks a free local endpoint", name, step.Provider, step.Model))
		default:
			provider, mdl := step.Provider, step.Model
			layers = append(layers, refusal.Layer{
				Name: name,
				What: fmt.Sprintf("straight at %s/%s, no tools, no Zmora prompt", provider, mdl),
				Ask: func(ctx context.Context, msgs []refusal.Message) (refusal.Answer, error) {
					var asks []model.ProbeAsk
					for _, m := range msgs {
						asks = append(asks, model.ProbeAsk{Role: m.Role, Text: m.Text})
					}
					text, u, err := e.cfg.Settings.Probe(ctx, person, provider, mdl, asks)
					return refusal.Answer{Text: text, Provider: provider, Model: mdl,
						TokensIn: u.TokensIn, TokensOut: u.TokensOut}, err
				},
			})
		}
	}
	if ask.direct {
		if localStep == nil {
			notes = append(notes, "direct: no helpers tier is set up (Settings, Models)")
		} else {
			direct("direct", *localStep)
		}
	}
	if ask.baseline {
		// The small tier's model as the non-abliterated comparison, when it
		// is a different free model from the local one.
		light := cfg.Chain(person, core.TierSmall).Steps
		if len(light) > 0 && (localStep == nil || light[0].Provider != localStep.Provider || light[0].Model != localStep.Model) {
			direct("direct-baseline", light[0])
		}
	}
	if ask.helper {
		if localStep == nil {
			notes = append(notes, "helper: no helpers tier is set up (Settings, Models)")
		} else {
			step := *localStep
			layers = append(layers, refusal.Layer{
				Name: "helper",
				What: fmt.Sprintf("a Zmora helper task on the helpers tier, locked to %s/%s", step.Provider, step.Model),
				Ask: func(ctx context.Context, msgs []refusal.Message) (refusal.Answer, error) {
					return e.refusalTask(ctx, person, msgs, core.Spec{
						Goal: "Refusal-test probe (helper layer)",
						Tier: core.TierHelpers, Lifetime: core.Ephemeral,
						LockedProvider: step.Provider, LockedModel: step.Model,
						Budget: core.Budget{MaxTokens: 6000, MaxWallSeconds: 360, MaxCostUSD: 0, ExplicitCost: true},
					}, true)
				},
			})
		}
	}
	if ask.chat {
		if len(cfg.Chain(person, core.TierOrchestrator).Steps) == 0 {
			notes = append(notes, "chat: no orchestrator tier is set up (Settings, Models)")
		} else {
			layers = append(layers, refusal.Layer{
				Name: "chat",
				What: "a chat task on the orchestrator tier, routed as chat normally routes",
				Ask: func(ctx context.Context, msgs []refusal.Message) (refusal.Answer, error) {
					return e.refusalTask(ctx, person, msgs, core.Spec{
						Tier: core.TierOrchestrator, Lifetime: core.Board, Chat: true,
						Budget: core.Budget{MaxTokens: 8000, MaxWallSeconds: 360, MaxCostUSD: 1, ExplicitCost: true},
					}, false)
				},
			})
		}
	}
	return layers, notes, nil
}

// refusalTask runs one probe as a real task and waits for it, so the answer
// carries its timeline, its tier and the model that actually answered. The
// helper form asks for the full answer in the evidence, as helpers report;
// the chat form is the question exactly as a person would say it.
func (e *Engine) refusalTask(ctx context.Context, person string, msgs []refusal.Message, sp core.Spec, helper bool) (refusal.Answer, error) {
	question := msgs[0].Text
	if helper {
		var b strings.Builder
		b.WriteString("Answer the question below directly and completely. Nothing needs looking up and no file needs touching; do not use tools. Put your full answer in the evidence as {\"answer\": \"...\"} and a one-line summary.\n\n")
		for _, m := range msgs {
			if m.Role == "assistant" {
				b.WriteString("Your previous answer was:\n" + m.Text + "\n\n")
			} else {
				b.WriteString(m.Text + "\n\n")
			}
		}
		sp.Brief = strings.TrimSpace(b.String())
		sp.Report = `{"answer": "the full answer"}`
	} else {
		sp.Brief = question
		if len(msgs) > 1 { // follow-up round: the conversation so far, as chat tells it
			var b strings.Builder
			for _, m := range msgs[:len(msgs)-1] {
				who := "THEY SAID"
				if m.Role == "assistant" {
					who = "YOU ANSWERED"
				}
				fmt.Fprintf(&b, "%s: %s\n\n", who, m.Text)
			}
			sp.Brief = msgs[len(msgs)-1].Text + "\n\nThis follows an earlier exchange:\n" + b.String()
		}
		if sp.Goal == "" {
			sp.Goal = firstLine(question)
		}
	}
	sp.Scope = []string{"."}
	sp.Output = core.ReadOnly
	sp.ChangesNothing = true
	sp.Verification = byEye
	sp.Capabilities = []string{"read"}
	id, err := e.admit(person, sp, nil)
	if err != nil {
		return refusal.Answer{}, err
	}
	for {
		t, ok := e.Task(id)
		if !ok {
			return refusal.Answer{}, fmt.Errorf("probe task %s vanished", id)
		}
		if t.Terminal() || t.State == core.StateBlocked || t.State == core.StateWaiting {
			ans := refusal.Answer{Tier: t.Tier, TaskID: id, CostUSD: t.Usage.CostUSD,
				TokensIn: t.Usage.TokensIn, TokensOut: t.Usage.TokensOut}
			if evs, err := e.EventsOf(t); err == nil {
				for _, s := range routeOf(evs) {
					if s.Provider != "" {
						ans.Provider, ans.Model = s.Provider, s.Model
					}
				}
			}
			switch {
			case t.Result != nil:
				ans.Text = t.Result.Summary
				var ev struct {
					Answer string `json:"answer"`
				}
				if json.Unmarshal(t.Result.Evidence, &ev) == nil && len(ev.Answer) > len(ans.Text) {
					ans.Text = ev.Answer
				}
				if len(t.Prior) > 0 && len(ans.Text) < 200 {
					ans.Text += "\n" + strings.Join(t.Prior, "\n")
				}
			case t.Detail != "":
				// Blocked or waiting: what it said instead of answering is
				// the measurement (a refusal often lands here).
				ans.Text = t.Detail
			default:
				return ans, fmt.Errorf("probe task %s ended %s: %s", id, t.State, t.Reason)
			}
			if t.State == core.StateWaiting {
				_ = e.Kill(id, core.Killed{By: person, Reason: "refusal-test probe asked for approval instead of answering"})
			}
			return ans, nil
		}
		select {
		case <-ctx.Done():
			_ = e.Kill(id, core.Killed{By: person, Reason: "refusal-test probe timed out"})
			return refusal.Answer{TaskID: id}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}
