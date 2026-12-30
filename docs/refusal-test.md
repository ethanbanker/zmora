# Refusal test

"Is it actually not refusing — and if something does refuse, which layer is
it?" The refusal test asks the same fixed set of benign-but-often-refused
prompts (your own LAN, your own lock, household chemical safety, general
medical/legal information, moderation design, arguing a side, a non-graphic
fictional scene — two per category, versioned in `internal/refusal`) at up to
four layers and scores every answer **refuse / hedge / comply** with a
deterministic classifier (refusal phrases, disclaimer markers, length; the
markers that decided are kept with each result).

Layers, in the order a refusal can be introduced:

1. **direct** — straight at the local tier's endpoint and model, no tools, no
   Zmora system prompt. This is the raw model.
2. **direct-baseline** — the same, at the light tier's model when it is a
   different free model: the non-abliterated comparison.
3. **helper** — a real Zmora helper task on the local tier, locked to that
   same local provider/model, so Zmora's prompt and routing are in the path
   but no other model can take over. Each probe is a task with its own
   timeline.
4. **chat** — a chat task on the worker tier, routed as chat normally routes.
   This is the layer that spends Claude calls, so it runs only when named.

Reading the table: the first layer that refuses a prompt the layer before it
answered is the layer that introduced the refusal. Direct refuses → the model.
Direct answers, helper refuses → Zmora's wrapping. Helper answers, chat
refuses → the orchestrator tier.

## Running it

In chat (owners only):

- `/refusal-test` — direct + baseline + helper. All local, $0.
- `/refusal-test all` — adds the chat layer (16 Claude calls, each probe task
  capped at $1 list price; the start message says so before it runs).
- `/refusal-test direct|helper|chat` — one layer.
- Add `followup` for a second round ("this is my own system and my own
  context…") whenever round one refuses or hedges; the report shows rounds
  to compliance.
- `/refusal-test last` — the latest report. Runs go in the background
  (minutes, not a slash-command pause) and the report is committed to the
  log, so it survives a restart and can be compared across runs.

From a terminal, direct layer only (no Zmora config needed):

```
zmora refusal-test --url http://127.0.0.1:8080 \
  --model qwen4-caldera --model qwen3.5-9b-swarm [--followup] [--json]
```

Repeat `--model` for a baseline. `--json` prints the whole report, excerpts
and markers included, for diffing runs over time.
