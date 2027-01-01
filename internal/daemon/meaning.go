package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"zmora/internal/core"
	"zmora/internal/embed"
	"zmora/internal/memory"
	"zmora/internal/model"
)

// Search by meaning. By default it is the small model built into
// Zmora (bge-small, internal/embed): fetched once in the background,
// then memory is found by meaning with no account, no spend and no
// setup, shared records included because nothing leaves the machine.
// A person who sets up an embedding model of their own under
// Providers uses that instead, for their own records only, as
// before. A person who turns the work off gets words alone, and so
// does everyone while the local model is still downloading or if
// the fetch failed: meaning only ever adds to the search by words.

const (
	embedEvery = 5 * time.Second
	embedPause = 5 * time.Minute // after a failure
	embedWait  = 5 * time.Second // a question waits no longer for its numbers

	localBatch  = 8                // records per local forward pass; a question queues behind at most one
	localBudget = 30 * time.Second // indexing per tick, so a first index catches up without hogging the machine
)

// embedMode is whose embedding model a person's memory uses:
// "provider", "local", or "" for words alone (turned off).
func (e *Engine) embedMode(profile string) string {
	cfg := e.cfg.Settings.Config()
	if cfg.Chain(profile, core.RoleEmbed).Switch == model.Off {
		return ""
	}
	if cfg.Does(profile, core.RoleEmbed) {
		return "provider"
	}
	if os.Getenv("ZMORA_LOCAL_EMBED") == "off" {
		return ""
	}
	return "local"
}

func (e *Engine) localEmbedDir() string {
	if dir := os.Getenv("ZMORA_EMBED_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(e.cfg.DataDir, "models", "bge-small-en-v1.5")
}

// localModel is the loaded local model, or nil while it is still
// being fetched. It never blocks a question on the download.
func (e *Engine) localModel() *embed.Model {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.localEmbed
}

// LocalEmbedStatus is why meaning search is not ready yet, in words
// for the Providers page: "" when it is ready (or turned off
// everywhere, when there is nothing to say).
func (e *Engine) LocalEmbedStatus() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.localEmbed != nil {
		return ""
	}
	return e.localEmbedWhy
}

// ensureLocalEmbed loads the local model, fetching it first if need
// be. Called from the background loop only; failure rests for
// embedPause and words carry on meanwhile.
func (e *Engine) ensureLocalEmbed(ctx context.Context) *embed.Model {
	if m := e.localModel(); m != nil {
		return m
	}
	e.mu.Lock()
	if time.Now().Before(e.localEmbedWait) {
		e.mu.Unlock()
		return nil
	}
	e.localEmbedWhy = "The local embedding model (bge-small, 133 MB once) is being fetched; memory is searched by words until it lands."
	e.mu.Unlock()
	m, err := embed.Ensure(ctx, e.localEmbedDir(), func(done, total int64) {
		e.mu.Lock()
		e.localEmbedWhy = fmt.Sprintf("The local embedding model (bge-small) is downloading, %d%%; memory is searched by words until it lands.", done*100/max(total, 1))
		e.mu.Unlock()
	})
	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		if ctx.Err() == nil {
			e.localEmbedWhy = fmt.Sprintf("The local embedding model could not be fetched (%v); memory is searched by words and it will be tried again.", err)
			e.localEmbedWait = time.Now().Add(embedPause)
		}
		return nil
	}
	e.localEmbed, e.localEmbedWhy = m, ""
	return m
}

// embed books, makes and accounts for one request to a person's embedding model.
func (e *Engine) embed(ctx context.Context, profile, what string, texts []string) (string, [][]float32, error) {
	about := core.Task{Profile: profile, Tier: core.RoleEmbed}
	e.booking.Lock()
	c, err := e.model.Choose(about, core.RoleEmbed, e.store.Spent)
	e.booking.Unlock()
	if err != nil {
		return "", nil, err
	}
	if err := e.sayRoute(profile, core.RoleEmbed, c); err != nil {
		return "", nil, err
	}
	req := core.ModelRequested{Tier: core.RoleEmbed, Model: c.Model, Plan: c.Plan}
	out, usage, err := e.model.Embed(ctx, profile, req, texts)
	if ctx.Err() == nil {
		if err := e.sayGone(profile, err, nil); err != nil {
			return "", nil, err
		}
	}
	if err := e.used(profile, req, usage, what, err); err != nil {
		return "", nil, err
	}
	return c.Model, out, err
}

// meaning is a question in numbers, or nothing: then the search goes by words.
// question says the text is a question, not a task brief: bge wants a
// retrieval prefix in front of questions only.
func (e *Engine) meaning(ctx context.Context, profile, query string, question bool) memory.Meaning {
	if query == "" {
		return memory.Meaning{}
	}
	switch e.embedMode(profile) {
	case "local":
		m := e.localModel()
		if m == nil {
			return memory.Meaning{}
		}
		var v []float32
		if question {
			v = m.EmbedQuery(query)
		} else {
			v = m.Embed([]string{query})[0]
		}
		return memory.Meaning{Model: embed.Name, Vector: v, Floor: embed.CosineFloor}
	case "provider":
		if e.EmbedTrouble(profile) != "" {
			return memory.Meaning{}
		}
		ctx, cancel := context.WithTimeout(ctx, embedWait)
		defer cancel()
		name, vs, err := e.embed(ctx, profile, "a question to memory", []string{query})
		if e.embedded(profile, err); err != nil {
			return memory.Meaning{}
		}
		return memory.Meaning{Model: name, Vector: vs[0]}
	}
	return memory.Meaning{}
}

type embedState struct {
	why   string
	until time.Time
}

// embedded notes how it went; after a failure the person's embedding rests a while.
func (e *Engine) embedded(profile string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil {
		delete(e.embedding, profile)
		return
	}
	e.embedding[profile] = embedState{err.Error(), time.Now().Add(embedPause)}
}

// EmbedTrouble is why a person's memory is searched by words only just now.
func (e *Engine) EmbedTrouble(profile string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if s := e.embedding[profile]; time.Now().Before(s.until) {
		return s.why
	}
	return ""
}

// embedMemory gives the embedding model what it has not seen yet, a little at a time.
func (e *Engine) embedMemory(ctx context.Context) error {
	return every(ctx, embedEvery, func(ctx context.Context) error {
		cfg := e.cfg.Settings.Config()
		var local []string
		for _, p := range cfg.People {
			if e.Halted() != nil {
				return nil
			}
			switch e.embedMode(p.Name) {
			case "local":
				local = append(local, p.Name)
			case "provider":
				if e.EmbedTrouble(p.Name) != "" {
					continue
				}
				// Every step of this chain has the same model; the settings see to it.
				name := cfg.Chain(p.Name, core.RoleEmbed).Steps[0].Model
				ids, texts, err := e.memory.Blank(p.Name, name, model.EmbedAtOnce)
				if err != nil {
					return nil // the index is broken; health says so
				}
				if len(ids) == 0 {
					continue
				}
				_, vs, err := e.embed(ctx, p.Name, count(len(ids), "memory record"), texts)
				if ctx.Err() != nil {
					return nil
				}
				var late rejected
				if errors.As(err, &late) {
					return err
				}
				if e.embedded(p.Name, err); err != nil {
					continue
				}
				if err := e.memory.SetVectors(name, ids, texts, vs); err != nil {
					e.embedded(p.Name, err)
				}
			}
		}
		if len(local) > 0 {
			e.embedLocal(ctx, local)
		}
		return nil
	})
}

// embedLocal indexes what the local model has not seen, shared
// records included, a few at a time until the tick's budget is spent.
func (e *Engine) embedLocal(ctx context.Context, people []string) {
	m := e.ensureLocalEmbed(ctx)
	if m == nil {
		return
	}
	until := time.Now().Add(localBudget)
	for _, profile := range people {
		for time.Now().Before(until) && ctx.Err() == nil && e.Halted() == nil {
			ids, texts, err := e.memory.BlankFor(memory.Grant{Profile: profile, ReadShared: true}, embed.Name, localBatch)
			if err != nil || len(ids) == 0 {
				break // the index is broken (health says so), or this person is caught up
			}
			if err := e.memory.SetVectors(embed.Name, ids, texts, m.Embed(texts)); err != nil {
				break
			}
		}
	}
}

// search is what a person or a worker finds in memory.
func (e *Engine) search(ctx context.Context, profile, query string, g memory.Grant, limit int) ([]memory.Hit, error) {
	return e.memory.Find(query, e.meaning(ctx, profile, query, true), g, time.Now(), limit, false)
}

// relevant is what a new task could need to know.
func (e *Engine) relevant(ctx context.Context, t core.Task, limit int) ([]memory.Hit, error) {
	text := t.Spec.Goal + "\n" + t.Spec.Brief
	hits, err := e.memory.Find(text, e.meaning(ctx, t.Profile, text, false), memory.Grant{Profile: t.Profile, ReadShared: true}, time.Now(), limit, true)
	for i := range hits {
		hits[i].Text = short(hits[i].Text, 300)
	}
	return hits, err
}
