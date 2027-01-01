# People

One install can serve several people. Each has their own way in,
their own tasks, providers, tiers, budget, schedules and memory.

## Owners and the others

The first person is an owner. Owners:

- add and remove people, and give anyone a new token;
- add servers by address and Claude sign-ins, which reach into this machine and
  its network;
- see everybody's work and can answer for it;
- set the rules for every task, the skills folder, backups and notes folders;
- resume after an emergency stop. Anyone who can sign in can stop everything.

Somebody who is not an owner works in a folder of their own, `people/NAME` inside
the work folder. For their tasks the rest of the work folder does not exist. They
can add providers that take an API key, and use those an owner shares with them.

## Adding somebody

If the page has a name and passkeys, people come in with an invite link; see
[Signing in](sign-in.md). Without one, on your own network:

On the **People** page, an owner gives a name and says whether that person is an
owner too. The token is shown once; pass it on yourself. The new person signs in
with it and is led through their own setup.

A lost token cannot be shown again. Make a new one on the People page, or on this
machine:

    zmora token NAME

To let a phone or another browser in without typing the token, `zmora code NAME`
prints a short code. It signs nobody out.

A new token signs out every browser that used the old one. A sign-in otherwise
lasts 30 days, or until you sign out. *Sign out everywhere* ends it on every device.

Removing a person removes their providers, tiers, budget and schedules, and ends
the tasks they started. Their records stay in the log. Nobody can remove
themselves.

## Sharing a provider

The owner of a provider can share it, and others can then put it in their tiers.
A provider that charges by use needs a limit first: dollars a day for each other
person. Providers are unshared by default. A Claude subscription can be shared
only when its owner explicitly opts in, for a team sign-in meant for the people
here; an optional daily amount caps each other person at list price. Outside
people running their own Zmora set up their own providers.

## From the command line

Commands that start work need to know whose it is when there is more than one
person:

    zmora task create brief.json --profile NAME

Or set `ZMORA_PROFILE`. With one person there is nothing to say.

The command line has no tokens: whoever can use your user on this machine can do
everything, for everybody.

## Being told

Each person chooses for themselves which notices they get and when to be left alone,
under **Phone and notices**; see [On your phone](phone.md). On the People page:

- **How it works for you**: a few lines on tone and judgment, such as "short
  answers, prefer the boring solution". At most 4000 characters. It goes with
  every task above the helpers tier. It cannot give permissions.
- **Notices to Discord**: paste a webhook address of a channel. A test message is
  sent first. It follows the same choices and quiet hours. The channel will show the titles of your tasks; you still
  answer here.

An owner can also name a program that gets every notice, as JSON on standard
input: `notify` in `config.json`, with an absolute path, or `--notify` for
`zmora daemon`. Each notice has `profile`, `kind`, `text` and `task_id`.

A notice that cannot be sent is tried again 15 seconds later, then after 30
seconds, 1 minute and 2 minutes. Then it is given up, and the record says why
(`zmora events`, type `notice.sent`).

## Webhooks

An owner can name one web address for each person, under **Webhook** on the
People page. When a task of that person ends, or needs an answer, Zmora posts a
short message there. Only an owner can, because it sends data out of this machine.

The address must use `https`, unless it is on this machine (`127.0.0.1`, `::1` or
`localhost`). A redirect is not followed. Tasks that ended before the address was
set are not told. Helpers that a task started are not told either; their task is.

The body is JSON, and has nothing else in it: never what a task found or wrote.

    {"event": "task.ended", "task_id": "t_6f1c0d2a9b3e", "state": "done", "title": "Count the lines in notes.txt"}

| Field | Is |
|---|---|
| `event` | `task.ended`, or `task.needs_answer` when it waits for a yes or a decision, or `test` from *Send a test* |
| `task_id` | The task, as on its page and in the API |
| `state` | `done`, `failed` or `killed` when it ended; `waiting-approval` or `blocked` when it needs an answer |
| `title` | The first line of its goal, at most 200 characters |

Each message has these headers:

| Header | Is |
|---|---|
| `Zmora-Timestamp` | When it was sent, in seconds since 1970 |
| `Zmora-Signature` | `sha256=` and the HMAC-SHA256, in hex, of the timestamp, a dot and the body, with the secret |
| `Zmora-Delivery` | The same for every try of one message; use it to drop doubles |
| `Zmora-Event` | The same as `event` |

The secret is made by Zmora when the address is saved, and shown once. Saving the
address again makes a new one. To check a message, compute the signature from the
raw body and compare it, and refuse one with an old timestamp:

    printf '%s.%s' "$TIMESTAMP" "$BODY" | openssl dgst -sha256 -hmac "$SECRET"

Any answer from 200 to 299 counts as received. Anything else, or no answer within
10 seconds, is tried again as above, with the same `Zmora-Delivery`.

**Sent twice?** When a message reached the webhook but another way of the same
notice, such as Discord, failed, that the webhook has it is written down, and after
a restart it is not sent there again. But if Zmora stops in the moment between the
webhook's answer and writing that down, it does not know, and sends it once more
after the restart. That cannot be avoided from this side. Drop a message whose
`Zmora-Delivery` you have seen.
