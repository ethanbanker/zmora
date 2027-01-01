# Tasks

A task starts from a brief: a JSON object that says what to do, where it may
write and how to tell it is done. You write one on the board, give a file to
`zmora task create FILE`, or let a schedule make one. An orchestrator task writes
briefs for its helpers.

    zmora task create brief.json [--profile NAME] [--wait]
    zmora task create - < brief.json

A brief is read strictly. A field that is not in the table below is refused, so a
misspelt limit cannot be dropped without notice. A refused brief never reaches a
model; the answer lists every field that is wrong.

## Fields

| Field | Default | What it is |
|---|---|---|
| `goal` | the first line of `brief` | The title: one line, at most 300 characters. Without one the title writer names it later |
| `brief` | required | The instructions, in your own words |
| `tier` | `auto` | `auto`, `helpers`, `small`, `orchestrator` or `deep`. The old names `local`, `light` and `worker` still work and mean helpers, small and orchestrator |
| `lifetime` | `ephemeral` | `ephemeral` or `board`; see below |
| `scope` | required | Paths the task may change, relative to the work folder. `.` is all of it |
| `output` | required | `read-only`, or the path it writes, inside `scope` |
| `verification` | required | How to tell it is done. Starting with `$`, it is a command the program runs |
| `capabilities` | `["read", "work"]` | What kinds of tools it may use; see below |
| `budget` | from the Rules page | `max_tokens`, `max_wall_seconds`, `max_cost_usd` |
| `playbook` | `none` | A name like `bug-fix`; it helps choose the tier and is shown to the model |
| `escalate_if` | none | When the task should stop and say what it is missing |
| `uncertain` | `false` | `true` sends work at tier `auto` to the deep tier |
| `changes_nothing` | `false` | With `read-only`: tasks it hands out may not write either |
| `answer_only` | `false` | The whole input is in the brief and the summary is the whole result: it holds no tools, is not judged, and never escalates by itself. Goes with `read-only` |
| `answer_format` | none | With `answer_only`: the summary's shape. `json` is checked by Zmora; anything else is said to the model and checked by whoever briefed it |
| `own_copy` | `false` | It works on a copy of the files; see below |
| `attempts` | `1` | 2 to 5 workers at once on the same brief; only in a delegated brief |
| `skills` | none | Up to 8 skills by name, or `name@1.2.0`; see [Skills](skills.md) |
| `notes` | none | Paths in your notes folder it may read; see [Memory](memory.md) |
| `notes_write` | none | Of those, the paths it may change |
| `project` | none | The [project](projects.md) it is part of. It then works in that project's folder and sees no other files. A helper is always in the project of its parent |
| `hand` | the first hand | The machine its commands run on, by name; see [Another machine](hands.md). A helper runs where its parent does unless it names one |
| `report` | `PASS\|ISSUES\|BLOCKED + evidence` | Recorded with the task. Nothing in this version reads it |

Paths in `scope`, `output`, `notes` and `notes_write` must be relative and must not
lead out with `..`. For a person who is not an owner, they are relative to that
person's own folder, `people/NAME` in the work folder.

Some fields are set by the program and refused in a brief: `parent_id`, `race`,
`try`, `job`, `folder`, `skill_pins`, `evidence_fields`, `remembered`, `noted`,
`untitled` and `attached`.

## Where it writes

A command may change what `scope` names. If `output` is `read-only`, nothing it
changes is kept. Tasks it hands out may still write, unless
`changes_nothing` is set; the form in the browser sets it when *Change files* is not
ticked. Changes anywhere else in the work folder are thrown away and
listed with the result.

Two tasks that write the same place, or one inside the other, do not run at the
same time: the second brief is refused while the first is running. Tasks with their
own copy are the exception, because their changes are compared before they land.

What a running task writes, its `output`, is read-only for the commands of every other
task until it is done, even if their `scope` covers it. This holds from the moment the
file or folder exists. Other files that both scopes cover are not protected: give a
task an `output` that names all it makes, or its own copy.

## How it is checked

When the model says the task is done:

1. The report needs a summary and evidence, and the files it names have to exist.
   Fields that a skill of the task asks for have to be in the evidence.
2. If `verification` starts with `$`, the program runs that command in the
   sandbox, in the work folder. If it fails, the model sees why and tries again.
   Two failures on one tier move the task one tier up; on the deep tier it stops.
3. If there is no command, the judge reads the result, when you have turned the
   judge on. Otherwise the result is taken as it is, and you look at it.

The page of a finished task says which of these it was, and so does the answer that a
task gets from its helpers.

A command is the only check a model cannot talk its way past. Use one where you can.

## Tiers

With `auto`, the brief decides, in this order:

1. a goal with `DEEP-REASONING` in it, or `uncertain`, goes to deep;
2. vague words such as "clean up", "whatever" or "as needed" go to the orchestrator;
3. a playbook that needs judgment, such as `review`, `design` or `planning`, goes
   to the orchestrator;
4. a playbook such as `classification`, `triage` or `first-pass` goes to small;
5. a goal that asks for judgment, such as "review", "design" or "write a post",
   goes to the orchestrator;
6. anything that may send something out goes to the orchestrator;
7. a mechanical playbook such as `extraction`, `format` or `test-run`, or a brief
   that a command can check, goes to helpers;
8. everything else goes to the orchestrator.

If you have set up no model for helpers or deep, the orchestrator does their work, and the task
says so.

A task that hands work on names a tier itself. It is told what each is good at: a step
or two that a command can check for helpers, long work for the orchestrator.

Asking for `helpers` or `small` does not always get it. Helpers never take vague
work or work that sends something out, and never change files that no command
can check, except in a mechanical playbook such as `extraction`, `format` or
`test-run`. Small never takes vague work or work that sends something out. Such
briefs run on the orchestrator, and the task says why.

A helpers or small model that has not finished after 20 steps, or after writing
4,096 tokens, hands the work to the orchestrator, which starts afresh and is told why. So
does one that is stuck, gives up or fails its check twice. Both numbers are on the
Rules page. If you have no orchestrator model, the small one may go on.

On the task's page, a queued task can be moved up a tier, or run first or later.

## Capabilities

| Capability | Gives |
|---|---|
| `read` | Your own tools of the read class |
| `work` | `shell`, which runs a command in the sandbox, and your own work tools |
| `web-read` or `external-read` | `web_get`, which fetches a public web page, `browse`, which looks at one in [a browser](browser.md), and your own tools of that class |
| `external-write` | `network_shell`, a command with the network, `browse_act`, which types and presses in the browser, and your own tools that send things. Each call needs a yes |
| `accounts` | Reading in [your accounts elsewhere](accounts.md). With `external-write` also changing something there, each time after a yes |
| `memory` | `remember`, which keeps a fact for later tasks. A helpers task also needs it to search memory |

Searching memory with `recall` is open to every task above the helpers tier. Notes
need no capability: `notes` and `notes_write` decide.

`destructive` and `spend` cannot be granted. An orchestrator or deep task may still ask
for such a tool of yours one call at a time, and a person says yes or no to each.
Helpers and small tasks may not ask.

## Budget

| Limit | Default | |
|---|---|---|
| `max_tokens` | 32768 | Tokens the models write for this task, all of its attempts together |
| `max_wall_seconds` | 1800 | Time it works. Waiting for you does not count, and the clock starts again when you answer a stopped task |
| `max_cost_usd` | 0.50 | Dollars at list price, its helpers included |

An owner can change the defaults on the Rules page. A task that reaches a limit
stops and waits for you. One answer gets room for no more tokens than are left, so
it cannot go past `max_tokens`; with fewer than 4,096 left, the task stops there
instead of asking for an answer that may come back empty.

Each person can also have rules of their own there, which can only be stricter
than everyone's: fewer tokens, minutes and dollars, shorter waits for an answer,
fewer helpers, more questions, and a small model that hands over sooner. That last
one is stricter because the small model is the one most likely to go wrong; what
the worker spends after it still counts against the task's budget. A looser value
is refused, with what holds for everyone, and one an older version saved counts as
everyone's.

These hold for every task, whatever its brief says: at most 100 steps; after 3
refused reports it moves one tier up, or stops and asks on the deep tier; the same
call with the same result runs at most 3 times; after 3 times no from you it stops
asking and waits; one command runs at most 30 minutes.

## Lifetime

`ephemeral` is work somebody waits for. `board` is work that waits on the board.

For a task you start, the difference is how long an approval stays open: 12 hours
for tasks on the board and those you start yourself, 30 minutes for a helper
whose parent waits for it. An owner can change both on the Rules page; a person's
own rules can only make them shorter. No answer in time counts as no.

A helper on the board is not waited for: its parent gets on with the rest.

## An orchestrator and its helpers

An orchestrator has no tools of its own. It hands parts of the work to helpers
with `delegate`, one brief or `{"tasks": [brief, ...]}`, and reads only their
results, never their steps.

- A helper's scope has to be inside its parent's, and it gets no capability its
  parent lacks. Memory is the exception: an orchestrator may give that.
- Helpers go at most 2 levels below the task you started, and at most 8 run at
  once for one parent. An owner can raise these on the Rules page, up to 5 and 32.
- Each helper gets at most an equal share of what is left of the parent's
  `max_cost_usd`.
- Orchestrator and deep tasks can delegate too. Helpers and small tasks cannot, and
  neither can a task with its own copy.

## Delegating to an agent seat

Agents set up in Settings (People → Agents) are seats with their own rights,
folder and budget. Anyone can hand one work:

- In chat, start a message with `@name` — typing `@` offers your agents.
  The turn runs under that seat's rights and budget, and its answer lands
  in the conversation. `/agents` lists yours.
- An orchestrator names a seat in a brief: `"agent_name": "muse"`. Several
  briefs naming the same seat fan out to it as swarm workers; the parent
  waits, collects and synthesizes as for any helpers.

Only your own seats can be delegated to — a mention never spends somebody
else's seat. A plain seat's work stays in the jail and inside its folder;
spend, delete and send still ask a person. Revoking or expiring a seat
stops new delegations. The timeline records who handed the work over.

## Its own copy, and several attempts

With `own_copy`, a task works on a copy of the work folder that nobody else sees.
Its changes reach the work folder together, once its check has passed. It cannot
delegate, and cannot use your own work tools, which would change the real files.
`own_copy` is for a task that changes files: not with `read-only`, not for an
orchestrator.

`attempts` asks for several workers on the same brief, each on its own copy. The
first whose `$` check passes is kept, and the others are ended. Only a brief
handed on with `delegate` can ask for attempts, and it needs a `$` verification.

## Watching it run

While a command runs, its task page shows the end of what it has printed so far,
under that step, with how long it has run and when it last printed something.
The page asks for more about once a second while you look at it. It follows the
end, unless you scrolled up in the box or are selecting text in it. When the
command ends, its result takes the place.

    zmora watch ID

does the same in a terminal: each step as it happens, and what a running command
prints, until the task ends or waits for you.

This is only for looking. Nothing of it is kept, and the result of a command is
the same whether anybody watched or not. Characters that could change the page or
your terminal are shown as codes, such as `‹U+001B›`.

## When a task stops

A stopped task waits for you on the board. On its page, or with
`zmora task resolve ID DECISION [--note TEXT]`:

| Decision | Means |
|---|---|
| `retry` | Carry on; the note is passed to the model |
| `raise` | Start again one tier up |
| `rerun` | A command that may have run did not, or running it again is safe |
| `ran` | It did run; carry on with the note as its output |
| `fail` | End it |

The task page also offers to accept a result you have read yourself, and to let a
task use the next provider of its tier. `zmora task kill ID` ends a task at any
time.

## Examples

In [`examples/briefs`](../../examples/briefs):

| File | Shows |
|---|---|
| `question.json` | A question that changes nothing |
| `write-a-file.json` | A file, checked by a command |
| `read-the-web.json` | Reading a web page |
| `orchestrator.json` | Work split among helpers |
| `needs-approval.json` | A command with the network, which waits for a yes |

[`examples/delegated/attempts.json`](../../examples/delegated/attempts.json) is a
brief as an orchestrator would hand it on, with three attempts.
[`examples/schedule.json`](../../examples/schedule.json) is a schedule:

    zmora schedule examples/schedule.json
    zmora schedule list
    zmora schedule run ID

A schedule needs `"enabled": true`, or it is saved switched off. Its brief is
checked when you save it, so a mistake shows now and not at night. A schedule can
also be made on the Schedules page. Besides `task`, a schedule's `kind` can be
`heartbeat` (a summary of what needs you, counted, not written by a model),
`memory` (keeping memory up to date) or `trouble` (looking at what keeps going
wrong); those three take no brief. A `reminder` has a `text`, and either `cron` or `once`, a
time like `2027-01-31T09:00:00Z`; see [Reminders](reminders.md).

A heartbeat tells you something once, and again only after a day. Each of these
counts: a question or a decision waiting for you, a sign-in that stopped working or
ends soon, work that runs on its fallback, money a fallback cost today, and four
fifths used of your daily budget or of a work's own daily limit.
