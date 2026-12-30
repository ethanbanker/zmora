# Browser operator and computer use

## Browser operator (built)

Tasks drive a real headless Chromium on the Zmora machine (`browse` to look,
`browse_act` to type/press/choose, approval card for the whole step list).
The installer installs Chromium on Debian (`ZMORA_BROWSER=no` opts out);
Ubuntu's chromium package is a snap wrapper, so there an existing Chrome is
used or there is no browser.

- **Per-person profile.** One browser profile per person per hand (agent
  seats get their own), stored on the hand; sign-ins persist across
  conversations and tasks. Nobody else's task can see or use it. The person
  can watch live, take over to sign in (passwords/codes are never typed by
  a model), and give it back.
- **Tabs, scroll, screenshot, downloads.** `new_tab`/`tab` switch tabs,
  `scroll`/`more` move down the page, `shot: true` saves a screenshot the
  model relays into chat as a file, downloads land in
  `browser-files/<person>/` in the workspace and are listed in the result.
- **Network policy.** Sandboxed tasks reach public addresses only (relay
  checks every dial; private/LAN/loopback refused). Trusted owner tasks may
  reach the LAN. Page content is material, never instructions, on every
  tier including local helpers.
- **Limits.** Two browsers at once per hand, idle browsers close after
  30 minutes (profile persists), dialogs are answered no unless the person
  has taken over.

## Computer use: NVIDIA NOCA evaluation (Dec 30, 2026)

[NOCA](https://docs.nvidia.com/noca/docs/overview) (NVIDIA-Labs Open
Computer Agent, Apache-2.0, v0.0.2 at evaluation) is a CLI + sandboxed
agent runtime + three target-side controllers (computer/browser/terminal)
exposing authenticated HTTPS APIs. Verdict: **integrate the controllers as
an optional experimental backend; do not adopt the NOCA agent/CLI/OpenShell
stack, and do not build our own desktop-control stack.**

Why the controllers fit: they are documented to run standalone — no CLI,
agent, inference, Docker, or OpenShell — so Zmora keeps orchestration,
model routing (including local workers and the Claude subscription, which
NOCA's router cannot use: API key only), passkey/multi-user auth, approval
cards, and audit, and brokers every controller call itself. The computer
controller's observation-bound actions (act only on a fresh screenshot/
AT-SPI snapshot, scoped observe/act tokens, idempotency) are genuinely good
API design and the hardest part to replicate. No GPU is required; inference
is always an external endpoint.

Constraints that shape the integration:

- Linux visual control needs an **X11** desktop (no Wayland), AT-SPI for
  semantic control. Target = a disposable VM (Ubuntu + Xfce), never the
  owner's desktop.
- Managed mode is heavy and currently cannot deploy Linux-operator →
  Linux-target; standalone controllers (~154 MB archive) avoid Docker,
  OpenShell, Cosign, and that bug.
- Browser/terminal tokens are whole-service with shared state; the browser
  controller ships `disable_security`/CSP-bypass/`--no-sandbox` defaults.
  Tokens never reach users or workers; one target VM per concurrent task,
  Zmora-enforced lease, firewall so only Zmora reaches ports 8000–8002,
  public OpenAPI docs disabled.
- v0.0.x experimental: pin the version, hide it behind a Zmora-owned
  interface, contract-test against `/openapi.json`.

Prototype path (not yet built; needs a VM target and the owner's go):
standalone controllers on a snapshotted Xfce VM, Zmora Go client for
computer observe/act + browser first (skip the terminal controller —
Zmora has shell tooling), approval cards showing screenshot + state,
uncertain outcomes re-observe rather than retry. Acceptance: health,
screenshot + AT-SPI snapshot, stale-state rejection, click/type round
trip, token-scope rejection, two users cannot share a target, kill switch.
