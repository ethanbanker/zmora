package daemon

import (
	"context"
	"errors"
	"time"

	"zmora/internal/core"
	"zmora/internal/memory"
	"zmora/internal/model"
)

// Search by meaning, for people who set up an embedding model. It only ever adds to
// the search by words: without it, or while it is down, words alone decide.

const (
	embedEvery = 5 * time.Second
	embedPause = 5 * time.Minute // after a failure
	embedWait  = 5 * time.Second // a question waits no longer for its numbers
)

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
func (e *Engine) meaning(ctx context.Context, profile, query string) memory.Meaning {
	if query == "" || !e.does(profile, core.RoleEmbed) || e.EmbedTrouble(profile) != "" {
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
		for _, p := range cfg.People {
			if e.Halted() != nil || !cfg.Does(p.Name, core.RoleEmbed) || e.EmbedTrouble(p.Name) != "" {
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
		return nil
	})
}

// search is what a person or a worker finds in memory.
func (e *Engine) search(ctx context.Context, profile, query string, g memory.Grant, limit int) ([]memory.Hit, error) {
	return e.memory.Find(query, e.meaning(ctx, profile, query), g, time.Now(), limit, false)
}

// relevant is what a new task could need to know.
func (e *Engine) relevant(ctx context.Context, t core.Task, limit int) ([]memory.Hit, error) {
	text := t.Spec.Goal + "\n" + t.Spec.Brief
	hits, err := e.memory.Find(text, e.meaning(ctx, t.Profile, text), memory.Grant{Profile: t.Profile, ReadShared: true}, time.Now(), limit, true)
	for i := range hits {
		hits[i].Text = short(hits[i].Text, 300)
	}
	return hits, err
}
