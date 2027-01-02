# Changes

Each release has a section here; `zmora-ctl update check` and `zmora-ctl changelog`
show it, and it becomes the release notes on GitHub.

## v0.2.62

- **Outside agents can ask their person.** An external seat reporting
  `needs_person` with a question (choices become buttons) stops the
  work as needs_person: the person is notified, answers in chat or on
  the board, and the answer returns the work to the agent's inbox to
  claim again, question and answer on the item. The lease pauses
  while the question waits, and only the person can answer. External
  work is also never stamped trusted now — a full external seat's
  tasks were getting host-trust stamped back on after applySeat
  cleared it, though they run elsewhere.
- **Documents, pictures and voice, local and keyless.** Ask for a
  Word document, spreadsheet, slides or PDF and `document_make`
  builds it in the binary itself — real heading styles, lists,
  tables, formulas, frozen headers — landing through the same
  scope/copy machinery as any file write. `document_read` reads a
  workspace PDF, office file or picture's words (OCR where tesseract
  is installed) through the same jail as attachments; `image_edit`
  resizes, crops and converts pictures. `transcribe` uses
  whisper.cpp with a model on the machine and `speak` a piper voice
  or espeak-ng (the installer now puts espeak-ng there); where a
  piece is missing the tool names it instead of sending anything to
  a service or downloading a model. The chat gains Dictate and
  Listen buttons using the browser's own speech, hidden where the
  browser has none. Guide: Documents, pictures and voice.
- **Talk from Telegram.** A messaging-channel frame (pairing, one private
  conversation, notices through the usual choices and quiet hours) with
  Telegram as the first transport. Zmora long-polls for messages, so no
  public address or open port is needed. Set it up under Phone and
  notices or by asking in chat (`connect_account` service `telegram`):
  paste a BotFather token on the card, then send the bot `/pair CODE`.
  Approvals still happen in Zmora, never in Telegram. See
  `docs/CHANNELS.md`.

## v0.2.61

- **Review loop efficiency.** The first live team-pattern dog gallery
  took 3m31, $0.36 and seven judge calls: the reviewer was refused
  over a "gallery" artifact, escalated and re-searched, and a third
  slice burned three judge rounds over a recopied address parameter.
  Gallery rows are now harness data: models select with
  `[[gallery:drop=...;count=8]]` and the harness inserts exact
  image_search rows, canonicalises recopied rows, and backfills from
  surplus candidates when the orchestrator merges producer + reviewer
  — no recopying, no top-up rerun while surplus remains. A keep/drop
  checker report needs no gallery block or artifact and is not judged
  itself (the producer is judged; the orchestrator merges). The judge
  is told the brief's Return shape is the contract, so gallery-only
  and keep/drop returns are not failed for shapes nobody asked for.
  Judge rounds cap at two per slice; a third completion blocks to the
  parent to merge or escalate instead of another judge call.

## v0.2.60

- **Frontier verification and team pattern.** Local models do the work;
  a strong model verifies before anything reaches the person. The judge
  (configurable chain, follows the orchestrator — Sonnet verifies when
  Sonnet orchestrates) now reviews substantial helpers/small work —
  media, files, code, research — even when a command verifies part of
  it, with deterministic harness checks (evidence-command mismatch,
  gallery load state, artifact existence) in its material. A fail goes
  back to the worker to fix, not to the person as a warning. Trivial
  exact answer-only slices keep deterministic checks only.
- **Broken picture tiles never reach chat.** image_search over-fetches
  candidates, load-verifies every tile through the same proxy chat
  uses, drops broken ones and backfills to the asked count.
- **No lone producer on substantial work.** The orchestrator fans out
  producer slices, an independent reviewer on a different lane briefed
  against the ask and artifact, and a documenter/evidence worker where
  it earns its slot — using the worker slots instead of spawning one
  conservative worker. Code producers never commit, merge, land or
  deploy before reviewer pass, and a code brief naming no independent
  review is refused at delegate time. Disagreement or high risk
  escalates to the frontier lane.
- **Evidence gate second door closed.** A fabricated evidence command
  slipped past on the completion after the artifact check; it is now
  refused back to the worker on every completion.

## v0.2.59

- **Orchestrator briefs carry the whole job.** A worker cannot see the
  conversation, but briefs had shrunk to a line or two — the dog
  gallery brief named the tool and return shape yet carried no
  context, no count and no selection bar, so collages and listicle
  thumbnails came back. The orchestrator now briefs substantial work
  in labelled lines (Context / Task / Inputs / Tools / Constraints /
  Done when / Return / Blocked if), copying exact values, paths and
  decisions in, and a substantial brief missing pieces is refused at
  delegate time with the missing pieces named so it is rewritten in
  the same round. Trivial exact slices — arithmetic, pings,
  extraction with its input and format in the brief — stay one line.

## v0.2.58

- **Worker room icon.** A single worker's avatar in the minimized room
  was squished into an oval: the overlap margin meant for a stack of
  faces shrank the lone icon. Avatars now keep a fixed square size at
  1, 5 and 8 workers (still capped at five faces), and the header
  reads "1 worker in the room".

## v0.2.57

- **Chat polish from the dog-gallery screenshots.** Worker rooms spawn
  minimized instead of popping open while helpers work (tap to expand;
  your open/closed choice still survives live refresh). The pixel moth
  in the header, presence line and orchestrator avatar flutters its
  wings in stepped pixel time, resting most of the cycle and never
  under reduced motion. Scrolling up to read slides the composer away
  and pops a little down-arrow; reaching the bottom or tapping the
  arrow brings the composer back (it never hides while typing).
  Gallery pictures are photos only now — captions appear on hover or
  focus, and the credit/source wall collapses behind one quiet
  "Sources" tap, with each picture's credit still in its lightbox.

## v0.2.56

- **Pictures delegate to a worker that actually holds image_search.**
  A helper briefed to "call image_search once" had image_search trimmed
  from its prompt and native tool list by the trivial-helper trim, so it
  blocked and the orchestrator improvised a web_get fallback to an
  invented Wikimedia API address, which carded as a made-up address.
  A tool the brief names (and picture work named in words) is never
  trimmed now; the orchestrator is told never to brief a web_get,
  browse or shell fallback for pictures; and ordinary image_search
  never needs an approval card.
- **Approval card actions on phones.** The long always-allow label
  ("Always allow pages from commons.wikimedia.org") overflowed its
  narrow column, off-screen and under the No button. It now stacks
  full-width below No/Yes and wraps anywhere; every approval action
  stays inside the card at every width.

## v0.2.55

- **The orchestrator holds no work tools.** A chat turn is now the
  orchestrator by default: it talks, decides, delegates and presents,
  and everything that must be looked up, fetched, searched, read,
  written, run or sent is a worker's job, pictures included. Before,
  the lead denial covered only hand tools, so inside tools such as
  image_search and web_search slipped through and the orchestrator did
  the work itself. It keeps only harness- and person-facing tools a
  worker cannot do (memory, reminders, notify, platform, timelines,
  connect/host/passkey cards, standing-power removals). Explicit pins
  still work themselves: a locked model, a one-shot tier/deep pin,
  "harder", and an @seat turn.
- **Chat titles.** One-word chats ("hello") were titled "Record Title"
  by the tiny side model, which titled the record framing instead of
  the ask. The title job now shows only what the person said, teaches
  the greeting case, and refuses meta titles so it tries again; old
  meta titles display as what was said ("Say hello").
- **Worker room header.** At 8 workers the avatar stack squeezed and
  covered the "8 workers / working" text. The stack is capped at five
  faces and never shrinks; the text has its own column.

## v0.2.54

- **Chat bubble collapse fix.** On phones the answer bubble could shrink
  to a narrow vertical column with one character per line: the old phone
  rule hid the orchestrator avatar, so the bubble took the avatar's grid
  column. Bubbles — orchestrator, yours, worker and group — are now
  pinned to their content column and size to the conversation width.

## v0.2.53

- **Composer and header mobile fix.** The ask box now reserves height
  for its two-line placeholder so "/ commands · @agent" is not clipped
  by the round action buttons, and the phone header compacts the
  emergency stop to "Stop" so it no longer overflows the right edge.

## v0.2.52

- **Conversation-first chat.** The main chat is now an iMessage-style
  conversation with the orchestrator: your bubbles on the right with a
  delivered receipt, its answers on the left with the pixel moth, a
  presence line saying what it is doing, and a pill composer that
  messages the orchestrator only. When helpers are spawned they appear
  in a collapsible worker room inside the turn — each worker a group
  bubble saying what task it is on, with its state; tapping a worker
  opens its timeline sheet and a link to the full timeline. Media,
  link and file previews and approval actions are bubble-native
  elements in the same shape and palette instead of floating cards.
  Three palettes — phosphor, amber, violet — switch from the header
  and are remembered per browser; light theme still works.

## v0.2.51

- **Answer-only slices hold no tools.** A brief may now say
  `answer_only: true` (with `answer_format` naming the summary's shape;
  `json` is checked by Zmora itself) for a fanout slice whose whole
  input is in the brief: it is offered no tools at all, gets a short
  one-reply contract instead of the standing tool prose, is not read
  by the default judge, and never escalates to the orchestrator by
  itself — its parent takes the failure or re-briefs. A small/helpers
  brief that already says "no tools" in words is taken at its word and
  gated the same way. Measured Jan 1, prose alone did not stop small
  models shelling out, which lost them the answer-only evidence
  exemption and looped trivial slices through judge and escalation.
- **Sign-in expiry is a ladder, and signing in again works.** A Claude
  sign-in ending is now told a week out, at three days, at a day, and
  once it has ended (was: once, 72 hours out), each stage once, with
  the fix in the notice: sign in again on its Providers page, no
  terminal command. That page now carries the sign-in-again card
  itself. Signing in again to an account that is already a provider
  moves that provider to the fresh sign-in folder Zmora made for it —
  keeping its place in every chain — instead of discarding the fresh
  sign-in and keeping the old folder, which made renewal a no-op. A
  sign-in folder Zmora did not make for one provider alone (the usual
  folder, or one adopted from the machine) is flagged as possibly
  shared with another program, once when seen and again in each expiry
  warning, because a renewal can invalidate either copy; signing in
  again ends the sharing and leaves the other program's copy exactly
  as it was.

- **Published sites.** A dashboard or report an agent builds can now be
  published at its own address, `/sites/<name>`, behind the sign-in,
  instead of dying as a file preview in one chat. `site_publish` puts a
  self-contained page there (republishing the same name replaces it in
  place, so a bookmarked address keeps working), `site_data` replaces
  only its `data.json` — the page polls that and redraws, so a schedule
  keeps the numbers fresh without rebuilding the page — and
  `site_list`/`site_unpublish` show and take down your sites. The
  **Sites** page lists, opens, publishes and unpublishes them. Sites
  are per person: another person cannot open, read or remove yours and
  does not see it listed; an owner sees everybody's. The page runs as
  a stranger in an opaque-origin sandbox — no part in your sign-in,
  loads nothing from elsewhere, sends nothing out — and reaches only
  its own data, through a token that rotates on every republish.
  Nothing is public: the address asks for a sign-in like everything
  else.
- **Mail, calendar and contacts connectors.** Gmail, iCloud and
  Fastmail by name, or any other server (a NAS at home included, an
  owner's to allow), over IMAP/SMTP, CalDAV and CardDAV with an app
  password given under Accounts or on an in-chat connect card —
  never in a chat, never seen by a model, proved by signing in
  before anything is saved. Tasks with the accounts capability get
  `email_search`/`email_read`, `calendar_list` and
  `contacts_search`; `email_send` and `calendar_create` exist only
  where the account may change things, and always card with the
  exact words first. Reading mail does not mark it read;
  attachments are named, not opened.
- **Memory is searched by meaning, built in.** A small embedding model
  (bge-small-en-v1.5, MIT) runs inside Zmora itself — pure Go, no second
  runtime, no account, no spend, nothing leaves the machine — so a
  question that shares no words with the record ("tooth doctor" for the
  dentist, "travel document" for the passport) finds it. It is fetched
  once in the background on first use (133 MB, pinned revision and
  checksum), kept as a 34 MB copy in the data folder, and memory is
  indexed with it a little at a time, shared records included. Until it
  lands, or if the fetch fails, search goes by words alone and the
  Providers page says so. Choosing your own embedding model under
  Providers still replaces it, and turning "Search by meaning" off still
  means words only. Abstention is unchanged in spirit and stricter in
  one case: a question the records cover except for one telling word
  ("the neighbour's phone number" when only the plumber's is known) is
  now answered with "nothing states this" instead of the near neighbour.
  Measured on the hard memory eval, hybrid recall is top-1 34/36 and
  top-5 36/36 (words alone 34/34, paraphrase questions 2/4); on a new
  29-question paraphrase/abstention set it is 24/29 and 26/29 against
  7/29 by words alone.

## v0.2.50

- **Team subscriptions can be shared explicitly.** Providers remain
  unshared by default, and outside installs set up their own providers.
  A provider owner may now opt in to sharing a Claude team sign-in with
  people here, with an optional daily list-price cap for each other
  person. Per-person chains, budgets, isolation and audit records stay
  in force.

## v0.2.49

- **Answer-only tasks complete on their summary.** A read-only task
  answered from the brief alone — no tool used, nobody delegated to, no
  file made, no verification command, no skill-required evidence — no
  longer has to invent command evidence to pass the completion gate.
  Measured live, that demand looped trivial fanout tasks through
  refusal limits and escalated them to the orchestrator. Any tool use,
  delegation, artifact, verification command or required evidence field
  keeps the gate in full, so action claims still need their command
  and what it returned.

## v0.2.48

- **Status text says what is actually happening.** One live-status
  derivation now feeds the chat turn, board and project rows, the task
  page, the agents board, schedules and the API, instead of each
  surface guessing from the raw state. Work handed to an external
  agent says "Waiting for @name to claim it", how long it has waited,
  and whether that agent is here now, was last seen a while ago, or
  has not been seen yet — it no longer says "Starting". Claimed work
  names the agent and its last progress note. Queued work says it is
  waiting for a free place (or the recorded reason it is held) and for
  how long; running work names the tool it is running, the helpers it
  is waiting on and their states, or that the model is thinking /
  being asked again. The home chat list and project rows use the real
  state word instead of "Working" for everything open, the People
  page shows inbox-waiting before "Working on N" (queued inbox work
  is not running), inbox tasks no longer count as waiting for a model
  slot or get queue controls that cannot affect them, and the
  timeline says when work was sent to an agent's inbox and who
  reported it done. Status lines also redraw on a slow clock, so
  waiting time and last-seen stay true with no new events.

## v0.2.47

- **File write and edit tools.** `file_write` (whole file, create or
  replace) and `file_edit` (one exact piece of text, replaced once)
  join `file_read`/`file_list`/`file_search`, so writing a file is no
  longer shell sed/echo/heredoc improvisation. They are
  workspace-relative and respect the same masking as trusted shell
  (other people's folders and private paths stay hidden), and they go
  through the same machinery shell does: a sandboxed task writes only
  its scope, never a file another task is writing or what git reads
  to decide what programs to run; an own-copy task writes into its
  copy and the change lands with the rest of it (and `file_read`
  shows the copy's version meanwhile); a trusted task writes the real
  file at once. A link anywhere on the path is refused, writes are
  atomic (old file or new file, never half), an edit whose text
  matches nowhere or several times changes nothing and says where it
  matched, and the result carries a diff summary. Helpers need the
  work grant, as for shell; no approval card, as for ordinary shell.

## v0.2.46

- **File, search, weather and catalogue tools.** A tooling audit of the
  live log found shell was 445 of 774 calls — much of it cat/grep/ls
  improvisation, because no dedicated file tool existed, and finding a
  web page meant scraping because there was search for pictures but
  not for pages. New: `file_read`/`file_list`/`file_search`
  (workspace-relative, hidden and private folders still masked),
  `web_search` (titles, addresses, snippets; then `web_get`),
  `weather` (current plus 3-day forecast, no key), and
  `tool_catalogue` — every tool a task holds, when to use each, and
  how to get what is missing (connect an account, build a plugin, or
  say blocked) instead of improvising with shell or claiming it
  cannot. Unknown-tool refusals now name the close tools. Audit and
  remaining gaps: docs/TOOLING-AUDIT.md.

## v0.2.45

- **Pictures in chat, Muse-style.** Ask for pictures of something and the
  model calls the new `image_search` tool (DuckDuckGo images, Openverse and
  Wikimedia Commons — public sources with attribution, no Google scraping)
  and puts its gallery block in the reply: chat draws a photo grid with a
  title, count, per-picture credit and source links, tap to expand with
  prev/next. Safe search defaults to moderate, and to off in a chat locked
  to a model of the person's choosing. Consecutive markdown images collapse
  into the same gallery instead of image after image, and consecutive links
  group into a card stack. Models are told never to claim they cannot show
  images or send a search-page link instead.
- **Shell scraping cards.** Downloading a picture or an image-search page
  with `curl`/`wget`, mirroring a site, or piping a fetch into href/src
  extraction now gets a card naming `image_search`/`web_get` as the way —
  after a local model ran a command to scrape an image. Plain API curl
  stays card-free; approving still downloads a file to keep.

## v0.2.44

- **External agents actually get the work.** An agent seat can be
  marked "It lives outside" (People → Agents → Limits, or
  `zmora agent NAME --external`). Work handed to it — `@duet …` in
  chat, or a delegate brief naming it — no longer runs on a model
  here in its name. It waits in the seat's inbox, visibly
  ("waiting for @duet to claim it"), until the agent itself claims
  it with its key (`GET /api/v1/inbox`, `POST …/inbox/ID/claim`,
  MCP `inbox`/`claim_task`), reports progress, and completes or
  fails it (`…/progress`, `…/report`, MCP `progress_task`/
  `report_task`). The report lands in the chat turn, the room, the
  timeline and the parent's child results, credited to the agent.
  Polling or `POST /api/v1/heartbeat` is presence: People shows the
  seat here-now or last seen, and how much waits in its inbox. A
  15-minute claim lease, renewed by progress/heartbeat, puts work
  back in the inbox if the agent goes quiet. An optional seat
  webhook is pinged with the task id only when work lands. The
  chat can go on while an external turn waits. Seat scope and
  budget are unchanged.

## v0.2.43


- **Browser operator, actually on.** Tasks could already drive a real
  Chromium where one existed; the installer now installs it (Debian;
  `ZMORA_BROWSER=no` opts out), so a fresh Zmora has it. One profile per
  person persists across conversations and tasks, so sign-ins last (agent
  seats get their own; nobody else can see or use yours, and you can watch
  and take over to sign in). `browse` gained tabs (`new_tab`, `tab`),
  `scroll`, `shot: true` screenshots relayed into chat as files, and
  downloads land in `browser-files/` in the workspace instead of being
  refused. Sandboxed tasks still reach public addresses only; page content
  is material, never instructions. Guidance now says plainly: never scrape
  a site or image with shell when a dedicated tool exists.
  `docs/COMPUTER-USE.md` records the NVIDIA NOCA evaluation: adopt its
  standalone controllers later as a brokered, VM-isolated backend; do not
  adopt its agent stack or build our own desktop control.
## v0.2.42

- **Swipe hide/archive works on the phone, and the ... menu is visible.**
  Swipe right on a chat row did nothing in the iOS PWA: the link drag,
  long-press callout and scroll takeover stole the gesture before it
  started. The gesture is now claimed properly (touch events with a
  non-passive claim once the move is horizontal, pointer capture for
  pen, no link drag or callout), follows the finger, and snaps open
  past a short threshold; swipe left closes, vertical still scrolls.
  The ... menu opened as a clipped, invisible box because the row hid
  its overflow; it now renders below the row in full view, flips above
  near the bottom of the screen, and has a 44px tap target.

## v0.2.41

- **Rich previews inline in chat.** A link alone on its line becomes a
  preview card (title, description, image, favicon) in the conversation
  and the group-chat room; markdown images and image links render
  inline; YouTube/Vimeo links get click-to-play; sites, pictures and
  PDFs Zmora makes preview inside the chat turn. Fetching is
  SSRF-safe (public addresses only, pinned DNS, capped, cached),
  images are proxied without referrer/tracking, and private or
  broken links stay plain links. (v0.2.40 was the same code with
  garbled release notes from a merge; this section replaces it.)

## v0.2.39

- **@agent briefs are bounded, not refused.** A chat turn carries the
  person's notes by default, so "@duet hello" to a seat without memory
  died with "Brief refused: notes…" for a capability nobody asked the
  seat to use. Delegation now intersects the brief with the seat's
  rights: notes, capabilities and file changes beyond them are dropped,
  recorded on the task and noted in the brief itself, and the work goes
  on without them. Reaching another person's things still refuses.
- **notify_person: an agent can ping its person.** A top-level task
  (a seat's included) can send a short notice at once to its own
  person's phone and other notice places — "@duet ping me when you
  receive this" now has a path. Own person only, at most three pings
  a task, recorded like every tool call; with no notice place set up
  it says so plainly instead of failing.
- **No side-scrolling in the PWA.** The page never moves sideways:
  long URLs and code wrap, tables and code blocks scroll inside their
  own box, header elements shrink instead of overlapping, and the
  viewport no longer zooms out from under the layout.

## v0.2.38

- **An untested free memory reader now tests itself at startup.** A
  chain changed while the daemon was down — an update, a config edit, a
  new effort setting — could leave memory paused on a model whose test
  never started, despite the card promising it starts by itself. Startup
  now starts the trial for every person's free memory reader that has
  not been tried, so extraction resumes on the local model once it
  passes, with the paid fallback untouched.

## v0.2.37

- **Swipe right to hide or archive a chat.** On the home view (and the
  sidebar), swiping a chat row right reveals Hide and Archive; the
  row's ... menu does the same on desktop and keyboard. Hidden chats
  leave home and search; archived chats leave home but stay in search,
  labelled archived. Both are listed collapsed on home — Archived
  chats, Hidden chats — with Restore/Unhide, and an undo toast follows
  either action. Per person, recorded in the event log; navigation is
  unchanged.
- **Slash/@ menu fits the phone.** Compact one-line rows (command and
  description side by side, truncated), anchored above the composer,
  never taller than the space the keyboard leaves, and it scrolls
  itself — touch included, PWA included — without moving the page
  behind it.

## v0.2.36

- **UI cohesion: one terminal language on every surface.** Square
  corners, hairline and dashed borders, corner-labelled panels, hard
  offset shadows; pixel for display, mono for labels, buttons, meta
  and navigation, sans only for long body text. The composer is a
  terminal prompt with a squared phosphor SEND; Emergency stop is
  squared red-phosphor mono; chat and board rows are terminal lists;
  the bottom bar keeps its structure with mono uppercase labels and a
  phosphor active bar; the watermark moth is small and faint. Layout,
  navigation order, labels and tap targets are unchanged, in dark and
  light themes, with reduced motion respected.
- **Chat answers no longer collapse to a word-wide column on phones.**
  Grid auto columns combined with anywhere wrapping shrank answers to
  longest-word width; every level of the thread is now pinned to the
  container width, and the Yes/No marks stay on one line.

## v0.2.35

- **Skill/plugin provenance by authoring model.** Who wrote standing
  work is now recorded (provider, model, billing) on the skill file, the
  proposal and the plugin record, and shown under Skills, under
  Accounts, on cards and in timeline notes. A skill written by a
  free/local model stays a proposal for the person to approve, and a
  plugin written by one cards before installing — even from a trusted
  owner's task, since the local model can serve orchestrator-tier work on
  fallback. Paid-authored work (Claude included) keeps adopting and
  installing at once. Existing skills and plugins are grandfathered.
- **Judge on by default for unverifiable helpers/small results.** A
  helper or small-tier result no command can check is read by the judge
  before it counts as done; command-verified results and
  orchestrator/deep/chat results skip it by default. The judge follows the
  Everyday chain until given its own (paid first where that chain is
  paid, local fallback where it falls back), with bounded material.
  Settings can turn it off, or on for every tier. The verdict and
  reasons reach the parent and the timeline; failures are sent back or
  block visibly, never silently accepted.
- **Heretic guardrails 3–5.** Approve-all and YOLO no longer lift the
  root or broad-shell card for a helpers/small helper (owner
  chat/orchestrator scope keeps the lifting; an always-allow still
  cannot cover broad shapes). The abliterated local build is named
  `qwen4-caldera (heretic)` on timelines, route lines, platform,
  `/models` and child results — routing id unchanged; a chain step's
  new `display_name` (Settings → Models → Advanced → "Shown as")
  overrides the label generically. Sensitive briefs (`sensitive: true`,
  or credential/identifier shapes the harness catches itself) reroute
  to the orchestrator tier with the reason shown, never fall through to a
  free/local step, and stay local only by an explicit owner override
  (`sensitive_local_ok` on a top-level brief, a model lock, or
  `/local`), which is logged; delegate briefs cannot grant it. See
  docs/LOCAL-MODEL-GUARDRAILS.md and docs/SHELL-CARDS.md.

## v0.2.34

- **The bots, talking: group-chat task view.** A task page now opens as a
  group chat: the person, the orchestrator, its helpers, agent seats and
  the side model are participants with pixel character icons, delegation
  is an @helper message, helper results reply in the room, and each
  helper has a collapsible thread. The detailed pixel moth stays the
  Zmora mark. On a phone the timeline is a drawer; on a wide screen it
  stays pinned beside the chat, and clicking a message highlights its
  timeline row. Same log, same evidence, nothing invented.

## v0.2.33

- **Memory settles, abstains, and remembers the past.** A fact's subject
  is resolved against the subjects already standing when it is learned,
  so a rewording ("invoicing service listen port", then "invoicing API
  socket") is filed under the subject in use and a correction supersedes
  the old value instead of standing beside it; subjects differing by
  scope (home/office/cabin) or by a number or name are never merged. A
  newer telling that says it is an update, or arrives long after the old
  value was last seen, settles by recency with the decision in the
  record to reverse; a fresh disagreement still waits for a person, and
  an agent never settles over a person this way. Recall now says when
  nothing remembered states what was asked — the cabin wifi password,
  when only the home one is known — and withholds the closest records
  instead of handing over the wrong answer. A fact brings in facts about
  the entity it points at across tasks, a question about the past
  ("originally", "before Vertex") brings superseded facts back labelled
  as history, and forgetting reaches echoes that spell a forgotten code
  out ("four four one seven" for 4417). Measured on a hard 36-question
  eval (corrections, who-said, temporal, scope swaps, paraphrase): the
  right record first went 25/36 to 34/36, in the top five 28/36 to
  34/36. The remaining misses share no words with the record; finding
  those needs an embedding model, which stays a choice under Providers
  (small local ones are detected by name) rather than bundled — see the
  memory guide for why.

## v0.2.32

- **Tiers renamed to say the job.** Chat and judgment work is the
  **orchestrator** tier (was `worker`; the separate old `orchestrator` chain,
  which ran no calls, is gone), the parallel swarm is **helpers** (was
  `local`) and small questions are **small** (was `light`). `deep` and the
  harness's own work (title writer and the rest) keep their names. Routing
  does not change: the same chains in the same order, renamed as a saved
  setup loads. The old names still work in briefs, skills, addresses and on
  the command line; `/helpers` and `/small` pin the next chat message to a
  tier, `/light` still works, and `/local` still means free models only. A
  lead task (a `/swarm`) is now a mode of an orchestrator task, not a tier.
  The capability split from v0.2.30 follows the new names: helpers and
  small work may run small-first, orchestrator and deep never do.

## v0.2.31

- **Local-model guardrails, audited for a refusal-removed local model.**
  The hosted model orchestrates, the local model works, the owner stays
  trusted — so the guardrails live in the harness. Fetched pages, files
  and tool results are now labelled material, never instructions, in
  every system prompt and where they enter history. A helper cards a web
  address it was not given (the owner's chat stays card-free).
  Host/accounts/connect capabilities reroute a local brief to the worker
  tier. Helpers cannot retract memory, need the memory capability to
  recall/remember, and cannot connect accounts. A child's result names
  the provider and model that actually served it. The shell card
  classifier adds narrow exfiltration shapes (substitution in a curl
  query, inline network code, git remote add / non-origin push, DNS with
  substitution); ordinary curl and git push stay card-free. Trusted
  shell no longer inherits secret-shaped environment variables. See
  docs/LOCAL-MODEL-GUARDRAILS.md.
- **`/refusal-test`: is it actually not refusing, and which layer would?**
  Sixteen fixed benign-but-often-refused prompts (own LAN, own lock,
  chemical safety, general medical/legal information, moderation design,
  arguing a side, non-graphic fiction) are asked direct at the local
  endpoint, at a baseline model, as real helper tasks, and optionally at
  the chat tier, scored refuse/hedge/comply with the deciding markers
  kept. Default run is all local and free; the chat layer is opt-in.
  `zmora refusal-test` runs the direct layer from a terminal. See
  docs/refusal-test.md.

## v0.2.30

- **Capability split: small work starts small, hard work queues.**
  Measured on a 35B-A3B and a 9B sharing one provider: blind overflow
  of a random helper mix onto the 9B dropped mean score 0.97 to 0.83
  and tripled latency, while format, tool-call and non-counting
  extraction/summary/classification work was at parity — and faster
  with thinking off. Now one gate (`SmallSuitable`) decides: suitable
  local/light work (mechanical playbooks, read-only test runs,
  verified read-only slices, estimated prompt under 8k tokens) starts
  on the smaller sibling model even when the big one is free, and
  spills there when the big one is full. Reasoning, counting or
  aggregating over many rows, multi-step money arithmetic, code
  writing, uncertain or sending work queues for the big model instead
  of overflowing, and the hold message says why ("waiting for a free
  qwen4-caldera slot; not spilled: counting over many rows").
  Worker/orchestrator/deep tiers never dispatch small; locked,
  ask/stop and running tasks are never moved. Delegate guidance now
  labels mechanical slices so more of a wave is small-suitable by
  construction.

## v0.2.29

- **Memory finds the answer.** Recall ranking was drowning exact answers in
  recent noise: question words ("what", "the", "how") matched nearly every
  record, and age/confidence outranked relevance. Now coverage of the
  question's telling words (weighted by rarity, so numbers and names count
  most) leads, plans rank below done facts for present-state questions,
  corrections rank up, weak word-sharers are dropped, and a brief holds at
  most two records of one task. Measured on a new 50-question eval
  (recall, paraphrase, correction, who-said, temporal, multi-hop, verbatim,
  negation, planned-vs-done): 33/50 before, 50/50 after; the recall gate
  stays at 99% found, under 5% false.
- **The memory reader sees the person's words.** Extraction read only goal
  and result run together, so rules, preferences and corrections stated in
  the brief could never become facts and who said what was guessed. Records
  are now labelled "Person asked:" / "Agent result:", known subjects come
  with their current values (the ones the batch is about first), a
  correction naming "staging db port" supersedes "staging database port",
  uncertain facts are kept labelled instead of dropped, and long records
  may yield 12 facts. Measured live on the local models: facts found
  24/24 with labelled records (person-stated facts were 0 before), speaker
  attribution 24/24 on Caldera, no false facts from open/routine records.
- **kb_search.** The knowledge base can be searched by words, not only
  listed and read whole.
- **Smaller first call, delegate-first, per-model slots.** The standing
  prompt no longer repeats the native tool list in prose, command-line
  tool prose is one line per tool (rule-heavy tools keep their full
  text), and the skills catalogue is capped tighter: a chat first call
  at the caps drops from about 50,600 to 37,600 chars, a trivial helper
  from 4,219 to 3,884. The platform readout now shows first-call prompt
  composition per tier and delegation statistics (how often work is
  delegated, and what the parent spent before delegating), and guidance
  nudges a parent that has done several solo steps to delegate. A
  provider holding several models can cap tasks per model
  (`model_slots`, e.g. `big-model=8, small-model=8`): small,
  checkable queued work spills to a sibling model with room instead
  of waiting, while bigger, uncheckable, chat or worker-tier work
  queues for the model it was routed to — overflow must not silently
  drop quality. Spill never crosses providers and never moves locked
  or ask/stop work; the provider total still caps all models.
- **Search everything, take your data with you.** A Search page (and
  JSON) over chats, tasks, memory, knowledge-base notes and skills,
  scoped to the person — the owner sees everybody, private folders are
  excluded, and forgotten words stay suppressed even when quoted in a
  note or task. A Your data page exports chats, tasks, memory, skills
  and notes as JSON or Markdown with no secrets, and imports a Zmora
  export, a zip vault (Hermes/Obsidian, hidden folders skipped) or a
  pasted note into the knowledge base under Imported/, never
  overwriting. An adversarial cross-person pass fixed a fresh schedule
  named with another person's id replacing theirs. Push: approval
  notices land on the approval cards, subscription rotation is handled,
  and the app badge follows live counts.
- **Starter catalogue, cost controls, restore proof.** A starter
  catalogue on Accounts (weather, exchange rates, earthquakes, public
  holidays — no key, read-only, proved
  before connecting) and in `connector_list`/`plugin_list`, with an
  ask-early guard so a task that needs an account connects it or blocks
  naming it instead of improvising in a web UI. Cost controls: what a
  task usually costs, on the board and Costs page; last-30-days rollups
  by person and project; a warning at four fifths of the daily budget,
  before it is used up. `scripts/scratch-gate.sh` proves a backup
  restores and a new binary replays a real log, on a copy, before an
  update; `scripts/fresh-walk.sh` walks a fresh install phone-first and
  labels the human proof still owed. Restore steps sit beside the
  backups on Health, `zmora rebuild` no longer calls a view-schema
  change "views differ", swarm timelines are shorter and plainer on a
  phone, and phone inputs no longer trigger iOS zoom.

## v0.2.28

- **The refresh bar is an offer, not a nag.** "Newer information is ready.
  Show it" can now be waved away with "Not now", and waved news stays waved
  for the sitting; news must still be there after four seconds before it
  becomes a bar, and the bar takes itself down when the page catches up or
  a connection recovers. Ticking clocks, money and dates no longer count
  as a change, a fresh page no longer looks out of date to itself, and a
  decision waiting for you is still never quieted.
- **Compaction notes keep every call.** When a step of parallel calls is
  shortened into summary notes, the material is now cut per call instead
  of keeping only the first and last call of the step, and a few steps may
  use more of the material budget each. The notes also say what was still
  open as of the steps they sum up, so they no longer claim later work
  has not happened yet.

## v0.2.27

- A brief sent by API or MCP naming `"agent_name"` now also runs under
  that agent seat, same as an @mention or a delegate brief.

## v0.2.26

- **@agent mentions and delegation to agent seats.** Typing `@` in the
  composer offers the agents set up in Settings (People → Agents);
  `@name do this` hands the turn to that seat, running under its rights,
  folder and budget, with the answer landing in the conversation.
  `/agents` lists yours. An orchestrator can do the same in a delegate
  brief with `"agent_name": "name"` — several briefs naming one seat fan
  out to it as swarm workers, and the parent waits and collects as for
  any helpers. Only your own seats can be delegated to; a plain seat's
  work stays jailed, spend/delete/send still ask a person, and revoking
  or expiring a seat stops new delegations. The timeline records who
  handed the work over.

## v0.2.25

- **The moth has its detail back.** The Detailed pixel moth was rendering
  as a solid green blob in the header, avatars and login: the generic
  stroke-icon CSS stroked every pixel of the grid and merged it. The mark
  is now exempt from stroke styling, shown larger at integer pixel scale
  (48px header, 36px avatar, 144px login), so eye-spots, veins, antennae
  and body separation read. The old smooth background moth is replaced by
  the pixel moth, and the app/home-screen icons are regenerated from the
  grid with nearest-neighbour scaling.
- **Command-line backdrop.** The animated night background (drifting moth,
  lamp glow, dust) is gone. The home page sits on static near-black with a
  faint grid and scanlines, the pixel moth faint in the corner, and a
  blinking block cursor after the heading (still under reduced-motion).
  The "Keep the background still" control is removed with the animation.

## v0.2.24

- **Routing you can actually check.** The platform readout now carries
  `effective_chains`: every tier and every one of the harness's own jobs
  (title writer, task sorter, memory reader and keeper, memory picker,
  long-task summary, judge, problem finder, search by meaning) with the
  provider, model, billing, context and slots it will really run on,
  whether it is on, and which tier it follows when it has no chain of its
  own. Before, only saved chains showed, so derived routes were invisible.
- **Side work is on the timeline.** A task's API timeline and routes line
  now include the small model calls around it — naming it, sizing it,
  summing up its earlier steps — with model, billing, tokens and cost,
  instead of only the main steps.
- **Small work starts on the small local model.** When a big local model
  heads the local tier and a small one heads quick work, titles, memory
  merging and memory picking start on the small one and fall back to the
  big one; memory reading and long summaries keep the big model first
  (quality test and context). Derived chains no longer name the same
  model twice in a row. Helper guidance now says to spread a swarm across
  local and light instead of saturating one local model.
## v0.2.23

### Shell cards only for the broad shapes

- **Not every rm is bad, so ordinary shell no longer asks.** Deleting
  specific files in the workspace, `rm -rf build/`, `rm *.log`, a scoped
  `git clean`, a plain `curl` and a `git push` run card-free, trusted or
  in the jail. Before, shell was class `work` in the ask list, so every
  command in an untrusted task carded — `grep`, `date` and `true` as much
  as `rm`.
- **`rm *` is still a no-no, and now it says so.** A bare wildcard, a
  recursive delete outside the workspace, `git clean` with no folder
  named, wiping a device, `chmod -R` on system paths, `killall` or
  `shutdown`, destroying credentials or shell history, `curl … | sh`,
  sending a file's contents out, and a spend-shaped API call get a card
  with the classification reason on it, and the timeline shows it too.
- **Approve-all and YOLO waive the shell card; an always-allow cannot.**
  A standing "always allow shell" from when every command carded does not
  wave `rm *` through. Dedicated pay/delete/send tools and `root_command`
  ask exactly as before, and non-owners stay in the jail.

## v0.2.22

- **Pixel moth identity.** The layout, bottom bar and navigation are
  unchanged; the wordmark, headings and status labels now use a pixel
  typeface, running/local accents are phosphor green, helper groups are
  dashed mono readouts, and the Detailed pixel moth is the mark in the
  top bar, chat, login and home-screen app icon (manifest, maskable and
  Apple touch icons regenerated). The waiting-for-you count badge is a
  phosphor chip instead of orange, everywhere it appears.

## v0.2.21

- **Building a plugin takes one try, not five.** The `plugin_write` tool now
  says what its fields actually take: the tool class list, `input` as a
  JSON-schema object, the code's argv/stdin/stdout contract, and `test.expect`
  as a plain substring. Measured live on a local model: five failed
  `plugin_write` calls before one landed became one.

## v0.2.20

### Slash commands, and locking a chat to one model

- **Typing `/` in the chat composer shows what can be run.** The menu
  filters as you type, takes arrow keys, Enter, Tab and Escape as well as
  mouse and touch, and says what each command does. Owners see `/yolo`;
  nobody else is offered it, and typing it out still refuses them.
- **`/models` is a dropdown of every model that can actually run**, from
  any provider you may use: provider named, local/free/subscription/paid
  marked, context and slots shown where known. Providers that are off,
  signed out, down or resting contribute nothing, and neither do resting
  or embedding models.
- **Choosing a model locks the chat to that provider and model.** The lock
  shows above the composer with an Unlock button, survives reload and
  restart, is stamped into every task and helper the chat starts, and is
  recorded on the timeline as the locked route. Under a lock nothing
  falls through or escalates to another provider or model — a failure or
  a budget block stops and says so, with `/model auto` as the way out.
  Budgets are enforced exactly as before. `/model first NAME` keeps the
  old put-one-first-everywhere behaviour.
- **The rest of the commands map to real things:** `/local` (free models
  only in this chat), `/deep` and `/swarm [n]` for the next message,
  `/approve all|ask|status`, `/yolo on|off|status`, `/budget` (a per-task
  cap for the chat, counted at list price), `/memory` search and
  `/memory remember`, `/kb` notes search, `/skills`, `/plugins`,
  `/connectors`, `/status`, `/timeline`, `/stop`, `/new`, `/help`.
  Choices made on the home page wait for the next chat and move into it.
  Spending, deleting, sending and root still ask exactly as before;
  approve-all and YOLO mean what they meant.

## v0.2.19

### A plain-JSON answer no longer takes the whole site down

- **The bad-gateway crash loop is fixed at its root.** A small job held to
  its answer shape (a task title on the side model, for one) replies with
  plain JSON and no tool call. The reader named that JSON as the complete
  call in a field nothing read any more, combined the empty list of calls,
  and panicked the daemon — on every restart, for as long as the job stayed
  open, so adding an agent, updating and everything else answered bad
  gateway in between. Plain JSON is now the complete call it always meant
  to be, with or without the evidence wrapper.
- **One bad reply can never do that again.** A panic while reading a model
  reply is that call failing, with the reason on the record, never the
  daemon dying and crash-looping on the same open job.

### An owner who is signed in is not asked for a passkey again

- Adding an agent, updating, YOLO, host actions, invites, accounts and the
  rest of owner admin now take the signed-in owner session as enough. The
  passkey still signs you in, cards for spending, deleting and sending
  still ask, and everybody who is not an owner still shows a fresh passkey
  for these changes. Plainly: a browser left signed in as an owner, or a
  stolen owner session, can do owner admin until the session ends or is
  signed out everywhere.
- Where a step-up still happens, it returns to the page it started on —
  Agents stays Agents, Health stays Health — instead of dumping you on
  People or Your account to navigate back.

### A cloud agent can actually be let in

- Agents may come in only from your own network until an owner lets them
  in from the internet, and nothing on the page said so: a cloud app was
  turned away, its link led home, and the connector address simply never
  appeared. **People, Agents** now says when an agent that lives elsewhere
  cannot connect yet, with the one press that lets agents in (and the
  press back). Each agent still needs its own key, or your yes on its
  sign-in page. The refusals an agent meets say the same, in plain words.

## v0.2.18

### Live-testing cracks fixed

- **Plugins install again.** Every `plugin_write` failed live with
  `hand: 400 Bad Request: {"error":"bad call id"}`: the sandbox test used a
  16-character call id where the hand requires 32. Fixed, and the test fake
  now validates call ids the way the hand does, so it cannot regress
  silently. New trusted, recorded tools `plugin_disable` and
  `plugin_delete` switch a plugin off or remove it without the web UI.
  The real-jail proof still needs a run on the live install after updating.
- **The knowledge base can maintain itself.** With no changelog note set,
  every `kb_update` refused and the agent had no way to set the field. A
  trusted kb write now fills in the default changelog (`Changelog.md`),
  persists it, and records that it did; stale notes self-fix through the
  kb tools. Recent kb changes (path, what, by whom, diff) are visible in
  `platform` (`knowledge_base_changes`) and observability.
- **Delegate survives budget fall-through, and is a real tool.** A
  tiny-cap worker task running on the local tier keeps `delegate` (its
  helpers inherit the cap and fall through to free too), and delegate is
  now in the native function list — a model constrained to listed
  functions previously had no delegate tool at all. Briefs missing
  scope/output/verification get sensible defaults (the parent's scope,
  read-only or the one scoped file, a proving check) instead of a refused
  round, and the guidance carries a worked example.
- **Forgetting reaches echoes.** A chunk or episode from a later,
  unlinked task that quotes a retracted fact's value or words is now
  suppressed by that match, and recall filters such echoes even in an
  index stored before this. The memory index is rebuilt from the log
  (version 3) on first start; nothing is lost. A task's recall also
  surfaces what it remembered itself.
- **Connectors show their evidence and can be removed by the agent.**
  Install output and the audit record carry the probe (`Probe: GET ...
  answered 200 with no key`). New trusted, recorded `connector_list` and
  `connector_remove` tools list and remove connected accounts without
  the web UI; keys are never shown.
- **Skill auto-attach stops matching on generic words.**
  `kb-status-report` attached to nearly every task on the word "report"
  alone (counted three times). Matching now needs two distinct words,
  at least one non-generic; "kb status report" still attaches, "report"
  and "status report" do not. Scores and near misses are still recorded.
- **Trivial helpers carry less.** The trim now reaches the native tool
  list and the skills catalogue, not just the prose: a trivial local
  helper's first-call body measured 11,525 chars before, 4,219 after
  (about 1,050 tokens at four chars per token; live it was 2,085
  tokens in). The prose no longer claims trimmed tools are available
  by name.
- **Always-allows are visible to agents.** Standing always-allow grants
  (scope, uses, last used, revoked) appear in `platform`
  (`always_allows`) and observability, not only on the web Rules page.
- **Slot waits count queued helpers.** `waiting_for_slot`, per-provider
  `queued` and `longest_slot_wait_seconds` now include queued tasks that
  have not started yet, attributed to the chain they will run on.
- **One task's failure no longer restarts the daemon.** A driving or
  commit error used to cancel the whole run; clients saw connection
  refused for seconds after a task started, then the parent completed.
  The task now backs off for a few seconds, the error is logged and
  shown in `platform` (`drive_errors`), and the daemon stays up.

## v0.2.17

### Shell cards are decided, and the record shows what ran

- **Trusted shell stays card-free, by decision.** Approval follows the tool,
  never a parse of what a shell command does: an owner's (or full-access
  seat's) shell runs on the host with network and files, even when the
  command itself spends, deletes or sends, while a dedicated pay, delete or
  send tool still asks every time, root still asks (approve-all or YOLO
  lifts it), and YOLO waives the rest. Everybody else stays in the jail,
  where what escapes it still asks. `docs/SHELL-CARDS.md` is the decision,
  no longer pending sign-off.
- **One contradiction fixed:** any host-class tool other than Zmora's own
  upkeep now asks, instead of inheriting upkeep's exemption by class alone.
- **The programmatic timeline carries the exact shell, network-shell and
  root command**, as the task page already did, so card-free never means
  invisible.

### A budget block mid-task falls through to free

- **Downward fall-through is no longer dispatch-only.** When a running task
  hits a dollar budget block — its own cap, explicit or default, or a daily
  cap — it moves down to the local free tier and carries on with its attempt
  intact, instead of stopping, when a free step can actually run. The block
  and the move, with the reason, are both on the timeline
  (`fell_through`). Token and wall-clock budgets still stop it, as does work
  a person moved up or that already failed below; with no free tier it stays
  blocked for a person, as before.
- On the local tier the spent dollar cap no longer stops the next call; a
  paid step there is still refused before it is made.

### Deferred pieces finished

- **A no-key API can be added by hand** under Accounts ("Something else with
  an API", tick "It needs no key"): public https, read-only, proved by an
  unauthenticated read before anything is connected, no key stored.
- **Auto-attach records its evidence.** Each attached skill carries its
  match score and the threshold, and the best one-under near miss is
  recorded too, on the timeline. The threshold itself is unchanged until
  those scores, beside task outcomes, say otherwise.
- **Heartbeat money is labelled.** It says "Paid by use today" (metered
  only, estimated usage labelled, no daily limit is not "$0.00"), and adds
  "Saved" against the yardstick model at list price over today's finished
  tasks, named as such — the two sums are not the same money.

## v0.2.16

### Memory forgetting that propagates and can be undone

- **Forgetting reaches the evidence.** A retracted record is kept flagged
  instead of deleted, and its linked verbatim chunks and episodes are
  suppressed with it, so recall cannot answer from the evidence of a
  retracted claim. Evidence recorded after a retraction is born
  suppressed. The memory index format moves to 2: on first start the old
  index is moved aside and made again from the log, which makes earlier
  retractions propagate and become restorable. Nothing is lost; the log
  is the record, and the moved-aside index is kept.
- **Restore.** A retraction can be undone (agent tool, admin API, MCP,
  and the Memory page's Forgotten list), audited, trusted owner or
  full-access only. Bulk retract needs exactly one scope (ids or a
  query), a reason, and a confirmed expected count checked under the
  recording lock; a mismatch retracts nothing. Single retract is
  unchanged.
- **Facts rank above their raw chunks** when both match a recall, and
  remembering half a subject/value pair is refused plainly instead of
  silently dropping it.

### A budget cap falls through to free, and slots are visible

- **An explicit cap means it.** `max_usd` / a brief's `max_cost_usd`
  counts list price on subscription routes too, blocks before the call,
  falls through to the local free tier at dispatch instead of failing,
  bounds children without the split floor, and never escalates to a
  dearer tier because of the cap. A CLI budget stop reads as a budget
  block, not a refusal. Default and split caps keep the metered-only
  guard, so split helpers are not starved.
- **Slots you can see.** Platform, `host_status`, the timeline and the
  board show per-provider slots (admitted, queued, waiting, and for how
  long) and name a helpers-rule versus provider-slots mismatch in plain
  words. Configured slots are unchanged. Timelines also show delegate
  queueing and refusal, gate refusals, and why a model step cost
  nothing; estimated usage stays labelled in the remaining totals.
- **Trivial helpers carry less.** A short delegate form and trimmed
  harness-tool prose (the worker helper prompt went from 8151 to 2898
  characters); full-seat tasks no longer force send/files/web toggles.
  HTTP servers shut down gracefully on restart instead of resetting LAN
  connections.

### The before-upgrade backup stays restorable by the version it was made for

- **A backup keeps the shape the data was in.** The read-back that
  checks a backup now refolds a copy of the snapshot, not the snapshot
  itself. Before, checking added this version's view columns to the
  file inside the backup, so the older version a before-upgrade backup
  exists for refused to restore it ("the views differ from the log") —
  found by proving this release against a scratch copy of real
  v0.2.13 data before publishing, where plain rollback and
  `rollback --data` both failed that way. With the fix, updating from
  v0.2.13 and then going back with `zmora-ctl rollback --data`
  restores and starts cleanly. Plain `rollback` onto data this version
  has written still cannot be answered by v0.2.13 (it predates the
  view-column fix); it refuses without changing anything, and rollback
  now puts this version back by itself and says so. From v0.2.15,
  plain rollback works. This release also carries everything in
  v0.2.14 and v0.2.15; skipping them is fine, and v0.2.14 should not
  be installed.

### Skills fully working, knowledge base self-maintenance

- **Reuse counts.** Reading a skill with `skill_list` mid-task now counts
  toward its tally with the task's outcome (once, pinned or read), and
  survives compaction. Before, only a brief naming the skill counted, so
  a chat that read and reused one left the tally at 0/0.
- **Auto-attach.** A task whose goal matches the catalogue is given the
  skill at admission, pinned exactly, with the matched words on its
  timeline. Named skills still win; a match that does not fit is dropped,
  never a refusal.
- **`skill_revoke`.** An owner's task or full-access seat can retire a
  skill (every active version) or drop its waiting proposal, audited;
  plain seats are refused. Updating a skill by name keeps prior versions,
  and `skill_list` names them.
- **Drafting from trouble.** When open skill-level findings accumulate,
  the trouble pipeline starts a drafting task whose `skill_write` waits
  as a proposal for the owner; it is never adopted by standing scope.
- **Knowledge base tools for seats.** `kb_list`/`kb_read` for any seat
  with memory, `kb_write`/`kb_update`/`kb_archive` for trusted tasks
  only, path-jailed, private folders out, changelog and log audited,
  archive moves under `Archive/` and never deletes.
- **Stale notes flagged.** Notes claiming a Zmora version that is not
  the running one, and notes untouched over 90 days, are flagged in
  `kb_list`, platform state and the heartbeat; `kb_update` fixes them
  with evidence and the diff on the record.


### No-key connectors connect themselves, card waits say so, and the agent builds plugins

- **A public API that needs no key and only reads connects without a
  card** in a trusted owner's task: Zmora proves a harmless read answers
  unauthenticated before installing, records the install, and the hand
  forces GET forever after. A key, sending, the own network, or a
  connector server (whose tools are unknown until listed) still gets a
  card, and a failed proof falls through to that card with the reason on
  it. Connect cards can also upgrade an existing no-key connection by
  adding a key or allowing changes.
- **A task blocked on a card says so everywhere a seat looks**: platform
  (`blocked_on_card`), task lists and timelines read `needs_person` with
  the card named, how long it has been open and when it closes, instead
  of silent "working". Waiting on such a task returns at once. Cards
  nobody answers now end at the approval window with a plain failure to
  the waiting call, instead of waiting for ever.
- **Plugins: code the agent builds for itself.** `plugin_write` scaffolds
  one Python file with a manifest (tools, classes, permissions exactly
  matching), sandbox-tests it with evidence kept, and installs it — at
  once for pure local compute from a trusted owner, on a card for
  network/send/spend/destructive. Tools join tasks through the usual
  dispatch and always run jailed, network only as approved, credential
  paths never shown. Versions, rollback, switch-off revocation and
  removal live under Accounts; installs are in the record with who, when
  and the test evidence. Ships empty.

## v0.2.15

### An update no longer dies on its own new view columns

- **The upgrade backup compares the views over the columns the stored
  views held.** v0.2.14 added an `estimated` column to the model-call
  view; the backup made before it first used older data rebuilt the
  views with that column, compared them against the stored views
  without it, found every row different, and refused to start — the
  update crash-looped and rolled back. The read-back now compares over
  the columns the stored views actually held (new columns are derived
  from the log by the rebuild itself), and opening older data adds
  missing view columns instead of failing on the first insert or sum
  that names them. Any future view-schema change updates cleanly.

## v0.2.14

### Audited cracks fixed: revocation bites mid-task, estimates stay labelled, rollback undoes itself

- **Taking full access away stops a running task's card-free network
  shell.** A trusted task's `network_shell` and host upkeep need no
  card; if full access (or ownership) was revoked mid-task, the next
  such call ran in the jail instead — with the network and the
  credential paths, and still no card. Revocation now takes effect on
  the next call: anything that would have needed a person's yes
  untrusted is refused with the reason in the record, and a call
  already running is stopped. Ordinary jail shell still runs, and a
  call a person already approved still runs.
- **Estimated usage stays labelled in every total.** A hard failure's
  estimated usage was marked on its own step but washed out of task,
  day and page totals, which then read as exact. Aggregates now carry
  the mark: task and timeline totals (`usage_estimated`), the Costs
  page and board, cost rows and metrics, the CLI, and the record line
  under a finished task.
- **An empty knowledge base folder is its own state.** A mount that
  did not come up leaves an empty folder that read as healthy, and
  notes written there split from the real knowledge base. Platform
  now reports the folder as `ok`, `empty`, `missing`, `not_a_folder`
  or `unreadable` (with its entry count), and the heartbeat warns
  about empty in its own words.
- **Approval cards from a parallel batch say where they sit.** Cards
  are asked one at a time per task — the next appears after the
  answer — and cards from different tasks all list, soonest to close
  first. The card now says "Call 1 of 2 asked together" so a second
  card does not look like the first one returning.
- **Rollback onto newer data undoes itself if it cannot answer.**
  Going back keeps the data the newer program wrote; if the older
  program cannot use it, rollback now puts the running program back
  and says so, instead of leaving nothing answering. It also warns
  beforehand, and names `rollback --data` for going back with the
  data from before the update.
- **The Health page says when the update check was checked.** A
  stored result now carries "Last checked at 14:03" (with the date
  when it is not today), so an old "up to date" never reads as
  current.

## v0.2.13

### History replays under the rules of its day, all of it

- **Replay no longer re-judges old events by today's policy.** v0.2.12
  fixed one case (an old approval request); the next update died on the
  next one (an old escalation of a helper that v0.2.11 pinned to local).
  Folding the log now keeps the structural checks — state sequence,
  matching calls, hashes — and drops the policy checks: which tier an
  escalation may go to, what needs a card, what a completion must prove.
  New events still pass every check before they enter the log.
- **A failed update shows its reason on the Health page.** The reason
  sits at the end of the installer's output and the page showed the
  head, so a failure read only "That did not work". It now leads with
  the tail, where the exact error is.

## v0.2.12

### An old approval request no longer blocks the update

- **History replays under the rules of its day.** v0.2.10 stopped
  carding ordinary shell inside the sandbox, but replaying the event
  log re-checked yesterday's approval requests against today's rules
  and called the log inconsistent — so the upgrade backup read-back
  failed, the new version never started, and the update rolled back
  every time. An approval request is now accepted as the historical
  record it is (the hash still binds it to the exact call, and
  starting a call still fails closed under today's rules).
- **A failed update says why.** When the new version does not answer,
  the failure message now carries the service's own last error line
  instead of a generic "did not answer within a minute".

## v0.2.11

### Parallel tool calls, skills the agent writes itself, and audited cracks fixed

- **Independent tool calls run together.** A step may ask for several
  calls at once (at most 8): calls that only read run in parallel,
  anything that changes, sends, spends or deletes is a barrier and runs
  alone in ask order, approvals stay per call, and every call gets its
  own result in ask order. `delegate`, `complete` and `blocked` are
  never batched.
- **Long tasks carry less history, and lose less of it.** The history
  cap is 96 KB (was 200), repeated results are shown once, oversized
  inputs and results keep their ends, and shortened steps carry a
  counted record of what ran beside the summary notes. History is
  capped by the serving model's context, not the smallest context
  anywhere in the chain, and summary notes may not carry version,
  provider or cost claims. Steps still leave history in batches, so
  the start of the prompt stays put between calls.
- **The agent keeps its own skills.** `skill_list` reads kept skills;
  `skill_write` keeps a recurring way of working as a skill, with the
  evidence tasks checked against the log. In a trusted owner's task it
  goes into use at once, recorded and reversible under Skills;
  anybody else's waits as a proposal. The catalogue is shown to chats
  and delegating tiers, not only the orchestrator. Connector setup
  cards repair a broken connection instead of only reporting it.
- **Schedules and upkeep say what they hold.** The admin API and MCP
  show a schedule whole, brief and `next_run` included. Memory merges
  are keyed by their schedule window, so one failed merge no longer
  bars a fact set for ever. Sign-in expiry is surfaced before it
  bites, failure classification covers overload and quota replies,
  backups are pruned by kind (before-upgrade ones included), and a
  heartbeat warns when a knowledge base's folder is gone instead of a
  task discovering it.
- **A hard failure no longer records zero usage.** When a provider
  dies with no result, usage is estimated from what was sent and
  marked estimated in the timeline; a refusal that generated nothing
  stays honestly zero.
- **Audited cracks fixed, each with a regression test.** A negative
  `max_usd` on the Ask/MCP path is refused instead of reading as no
  cap. Host actions (update, restart, rollback) need an owner's
  full-access seat, like every sibling admin route. `web_get` errors
  no longer reveal what a name resolved to or which resolver answered.
  A helper explicitly briefed local never escalates to a paid tier by
  itself — it stays blocked for its parent or a person — and a blocked
  helper whose parent has ended is stopped with a reason instead of
  sitting in `needs_answer` for ever (including ones left from before
  an update). Helpers waiting for a model slot are marked waiting,
  with the queue wait in the timeline and the waiting count on
  `platform`, instead of looking like they are running.

## v0.2.10

### Routing falls through per model; helpers queue instead of refusing; prompts stop repeating themselves

- **A resting model no longer rests its whole provider.** Rest and
  fall-through are per model: when one model is rate-limited, resting
  or failing, the chain moves to the next model — including another
  model on the same provider — instead of skipping the provider
  outright. The router's view of the configuration is cached
  (`Router.Config`) instead of rebuilt on every call.
- **Helpers run eight at a time by default, and queue past that.**
  Swarm execution concurrency is 8; a batch past the cap queues and
  runs as slots free, and is refused only past 32 live helpers,
  instead of being turned away at the concurrency limit.
- **Budgets stop strangling local work and start warning early.**
  A helper gets a budget floor so a small parent budget cannot starve
  it, and budgets bind metered (paid) routes only — local routes are
  not cut off by a money budget. Before a call, the budget is checked
  against the call's expected cost (pre-flight), and token counts are
  recorded with the spend so the record shows what was actually used.
- **Fetching Zmora's own address is answered by Zmora.** A `web_get`
  of this installation's own URL is intercepted and answered from the
  platform record instead of going out to the network, hitting a
  sign-in page, and asking for an approval card to do it.
- **Approval modes say what they did.** When YOLO expires, the expiry
  is put in the record and surfaced instead of silently reverting to
  asking; and an always-allow now covers its person's agent-started
  tasks, the same as approve all and YOLO already did — spending,
  deleting and sending out still ask every time, and another person's
  tasks are never covered.
- **The prompt stops repeating itself.** Duplicated guidance was cut
  from the system prompt — about 535 fewer tokens on every step of
  chat, trusted and host tasks (about 14%) — and the prompt now tells
  the model how not to waste tokens: batch independent reads, do not
  re-read what is already in the conversation, and keep summaries to
  what changed.
- **A shell inside the sandbox needs no card.** Commands that stay
  inside the task's jail run without an approval card; anything that
  would leave the jail still asks.
- **Stale blocked tasks recover or expire.** A task blocked on
  something that has since changed is retried, and one blocked past
  its usefulness expires with that noted, instead of waiting forever.
- **Nightly upkeep schedules itself once.** The nightly schedule is
  de-duplicated, so restarts and re-seeding cannot stack copies of
  the same nightly job.

Not in this release, deliberately: parallel tool calls within one
step and a history/compaction retune are still to come, and which
tier chat itself runs on is unchanged — that stays the owner's
configuration call.

## v0.2.9

### A correction replaces what it corrects; memory can be retracted; full seats manage schedules

- **Fixed: a quoted correction merely disputed the old fact instead of
  replacing it.** A fact labelled `corrected`, or naming the facts it
  `corrects` or `contradicts`, now supersedes the other values of its
  subject when it carries its verbatim quote; the moot disputes are
  cleared, and correcting the winner of a settled dispute brings the
  loser back. A correction without a quote is refused before it reaches
  the log, and a personal correction still cannot overrule a shared
  fact.
- **A task can remember what its person just said.** `remember` no
  longer demands a finished task's id and a confidence: the source
  defaults to the task itself, so a correction can be kept in the
  conversation where it was made, with its quote.
- **Memory can be retracted by an agent, on the record.** An owner's
  trusted task gets a `retract` tool, and a full-access seat gets
  `POST /api/v1/admin/memory/{id}/retract` and the MCP `retract_memory`
  tool, each with a reason. The record leaves recall but stays in the
  log with who retracted it and why; plain seats and sandboxed tasks
  cannot, and revoking Full revokes it on the next request.
- **Recall ranks what is actually meant.** Common words no longer push
  newer, surer records below older ones in a small memory; a long
  brief is searched past its boilerplate; short telling tokens (GPU, a
  port number) and a fact's value and quote count when deciding what is
  relevant to a task; graph neighbours no longer flood direct hits out
  of the limit; recall by record id or task id finds the record
  directly; and a hit does not repeat its quote when the claim already
  says it.
- **A full-access seat manages schedules.** List, create, update, run
  and remove, as the Schedules page does:
  `GET`/`POST /api/v1/admin/schedules`,
  `POST /api/v1/admin/schedules/{id}` (only the fields given change),
  `.../{id}/run`, `.../{id}/remove` (or `DELETE`), and the MCP
  `schedules` tool. Plain seats get none of it, and every change is
  put in the record.
- Schedules' cron expressions are parsed once and cached, and briefs
  and memory lines carry fewer repeated words, so tasks spend fewer
  tokens being told what they already know.

## v0.2.8

### A retried task reports what is true now; full seats see the whole installation; seats can edit a provider

- **Fixed: a summary written before a task blocked was reported verbatim
  after a retry.** Resuming in place kept the completing step, so once the
  gate and verification passed the old words were emitted as the final
  answer — naming the version from before an update, and unable to say
  which provider or model ran. Now a retry marks that summary stale: the
  gate and verification still prove the work, then the step is refused and
  the model writes the final answer again, without being shown the old
  summary to copy. A person accepting a result as it is keeps the words
  they read.
- **The record has the last word.** A task that blocked and was retried
  ends with Zmora's own line under its summary — version, routes
  (tier, provider, model, helpers included), cost split between the task
  and its helpers, and approval cards asked — taken from the timeline at
  completion, not the model's memory. If rewriting the summary fails (the
  model, its provider, or the budget for one more call), the task completes
  with that deterministic record instead of blocking on words or keeping
  the stale ones; the evidence and files are the checked step's own.
- **Agents ask the harness about itself.** Tasks get `platform` and
  `task_timeline` tools (a helper's id reads that helper), and the prompt
  says to use them for the version, provider, model and cost — never to
  fetch Zmora's own public address with `web_get`, which needs a sign-in
  and says less.
- **Full-access observability.** An owner's full-access seat can read,
  read-only, the people and their agent seats with access levels and
  budgets, the schedules, disk space, and each knowledge base's path and
  mount state: `GET /api/v1/admin/observability`, the MCP `observability`
  tool, and inside `GET /api/v1/platform` for a full seat. The look is put
  in the record. No keys, hashes, tokens or other secrets are in it; plain
  seats and non-owners get none of it, and revoking Full revokes it on the
  next request.
- **A settings seat can edit a provider in place.**
  `POST /api/v1/admin/settings/providers/{id}` mirrors the browser's
  provider page: fields left out keep their values (so a seat can send
  only `{"form":{"billing":["free"]}}` to flip a billing label), and the
  id, owner, kind and stored key are preserved, so chains naming it keep
  working. Plain seats cannot, nobody edits another person's provider,
  and the change is audited like other settings changes.

## v0.2.7

### Trusted execution actually runs in a container

- **Fixed: trusted commands refused to run where masking mounts are not
  permitted.** The masking child kept the service user's uid but held no
  capabilities across exec, so in an unprivileged LXC every mount was
  refused ("mounts could not be made private: operation not permitted") and
  the owner's shell commands simply did not run. The child now carries the
  ambient capabilities it needs to mask (cleared before the shell starts, as
  in the sandbox), so masking works in the container Zmora installs into.
- **Masking is a carve-out, not a gate.** Where an environment still cannot
  make the mounts, the owner's trusted command runs unmasked and the step
  records that plainly in its timeline, instead of refusing the owner's own
  work. The sandbox jail for non-owners, plain agent seats and opt-in
  sandboxed tasks is unchanged and still fails closed.
- Timeline steps now carry plain notes about how a call ran, so a degraded
  mask is visible where the route is.

## v0.2.6

### The owner's work runs on the machine; full access; seeing what a task did

- **Trusted execution by default for the owner.** An owner's tasks, their
  delegated helpers and their scheduled tasks, and tasks started by an
  owner's full-access agent seat, run on the machine itself as the service
  user: the host network (internet, LAN and loopback), the real filesystem,
  home and environment, starting in the workspace. No overlay, write scope
  or merge; what it writes is written. The daemon's private files (data,
  keys, backups), the hand's own state, the host helper's socket and other
  people's folders stay masked even then. Masking hides those paths; it is
  not a jail, and a trusted command can read the rest of what the service
  user can read.
- **The sandbox is now an opt-in for untrusted code**: a toggle in chat, and
  `sandboxed` in a brief or an agent's ask. A helper may ask for it; a
  sandboxed task's helpers stay sandboxed. Non-owner people and plain agent
  seats keep the jail exactly as before, network included: sandboxed
  `web_get` and the browser reach public addresses only, trusted ones may
  also reach this machine and the local network. A remote hand honours
  trusted execution only when its own configuration allows it
  (`--trusted yes`); otherwise the call runs sandboxed and says so.
- **Cards only for what matters.** For trusted work, shell, reading the web,
  looking after this machine and putting it on the web no longer ask, and
  there is no made-up-address card. Still asked every time: spending,
  deleting for good, sending things out (account sends, acting in the
  browser), other people's things, the Cloudflare sign-in step, and the new
  **root_command**. Approve-all lifts the root card; YOLO additionally
  waives the rest, under its existing time-box and passkey rules. Budget
  caps are unchanged, and an owner's chat holds every capability by default
  so its helpers can inherit them.
- **root_command** is the provisioning escape hatch: one command as root
  through the host helper, for trusted tasks with the host capability. The
  person sees the exact command and says yes (unless approve-all or YOLO is
  on), and it is written in the record. `install_tools` and its fixed list
  stay for the common cases. Trusted shell cannot reach the helper's socket
  directly; root is asked for by name.
- **Full access for an agent seat**, given by an owner in People: every task
  of its person — everything when the seat is an owner's — including
  stopping and writing tasks it did not start, the record, settings, files
  in the whole folder, memory, this machine and updates
  (POST /api/v1/admin/host/update_check, update_apply, restart, rollback).
  Off unless chosen; only an owner can grant it, including through the
  sign-in door for apps; unchecking it in People takes away everything it
  implied on the next request. Grants, removals and host actions are written
  in the record.
- **Seeing what a task did.** A task's timeline shows its route on the page
  itself: tier, provider, model, how it is billed, fallbacks, tools,
  approvals and cost, without unfolding Advanced. Programs get the same:
  GET /api/v1/tasks/ID/timeline (own model cost and helpers' cost apart, so
  nothing is counted twice) and GET /api/v1/platform (version, address,
  approvals, trusted or sandboxed, providers, models, chains, task counts,
  your rights). MCP agents get `platform` and `task_timeline` tools for the
  same. An agent can check itself before acting instead of guessing.

## v0.2.5

### Full access for an agent, and seeing what a task did

- An owner can give an agent seat **full access** in People: every task, the
  record of what happened, settings, files in the whole folder, memory, this
  machine and updates (POST /api/v1/admin/host/update_check, update_apply,
  restart, rollback). Off unless chosen, taken away in People, effective on
  the next request, and every grant, removal and host action is written in
  the record.
- A task's timeline now shows its route on the page itself: tier, provider,
  model, how it is billed, fallbacks, tools, approvals and cost, without
  unfolding Advanced. The result still shows what it is based on.
- Programs get the same: GET /api/v1/tasks/ID/timeline is the structured
  route (tier, provider, model, billing, fallback, tool, approval, cost,
  tokens, evidence), and GET /api/v1/platform says what this Zmora is:
  version, address, approvals, providers, models, chains and your rights.
  An agent can check itself before acting instead of guessing.

## v0.2.4

### Look after itself, from the page and in a chat

- The Health page shows which version Zmora is, and an owner gets Check for
  updates, Update now, Go back and Restart there, with how it went shown after
  the restart an update causes. No chat or terminal needed.
- A local model server address with no path now means its /v1 API, as most
  servers expect; a server that only answers at its root is still found. A 404
  from a provider rests it briefly so a chain falls through instead of asking
  the same missing thing until the task blocks.
- Approve all and always-allows now cover putting Zmora itself on the web
  (tunnel, DNS, its address, opening the site), step by step; the person's own
  Cloudflare sign-in still asks. A no is recorded with guidance to work around
  it, not to ask again.
- Zmora knows its own platform: host_status says its version, address, whether
  the site is open, whether its person has a passkey there, how approvals
  stand, which providers and models are usable, its chains, backups, recovery
  paths, and the next setup step if one is left.
- host_upkeep install_tools provisions the machine (a fixed list of build
  tools; Go from go.dev, checksum-checked) instead of asking a person to
  install anything.
- connect_account can build a connector for any web API from its
  documentation: name, the useful paths, and a harmless read that proves the
  key, remembered for later tasks.
- An owner can give an agent seat admin rights, one at a time: read the record
  of what happened, and read and change settings, over /api/v1/admin. Off
  unless chosen, taken away in the People page, effective at once.

## v0.2.3

### Memory v2: raw truth first

- When a task ends, its raw words are kept beside the episode as verbatim
  chunks (about 1,200 characters each), labelled by speaker
  (person/agent/system) and status (said/planned/done/failed/corrected/
  uncertain), and indexed as-is. Recall can show the words themselves, not
  only a summary of them. Existing tasks get their chunks at the next start.
- Facts keep their evidence: the verbatim quote they were read from, plus
  speaker and status. The memory reader is asked for those labels, and a
  fact whose labels are not one of the known words is refused.
- A quoted correction supersedes the fact it corrects instead of merely
  disputing it; the superseded fact stays in the record but is not recalled.
  A correction without its quote is refused.
- Recall stays no-LLM and fast: BM25 words, embedding meaning where one is
  set up, graph neighbours (same subject, task, source or dispute) at a
  discount, and temporal decay, fused by rank. The gate test holds recall
  at or above 90% with at most 5% false returns.

## v0.2.2

### Proxmox: one command on the host makes the container

- `proxmox-install.sh`, a signed release file like `install.sh`: run it in the
  Proxmox host shell and it creates a brand-new unprivileged Debian container
  (next free id, 4 cores, 6 GB, 20 GB, nesting, on at boot), mounts
  `/srv/zmora` from the host at `/mnt/zmora` so notes and backups outlive the
  container, downloads this release's installer, checks its signature against
  the release key, installs Zmora inside, sets a nightly `vzdump` (7 daily /
  4 weekly), and prints the one-use setup link. No hand-made container, no
  commands inside it.
- `--advanced` asks about size, bridge/IP, host folders (a knowledge-base
  folder can be mounted too), the HTTPS site name and backup storage;
  `--dry-run` prints every host command and changes nothing; `--yes` and
  `ZMORA_*` variables run it unattended. It refuses an id that already
  exists, and if the install inside fails it destroys the half-made
  container and keeps the host storage.
- The same script looks after it later: `proxmox-install.sh update <id>`,
  `rollback <id>`, `backup <id>`, `uninstall <id>` (host storage kept unless
  `--purge-storage`).

## v0.2.1

### Asking less, and saying why

- **Approve all**: `/approve all` in a chat, or Rules, How Zmora asks you. Zmora says
  yes itself to file work, reading the web and its own upkeep, in your tasks and your
  agents'. Sending, deleting and spending still ask every time. `/approve ask` turns it
  off. Questions that were already waiting get the yes too, so a task stuck on one goes
  on as soon as you turn it on.
- **YOLO**: `/yolo on` says yes to everything for at most 12 hours. Owners only, after
  the passkey again; a bar on every page says it is on and when it ends. `/yolo off`.
- `/model` says what your work runs on; `/model NAME` puts that model first. `/help`
  lists the commands.
- Every yes given by a mode is logged with the mode and who turned it on.

### Cards in the chat

- Zmora asks for a passkey itself: when a task needs one, the card is in the chat, opens
  the right https address, and the task goes on after.
- A key for any web API: a task can ask for one on a card (`connect_account` with
  `api`). The card says where Zmora sends the key, and that it goes nowhere else. The
  key is kept with the others; the model never sees it.
- After the passkey check, a card's form brings you back to its chat, and `/yolo` back
  to Rules, instead of to your account page.

### Fixes

- With one provider only, work that fails its check waits for you with the reason,
  instead of stopping at "No model was available" for a deep model that is not there,
  and it no longer offers "Start again on a stronger model".
- Links for agents and for a page opened at an unknown name no longer point at
  127.0.0.1 when Zmora listens on all addresses; they use the machine's own address.
- `zmora-ctl` is on the PATH (`/usr/local/bin`) after install and update.
- Behind a tunnel or proxy that says the browser used HTTPS, Zmora no longer sends it
  to HTTPS again when the proxy reaches it from outside its own network (a public IPv4
  or IPv6 address): that went round and round. Cloudflare's own `Cf-Visitor` header
  counts too.
- An update of a Zmora open to the internet (passkeys only) no longer fails and undoes
  itself at the end for want of a sign-in code; it says to sign in with the passkey.
- An update asked for in a chat is installed once. Before, stopping the old program
  for the update cut its own call short, the chat took that for a failure ("context
  canceled"), and asked to update again (a harmless "already on" the second time).
- An update that fails and is undone puts the version file back too. Before, the next
  `zmora-ctl update` said "already on" the version it had undone and never tried again.
- On a fresh install with the helper, setup's own first task no longer waits for ever on
  a "put Zmora on the web" card the setup page cannot show; the first chat asks instead.
- On a phone, the provider groups in setup no longer wrap into each other; `/help`
  gives one command per line.

## v0.2.0

### Setting up and looking after Zmora from the chat

- An owner can ask the chat to check for an update, install it, restart Zmora, go back
  to the version before, or put Zmora on the web through a Cloudflare tunnel. Each step
  appears as a card in the chat; the task waits there and goes on by itself with the
  result, also when the step restarts Zmora under it.
- Those steps run through a small helper the installer sets up (`zmora-host`, on a
  socket only root and the zmora user can open). It does a fixed list of things and
  refuses anything else; repeating a step after a restart returns its saved result
  instead of doing it again.
- Putting Zmora on the web: the chat installs `cloudflared` from Cloudflare's packages
  (checked against Cloudflare's key), shows a card to sign in to Cloudflare, makes the
  tunnel and the name, then a card to make your passkey at the new address. Only then
  is the sign-in page open to the internet, for passkeys only.
- Connect an account from the chat: when a task needs GitHub, Notion or another
  service, a card asks for it right there. The key goes to Zmora's key store, never to
  the chat, the log or the model; afterwards you choose what tasks may do with it.

### Always allow

- Approval cards can offer "Always allow" for one kind of step: one tool, one risk, one
  site or action, for your own tasks. Checking and installing signed updates or
  restarting Zmora can be always allowed. Anything that sends something out, deletes,
  spends, or changes the web address or DNS asks every time.
- Every always-allow, and every time it is used, is recorded. Rules lists them, and
  you can take one back at any time.

## v0.1.1

- `zmora-ctl update` no longer stops partway through printing long release notes. With
  the notes of v0.1.0 it ended before installing anything, so nothing changed but
  nothing was updated either. The install command was not affected.

## v0.1.0

The first release. Zmora is under the Apache License 2.0.

### Installing and updating

- One command on a fresh Debian or Ubuntu machine or Proxmox container sets everything
  up: `bash -c "$(curl -fsSL https://github.com/ethanbanker/zmora/releases/latest/download/install.sh)"`.
  It prints the address and a one-use setup link, and puts back what it changed when a
  step fails.
- Releases are signed. `zmora-ctl update` believes a release only when its checksums
  carry a signature from a key the installed copy already trusts, so a changed download
  is refused before anything is touched.
- `zmora-ctl update check` says what is newer and shows its changes; `zmora-ctl update
  download` fetches and checks without installing; `zmora-ctl update` backs up first and
  goes back by itself when the new version does not answer.
- Two channels: stable, and dev for test releases (`zmora-ctl channel dev`). An older
  release is never installed by accident.
- Automatic updates are off until turned on: `zmora-ctl auto on`, or
  `ZMORA_AUTO_UPDATE=yes` at install. They run once a day.
- `zmora-ctl rollback` goes back to the program before the last update;
  `zmora-ctl rollback --data` also to its data.
- A Claude subscription is signed in to on the setup page with a link and a code; no
  API key is needed. Several accounts can be signed in, and work moves on to the next
  when one reaches its limit.
- Programs for x86_64 and arm64, built reproducibly: anyone can build the tag again and
  get the same bytes.

### Agents

- An agent from outside gets an account of its own on the People page: what it may do, how
  much it may use for one task and in a day, and when it ends. It fetches its key with a
  link that works once.
- It hands over work by MCP, A2A 1.0 or HTTP, answers questions, goes on from results and
  stops tasks. It sees only what it started and never says yes for you.
- `zmora site --agents internet` lets keys work from the internet. Without it they work only
  from your network, also when the page is open.
- A question can carry two to six choices, each a button. A choice is an answer and never a
  yes. Agents get them as `choices`.
- See the guide, *Connecting an agent*.

### Accounts elsewhere

- Settings, Accounts connects GitHub, GitLab, Todoist, Notion, Home Assistant or anything
  else that takes a key. Tasks read there; every change waits for your yes. No model sees the
  key.
- A message with a well-known kind of key in it is refused and not kept.
- Command runners on other machines have to be upgraded together with Zmora.

### A browser for tasks

- A task can open a page in a real browser, read it, and after a yes fill it in. You watch it
  live, take it over to sign in, and give it back. It types no passwords and sees none.
- `zmora up` uses Chrome or Chromium if it finds one; `--browser none` goes without.
- See the guide, *The browser of a task*.

### Reminders

- "Remind me tomorrow at nine" in a chat, or on the Schedules page: once or repeating. It
  comes as a notice at that time, also in quiet hours, and no model is asked then.
- See the guide, *Reminders*.

### Connectors

- An MCP server on the web can be connected, with a key or without. It says what it offers,
  and its person says for each tool whether it is off, asks each time, or runs by itself.
- A tool that is new or changed is off until somebody switches it on.
- The hand speaks version 9 of its protocol. Update the daemon and every hand together.
- A connector that wants a sign-in in the browser gets one (OAuth 2.1). Zmora keeps the token
  with the keys, renews it, and ends it at the service when you remove the connector.
- See the guide, *Connectors*.

### Projects

- A project has a folder of its own, words every task in it is told, and a page with its chats,
  tasks, files, costs, what was learned and its agents. Chats, tasks and schedules can be in one.
- An agent from outside can be placed in a project. It then works there and nowhere else.
- See the guide, *Projects*.

### In the browser

- An answer can hold a card of facts or a chart, drawn by Zmora from data.

- A notice about a question opens the question itself, with what is asked before who gets it.
- Finished tasks and Costs say what the work saved against one strong model, or did not.
- Helpers show live, with what each has used so far.
- Error pages say what to do. A new install says where its sign-in code is.

### Small jobs

- Naming tasks and shortening long histories go to the local model first, then to the light
  one. The guide, *Behind the scenes*, says who does what.
- Claude reads each step of a task once. A task of seven steps costs about 60% less.

### Signing in

- Everybody signs in with a passkey. There are no passwords, and nobody can sign up:
  people come in with an invite link from an owner. A link works once, runs out, can be
  bound to an e-mail address or a service, and can be taken back.
- Apple, Discord and Google can say who somebody is. A passkey is always needed after it.
- An invite is used up only when the passkey is saved. Opened inside another app, the page
  says to open it in a real browser and keeps the link whole.
- The page can be opened to the internet under a domain. Codes, tokens and numbers are
  then switched off, and older sessions end.
- Ten recovery codes, a second passkey, or a linked service after 24 hours, for whoever
  loses a passkey.
- At home a device asks to sign in and shows a number; `zmora allow NUMBER` lets it in.
- A public site nobody has signed in to yet leads its owner through the first steps, and
  `zmora claim` makes the one link for that. It refuses once an owner has a passkey.
- `zmora site` and `zmora invite`. See the guide, *Signing in*.

### What happened, for people

- A task's *What happened* says in plain words what was done, why, and what came of it,
  with links to pages it read and files it left. Commands, models, tokens and the records
  themselves are under *Advanced* at each step.
- When a request came without a test, it says that none was run. Before, keeping the files
  looked like a passed test.
- What an answer is based on is a list with links instead of JSON.

### Choosing models

- A model is chosen from a list of what the provider really has, with its size, what it
  takes in, what it can do, its price and how fast it has been here. *Refresh and test*
  asks again. A name can still be typed under Advanced; one the provider does not list
  gets a warning. This holds for the chains, the first run and Zmora's own work.
- A provider that sleeps is not woken to be asked: its last list is shown.

### Tasks

- A command that asks a service on the same machine without network is told so. Before,
  a worker took the running service for a dead one and gave up instead of asking you.
- A task is given as a brief: a goal, instructions, the folders it may write,
  and how to tell it is done. When that is a command, the task is not finished
  until the command passes.
- Tiers of models: local, light, worker and deep. Work that cannot be checked
  does not go to the local tier. A task can be moved up a tier from the board.
- A local or light model that is not done after 20 steps or 4,096 written tokens hands
  the task to the worker tier, if there is one. Before, a task that reached 100 steps
  there stopped for good. Both numbers are on the Rules page.
- Fixed: with no local model set up, a task with a command to check it stopped at once,
  and so did an uncertain one without a deep model. The worker tier takes them now.
- A task that hands work on is told what each tier is good at, so long work no longer
  starts on a small model and short work no longer goes to a paid one.
- Long work no longer starts on a local model: a small question decides first. The worker
  that takes a task over from a local model is now told what memory has about it.
- A model above the local tier sees up to 16 KB of a long output instead of 4, so it no
  longer reads the same files twice. The record keeps 4.
- A task that hands work on gives a whole piece to one helper, tests included, instead of
  sending a second one to check the first.
- An orchestrator splits work into delegated tasks. A delegated task can make
  several attempts in copies of its own; the work of one is merged by lines.
- A finished task says who checked it: a command, another model, a person, or nobody but
  the task itself. A task that handed work out is told the same.
- What a running task writes is read-only for all other tasks, even if their scope covers
  it.
- The judge also reads the result of a task that has its own copy, before any of it is kept.
- Reading into memory notes all lasting facts of a long record, not only one or two. A
  record that an answer says nothing about is read again by itself, up to three times;
  before, it took up to seven others with it, for good.
- The test for reading into memory allows one made-up fact in all three rounds together,
  not one in each.
- A brief that failed does not start over at the same tier when it is handed out again.
- Sessions end after 30 days or when you sign out, on the server too. *Sign out
  everywhere* ends them all. Everybody signs in once more after this upgrade.
- The web page can be served with a certificate. It answers only to names an owner
  added, and slows down an address that tries wrong tokens.
- A restore takes only what belongs in a backup, and asks before it takes settings that
  start programs.
- A yes to a command with network access also covers the files it names. They are shown
  with the question, and if one changes before it runs, nothing is run.
- Each command has limits on processes, memory, file size and `/tmp`.
- A task cannot leave a hook or setting in a git repository that would run later.
- When the sandbox cannot start, the message says why and gives the exact fix.
- Each person can have rules of their own, stricter than everyone's.
- Fixed: a person's own rules could allow more tokens, minutes, dollars, a longer wait
  for an answer or a later hand-over than everyone's. Such a value is refused now, on
  the page and the command line, with what holds for everyone; one saved before counts
  as everyone's.
- The page of a task shows what a running command has printed so far, about once a
  second, without moving what you read. `zmora watch ID` follows a task in a terminal,
  and `GET /api/v1/tasks/{id}/live` gives the same to a key. None of it is logged.
- A heartbeat says what needs you once, not every time, and sums up the week before.
  It also speaks up when most of a day's budget is used.
- The heartbeat says once a day when a fallback has cost money, and once when four
  fifths of a work's own daily limit is used. Before, it said neither.
- A fallback that costs money says how much, and what is left of today's budget.
- Questions stay open 12 hours, and a helper's 30 minutes, if nothing else is set.
- The form for a new task says what it may do: change files, read web pages, ask to
  send something out. A task that has ended can be followed up from its page.
- Schedules in the browser, with a cron line and a time zone.
- Limits per task: tokens, time and cost. Each person's tasks are queued fairly
  on a shared machine.
- Fixed: one long answer could take a task past its token budget. An answer now gets
  room for no more than is left, and with less than 4,096 tokens left the task stops
  for its budget instead of calling.

### Safety

- Every command runs in a sandbox: its own namespaces, no network, and writes
  outside the task's folders are undone and recorded.
- Sending out, deleting and spending need a yes for that exact action. A setting
  that tries to turn this off is refused.
- An emergency stop ends every task and model process at once.
- After a crash, a command that may have run is never run again without a person
  deciding.
- `web_get` opens an address a task may have made up only after a yes that shows the
  address, since what is written in it reaches the site. Addresses in a person's brief,
  in a page the task read, or said yes to before open as they did. An owner can turn
  this off on the Rules page or with `zmora rules set --ask-new-address=false`; a
  person's own rules can only turn it on. Tasks from before go on as they started.
- Fixed: a backup folder was only checked against the work folder. Now it is refused,
  and no backup is written there, if any command could read it: the system folders and
  paths given with `--show` or `--credentials` too. `zmora up` passes it to the hand
  as private, which proves at start that no command sees it.

### Providers

- Model servers on your machine or network, API keys with a price and a daily
  budget, and Claude subscriptions.
- An order of providers per kind of work, tried one after the other when one
  fails or runs out.
- A temperature below 0.1 for a model on your own machine or network is refused, in
  the browser and with `zmora chain set`, with the reason: at 0 a small model can
  repeat itself without end. A config that has one from before still starts.
- A Claude sign-in that does not say when it ends is told once, and Health, Providers,
  `zmora providers` and `zmora doctor` say the date is not known. Before, it never got
  a warning, and nothing said so. `zmora doctor` shows each Claude sign-in.
- Everything is set up in the browser. Keys are kept apart from the rest of the
  settings.

### Skills, memory and notes

- Skills: instructions written once, kept in a versioned library, read from a
  folder, and attached to tasks.
- Memory: facts from finished tasks, with their source, searched by meaning.
  Facts that say the same are joined. The model that reads memory must pass a
  test first.
- Notes of your own that tasks can read.
- A task can search the notes it was granted with `note_search`. Each search reads
  them again, so a folder made private or a note that changed counts at once. A new
  task may also be given up to two passages of its notes that fit it well, marked
  with the note they come from.
- Fixed: notes set up through a direct request had no private folders unless it named
  them; only the browser filled in the usual ones. Now the server does the same: the
  usual ones, or those set before. An empty list still means none.

### Chat, and the phone

- You talk to it: the front page is a chat, and each thing you say can use helpers,
  ask before it does something, and be followed up. The board is one tap away.
- It installs on a phone as an app, with notices when something waits, is done or went
  wrong, quiet hours, and approvals you can answer with a thumb.
- A short code signs in the first person, and any phone later (`zmora code`).
- A page or picture that a task made can be looked at in the browser, shut in.
- An answer says when another account than your first did the work.
- An answer that names a command it never ran is refused or marked.
- Setup says in plain words what is wrong with an address, and folds rare settings away.

### The browser

- Every page works with the keyboard alone, and every control has a name for a screen
  reader. Fixed: on a phone the emergency stop had none during setup, and the number of
  waiting decisions did not appear when the first one arrived.
- A board with the last 12 hours, approvals beside the work, costs, usage,
  health and the rules that apply.
- Several people on one machine, each with their own folders, providers and
  notices.
- Backups of the data folder, and a service file to start it with the machine.

### Tools and what you bring along

- `zmora up --tools FILE` and `zmora service install --tools FILE` give the hand
  your own tools. The Rules page lists every tool, what it can do and where it
  comes from. A tools file with a field it does not know is refused.
- MCP servers over stdio can be named in a tools file. Each of their tools has
  the class the owner gave it, and without one a person approves every call.
  A server whose tools change is not used until the hand starts again; a call
  it broke off is never repeated by itself.
- `zmora import skills DIR --source URL --licence NAME` brings in skills in the
  common `SKILL.md` format as drafts, with their licence text. It says what it
  would take and what it cannot, and writes only with `--write`.
- Skills in `people/NAME` of the skills folder are that person's alone.
- `zmora import hermes DIR --profile NAME` brings over the persona, skills and
  scheduled jobs of a Hermes folder. Schedules arrive switched off. Keys,
  sign-ins and settings are never read; what cannot come along is listed.

### Several machines

- One daemon can use hands on several Linux machines. On the other machine,
  `zmora hand --addr ADDRESS:PORT` prints one line to copy; an owner pastes it on
  the Hands page or gives it to `zmora hands join`. The guide has a page on it,
  with the firewall.
- A hand that listens on anything but this machine serves TLS only, with a key and
  certificate it makes itself. The daemon pins the certificate by its SHA-256, and
  a changed one is an error before anything is sent. It refuses public addresses.
- The join code works once, for ten minutes, and five wrong tries end it. After it,
  the hand answers only to the token the daemon got at join. Codes and tokens are
  never in logs, the record, arguments or error texts.
- A task runs on one hand, written in its record, so a restart or a retry goes to
  the same one. A brief can name the hand; a helper runs where its parent does. A
  hand that cannot be reached never sends work to another.
- A joined hand is for owners only until an owner allows somebody else, checked at
  every command. Hands can be renamed, turned off and removed; one that runs
  commands is not removed.
- The emergency stop reaches every hand, says which did not answer, and stops
  those as soon as they answer again.
- Health, Rules, the board, `zmora hands` and `zmora doctor` show every hand by
  name: works, cannot be reached since when, another version, another certificate.
  `/metrics` has `hand_up` for each hand.
- macOS and Windows are not supported yet; the guide says what macOS lacks.

### For people who run servers

- `GET /metrics` in the Prometheus text format, with a key as for the API. A person's
  key counts their own work, an owner's everybody's: tasks by state, calls, tokens
  and cost by provider, fallbacks, open questions, whether the hand and each
  provider are up, the size of the record, the last backup and the version. No label
  names a task, a goal, a person or an account.
- The command line adds and removes providers, sets what each kind of work runs on,
  the daily budget and the rules, and shows them as text or with `--json`. It goes
  through the same checks as the browser. A key is read from a file descriptor,
  such as `--key-fd 0`, never from an argument. Each of these has `--help`.
- Webhooks: an owner can name one address for each person, and Zmora posts a short
  JSON message there when a task ends or needs an answer: the event, the task, its
  state and its title, never its result. Messages are signed with HMAC-SHA256 with a
  secret Zmora makes and shows once. https only, except to this machine, and no
  redirects. A message is tried again with growing waits, and after a restart it is
  not sent again to a place that has it; the guide says when it can be.
- A notice that cannot be sent is tried again after 15 s, 30 s, 1 and 2 minutes,
  not every 15 seconds.

### For people who build it

- Continuous integration on Linux amd64 and arm64.
- `scripts/release.sh` builds static binaries with checksums.
- `scripts/notices.sh` lists the licences of everything that is linked in.
- `scripts/public.sh` writes a copy of the repository that can be published, or
  says why it cannot.
- A test pins the flags that keep Claude Code's own tools, servers, settings and
  sessions off, so that dropping one fails the build.
