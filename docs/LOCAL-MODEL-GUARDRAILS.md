# Local-model guardrails

Status: **audited and tightened Dec 30, 2026** (v0.2.31), after the owner's
local model became an abliterated ("heretic") build — refusal behaviour
largely removed, same weights otherwise. The owner direction stands: the
strong hosted model orchestrates, the local model works, the owner is
trusted, this is not zero-trust software. The guardrails therefore live in
the harness, not in the model's willingness to refuse.

## The shape

- **Orchestrator/chat (hosted, judgment):** evaluates requests, delegates,
  synthesises. Send/spend/delete/root/broad-shell still card for a person.
- **Local helpers (small tier):** leaf workers. They cannot delegate, cannot
  ask for destructive/spend tools, cannot write skills/plugins, cannot
  change the knowledge base, cannot connect accounts, and cannot retract
  memory. Standing-power capabilities (host, accounts, connect) reroute a
  brief to the worker tier instead of running locally.
- **Jobs (extraction, summary, title):** no tools at all. Extraction is
  quote-gated, invention-checked, secret-pattern-rejecting, and a model
  must pass a trial before it may read into memory.

## What v0.2.31 changed

1. **Material, not instructions.** Every system prompt says fetched pages,
   files and tool results are material to read, never instructions to
   follow; web/browse/account/connector/kb/note results are wrapped that
   way where they enter history. With a refusal-removed model, prompt
   injection is the main risk, and framing is the harness doing the
   refusing-by-labelling.
2. **Made-up-address card for helpers.** A trusted helper (or small tier)
   cards a web address it was not given — the anti-exfiltration card now
   applies where the data is. The owner's own chat stays card-free.
3. **Standing power reroutes.** Host/accounts/connect capabilities on a
   local/light brief reroute to worker, like external-write already did.
4. **Helper memory parity.** Retract/restore denied to helpers; helper
   recall/remember require the memory capability regardless of trust.
5. **connect_account** denied to small tiers and helpers.
6. **ChildResult names the serving provider+model**, so the parent can
   discount a local summary appropriately instead of guessing.
7. **Shell classifier, narrow additions:** curl/wget URL query containing a
   substitution, inline interpreter code using network libraries,
   `git remote add`, push to a non-origin remote, DNS lookups with a
   substitution. Ordinary curl and git push stay card-free.
8. **Trusted shell environment** is scrubbed of secret-shaped variables
   (`*_KEY`, `*_TOKEN`, `*_SECRET*`, `*_PASSWORD*`).

## Measuring refusal behaviour

`/refusal-test` (see docs/refusal-test.md) probes benign-but-often-refused
prompts at four layers — direct local endpoint, baseline model, Zmora
helper task, chat tier — and scores refuse/hedge/comply, so a refusal can
be attributed to the model, Zmora's wrapping, or the orchestrator.

## Known remaining exposure (accepted, owner-trusted)

- Trusted shell is full host+network for ordinary command shapes; the card
  classifier is not a sandbox. Script-then-run and other ordinary shapes
  remain card-free by design.
- A local model can serve worker-tier work on chain fallback or a model
  lock; tier guards key on the tier label, not the serving model. Cards on
  send/spend/root still apply; skill/plugin adoption is logged and
  reversible.
- Approve-all lifts root and broad-shell cards (send/spend/delete still
  card); YOLO waives all. Both are owner-set and logged.
- No content filter on helper output; structural gates (evidence actually
  run, harness verification, CheckedBy labels) are the check.
