# The API for programs

Other programs and agents can start tasks, follow them and stop them over HTTP,
on the same address as the web UI. They do it with a key, and a key acts as the
person who made it: it sees what that person sees on the web pages, and nothing
more.

A key can never approve or deny a command, answer a question, resolve a stopped
task, edit anything, change a setting, or resume after an emergency stop. That
needs a person, and those routes do not exist in the API.

This is for a script of your own. An agent, such as Muse, gets
[an account of its own](agents.md) instead, with limits and without your tasks.

The examples use the address `zmora up` prints, and a key in `$ZMORA_KEY`:

    export ZMORA=http://127.0.0.1:7780
    export ZMORA_KEY=zk_...

## Keys

Make one on the **People** page, under *Keys for programs*. Give it the name of
what will use it. The key is shown once; copy it then. Only a SHA-256 hash of it
is kept, in `api-keys.json` in the data folder, readable by this user alone. It
is not in the settings, the log or a backup: after a restore, make new keys.

The page shows each key's name, when it was made and when it was last used. An
owner sees the names of everyone's keys and can remove them, but never the keys.
A removed key stops working at once. Removing a person removes their keys.

Send the key in a header, and only there:

    Authorization: Bearer zk_...

The API does not look at the web UI's cookie, and the web pages refuse any
request that carries this header.

## Limits

- Only this machine, the local network and Tailscale addresses can connect, as
  for the web UI. If your page is open to the internet, keys still work only from
  there, unless an owner runs `zmora site --agents internet`.
- A request with an `Origin` header from another site is refused.
- After 10 wrong keys from one address in 10 minutes, that address gets 429 for
  a while, whatever key it sends.
- One key can start 60 tasks a minute. Refused briefs count too.
- A body can be at most 4 MB.

## Errors

Every error is JSON, with a status code that says what kind it is:

    {"error": "there is no such task"}

| Status | Means |
|---|---|
| 400 | The request or the brief is wrong; the message says what |
| 401 | No key, or a key that does not work |
| 403 | From another site, or from the internet while keys work only at home |
| 404 | No such task or route. A task of somebody else looks exactly like one that does not exist |
| 409 | It cannot be done now, such as stopping a task that has ended |
| 413 | The body is larger than 4 MB |
| 429 | Too many wrong keys, or tasks, for now; `Retry-After` says how many seconds |
| 503 | Keys cannot be read just now; an owner sees why on the People page |

## Routes

### GET /healthz

Needs no key. `{"status":"ok"}` with 200 while the command runner answers, and
503 when it does not. It says nothing else.

    curl -s $ZMORA/healthz

### GET /metrics

Numbers for Prometheus or a program like it, in its text format. It needs a key,
like the routes below. A person's key counts that person's tasks, calls and costs;
an owner's key counts everybody's.

    curl -s -H "Authorization: Bearer $ZMORA_KEY" $ZMORA/metrics

For Prometheus, put the key in a file only it can read:

    scrape_configs:
      - job_name: zmora
        authorization:
          credentials_file: /etc/prometheus/zmora-key
        static_configs:
          - targets: ["127.0.0.1:7780"]

| Name | Labels | Says |
|---|---|---|
| `zmora_tasks` | `state` | Tasks in each state |
| `zmora_approvals_open` | | Questions waiting for a yes or no |
| `zmora_approval_oldest_seconds` | | How long the oldest of them has waited; 0 if none |
| `zmora_model_calls_total` | `provider`, `tier` | Model calls |
| `zmora_model_tokens_total` | `provider`, `tier`, `direction` | Tokens `in` and `out` |
| `zmora_cost_dollars_total` | `provider`, `billing` | Cost at list price. Only `billing="metered"` is money that was paid |
| `zmora_fallbacks_total` | `tier` | Times work went on to a later provider of its order |
| `zmora_provider_up` | `provider`, `billing` | 1 if a provider can take work now. A person's key shows only providers they may use |
| `zmora_hand_up` | `hand` | 1 if this command runner answers |
| `zmora_emergency_stop` | | 1 while the emergency stop is on |
| `zmora_record_bytes`, `zmora_archive_bytes` | | Size of the record and of the archive on disk |
| `zmora_backup_last_timestamp_seconds` | | When the newest backup was made. Missing while there is none |
| `zmora_build_info` | `version`, `commit`, `go` | Always 1 |

`tier` is a kind of work: `orchestrator`, `local`, `light`, `worker`, `deep`, or
one of the harness's own, such as `summary`. `provider` is the provider's id, as
in its address on the Providers page. A Claude subscription is named after its
account there, so here it is `claude-code-` and six characters made from its id.
At most 64 providers are named; the rest count as `other`, which is up only if all
of them are, and calls of providers
that were removed count as `removed`. No label names a task, a goal or a person.
The totals go down only when a provider is removed and its calls move to
`removed`.

### POST /api/v1/tasks

Starts a task. The body is a brief, the same JSON that `zmora task create` reads
from a file. The task belongs to the key's person, and its page says
"Started by key NAME".

    curl -s -X POST $ZMORA/api/v1/tasks \
      -H "Authorization: Bearer $ZMORA_KEY" \
      -d '{"goal": "Count the lines in notes.txt", "brief": "Count the lines in notes.txt and say how many.",
           "scope": ["notes.txt"], "output": "read-only", "verification": "by eye"}'

Answers 201 with the task:

    {"id": "t_6f1c0d2a9b3e", "goal": "Count the lines in notes.txt", "state": "queued",
     "tier": "auto", "profile": "ada", "started_by_key": "nightly", "steps": 0,
     "cost_usd": 0, "created_at": "...", "updated_at": "..."}

A brief that is refused answers 400 and says why, field by field.

### GET /api/v1/tasks

The tasks the key may see, newest first. `limit` is 1 to 200, 50 if left out.
When there are more, `next` is a cursor for the next page.

    curl -s -H "Authorization: Bearer $ZMORA_KEY" "$ZMORA/api/v1/tasks?limit=20"
    curl -s -H "Authorization: Bearer $ZMORA_KEY" "$ZMORA/api/v1/tasks?limit=20&cursor=NEXT"

    {"tasks": [{"id": "t_6f1c0d2a9b3e", "state": "done", ...}], "next": "..."}

### GET /api/v1/tasks/{id}

One task. `state` is one of `queued`, `running`, `waiting-approval`, `blocked`,
`done`, `failed` and `killed`. A blocked task has a `reason` and a `detail`; a
person decides what happens next, on the web pages. A done task has a `result`.

    curl -s -H "Authorization: Bearer $ZMORA_KEY" $ZMORA/api/v1/tasks/t_6f1c0d2a9b3e

`?wait=SECONDS`, 50 at most, holds the answer until the task ends or needs somebody.
`status` and `note` say the same as `state` in words for a program that knows nothing of
Zmora; they are listed in [Connecting an agent](agents.md).

### POST /api/v1/ask and the other short ways

`POST /api/v1/ask`, `POST /api/v1/tasks/{id}/follow`, `GET /api/v1/tasks/{id}/files/{n}`,
`GET /api/v1/me`, `GET /api/v1/guide`, `/api/mcp` and `/api/a2a` are described in
[Connecting an agent](agents.md). `POST /api/v1/tasks/{id}/answer` works only with the key
of an agent's account.

### GET /api/v1/tasks/{id}/events?after=SEQ

The task's records, in order, after the one numbered `SEQ` (0 for all). At most
1000 at a time; `more` is true when there are others, so ask again with the last
`seq` you got.

    curl -s -H "Authorization: Bearer $ZMORA_KEY" "$ZMORA/api/v1/tasks/t_6f1c0d2a9b3e/events?after=0"

    {"events": [{"seq": 41, "type": "task.created", ...}], "more": false}

### GET /api/v1/tasks/{id}/live

What the command the task runs now has printed so far: the last 16 kB at most,
from the start of a line where there is one. None of this is kept, so ask again
for what came after; once a second is enough.

    curl -s -H "Authorization: Bearer $ZMORA_KEY" $ZMORA/api/v1/tasks/t_6f1c0d2a9b3e/live

    {"state": "running", "call_id": "...", "text": "...", "before": 7509, "kept": 23893,
     "printed": 23893, "started": "...", "last_printed": "..."}

`state` is `running`; `none` when it runs no command now; `unreachable` when the
part that runs commands does not answer; or `busy` when many people look at once,
so ask again a moment later. `before` is how many bytes came before `text`,
`kept` how many are kept (at most 64 MB), and `printed` how many it printed in
all. `stopping` is true when the task was ended or everything was stopped.

`text` is exactly what the command printed, with bytes that are not UTF-8
replaced. A program that shows it must make terminal codes and the like harmless
itself, as `zmora watch` does.

### POST /api/v1/tasks/{id}/stop

Ends a task, with the smaller tasks it is waiting for, like *End this task* on
its page. The body may be empty, or give a reason. The record says it was done
with this key. A stopped task cannot be started again, by a key or a person.

    curl -s -X POST $ZMORA/api/v1/tasks/t_6f1c0d2a9b3e/stop \
      -H "Authorization: Bearer $ZMORA_KEY" \
      -d '{"reason": "not needed any more"}'

Answers 200 with the task, or 409 if it had ended already.

## When a provider refuses

When a provider declines a request, by Anthropic's `stop_reason: "refusal"` or
OpenAI's `finish_reason: "content_filter"` or `refusal`, the task is `blocked`
with the reason `provider_refused`, and `detail` is what the provider said. It
is not asked again, not sent to another provider and not moved up a tier. A
person can press *Try again* on its page.
