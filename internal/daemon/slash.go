package daemon

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"zmora/internal/core"
	"zmora/internal/model"
)

// Commands in a chat: a line that starts with / is for Zmora itself, not a task.
//
//	/approve           how Zmora asks you now
//	/approve all       approve all on;  /approve ask (or off) asks again
//	/yolo [on|off]     YOLO, owners only, for 12 hours
//	/model             what each kind of work runs on first
//	/model NAME        put the model whose name has NAME first, wherever it is in your lists
//	/help

var errSlash = errors.New("that is not a command here. Try /help")

const slashHelp = "/approve: how Zmora asks you now.\n/approve all: it says yes itself to files, reading the web and its own upkeep. Sending, deleting and spending still ask.\n/approve ask: it asks again.\n/yolo on: it says yes to everything, for 12 hours (owners only).\n/yolo off: it asks again.\n/model: what your work runs on.\n/model NAME: that model first."

// IsSlash says whether text is a command for Zmora rather than something to do.
func IsSlash(text string) bool {
	f := strings.Fields(text)
	return len(f) > 0 && strings.HasPrefix(f[0], "/") && len(f[0]) > 1 && !strings.Contains(f[0][1:], "/")
}

// Slash runs a chat command for person and says what came of it.
func (e *Engine) Slash(person, text string) (string, error) {
	f := strings.Fields(strings.ToLower(strings.TrimSpace(text)))
	arg := ""
	if len(f) > 1 {
		arg = strings.Join(f[1:], " ")
	}
	switch f[0] {
	case "/help", "/?":
		return slashHelp, nil
	case "/approve":
		switch arg {
		case "":
			return e.modeWords(person), nil
		case "all", "on", "everything":
			return e.slashMode(person, core.ModeApproveAll)
		case "ask", "off", "none":
			return e.slashMode(person, core.ModeAsk)
		}
		return "", errors.New("/approve all, or /approve ask")
	case "/yolo":
		switch arg {
		case "", "on":
			return e.slashMode(person, core.ModeYolo)
		case "off":
			return e.slashMode(person, core.ModeAsk)
		}
		return "", errors.New("/yolo on, or /yolo off")
	case "/model", "/models":
		if arg == "" {
			return e.modelWords(person), nil
		}
		return e.modelFirst(person, arg)
	}
	return "", errSlash
}

func (e *Engine) slashMode(person, mode string) (string, error) {
	if _, err := e.SetMode(person, person, mode); err != nil {
		return "", err
	}
	return e.modeWords(person), nil
}

func (e *Engine) modeWords(person string) string {
	m, on := e.ModeOf(person)
	switch on {
	case core.ModeApproveAll:
		return "Approve all is on (" + m.By + " turned it on): Zmora says yes itself to files, reading the web and its own upkeep, in your tasks and your agents'. Sending, deleting and spending still ask. /approve ask turns it off."
	case core.ModeYolo:
		return "YOLO is on until " + m.Until + ": Zmora says yes to everything in your tasks and your agents', sending, deleting and spending too. /yolo off turns it off."
	}
	if yoloEnded(m, on) {
		return "YOLO ended at " + m.Until + ", so Zmora asks you again for what needs a yes, except what you always allowed. /yolo on turns it on again; /approve all is the milder form."
	}
	return "Zmora asks you for what needs a yes, except what you always allowed. /approve all or /yolo on to change that."
}

func (e *Engine) modelWords(person string) string {
	cfg := e.cfg.Settings.Config()
	var l []string
	for _, tier := range model.Tiers {
		ch := cfg.Chain(person, tier)
		if len(ch.Steps) == 0 {
			continue
		}
		var names []string
		for _, s := range ch.Steps {
			names = append(names, s.Provider+"/"+s.Model)
		}
		l = append(l, core.WorkName(tier)+": "+strings.Join(names, ", then "))
	}
	if len(l) == 0 {
		return "No model is set up for you yet: Settings, Models."
	}
	return strings.Join(l, ". ") + ". /model NAME puts that one first."
}

// modelFirst puts the model whose provider/model has name in it first, in each of the
// person's own lists that hold it.
func (e *Engine) modelFirst(person, name string) (string, error) {
	cfg := e.cfg.Settings.Config()
	match := func(s model.Step) bool { return strings.Contains(strings.ToLower(s.Provider+"/"+s.Model), name) }
	var found []string
	for _, tier := range model.Tiers {
		for _, s := range cfg.Chain(person, tier).Steps {
			if match(s) && !slices.Contains(found, s.Provider+"/"+s.Model) {
				found = append(found, s.Provider+"/"+s.Model)
			}
		}
	}
	switch {
	case len(found) == 0:
		return "", fmt.Errorf("none of your models is called %q. %s", name, e.modelWords(person))
	case len(found) > 1:
		return "", fmt.Errorf("%q could be %s: say which", name, strings.Join(found, " or "))
	}
	var moved []string
	err := e.saveSettings(person, nil, func(c *model.Config) error {
		if c.Chains[person] == nil {
			c.Chains[person] = map[string]model.Chain{}
		}
		for _, tier := range model.Tiers {
			ch := c.Chain(person, tier)
			i := slices.IndexFunc(ch.Steps, match)
			if i < 0 {
				continue
			}
			if i > 0 {
				ch.Steps = append([]model.Step{ch.Steps[i]}, slices.Delete(slices.Clone(ch.Steps), i, i+1)...)
				c.Chains[person][tier] = ch
			}
			moved = append(moved, core.WorkName(tier))
		}
		return nil
	}, "put %s first, from a chat", found[0])
	if err != nil {
		return "", err
	}
	e.tryFree(person)
	return found[0] + " comes first now for: " + strings.Join(moved, ", ") + ".", nil
}
