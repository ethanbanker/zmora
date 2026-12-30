# Coming from another agent

If you used Hermes, another program that runs agents, Zmora can take over part
of what is in its folder (`~/.hermes` unless you put it elsewhere):

    zmora import hermes ~/.hermes --profile NAME

`NAME` is the person here it is for. It only reads, and says what it would do
and what it cannot carry over, and why. To do it, start Zmora and run the same
again with `--write`. A second run changes nothing and says so.

## What comes along

| There | Here |
|---|---|
| `SOUL.md` | How that person wants to be worked for, on the People page. If they have set that already, and it differs, it is left as it is |
| `skills/` | Their own skills, as drafts in `people/NAME/imported` of the skills folder. See [Skills](skills.md) to make one active |
| `cron/jobs.json` | Schedules, **switched off**. Look at each on the Schedules page, then switch it on |

A job becomes a schedule with a task that may look at and change files in that
person's folder, and goes on the board. What it said where to send its answer,
its own choice of model and the skills it used are not carried over; the import
says so for each. A job that runs every few minutes or hours becomes one at
fixed times, such as every 30 minutes on the hour and half hour. A job that was
to run only once, or every 45 minutes, cannot be a schedule here, and is listed.

A skill that names its licence, such as one that came with Hermes, needs the
licence text next to it. Without it, it is not taken: bring it in with
[`zmora import skills`](skills.md#skills-from-elsewhere) instead.

## What stays behind

Only three things are ever opened: `SOUL.md`, the `.md` files under `skills/`,
and `cron/jobs.json`, and only plain files, not links. Everything else is looked
at by its name only, so a key is never read, copied or printed:

- `.env` and `auth.json`: keys and sign-ins. Add your providers again on the
  Providers page.
- `config.yaml`: its settings, which can hold keys.
- `memories/`: memory here is made from finished tasks. Copy what matters into a
  note of yours; see [Memory](memory.md).
- `sessions/`, `state.db`, `logs/`: past conversations and logs.
- `hooks/` and `plugins/`: they run programs. Give programs to tasks through a
  [tools file](tools.md).
- `profiles/`: bring each profile over by itself, with its folder as `DIR`.

A knowledge-base vault (the Markdown notes themselves, as kept for Hermes
or Obsidian) comes in through the web page instead: zip the vault, then
Settings → **Your data** → Import. The notes land in that person's
knowledge base under `Imported/`, folders kept, hidden folders skipped,
and nothing already there is overwritten. See [Memory](memory.md).
