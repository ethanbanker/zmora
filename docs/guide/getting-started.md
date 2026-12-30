# Getting started

## What the machine needs

- **Linux**, on x86-64 or 64-bit ARM. Other systems are not supported.
- **Linux 5.12 or newer.** Every command runs in kernel namespaces of its own:
  user, mount, process, IPC and network. Its view of the work folder is an
  overlay mounted inside the user namespace. The program needs nothing else to do
  that: no bubblewrap, no Docker, no root.
- **Ordinary users must be allowed to make user namespaces.** Most distributions
  allow it. Ubuntu 23.10 and newer restrict it through AppArmor; to lift that:

      sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0

  To keep it after a restart, put `kernel.apparmor_restrict_unprivileged_userns=0`
  in a file in `/etc/sysctl.d/`. Inside a container (LXC, Docker), nesting has to
  be allowed by whoever runs the container.
- `/bin/sh`. Commands run with it, and use whatever programs the machine has.
- To build: **Go 1.27.5 or newer**. No C compiler is needed.

You can try whether user namespaces work with `unshare --user --map-root-user true`.
It prints nothing when they do. Once it is built, `zmora doctor` checks all of this
and gives the exact fix. The program checks for itself as well: the part
that runs commands tests its sandbox when it starts, and does not start if the
sandbox does not hold.

## Build

    make build

This makes `bin/zmora`. Without `make`:

    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/zmora ./cmd/zmora

## Start

    ./bin/zmora up

It prints where the web page is and a code to sign in with:

    zmora daemon: web UI on http://127.0.0.1:7780

      Open that address to set it up. Sign in with this code: ABCD-EFGH
      It works for 15 minutes; "zmora code" makes another.
      The token in /home/you/.zmora/web-token works too.

If it runs in the background, the code is not in the log; `zmora code` shows one.
Without typing a code: choose **Ask to sign in** on the page and allow the number it shows
with `zmora allow NUMBER`. [Signing in](sign-in.md) has the rest, also for a site on the
internet.

What `up` uses unless you say otherwise:

| | Default | Change it with |
|---|---|---|
| Data folder: record, settings, keys | `~/.zmora` | `--data DIR`, or `ZMORA_DATA` |
| Work folder: what tasks see and change | `~/zmora-work` | `--work DIR` |
| Web page | `127.0.0.1:7780`, this machine only | `--web ADDRESS:PORT` |
| Between the daemon and its hand | `127.0.0.1:7711` | `--hand ADDRESS:PORT` |

To open the web page to your other devices, give the machine's own address, such
as `--web 10.0.0.5:7780`. It answers only to the local network and to Tailscale
addresses, and refuses everyone else, until an owner opens it to the internet
([Signing in](sign-in.md)). The same
address answers over `http` and over `https`, the latter with a certificate Zmora
makes itself. Your browser warns about it until you trust that certificate; see
[On your phone](phone.md). To use one of your own, add `--cert FILE --key FILE`. To
open it by a name, such as `http://mybox:7780`, an owner first adds that name under Rules.

## Set it up

The first page leads you through it:

1. **Account.** Your name. You become the owner of this install, and the token you
   signed in with becomes yours.
2. **Provider.** Something that answers: a model server on your own hardware, an
   API key, or a Claude subscription. See [Providers](providers.md). The program
   tests it with a request that costs nothing.
3. **Models.** Which provider and model each tier uses. One tier is enough to
   start; the orchestrator tier is the one most tasks need.
4. **Budget.** Only if a provider charges by use: how many dollars a day you allow.
   Without a budget nothing that charges by use runs.

A fresh install has no providers, models or budget. Everything is set in the
browser and kept in `~/.zmora/config.json`, with keys apart in `~/.zmora/keys.json`.
Both are readable by your user only.

## The first task

On the board, write what should be done and press the button. The form fills in
the rest: it only reads, may look at the whole work folder, and you check the
result yourself. Three boxes give it more:

- **Change files** in the work folder. Its changes stay on a copy until it is done.
- **Read web pages**, public ones only.
- **Ask to send something out**, such as `git push`. You see each command first.

Under *Limits and checks*, **Lead** splits a big request up and hands the parts to
others. When a task has ended, **Ask for more** on its page goes on from there.

Or from the command line, with one of the examples:

    ./bin/zmora task create examples/briefs/question.json --wait

`--wait` waits until the task stops and prints how it ended. Without it the
command prints the task's id; `zmora task show ID` shows everything about it, and
`zmora watch ID` follows it as it runs.

When a task wants to do something that needs a yes, it waits. The board shows it,
and so does the command line:

    ./bin/zmora approvals
    ./bin/zmora approve ID HASH      # the first 8 characters of the hash are enough
    ./bin/zmora deny ID --reason "not now"

Every command and what it takes: `./bin/zmora` without arguments.

## Keep it running

    ./bin/zmora service install

This writes a systemd user service that runs `zmora up` and starts it again if it
fails. Options after `install` are passed on to `up`, such as
`zmora service install --work ~/projects`. It stops when you sign out, unless you allow your user
to keep services running: `loginctl enable-linger $USER`. `zmora service remove`
takes the service away; your data stays.

## How long it takes

Measured on 2026-12-27 with `accept/first_task.py`, which goes through the pages in a real
browser with a local model: 23 seconds to build with nothing compiled before, and 8 from
the start to the first finished task, with 7 clicks, 4 fields and about 600 words on the
pages. Go and its modules were on the machine already and the model was loaded. The time a
person needs to read and decide comes on top.
