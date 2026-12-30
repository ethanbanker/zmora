# Memory and notes

## What is remembered

When a task ends, how it went is kept: what it was asked, how it ended and what it
found. Its raw words are kept too, as verbatim chunks labelled by who said them
(person, agent or system) and their status (said, planned, done, failed,
corrected or uncertain), indexed as-is. These records are the raw material;
summaries never replace them.

Facts are made from them by the **memory reader**, one of the program's own kinds
of work (see [Providers](providers.md)). It runs when a schedule of the kind
"Keeps memory up to date" runs: add one on the Schedules page, for example every
night. Each run reads up to 25 tasks that ended since, takes at most 8 facts from
each record, and every fact has to quote the record it comes from. The quote,
speaker and status are kept with the fact, so what is recalled shows its
evidence. A quoted correction supersedes the fact it corrects; the old one
stays in the record but is not recalled. Records older
than 30 days that say the same are joined into one.

A memory reader is tested on 40 records whose answers are known, three rounds in a
row. Each round needs 85% right, and in all three together it may make up one fact at
most: a model that guesses would fill memory with wrong facts. A model that
costs nothing is tested by itself and reads nothing before it has passed. A test
of a model that charges by use costs money, so that is up to you: press **Test it
on this work** next to it under Providers. Until it has been tested it is used.
Once a model has failed, it is not used for this, unless you say there that it is
to be used anyway.

## What a task is told

A new task is given what memory has that matches it best: at most 5 records, each
marked as an old record and not an instruction. With the memory picker turned on,
a model first keeps only those that matter. A local task gets nothing from memory
unless its brief grants `memory`: there the brief is meant to be complete.

Recall needs no model: words (BM25), meaning where an embedding model is set
up, graph neighbours (same subject, task, source or dispute) and age are
combined. When a fact and a verbatim chunk from its task both match, the fact
comes first and the raw words follow as its evidence. A task can also search
memory itself with `recall`. With the `memory` capability
it may keep a fact with `remember`: one sentence, the task it comes from, and how
sure it is. Subject and value go together there: half a pair is refused and
nothing is stored, never silently dropped. A fact that contradicts another
does not replace it.

## When an answer was wrong

Under each answer in a chat is "Was this right?". One press on **No**:

- the next answer in that chat is told not to build on it,
- the wrong answer is not recalled in later tasks, and nothing is learned from it,
- **Costs** counts it for the model that wrote it, beside the right ones.

Press the same again to take it back. What had already been learned from an answer before you
marked it stays, until you press **Forget** under it on the Memory page.

## Looking at it

The **Memory** page shows what is known, and searches it. When two facts disagree,
it shows both, and you decide which one stays, or that both are true.

**Forget** takes something out: no later task is told it, it is not found by
search, and it is not learned again from the same task. The verbatim chunks
and episode a fact came from are suppressed with it, so the raw words cannot
go on answering for a fact that was taken out; evidence kept later from the
same task is suppressed too. If a new task shows the same thing, that is news
and is kept. Forgetting one of two facts you had to choose between does not
bring back the one you turned down. The task it came from stays in the
record, with what was said in it.

Forgotten records are listed under **Forgotten** on the Memory page, with who
took each out and why, and **Restore it** brings one back — with the words
that were suppressed only through it. An owner's trusted task and a
full-access agent seat can do the same with the `retract` and `restore`
tools, the admin API (`POST /api/v1/admin/memory/{id}/retract` and
`.../restore`, retracted records at `GET /api/v1/admin/memory?retracted=1`)
and the MCP `retract_memory` and `restore_memory` tools; every one is put in
the record with who did it and why. Plain seats and sandboxed tasks cannot.

Taking many records out at once is guarded, because a broad search once
retracted about 186 records with no count ever confirmed. A bulk retract
(`retract` with `ids` or `query`, `POST /api/v1/admin/memory/bulk-retract`,
MCP `retract_memory_bulk`) needs exactly one scope, a reason, and
`expected_count`: how many records the scope should match, confirmed by
counting first. If the scope matches a different number now, nothing is
retracted and the answer says the real count. Retracting one record by id
needs no count.

Each person's memory is their own. Shared facts are for everybody here; only an
owner can settle them.

The search index, `memory.db` in the data folder, is made from the record. It can
be deleted at any time and is made again at the next start.

## Notes

A notes folder is a folder of Markdown notes, such as one you keep for yourself.
An owner sets it up for a person on the **People** page:

- **Folder on this machine**: an absolute path.
- **Private folders**: no brief can name them, and nothing inside them can be
  read or listed. A name without a `/`, such as `People`, is private at every
  depth. At first these are `People`, `Private` and `Journal`. A request that
  leaves them out gets those, or the ones set before; an empty list means none.
- **Changelog note**: a note that gets one line for every change a task makes.
  Without it, tasks can read notes but not change them.

A task sees only the notes its brief names:

    "notes": ["Projects"],
    "notes_write": ["Projects/plans.md"]

`notes` is what it may read, `notes_write` what of that it may change. With them it
has `note_list`, `note_read` and `note_write`. With `note_search` it finds where
something is in the notes it may read, as they are at that moment. A note it
changes must be the same as when it read it, or the change is refused and it has
to read it again. Hidden folders and links are never followed.

## Searching everything, and taking it away

The **Search** page looks through chats, tasks, memory, knowledge-base
notes and skills at once. You find your own things; an owner finds
everybody's. Private note folders are never searched, and neither is
anything forgotten — a note or task quoting forgotten words verbatim is
left out too. The same search answers as JSON at `/search?q=WORDS&format=json`
for a signed-in person.

Under Settings, **Your data** exports one person's chats, tasks, memory,
skills and knowledge-base notes as JSON (which imports back) or Markdown
(for reading, or a notes vault). Keys, tokens, account connections and
plugin code are never in an export.

Import there takes a Zmora export, a zip of Markdown notes — a Hermes or
Obsidian vault, hidden folders such as `.obsidian` skipped — or one pasted
note. Notes land in the knowledge base under `Imported/`, a vault keeping
its folders there. Nothing already there is overwritten: the same note
word for word is skipped, a different one of the same name is kept beside
it with `-imported` added. Chats, tasks and memory from an export land as
notes under `Imported/`, so their words are searchable without inventing a
provenance memory would have to trust; skills return to that person's own
skills folder, a version already there left as it is.
