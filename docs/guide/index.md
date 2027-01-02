# Guide

Zmora runs AI agents on your own Linux machine. You give it a task, it picks a
model for it, runs the commands in a sandbox, and asks you before anything is sent
out or paid for.

Start here:

1. [Getting started](getting-started.md): what the machine needs, building it,
   the first sign-in, the first provider and the first task.
2. [Providers](providers.md): local model servers, API keys with a daily limit,
   a Claude subscription, and the order in which they are tried.
3. [Tasks](tasks.md): every field of a brief, its default, and what is enforced.
4. [Safety](safety.md): what a command can and cannot reach, what always needs a
   yes, the emergency stop, and what is not protected against.

When you need them:

- [Behind the scenes](behind-the-scenes.md): who does the small jobs around your tasks,
  and what you can change.
- [Connectors](connectors.md): tools of services on the web, over MCP.
- [Plugins](plugins.md): code your agent builds, sandbox-tested, for later tasks.
- [Files you attach](files.md): ask about a PDF, a sheet or a letter, and what such a file
  cannot do.
- [Documents, pictures and voice](media.md): Word, Excel, slides and PDF made on this
  machine, OCR, dictation, and local transcription and speech.
- [Reminders](reminders.md): be told something at a time you chose.
- [Projects](projects.md): keep the chats, tasks, files and agents of one thing together.
- [Published sites](sites.md): a dashboard or report at its own address, behind
  your sign-in, with numbers that refresh.
- [The browser of a task](browser.md): watch it, take it over to sign in, give it back.
- [Your accounts elsewhere](accounts.md): let tasks use GitHub and others without seeing
  the key.
- [Connecting an agent](agents.md): an account with limits for an agent such as Muse,
  over MCP, A2A or HTTP.
- [The API for programs](api.md): start and follow tasks from a script.
- [Your own tools](tools.md): programs of yours that tasks may call.
- [Skills](skills.md): instructions you write once and attach to tasks.
- [Memory](memory.md): what tasks remember, and your notes.
- [Signing in](sign-in.md): passkeys, invite links, Apple, Discord and Google, and
  opening the page to the internet.
- [On your phone](phone.md): an app on the home screen, and notices.
- [People](people.md): more than one person on one machine.
- [Another machine](hands.md): commands of some tasks on a second Linux
  machine.
- [Coming from another agent](coming-from.md): persona, skills and scheduled
  jobs from Hermes.
- [Backup and upgrade](backup-and-upgrade.md)
- [Troubleshooting](troubleshooting.md)

Examples of briefs, a tools file and a schedule are in [`examples/`](../../examples).

## Words used here

| Word | Meaning |
|---|---|
| task | one piece of work, from your request to its result |
| brief | what a task is told: the goal, the instructions, where it may write, how to check it |
| provider | a model server or an account that answers: your own server, an API key, a subscription |
| tier | how capable a model a task needs: helpers, small, orchestrator, deep; the orchestrator decides and delegates |
| hand | the part that runs commands, in a sandbox; it can run on another machine |
| daemon | the part that decides what happens next and keeps the record |
| work folder | the folder tasks see and work in |
| data folder | where the record, settings and keys are kept, `~/.zmora` unless you say otherwise |
