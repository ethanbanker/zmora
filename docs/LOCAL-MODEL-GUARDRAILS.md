# Local-model guardrails

Status: **audited and tightened Dec 30, 2026** (v0.2.31, provenance and
judge defaults after), after the owner's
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
- **Standing work is gated by author, not tier label.** A local model can
  serve worker-tier work on chain fallback or a model lock, so skill and
  plugin adoption keys on the authoring provider/model/billing of the
  serving step. Free/local-authored skills stay proposals and
  free/local-authored plugins card for a person; paid-authored (Claude
  included) keeps the instant trusted path. Provenance is recorded on
  the skill file, the proposal and the plugin record, and shown under
  Skills, under Accounts, on the card and in the timeline notes.
  Records from before provenance was tracked are grandfathered.
- **The judge is on by default for unverifiable local/light results.**
  A helper or small-tier result no command can check is read by the
  judge before it counts as done; a result the brief's command verifies
  skips the judge (the command is the check), and worker/deep/chat
  results are not judged by default. The judge follows the worker
  (Everyday) chain until given its own — paid first where that chain is
  paid, local fallback where it falls back — with bounded material
  (brief, report, named files, last steps), so each judgment is one
  capped call. Turning the judge off in Settings disables it; turning
  it on explicitly judges every tier, as before. The verdict, reasons
  and judging model travel to the parent in the child's result and show
  on the timeline; a fail sends the work back, and a judge that cannot
  be asked blocks visibly for a person instead of passing silently.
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

## Suggestions 3–5, implemented after v0.2.31

3. **Approve-all/YOLO scope.** Neither mode lifts the root or
   broad-shell card for a local/light child task; owner
   chat/orchestrator scope (and worker helpers) keep the lifting, and
   an always-allow still cannot cover broad shapes for anyone. See
   docs/SHELL-CARDS.md.
4. **The heretic build is named.** Timelines, route lines, the
   platform readout, `/models` and child results show
   `qwen4-caldera (heretic)`; the routing id stays `qwen4-caldera`.
   Generically, a chain step may carry `display_name` (Settings →
   Models → Advanced → "Shown as", or `display_name` in config),
   which wins over the known-model label; no config edit is needed
   for the heretic label itself.
5. **Sensitive-data routing.** A brief may set `sensitive: true`, and
   a narrow mechanical classifier catches carried material itself:
   a credential with its value, known token shapes, a labelled
   personal/financial/medical identifier with its value, an SSN
   shape, a Luhn-valid card number, a checksum-valid IBAN. Naming a
   thing is not carrying it — password fields, card-validation code,
   medical-records pages, token counts, hashes, dates, phone numbers
   and emails stay local. Sensitive work reroutes from local/light
   to the worker tier with the reason on the route (the reason names
   the kind, never the value), the router skips free/local steps on
   every tier so a worker chain cannot fall through to the local
   model, and a budget block does not fall through to local either.
   An explicit owner override keeps it local consciously:
   `sensitive_local_ok: true` on a top-level (person's own) brief, a
   model lock, or `/local` — logged in the spec and named in the
   route reason. A delegate brief is model-written, so the daemon
   strips `sensitive_local_ok` from it (and from plain agent seats):
   a model cannot wave its own reroute. The harness's own role work
   (title/summary/embedding) is exempt from the free-step skip.

## Known remaining exposure (accepted, owner-trusted)

- Trusted shell is full host+network for ordinary command shapes; the card
  classifier is not a sandbox. Script-then-run and other ordinary shapes
  remain card-free by design.
- A local model can serve worker-tier work on chain fallback or a model
  lock; tier guards key on the tier label, not the serving model. Cards on
  send/spend/root still apply, and skill/plugin adoption now keys on the
  authoring model's billing (above), so standing work from the local
  model waits for a person. Other worker-tier work it serves is still
  trusted-scope work: logged and reversible, not carded per action.
- Approve-all lifts root and broad-shell cards (send/spend/delete still
  card); YOLO waives all. Both are owner-set and logged.
  send/spend/root still apply; skill/plugin adoption is logged and
  reversible.
- Approve-all lifts root and broad-shell cards in owner
  chat/orchestrator scope (send/spend/delete still card); YOLO waives
  all there. In a local/light helper, root and broad shell always
  card (suggestion 3 above). Both modes are owner-set and logged.- No content filter on helper output; structural gates (evidence actually
  run, harness verification, the default judge on unverifiable
  local/light results, CheckedBy labels) are the check.
