# Backup and upgrade

## What is where

Everything is in the data folder, `~/.zmora` unless you chose another:

| | |
|---|---|
| `zmora.db` | The record: every step of every task, in order. Everything else is made from it |
| `config.json` | People, providers, tiers, budgets, rules |
| `keys.json` | API keys and Discord addresses |
| `web-token` | The token that opened setup |
| `session-key`, `sessions.json` | What signs browser sessions, and which were signed out. Never in a backup |
| `artifacts/`, `archive/` | Long outputs, and the steps of tasks that ended long ago |
| `given/` | Files that were [attached](files.md). Not in a backup |
| `skills/` | Skill files, unless another skills folder was chosen |
| `memory.db` | The search index of memory; made again from the record if it is missing |
| `hand/` | The record of the part that runs commands: which calls it has seen |

The work folder, `~/zmora-work` unless you chose another, is yours. It is not part
of a backup.

## Backups

A backup is made once a day by itself — checked every ten minutes, so a
machine that was off at night is backed up within minutes of the next start
instead of missing the day — and the newest 7 are kept. They go beside the data folder, in `~/.zmora-backups`. An
owner can change how many are kept, and where, on the Health page; 0 makes none.
A backup holds your keys and tokens, so no command of a task may be able to read
the folder: not in the work folder, the system folders such as `/opt`, or a path
given with `--show` or `--credentials`. Such a folder is refused, with the reason,
and so is a backup with `--to` there. Every backup checks this again before it is
written; if the part that runs commands has never answered, none is made. `zmora up`
also has the part that runs commands prove at start that it cannot see the folder.

To make one now:

    zmora backup [--to FILE]

It works while everything runs. A backup holds the record, the settings, the keys,
the web token, long outputs, the archive and the skills folder. Before it is kept,
its copy of the record is read back and checked.

After a restore everybody signs in again. If the settings in a backup start a
program, such as one for notices, the restore stops and names it; add `--trust` if
it is yours.

A backup leaves out the hand's record on purpose. Only the one in use knows which
commands have run since.

## Restore

Stop everything first: the service, or `zmora up`. Then:

    zmora restore FILE

The backup is read and checked before anything moves. What was there is moved
aside to `~/.zmora.before-restore-TIME`, never deleted. The hand's record is taken
over from it, so that no command runs twice.

## Old records

Steps of tasks that ended 30 days ago or more are moved to the archive once a day,
and the task is summed up in the record. An owner can change the days on the
Health page. `zmora tidy [--days N]` does it now.

`zmora rebuild` makes the views of the record again and says whether they were
right. The daemon has to be stopped.

## Upgrade with the installer

If the [install command](../../README.md) set Zmora up, `zmora-ctl` (as root) does
updates:

| | |
|---|---|
| `zmora-ctl update check` | whether a newer release is on your channel, and its changes (exit 10 when there is one) |
| `zmora-ctl update download` | fetch and check it; nothing is installed |
| `zmora-ctl update` | check, back up, install, and go back by itself if the new version does not answer |
| `zmora-ctl channel stable\|dev` | stable releases only, or test releases too |
| `zmora-ctl auto on\|off` | update by itself once a day, between 4 and 6 in the morning. Off unless you turn it on |
| `zmora-ctl changelog` | the changes of the installed release |
| `zmora-ctl rollback` | the program from before the last update; `--data` also its data |
| `zmora-ctl status` | program, service, address, backups, channel, last update |

A release is installed only when its checksums carry a signature from a key this
copy already trusts, and every file matches them. A release that is changed,
unsigned, or signed by another key is refused before anything is touched, and so is
an older version than the one installed (`--allow-older` to go back on purpose).
The options given at the first install, such as the port or the mount, are kept.

## Upgrade by hand

1. Build or download the new program. `zmora version` says which one it is.
2. Stop the old one: `systemctl --user stop zmora`, or Ctrl-C on `zmora up`.
3. Put the new program where the old one was, and start it again.

The first time another version starts on your data, it makes a backup before it
changes anything and says where it is. If that fails, it does not start; the message
says why. These backups are named `...-before-upgrade.tgz` and are not cleared away.

`zmora up` stops its hand when it stops. A hand left over from a crash is taken
over at the next start, but a hand of an older version is refused: stop that
process, and start again.

The service starts the program by its full path. If you move the program,
run `zmora service install` again from its new place.

To go back, stop it, and run `zmora restore FILE` with the old program and that
backup. An old version that finds settings or records it does not know says so and
stops. It never skips them.

## Release builds

[Releasing](../RELEASING.md) says what a release holds and how it is made and
checked. Check a download by hand with:

    sha256sum -c SHA256SUMS --ignore-missing

## Checking a backup before you need it

A backup nobody has restored is a hope. From the source, with any recent
program:

    scripts/scratch-gate.sh restore FILE

It restores the backup into a throwaway folder, reads the whole record
back, and deletes the folder. Nothing live is touched. The same command
with `replay` and a newer program checks that version against a copy of
your real record before you update. The Health page's Backups section
also spells out the restore steps where the backups are.
