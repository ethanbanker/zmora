# Messaging channels: architecture

How a person talks to Zmora from an app they already have, instead of only
the web page. Telegram is the first transport. This is the frame the next
one (Matrix, a generic webhook bot, Signal via a bridge) plugs into.

## Why this shape

The audit gap was "web-only channels": notices could leave (Web Push,
ntfy, a webhook, a Discord webhook) but nothing could come in. A channel
is two-way, and inbound is where the danger is: a message becomes a chat
turn with the person's rights. So the frame is built around identity and
containment first, transport second.

Three choices carry the design:

1. **Outbound-only transports are preferred.** Telegram long-polling
   (`getUpdates`) needs no public address, tunnel or open port on a home
   install. A transport that needs inbound HTTP (a webhook bot) must say
   so in its setup copy and only work where the site is already open;
   it is not the default shape.
2. **A channel is harness-level, not an account.** It is deliberately not
   a `ConnectKinds` entry: those give a model tools, and a model must
   never hold a bot token or be able to message arbitrary chats. The
   credential lives with the keys (`channel:<kind>:<person>`), is tried
   before it is saved, never shown again, and never enters a task, brief
   or log.
3. **Pairing is the identity.** A credential alone answers nobody. One
   private conversation pairs with a one-time code shown in Zmora and
   typed in the app (15 minutes, single use, bound to person and kind,
   spent even on a wrong-person attempt). Group conversations never
   pair. Unpaired senders get a throttled plain refusal and no task, no
   model call, no information.

## The frame

- `internal/model/channel.go` — `ChannelKinds` registry (name, where to
  make the credential, what the form asks), `Person.Channels`, token
  storage and pruning with the other secrets. Non-secret state only:
  label, paired chat id, conversation root, awaiting turn, update offset.
- `internal/daemon/channel.go` — the shared machinery:
  - `channelTransport` interface: `Who` (prove a credential before
    saving), `Poll` (private text messages from people only, offset
    moves past everything else), `Send`.
  - `watchChannels` supervisor: one poller per set-up channel,
    reconciled against settings every 2s, so save/pair/remove needs no
    restart. Backoff on errors; a refused token does not get asked
    faster.
  - Dispatch: pair, `/new`, `/status`, `/help`, or a turn via
    `Engine.Say` with the same `May` as a new web chat. One turn at a
    time per channel; a second message is told to wait.
  - Reply delivery: the awaiting turn's summary (or failure) is sent
    back once; a turn waiting for approval is announced once, and the
    yes still happens in Zmora, never in the channel.
  - Setup routes on Phone and notices: save (tried first), pair code,
    test, unpair, stop-and-forget.
- Notices need no new code: a paired channel is a place in `places()`,
  so notice kinds, quiet hours, digests and `notify_person` apply
  unchanged.

## Delivery semantics

The update offset is stored **before** messages are acted on. A crash or
restart therefore never answers the same message twice — the same
"a command never runs twice" rule as the event log. The price is that a
crash between storing and acting loses that message; it is still in the
app to resend. Reply sends that fail keep the turn awaiting and retry on
the next supervisor round; a multi-part reply that fails halfway can
repeat its first parts, which is visible and harmless.

## Adding a transport

1. Add a `ChannelKinds` entry with honest setup copy: what account it
   needs, what it costs, whether it needs a public address.
2. Implement `channelTransport` in `internal/daemon/<kind>.go`. Errors
   must never contain the credential or an address holding it. `Poll`
   filters to private, human, text messages and advances past the rest.
   `Send` posts plain text only — model output stays text.
3. Register it in `channelTransports`.
4. Test against a local mock of the service, as `channel_test.go` does
   for Telegram: no real account in tests, ever.

Candidates, in order of fit: Matrix (outbound `/sync` long-poll, same
shape as Telegram, self-hostable; needs a bot account on some homeserver
and E2EE rooms are a real complication), a generic signed-webhook bot
(inbound; only where the site is open), Signal/WhatsApp bridges (need a
phone-number account and a bridge process; not single-binary friendly).

## Not built, on purpose

- Approving from the channel (spend/send/delete yes-or-no). Revisit only
  with a per-action confirmation that shows exactly what will run, and
  even then not for spend.
- Files, images and voice inbound; media outbound beyond text.
- Multiple paired conversations per kind, or one bot shared by several
  people. One person, one bot, one private chat keeps identity obvious.
