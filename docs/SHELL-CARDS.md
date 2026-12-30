# Shell cards: what bypasses an approval card today

Status: **report only, pending Ethan's sign-off. Nothing here changes
behaviour.** Written 2026-12-29 against v0.2.14 (`CallNeedsApproval` in
`internal/core/tools.go`, `ModeSays` in `internal/core/mode.go`).

## The rule as built

Approval is decided by the **tool and its class, never by what a shell
command string does**. Zmora does not parse a command to see whether it
spends, deletes or sends. So the same action gets a card through a
dedicated tool and no card through trusted shell.

## Trusted tasks: no card, whatever the command does

A trusted task is an owner's task, its helpers, its scheduled tasks, or
a task from an owner's full-access seat, unless it asked to be
sandboxed. In one, these run with **no approval card**:

- `shell` (class work) and `network_shell` (class external-write,
  explicitly exempted because trusted shell already has the network).
  The command runs on the host as the service user, with the host
  network (internet, LAN, loopback), the real filesystem, home and
  environment, starting in the workspace. Zmora's private files (data
  folder, keys, backups), the hand's state, the host helper's socket
  and other people's folders stay masked; everything else the service
  user can read or write is reachable. Concretely, with no card:
  - **Spend:** `curl` a payment/checkout API, buy through a CLI, call
    a metered API with a key the service user can read, start a paid
    cloud resource.
  - **Delete:** `rm -rf` anything the service user owns outside the
    masked paths, truncate or overwrite files, drop a local database,
    `git push --force`, delete remote branches/tags.
  - **Send:** `curl -X POST` to any webhook/API, send mail or a
    message through a CLI, `git push`, `ssh`/`scp`/`rsync` to another
    machine, upload files anywhere.
  - Also card-free: installing packages as the service user, editing
    configs, `systemctl --user` changes, killing processes.
- `web_get` / `browse` (external-read), including an address the model
  made up: no made-up-address card when trusted. A GET can still carry
  data out in the URL and can trigger actions on sites that act on GET.
- `host_upkeep` (update check/apply, restart, rollback, install
  tools) and `host_web` steps other than `cloudflare_sign_in`.

Every such call is still written in the record/timeline before it runs,
and revoking full access or ownership mid-task stops the next
card-free network-shell/upkeep call (v0.2.14). There is no
pre-approval, only the record.

## What still gets a card, even trusted

- Dedicated tools in the spend, destructive or external-write classes
  other than the exemptions above: a pay tool, a wipe/delete tool, an
  account send tool, `browse_act`. Asked every time; an always-allow
  cannot cover them, and approve-all does not lift them.
- `root_command`: asked every time, unless approve-all or YOLO is on.
- `host_web` `cloudflare_sign_in`: the person's own sign-in step.
- Any tool whose class is unknown: fails closed, gets a card.
- YOLO (owner only, 12 hours at most) waives all of these too.

## Sandboxed tasks

Ordinary `shell` needs no card inside the jail (workspace/scope only,
no network, empty home): deleting inside the scope is card-free there
too, by design. What escapes the jail still asks: `network_shell` and
other external-write, a made-up web address, spending and deleting
tools.

## The decision this leaves open

Whether trusted shell should stay card-free for spend/delete/send
shaped commands (the current "owner's work is trusted, not zero-trust"
stance), or whether some command shapes should card despite the tool
class. No change is made until Ethan signs off either way.
