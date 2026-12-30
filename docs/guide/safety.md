# Safety

The limits below are held by code: by the kernel's namespaces, by checks before a
call is made, and by a record that is written before anything happens. None of
them depends on a model doing as it is told, and none can be turned off by a
brief, a skill or a setting.

## What a command can reach

This is not zero-trust software. An owner's own work is trusted: an owner's
tasks, their helpers and scheduled tasks, and tasks started by an owner's
full-access agent seat run on the machine itself as the service user, with
the host network (internet, LAN and loopback), the real filesystem, home and
environment, starting in the workspace. Writes are real and immediate; there
is no copy, scope or merge. Two carve-outs stay masked even then: Zmora's
private files (the data folder, keys and backups), the hand's own state and
the host helper's socket, and other people's folders. Masking hides those
paths; it is not a jail, and a trusted command can read the rest of what the
service user can read, including inspecting Zmora's own processes.

The sandbox is for everybody else and for untrusted code: non-owner people,
plain agent seats, and any task that asks to be sandboxed (the chat toggle,
or `sandboxed` in a brief). A helper may ask for the sandbox; a sandboxed
task's helpers stay sandboxed. A hand on another machine honours trusted
execution only when configured with `--trusted yes`; otherwise the call runs
sandboxed there and says so.

A sandboxed command that a model writes runs through `shell` in a sandbox of
its own.

| | Inside the sandbox |
|---|---|
| Reads | The system folders `/usr`, `/bin`, `/sbin`, `/lib`, `/lib32`, `/lib64`, `/etc` and `/opt`, read-only; the work folder; paths you add with `--show` |
| Writes | What the task's `scope` names, and a `/tmp` of its own. Other changes to the work folder go to a layer that is thrown away, and are listed with the result |
| Home | An empty folder of its own. Your real home folder is not there |
| Network | None. Attempts to connect are counted and reported |
| Processes | Its own only. It cannot see or signal others |
| Powers | None: no root, no new privileges |
| Use | 1024 processes, 4 GB of memory for each process, 4 GB for each file, 4 GB of `/tmp` for a task. `zmora up` and `zmora hand` take `--max-processes`, `--max-memory-mb`, `--max-file-mb` and `--max-tmp-mb`. There is no limit on all processes together |
| Time | 30 minutes at most, less if the command asks for less |

When a command ends, everything it started ends with it. When the part that runs
commands starts, it tests that a command cannot write to `/usr` and cannot read
the part's own files. If that does not hold, it does not start.

`--show PATHS` adds folders commands may read. `--credentials PATHS` adds folders
that only an approved network command may read, such as the folder with your SSH
key for `git push`.

Writes into the scope are checked against the real path, so a link planted in the
work folder cannot widen it.

### Files that an approved command names

For `sh deploy.sh`, what counts is in the file. So when a command with network access
names files in the work folder, you see them with the question. If one of them is
different when the command is about to run, nothing is run and the task has to ask
again. Files that only another file names, and what is inside a folder it names, are
not checked. Read the script when it calls others.

### Git repositories in the work folder

You may run git there yourself later, outside the sandbox, so a task cannot leave
anything that git would run:

- In a repository that is there already, `.git/hooks` and `.git/config` are read-only.
  Add, commit, branch and merge work as usual.
- In a repository a task makes, hooks are turned off and settings that could run a
  program are moved to `.git/config.held` for you to look at.

Folders such as `node_modules` are not searched, nor is anything past 20,000 folders
or 12 levels deep. A command says so when it reached that. Bare repositories are not
covered.

## What always needs a yes

| Class | Examples | Needs a yes |
|---|---|---|
| read | your own read tools | never |
| work | `shell`, your own work tools | only a broad or destructive shell shape (`rm *`, a recursive delete outside the workspace, `curl … \| sh`); ordinary commands, deleting specific files included, never |
| external-read | `web_get`, `browse` | if an owner says so on the Rules page; an address the task was not given, unless an owner says otherwise |
| external-write | `network_shell`, `browse_act`, your own tools that send things | **always**, except trusted `network_shell` (trusted shell already has the network) and trusted host-web steps other than the Cloudflare sign-in |
| destructive | your own tools that delete | **always** |
| spend | your own tools that pay | **always** |
| host | looking after this machine, `root_command` | upkeep never for trusted work; `root_command` **always**, unless approve-all or YOLO is on |

A settings file that says otherwise for the last three is refused at start. A
class the program does not know needs a yes too, and so does any host-class
tool other than Zmora's own upkeep.

Shell is risk-tiered (docs/SHELL-CARDS.md): not every rm is bad, so deleting
specific files in the workspace, `rm -rf build/` and `rm *.log` run card-free,
while `rm *`, a recursive delete outside the workspace, piping a download into
a shell, sending a file's contents out and a spend-shaped call get a card that
says why. Approve-all and YOLO waive that card; an always-allow cannot cover
it. A dedicated pay, delete or send tool still asks every time. Every command
is written in the record, exact text and all, before it runs, and shows on the
task timeline. YOLO waives even the dedicated-tool and root cards while it
is on. Everybody else — a non-owner, a plain agent seat, a task that asked
to be sandboxed — stays in the jail, where ordinary shell needs no card, a
broad shape does, and what escapes the jail still asks.

What you approve is exactly what runs. You see the command and every input, with
hidden and direction-changing characters shown as codes such as `‹U+202E›`. You
can change a text before you approve it. The approval covers a hash of the tool,
its class, its command and its input. Anything with another hash cannot start, and
the part that runs commands works out the hash again for itself.

An approval stays open for 12 hours, or 30 minutes for a helper whose parent
waits. Then nothing is run, and the task stops and waits for you.

For a sandboxed task, `web_get` fetches only from the public internet.
Addresses on this machine, the local network, Tailscale and the like are
refused, also when a name points there. The [browser](browser.md) of a task
keeps to the same rule, for everything a page loads. A trusted task may also
fetch this machine and the local network, and its browser may open them; a
browser is remade when a task's trust changes, so a sandboxed task never
inherits a trusted browser's reach.

### Web addresses a task made up

Whatever is written in an address reaches the site it points to, so a task could
hide words from the work folder in one it makes up. Unless an owner chose
otherwise on the Rules page, `web_get` and `browse` open without a yes only an address that
is word for word:

- in the brief, when a person or their program wrote it. A brief another task
  handed out was written by a model: there only the addresses count that the other
  task was given itself. What a follow-up says of the task before does not count;
- in a page `web_get` fetched earlier in the same task, as far as the record of the
  task keeps it: of a long page, its start and end, 4 KB in all;
- or one a person already said yes to in that task.

For any other, you see the exact address and say yes or no. Trusted work has
no made-up-address card. A person's own rules can only ask more for
sandboxed work. This is decided from the record of the task, so it comes out
the same when the record is read again; tasks from before this change go on as
they started.

`web_get` follows redirects, up to ten, and each one only to the public internet.
Where a redirect leads is chosen by the site, not by the task, so it carries
nothing the task made up.

## Spending

Nothing that charges by use runs without a price for the model and a daily
budget. Before each call, the most it can cost is set aside, and the call is not
made if that does not fit. See [Providers](providers.md).

## A command never runs twice by itself

Every call is written down before it starts, and the part that runs commands keeps
its own record on disk. After a crash, a call it has never seen is started; one it
saw is collected or reattached. If nobody can tell whether it ran, the task stops
and asks you. `zmora recovery` shows what the last start found.

## Emergency stop

    zmora stop [--reason TEXT]

Or **Stop everything now** in the browser. Running commands are ended, and nothing starts
until `zmora resume`, or an owner resumes it in the browser. The stop holds across
restarts. Anyone who can sign in may stop everything.

## The web page and the command line

- The web page answers only to this machine, the local network and Tailscale
  addresses. Everybody signs in with a token of their own. Buttons only work from
  the page itself, not from another site.
- On a network address it answers over both `http` and `https`. Over `http`, others on
  the network could read along, your token included, so on a network you share use
  `https`: trust the certificate Zmora makes ([how](phone.md)) or give your own with
  `--cert FILE --key FILE`.
- The certificate authority it makes can vouch only for private addresses and this
  page's own names. Its key stays in the data folder. Whoever gets that key could
  pretend to be this page to a phone that trusts it, and nothing beyond that.
- A sign-in code is eight letters, works for 15 minutes and three times, and ends when
  Zmora restarts. The limit on wrong tokens holds for codes too.
- It answers only to names an owner added under Rules, so no web site can reach it
  through your browser. After ten wrong tokens in a minute, that address has to wait.
- The command line talks to the daemon through a socket in the data folder that
  only your user can open. Whoever can act as your user on this machine can do
  everything, without a token.

## What this does not protect against

- **Someone with a kernel exploit.** The sandbox stops accidents and invented side
  effects. It is not a wall against an attacker in the kernel.
- **What is readable in the system folders.** A command can read everything your
  user can read in `/etc`, `/opt` and the other system folders, and the whole work
  folder. Keep secrets out of them.
- **What a model sees, its provider sees.** Files a task reads go to the provider
  that runs it. Use a local server for what must stay at home.
- **Files a task may change, it may also delete.** Deleting inside the scope is not
  asked about. Name a small scope, use a copy, or keep the folder in git.
- **A browser a person signed in with** has its own list of limits, in
  [The browser of a task](browser.md).
- **Your accounts elsewhere** have their own list of limits, in
  [Your accounts elsewhere](accounts.md).
- **Reading the web.** `web_get` may fetch a public address it was given without
  asking, unless an owner put all of it behind a yes. Which link of a page it
  follows is still its choice, and the site sees that choice. Turn on the yes for
  every page, or leave `web-read` out of briefs, where that matters.
- **Pages a task reads may try to give it orders.** Such text cannot widen a
  task's rights, but it can steer what the task does within them.
- **Files you attach may try the same.** What holds against it whatever a model believes
  is in [Files you attach](files.md).
- **An approved network command can do whatever it says.** It has the network and
  the paths given with `--credentials`. Read it before you say yes.
- **Your own tools run as they are**, outside the sandbox, with your user's rights.
  See [Your own tools](tools.md).
- **Persona and skills are words.** They can steer a model. They cannot grant a
  right, and the program does not let them.
