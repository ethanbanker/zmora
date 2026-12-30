# Shell cards: the decision

Status: **decided, Dec 29, 2026.** This follows the owner's established
direction that day: remove owner-scope guardrails, the trusted owner gets
full network, host and files, cards are only for spending, destructive
actions, sending out and other people's things, and YOLO lifts the limits.
Trusted shell bypassing the spend/delete/send cards is therefore not a hole
to patch; it is the decision. The owner can override it — say so and this
page and `CallNeedsApproval` change together — but until then nothing here
is pending.

## The rule

Approval is decided by the **tool and its class, never by what a shell
command string does**. Zmora does not parse a command to see whether it
spends, deletes or sends. The same action gets a card through a dedicated
tool and no card through trusted shell, by construction.

## Trusted tasks: no card, whatever the command does

A trusted task is an owner's task, its helpers, its scheduled tasks, or a
task from an owner's full-access seat, unless it asked to be sandboxed.
In one, these run with **no approval card**:

- `shell` and `network_shell`. The command runs on the host as the service
  user, with the host network (internet, LAN, loopback), the real
  filesystem, home and environment, starting in the workspace. Zmora's
  private files (data folder, keys, backups), the hand's state, the host
  helper's socket and other people's folders stay masked; everything else
  the service user can read or write is reachable. Concretely, with no
  card: spending through a CLI or payment API, `rm -rf` of anything the
  service user owns outside the masked paths, `git push --force`, sending
  mail or webhooks, `ssh`/`scp`/`rsync`, installing packages as the
  service user, editing configs, killing processes.
- `web_get` / `browse`, including an address the model made up.
- `host_upkeep` (update check/apply, restart, rollback, install tools)
  and `host_web` steps other than `cloudflare_sign_in`.

Every such call is written in the record before it runs, with the exact
command, and shows on the task timeline (the page and the programmatic
timeline both carry it), so card-free never means invisible. Revoking
full access or ownership mid-task stops the next card-free
network-shell/upkeep call. There is no pre-approval, only the record.

## What still gets a card, even trusted

- Dedicated tools in the spend, destructive or external-write classes
  other than the exemptions above: a pay tool, a wipe/delete tool, an
  account send tool, `browse_act`. Asked every time; an always-allow
  cannot cover them, and approve-all does not lift them.
- `root_command`: asked every time, unless approve-all or YOLO is on.
- `host_web` `cloudflare_sign_in`: the person's own sign-in step.
- Any tool whose class is unknown, and any host-class tool other than
  `host_upkeep`: fails closed, gets a card.
- YOLO (owner only, 12 hours at most) waives all of these too.

## Everybody else

A non-owner person's tasks, a plain agent seat's tasks, and any task that
asked to be sandboxed run in the jail: ordinary `shell` needs no card
inside it (workspace/scope only, no network, empty home), and what escapes
the jail still asks — `network_shell` and other external-write, a made-up
web address, spending and deleting tools, root.

## Where it is enforced

`CallNeedsApproval` and `ModeSays` in `internal/core`, regression-tested in
`internal/core/trusted_test.go` (spend/delete/send-shaped trusted shell
card-free; dedicated tools, root, unknown class and unknown host tool
carded; plain/sandboxed seats carded for what escapes the jail;
approve-all lifts root only, YOLO waives the rest).
