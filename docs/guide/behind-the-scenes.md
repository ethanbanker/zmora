# Behind the scenes

Around your tasks there is small work that nobody asks for by name: giving a task a
title, shortening a long history, choosing what to remember. This page says who does
each job, what happens if they cannot, and what you can change.

The rule is: **the cheapest model that passed a test of the job does it, and another
one stands by.** If neither can, the task goes on without that help, and the task's
page says so under "What happened".

## Who does what

This is what you get with a local model, a small model such as Claude Haiku, and an
orchestrator model such as Claude Sonnet. Without a local model the small one does its jobs.

| Job | First | If that fails | If nobody can |
|---|---|---|---|
| Name a task | Local | Small | The first line of what you wrote |
| Shorten a long history | Local | Small | The oldest steps are left out, and the model is told |
| Decide if a task is long or short | Small | | The local model starts, and hands over if it is too much for it |
| Read finished tasks for memory | Local if it passes the test, otherwise Small | Small | Nothing new is learned |
| Join facts that say the same | Local | Small | Only facts in the same words are joined |
| Pick what a task is reminded of (off) | Local | Small | The five closest records |
| Search memory by meaning | The embedding model built into Zmora (bge-small, on this machine), or one you chose | | Search by words |
| Judge a result no command can check (off) | Orchestrator | | It waits for you to look at it. While this is off, a result is taken when its files exist and its report is complete |
| Explain what keeps going wrong | Orchestrator | | Problems are counted, not explained |

"Small" and "Orchestrator" have an order of their own, such as a second subscription.

These jobs use no model at all, so they cost nothing and cannot make anything up:
checking an answer with a command, cutting long output, saving each step, adding up
costs, and going on after a restart.

## How a task stays small

- **What was read once is not paid in full again.** Each call begins with exactly the
  same text as the last one, so the provider can reuse it. A step's details show how
  much was "read before".
- **Long output is cut.** A model sees the start and the end of it, and is told that
  something is missing.
- **A long history is shortened.** At 200 KB of steps, the older ones become notes and
  the newest third stays as it is. A note that names a number, path or word that is not
  in the steps is thrown away.
- **Helpers start clean.** A helper gets its own brief, not the conversation. What comes
  back is its report and its files, not everything it read.
- **Work that moves to a stronger model takes a report along**, so it does not start blind.
- **Every step is saved before the next begins.** After a crash or a restart a task goes
  on where it was. A command that may already have run is not run again without asking.

## What you can change

Under **Models**, "Its own work", each job has:

- **on or off**, for the jobs a task can go on without,
- **its own models and their order**,
- **its own daily limit** in dollars,
- for the long task summary, **how long a history may get** before it is shortened.

Until you change something, a job uses the models in the table. **Costs** lists each
job on a line of its own, so you can see what the small work costs.
