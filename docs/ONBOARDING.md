# Guided first run (/start/)

The page Duet handed in (agents/duet-e8703d/onboarding), built into the daemon.

- **Flag:** `start.json` in the data folder. `zmora up` writes it, on, only for a data
  folder with nothing of Zmora's in it (no config.json, zmora.db, keys.json or
  start.json), so an instance that was there before never sees it. `zmora start on|off`
  changes it; turning it off hides the page and its calls (404) and keeps what was saved.
- **Where:** the page is `/start/`; its calls are `/start/api/...` (the `zmora-api` meta).
  Home goes to `/start/` while the page is on and not finished: for anybody while there
  is nobody, then only for the owner.
- **Built in:** `index.html`, `onboarding.css`, `onboarding.js`, `api.js` under
  `internal/daemon/web/ui/onboarding`, plus `/start/theme.css`, made from the colours of
  `ui.css`. The stand-in daemon (`mock.js`), its preview theme, `check.py` and the walk
  test stay in `dev/onboarding` and are never served (`TestTheSetupPageShipsNoStandIns`).
- **Who:** before there is an owner only `GET state`, `claim` and the two passkey calls
  answer; everything else is for an owner, after their passkey at the site. Writes must
  be same-origin JSON (or the upload form).

| Call | Does what the existing code does |
|---|---|
| `GET /setup/state` | start.json plus `passkeys`: whether a passkey can be made where the page was opened |
| `PUT /setup/steps/{step}` | start.json only; owner and models cannot be skipped |
| `POST /setup/owner/claim` | the setup code of `zmora code` or the install token, as at `/login`, with its wrong-try limit; refused on an open site (use `zmora claim`) |
| `POST /setup/owner/passkey/options` | the same options as `/pass/new` |
| `POST /setup/owner/passkey` | checks it as `/pass/keep` does, makes the owner with the passkey and recovery codes (shown once), signs in. Without a site address: owner by code, passkey later |
| `GET /setup/providers/catalog` | the provider kinds that take an address or key; model servers answering on this machine's loopback |
| `POST /setup/providers/test` | the provider form's checks, then asks it for models; saves nothing |
| `POST /setup/providers` | the provider form (`saveProvider`) |
| `POST /setup/providers/signin` | starts a subscription sign-in with the machine's Claude Code (`beginSignIn`) |
| `POST /setup/providers/signin/{id}` | finishes it with the pasted code, adds and tests it (`endSignIn`) |
| `POST /setup/providers/adopt` | adds a sign-in already on this machine (`adoptSignIn`) |
| `PUT /setup/models` | the worker and orchestrator chains (`saveChain`), task cap, daily budget |
| `POST /setup/models/try` | one call to the main model, counted as spending |
| `POST /setup/knowledge/check` | counts readable files in a whole path on this machine |
| `POST /setup/knowledge` | sets the owner's notes folder, as the people page does; `create` makes `notes/ID` in the data folder |
| `POST /setup/knowledge/{id}/import` | files into a folder made here only; 25 MB a file, 200 a time; a linked folder is only read |
| `PUT /setup/memory` | the owner's persona: what to call them, about them, reply length |
| `GET /setup/connections/catalog` | the connection kinds; connecting is under Settings, Connections |
| `POST /setup/connections/{id}/start` | where to get that connection's key |
| `PUT /setup/agents` | checks the names; every agent uses the chosen models |
| `PUT /setup/approvals` | whether running a command asks (`approvals.work`); sending, spending, deleting, pushing and installing always ask; task and day caps |
| `POST /setup/first-task` | a conversation, as the chat page starts one |
| `GET /tasks/{id}` | that task's state and summary, the owner's own only |
| `POST /setup/finish` | marks start.json finished; home is home again |

What follows is Duet's contract as handed in.

---

# Zmora first-run setup: contract and landing plan

A fresh instance opens this flow instead of the home page until its owner finishes or skips each step:
owner claim and passkey, AI providers and models, knowledge base, memory, agents and connections, approvals and budgets, first delegated task.
Nothing in it names a person, host, model or provider. Every choice comes from the daemon, and every default is generic and on the safe side.

## Files

| File | Ships | What it is |
|---|---|---|
| `index.html` | yes | Page shell. No inline script or style, so it works under `script-src 'self'; style-src 'self'`. |
| `onboarding.css` | yes | Layout. Colours only from the theme variables `--bg --sunk --line --local --run --quiet --ink --needs --bad`. Every selector is under `.ob`. |
| `onboarding.js` | yes | The seven steps, checklist, resume, mobile layout. Builds the DOM with `textContent` only. |
| `api.js` | yes | The only file that calls the daemon. `ENDPOINTS` lists every call. |
| `mock.js` | preview only | Pretend daemon, loaded only with `?mock=1`. Setup code `2468-1357`. Drop it from production builds. |
| `preview-theme.css` | preview only | Theme values for previewing outside the daemon. Drop it and its `<link>` when the daemon's shell supplies the variables. |
| `check.py` | dev | Rule checks. `python3 onboarding/check.py` must print OK. |
| `tests/walk.mjs` | dev | Browser walk on the preview backend with a virtual passkey device: `node tests/walk.mjs <onboarding dir> <screenshot dir> [paced]`. Needs `playwright-core` and `@sparticuz/chromium` (or swap in a local Chromium). |

## Mounting

- Serve the folder at `/setup/` (or any path) from the daemon's embedded UI. `index.html` reads the API base from `<meta name="zmora-api" content="/api/v1">`.
- If the daemon uses CSRF tokens, render `<meta name="csrf-token" content="…">` into `index.html`; `api.js` sends it as `X-CSRF-Token`.
- Calls use `credentials: 'same-origin'`. After the passkey step the daemon sets the owner's session cookie; every later call needs it.
- Routing: while `GET /setup/state` says `fresh: true`, the home route redirects to `/setup/`. After `POST /setup/finish`, `/setup/` redirects home.
- Errors: any non-2xx answer with `{"error": "plain sentence"}`. The page shows that sentence as is, so write it for a person.

## Endpoints (all JSON, under the API base)

`GET /setup/state` → `{fresh, steps: {owner, models, knowledge, memory, agents, approvals, first_task: "todo"|"done"|"skipped"}, data: {started_at, <step>: {…}}}`.
Open to anyone while no owner exists (it holds nothing secret then); owner-only afterwards. `data.started_at` is set the first time the page is opened and drives the setup timer.

`PUT /setup/steps/{step}` `{status: "done"|"skipped"|"todo", data}` → the new state. Saves progress for resume. `data` holds only what the page shows again (never keys). `owner` and `models` can't be skipped.

`POST /setup/owner/claim` `{code, name}` → `{claim_token}`. The code is printed once to the terminal or log on first start, is single use, and expires. Rate-limit wrong codes. Answers 409 once an owner exists.

`POST /setup/owner/passkey/options` `{claim_token}` → WebAuthn `PublicKeyCredentialCreationOptions` as JSON, binary fields base64url, wrapped as `{publicKey: …}`. Ask for `residentKey: "required"`.

`POST /setup/owner/passkey` `{claim_token, credential}` → `{ok}`. `credential` is the `PublicKeyCredential` as JSON with base64url fields (`id, rawId, type, response.clientDataJSON, response.attestationObject, response.transports`). Verify, store, make this person the owner, set the session cookie, burn the code.

`GET /setup/providers/catalog` → `{kinds: [{id, label, needs_url, needs_key, default_url}], found: [{kind, label, url}]}`. `kinds` is every provider type the daemon supports. `found` is local model servers the daemon detected on its own machine (for example, OpenAI-compatible servers answering on loopback ports). Empty lists are fine.

`POST /setup/providers/test` `{kind, url, key, label}` → `{ok, error, models: [{id, label, local, price_in, price_out, ctx}]}`. Connects, lists models (discovery), stores nothing. Prices are USD per million tokens; `local: true` means no cost.

`POST /setup/providers` `{kind, url, key, label}` → `{id}`. Stores the provider; the key goes to the daemon's secret store and never comes back to the browser.

The catalog also has `signin: {kind, label, available, missing, found: [{dir, account}]}` and each kind `advanced` (an API billed by use where a subscription to the same models can be signed in to; the page lists those last, under "Advanced"). A subscription is signed in to, never given a key:

`POST /setup/providers/signin` `{}` → `{id, url}`. Claude Code on the daemon's machine starts its own sign-in in a folder of its own and shows `url`; the person opens it on any device and signs in. At most three are open per person; each ends after 15 minutes.

`POST /setup/providers/signin/{id}` `{code}` → `{ok, error, id, label, kind, account, tested, detail, models}`. The code the sign-in page showed is passed to Claude Code as typed and kept nowhere; one try per sign-in. The account is added as a provider of the person and tested. The same account signed in to again is the one already there. Each account is a provider of its own; the main model then has one step for each of them, so they take turns when one reaches its limit.

`POST /setup/providers/adopt` `{dir}` → as above. Adds a sign-in found on this machine (`signin.found`) for the owner.

`PUT /setup/models` `{main, fallbacks: [model ids in order], caps: {task_usd, day_usd}}` → `{ok}`. `null` cap means none.

`POST /setup/models/try` `{model}` → `{ok, error, reply, ms, usd}`. One short test prompt through the real routing, counted against the caps.

`POST /setup/knowledge/check` `{path}` → `{ok, error, files, bytes}`. Read-only look at a folder on the daemon's machine.

`POST /setup/knowledge` `{mode: "path"|"create", name, path}` → `{id}`. `path` links an existing folder read-only; `create` makes an empty base.

`POST /setup/knowledge/{id}/import` multipart, field `files` (many) → `{files}` imported count.

`PUT /setup/memory` `{call_me, about, reply_style: "short"|"balanced"|"detailed", keep: {preferences, facts}}` → `{ok}`. Writes the first, owner-written memory page.

`GET /setup/connections/catalog` → `{connections: [{id, label, about, connected}]}`.

`POST /setup/connections/{id}/start` → `{url}`. An `https://` sign-in address that the page opens in a new tab, or empty when the connection needs no sign-in. The page opens nothing else.

`PUT /setup/agents` `{agents: [{name, role, model}]}` → `{ok}`. First run starts with one agent, "Assistant", on the main model.

`PUT /setup/approvals` `{ask: {send, spend, delete, shell, push, install}, budgets: {task_usd, day_usd, month_usd, warn_pct}}` → `{ok}`. Every `ask` defaults to true.

`POST /setup/first-task` `{agent, text}` → `{task_id}`. A normal delegated task under the approvals and budgets just saved.

`GET /tasks/{id}` → `{status: "working"|"done"|"needs_person"|"needs_answer"|"failed"|"stopped", summary, cost_usd}`. Polled every 1.5 s.

`POST /setup/finish` → `{home}`. Sets `fresh: false`.

## Defaults on a fresh instance

Empty name, empty knowledge, empty memory, no providers or connections. Generic suggestions only. Caps prefilled as placeholders ($1 a task, $10 a day) but saved only if the owner types them. Every "ask me first" box on. Nothing personal and no specific vendor is hardcoded; `check.py` fails if it finds one.

## Acceptance

- Walk from setup code to finished first task in under 10 minutes: preview walk below, and the same walk on a real fresh install before cutover.
- `python3 onboarding/check.py` prints OK.
- Browser walk on the preview backend (desktop 1440x900 and phone 390x844, dark and light): every step, a wrong setup code, a refused key, the test-message gate, reload mid-way resumes on the same step with progress kept, no sideways scroll, no console errors.

## Landing (low risk, reversible)

1. Review: read `api.js` against this contract; map each endpoint to a daemon handler (new handlers where none exist).
2. Integrate behind a flag, for example `ui.onboarding: off` by default. With it off, nothing changes for existing instances.
3. Preview: build with `mock.js` and `preview-theme.css`, open `/setup/?mock=1`, and run the browser walk. Then a real fresh instance in a throwaway data folder, flag on, timed walk.
4. Deploy: production build without the two preview files, flag still off. Turn it on for new instances only; existing instances already have `fresh: false`.
5. Notify the owner of what changed, with screenshots.
6. Rollback: turn the flag off (the home page comes back, saved settings stay), or revert the commit. The flow only writes through normal settings endpoints, so no data migration is needed either way.
