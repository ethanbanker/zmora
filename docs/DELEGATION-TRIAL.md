# Worker-flip trial: design (not run)

> Tier names below are as they were when this was measured. Since the
> rename, chat's tier is called **orchestrator** (was worker), the swarm
> tier **helpers** (was local) and **small** (was light); the separate old
> orchestrator chain is gone. The flip this trial would test — putting
> local models first on the orchestrator chain — is unchanged and still
> the owner's config decision.

Dec 30, 2026 gap audit, gap 2. Measured then: the orchestrator chain
ran **0 calls**; chat ran on the worker tier, Sonnet first; the parent
did helper-shaped work itself for **32–42s** before delegating; the
local 9B sat idle. That is the biggest cost/latency lever left, and
flipping a chain is the owner's config decision — the platform does
not flip it. This is the trial to run when the owner says so.

## What already changed without a flip

- **Delegate-first guidance** in every prompt that may delegate, plus a
  tail nudge after 4 solo tool steps with nothing handed out.
- **Measurement**: `platform` → `delegation` (last 100 tasks that could
  delegate: rate, helpers, orchestrator tasks, average parent tool
  steps / tokens-in / model seconds before the first delegate) and
  `prompt_first_call` (first-call body composition per tier).
- **Per-model slots + spill**, so a swarm wave uses both local models.

Read `delegation` before the flip: that is the baseline. If
delegate-first alone moves parent-seconds-before-delegate under ~10s
and the rate up, the flip may not be needed.

## The flip being trialled (owner's call, one config change)

Chat/worker chain from `Sonnet → Caldera → 9B` to
`Caldera → 9B → Sonnet` (local first, paid as fallback), orchestrator
unchanged. Nothing else changes: same budgets, same helpers rule,
same per-model slots (Caldera 8, 9B 8, provider total 16).

## Protocol

1. **Baseline (3 days or 30 delegable tasks, whichever first):** record
   `platform.delegation`, plus per-task wall time and tokens for chat
   tasks from the timeline. Note any task the owner judged bad.
2. **Flip** the worker chain in Settings. Record the date/time; the
   change is in the log (`noteChange`), so before/after is auditable.
3. **Trial (same length):** same readings. Watch specifically:
   - delegation rate and parent overhead (expect: parent is now free,
     so overhead costs latency, not money — rate may fall, that is
     fine if wall time and quality hold);
   - chat answer quality on judgment/conversation tasks (the risk:
     a local model coordinating *and* talking);
   - fallback frequency to Sonnet (budget/quality escapes) and why;
   - swarm wall time on a repeated batch task (spill should show
     Caldera 8 + 9B admitted on platform slots).
4. **Decide** on pre-agreed gates, e.g.: keep the flip if median chat
   wall time is no worse than 1.5× baseline, no quality complaint the
   owner attributes to the flip, and paid tokens per chat task fall
   by half or more. Otherwise revert the chain (one config change,
   recorded the same way) and keep delegate-first + spill.

## What this trial cannot show

- Long-tail quality (rare hard tasks) — 30 tasks will not sample it;
  the Sonnet fallback and escalation paths are the safety net, and
  their trigger rate is part of the readout.
- Whether an orchestrator-first shape (chat → orchestrator tier →
  workers) beats local-first worker. That is a second trial, only if
  the first leaves coordination quality as the complaint.
