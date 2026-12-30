# Your accounts elsewhere

A task can use GitHub, GitLab, Todoist, Notion, Home Assistant or anything else that takes
a key, without ever seeing that key.

## Connect one

1. Open **Settings, Accounts** and pick the service.
2. Follow the link to the page where that service makes keys. Give the key as little as it
   needs: only some repositories, and only reading if nothing should change.
3. Paste the key there. It is tried once before it is saved, and never shown again.
4. Tick **It may ask to change things there** only if you want that.

If your page can be reached from the internet and you are not an owner, you show your passkey first. An owner who is already signed in is not asked again.

Never paste a key in a chat. A chat is stored, and models read it. If Zmora sees a key of a
well-known kind in what you write, it refuses the message and keeps nothing of it. It does
not know every kind.

## What a task can do with it

| | Needs a yes | Which tasks |
|---|---|---|
| Read | No | A chat or task where **Use your accounts** is ticked, or a brief with the `accounts` capability |
| Change, add or delete something | Yes, each time. You see where it goes and all that is sent | The same, if it may also send things out |

Your accounts are yours alone: tasks of other people here do not see them, and neither do
agents from outside. They work on the first machine only.

A task that may use accounts, and whatever it hands on, always asks before it opens a web
address nobody gave it. That holds also if you switched that rule off, because such an
address could carry out what was read.

## Take one away

**Remove** deletes the key here at once; it needs no passkey. A change that still waits for
its yes then does nothing. Backups made before still hold the key, so delete it at the
service too.

## What this does not protect against

- **What was read is seen by the model's provider**, like everything a task reads.
- **What was read can end up in a file, a note or memory**, and other tasks may read those.
- **Text in an account can try to give orders**, such as an issue written by a stranger. It
  cannot widen what the task may do.
- **A service that changes things on a GET** would do so without a yes. Those listed here
  do not. Check that before you connect something else.
- **An answer that repeats the key** has it blanked out, also in the usual encodings. A
  service that scrambled it in another way would get past that.
- **The keys are in a file that only the account Zmora runs under can read.** They are not
  encrypted, so whoever is that user or root on the machine can read them.
