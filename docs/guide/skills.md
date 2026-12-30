# Skills

A skill is a set of instructions you write once and attach to tasks by name: how
to write a changelog, how this project runs its tests. A playbook is a skill that
is a checklist.

## Where they live

Skills are Markdown files in the skills folder: `~/.zmora/skills` unless an owner
chose another on the Rules page. Every `.md` file below it is read, also in
folders below. `README.md` files and hidden folders are left out, and links are
not followed.

The skills folder and the work folder have to be apart, or a task could change
its own skills. `zmora up` does not start otherwise, and the Rules page refuses
such a folder.

The folder is read when the program starts, and when an owner presses **Read the
folder again** on the Skills page. Every version is kept in the record with its
full text, so a task can always say exactly what it was given. A changed text
under a version that is known already is refused: raise the version number.
Skills in the folder are there for everybody on this machine, but for those in
`people/NAME`, which only that person's tasks get.

## Skills from elsewhere

Skills written for other agents, in the common `SKILL.md` format, can be brought
in. Say where they come from and under which licence:

    zmora import skills ~/src/their-skills --source https://example.com/their-skills --licence MIT

It only reads, and says what it would bring in, what it would leave out of each,
and what it cannot take and why. Run it again with `--write` to write the files to
`imported/` in the skills folder; with `--profile NAME`, to that person's own
folder. A file that is there already is never replaced, so a second run changes
nothing and says so.

- The licence text goes into each skill. It is the `LICENSE` file (or `LICENCE`,
  `COPYING`) in the skill's folder or a folder above it, or the file you name
  with `--notice FILE`. Without one nothing is taken.
- A skill that names another licence than `--licence` is not taken.
- Of the frontmatter only `name` and `description` are kept. Fields such as
  `allowed-tools` mean nothing here: what a task may use is in its brief. A
  description longer than 300 characters is shortened. The body is kept word
  for word.
- A `SKILL.md` is one skill. Other files in its folder are not brought along,
  and it says how many there are.
- Every imported skill is a **draft**, and no task gets a draft. Read it first.
  To use it, change `status: draft` to `status: active` and raise the version,
  such as to `1.0.1`, then press **Read the folder again** on the Skills page.

## The file

This one is [`examples/skills/changelog-entry.md`](../../examples/skills/changelog-entry.md):

    ---
    name: changelog-entry
    version: 1.0.0
    kind: skill
    description: Writes one changelog entry for a change, in plain words.
    status: active
    tier: orchestrator
    needs: [read, work]
    evidence: [entry]
    author: you
    eval: untested
    ---
    Read the diff first. Write one line for each change a user would notice.
    Put the line under Added, Changed or Fixed. Put the line you wrote in the
    evidence as "entry".

| Field | |
|---|---|
| `name` | Lower-case letters, digits and `-`, at most 64 characters |
| `version` | Three numbers, like `1.2.0` |
| `kind` | `skill` or `playbook` |
| `description` | One line, at most 300 characters |
| `status` | `active`, `draft` or `retired`. Only active skills go with tasks |
| `tier` | The lowest tier that may run it: `helpers`, `small`, `orchestrator`, `deep`. The old names `local`, `light` and `worker` still work |
| `needs` | Capabilities the brief has to grant already: `read`, `work`, `external-read`, `external-write` |
| `evidence` | Fields that the task's report has to have, such as `[entry]` |
| `author` | Who wrote it. Required |
| `eval` | `untested`, `passed` or `failed` |
| `parent` | Optional: the version this one was made from |
| `source`, `licence`, `notice` | For text from elsewhere: all three, the notice with the full licence text |

The values are simple: text, a list in brackets like `[read, work]`, or for
`notice` a block that starts with `|`. Text with `: ` or ` #` in it, or that starts
with a sign such as `@`, `[` or `'`, goes in double quotes. Anything else is
refused, not guessed at. A file is at most 64 KB, and invisible characters that
could hide text are refused.

A playbook's body is a checklist, one step a line:

    - [ ] Run the tests and note which fail.
    - [ ] Fix one failure at a time.

## Using them

    "skills": ["changelog-entry"]

A name alone gets the highest active version. `changelog-entry@1.0.0` asks for
exactly that one. At most 8 skills
go with one task.

A brief is refused when one of its skills:

- is a draft, retired, or not there;
- needs a higher tier than the task runs on;
- needs a capability the brief does not grant. A skill never adds one;
- together with the others would take more than half of the task's `max_tokens`.

The model gets the body of each skill, marked with its name, version and hash.
The fields in `evidence` are then required: a report without them is sent back.

## Skills Zmora writes itself

When work will recur, the agent keeps how it did it as a skill (`skill_write`),
naming the finished tasks that show it works; the record checks that evidence.
It updates the skill that exists instead of duplicating it, and the catalogue
of kept skills is shown to chats and to anything that briefs helpers, so a
later task reads or names the skill instead of working the way out again.

In an owner's trusted task the skill goes into use at once, recorded with its
author task and evidence, and a change note says so. Anybody else's waits as a
proposal on the Skills page. Either way every version stays in the record:
retire or roll back there, and tasks that ran a version keep naming it exactly.
A skill never adds a capability, and an update cannot drop evidence the old
version required.
