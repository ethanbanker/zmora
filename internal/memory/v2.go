package memory

// Memory v2: raw truth first. Verbatim chunks of what was asked and what came
// back are indexed as-is, labelled by speaker and status, so recall never has
// to trust a summary alone. Facts made from them carry their quote. Recall is
// no-LLM: BM25 words, vector meaning where an embedding exists, graph neighbours
// (same subject, task, source or dispute) and temporal decay, fused by rank.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"zmora/internal/core"
)

// Chunk is one verbatim piece of raw material from a finished task.
type Chunk struct {
	Task    string `json:"task"`
	Speaker string `json:"speaker"` // person | agent | system
	Status  string `json:"status"`  // said | planned | done | failed | corrected | uncertain
	Text    string `json:"text"`
	Ordinal int    `json:"ordinal"`
}

const chunkSize = 1200

var speakers = []string{"person", "agent", "system"}
var statuses = []string{"said", "planned", "done", "failed", "corrected", "uncertain"}

// ChunksOf cuts a finished task's raw words into verbatim chunks: what the
// person asked, and what the agent answered or how it ended. Nothing is
// summarised, reworded or dropped except secrets are the caller's concern,
// exactly as for episodes.
func ChunksOf(t core.Task) []Chunk {
	if !t.Terminal() || t.Spec.Job != nil {
		return nil
	}
	var out []Chunk
	add := func(speaker, status, text string) {
		for _, piece := range verbatim(text) {
			out = append(out, Chunk{Task: t.ID, Speaker: speaker, Status: status, Text: piece, Ordinal: len(out)})
		}
	}
	add("person", "said", strings.TrimSpace(t.Spec.Goal+"\n"+t.Spec.Brief))
	if t.Result != nil {
		add("agent", t.State, t.Result.Summary)
	} else if t.Detail != "" {
		add("system", t.State, t.Reason+": "+t.Detail)
	}
	return out
}

// verbatim cuts at paragraph or space boundaries, never inside a word if it
// can help it, and keeps every byte of meaning: joining the pieces with a
// space gives the text back apart from the cut points.
func verbatim(text string) []string {
	text = strings.TrimSpace(text)
	var out []string
	for len(text) > chunkSize {
		i := strings.LastIndex(text[:chunkSize], "\n\n")
		if i < chunkSize/2 {
			i = strings.LastIndexAny(text[:chunkSize], " \n")
		}
		if i < chunkSize/2 {
			for i = chunkSize; !utf8.RuneStart(text[i]); i-- {
			}
		}
		out = append(out, strings.TrimSpace(text[:i]))
		text = strings.TrimSpace(text[i:])
	}
	if text != "" {
		out = append(out, text)
	}
	return out
}

func (s *State) chunk(ev core.Event) (func() changes, error) {
	p, err := decode[Chunk](ev)
	if err != nil {
		return nil, err
	}
	t := s.tasks[p.Task]
	switch {
	case t.Profile != ev.Profile || ev.Profile == Shared:
		return nil, fmt.Errorf("%s has no task %q", ev.Profile, p.Task)
	case !t.Ended:
		return nil, fmt.Errorf("task %s has not ended", p.Task)
	case strings.TrimSpace(p.Text) == "" || len(p.Text) > chunkSize+200:
		return nil, errors.New("a chunk is verbatim text of at most about 1200 characters")
	case !slices.Contains(speakers, p.Speaker):
		return nil, errors.New("speaker is person, agent or system")
	case !slices.Contains(statuses, p.Status) && p.Status != "killed":
		return nil, errors.New("status is said, planned, done, failed, corrected or uncertain")
	}
	r := Record{ID: id("ch_", ev.Profile, p.Task, fmt.Sprint(p.Ordinal)), Profile: ev.Profile, Kind: KindChunk,
		Text: p.Text, Task: p.Task, Tasks: []string{p.Task}, Evidence: "task:" + p.Task,
		Confidence: 1, TS: ev.TS, Reinforced: ev.TS, Count: 1,
		Speaker: p.Speaker, Status: p.Status, Ordinal: p.Ordinal}
	if _, ok := s.recs[r.ID]; ok || s.wasForgotten(r, p.Task) {
		return nil, ErrKnown
	}
	// Verbatim words kept after a fact they evidence was retracted (the task
	// ended, or memory was rebuilt) stay suppressed with that fact instead of
	// answering for it again.
	r.RetractedVia = s.suppressors(r)
	return func() changes {
		s.recs[r.ID] = r
		return changes{recs: []string{r.ID}}
	}, nil
}

// RetainChunk makes the event that keeps one verbatim chunk.
func (s *State) RetainChunk(g Grant, c Chunk) (core.Event, error) {
	return s.propose(g, g.Profile, EvChunk, c)
}

// neighbours are the graph edges of a record: same subject, same task, its
// source episode, and facts it disputes. Recall expands along them at a
// discount, so a hit brings its context and its correction with it. A
// history question also expands to superseded neighbours, labelled.
func neighbours(r Record, visible []Record, history bool) []string {
	var out []string
	for _, o := range visible {
		if o.ID == r.ID || (o.Superseded != "" && !history) || o.Kind == KindEpisode {
			continue
		}
		switch {
		case r.Subject != "" && norm(o.Subject) == norm(r.Subject):
		case slices.Contains(o.Tasks, r.Task) && r.Task != "":
		case o.Source != "" && o.Source == r.ID:
		case r.Source != "" && o.ID == r.Source:
		case slices.Contains(r.Conflicts, o.ID):
		default:
			continue
		}
		out = append(out, o.ID)
	}
	return out
}
