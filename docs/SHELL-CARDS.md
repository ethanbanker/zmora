# Shell cards: the decision

Status: **refined Dec 30, 2026.** The Dec 29 decision (approval follows the
tool, never the command) made trusted shell entirely card-free. The owner
then corrected the other end of it, from real use:

> not every rm command is bad. rm in the workspace who cares rm * is a no no
> though. maybe we just need to refine that more. i was definitely getting
> prompted for any rm.

Both ends now hold: ordinary shell runs card-free, and the broad or
destructive shapes get a card that says why. This is still not zero-trust
software — the owner's work is trusted, the card is for the shapes a person
would want to see first, and approve-all or YOLO waives it.

## Why ordinary rm prompted before

There was never an rm rule. Shell is class `work`, and `work` was in the
ask list, so in a task that was not trusted — a plain agent seat, a
sandboxed task — **every** shell command got a card, whatever it did: the
live log shows 48 `shell`/`work` cards on Dec 29, for `grep`, `date` and
`true` as much as anything with `rm` in it. The owner answered one with an
always-allow for shell. Trusted tasks and in-jail shell later stopped
carding ordinary commands, which swung to the opposite extreme: `rm *`
also ran card-free. This refinement is the middle: classify the shape.

## The rule

`ShellCardReason` in `internal/core` reads a `shell` or `network_shell`
command the way a person skimming it would — quoted text is not a command
(`echo "rm *"` is ordinary), a command substitution is (`echo $(rm *)`
cards), a heredoc fed to `cat` is data and one fed to `sh` is a script,
`cd` and plain variable assignments are followed (`d=$(mktemp -d)` then
`rm -rf "$d"` is a scratch folder). It is a card classifier, not a
sandbox: it does not prove what a program will do.

### Card-free, trusted or in the jail

- Deleting specific files: `rm old.txt`, `rm -f build/out.o`
- A scoped recursive delete in the workspace: `rm -rf build/`,
  `rm -rf ./node_modules`, `rm -rf src/generated`, `rm -rf build/*`
- A scoped pattern: `rm *.log` — the pattern names what goes
- `git clean` scoped to a folder: `git clean -fdx build/`; a dry run
- A scratch folder: `rm -rf /tmp/mybuild`, `rm /tmp/x.txt`
- Reading and ordinary sending: `curl https://…`, `curl -o file …`,
  posting plain data, `git push` (force-with-lease included)
- `chmod +x script.sh`, `chmod -R u+w build`, `kill <pid>`,
  `dd … of=disk.img`, `find build -name '*.o' -delete`

### A card, with the reason on it

- Everything at once: `rm *`, `rm -rf *`, `rm ./*` — a bare wildcard, as
  against a scoped pattern like `*.log`
- A root itself: `rm -rf .`, `..`, `~`, `/`, `/*`, `$HOME`
- A recursive delete outside the workspace: `rm -rf ../other`,
  `rm -rf ~/old`, `rm -rf /home/someone/project`, one of an unknown
  variable (`rm -rf "$SOMEWHERE"`), or after `cd` out of the workspace
- `git clean` with no folder named, or of `.`
- Wiping a device: `mkfs…`, `wipefs`, `dd … of=/dev/sda`, writing to a
  device or a system file (`echo x > /etc/passwd`)
- `chmod`/`chown -R` on system paths, home, or the workspace root
- `killall`, `shutdown`, `reboot`, `poweroff`, `systemctl poweroff`
- Destroying credentials or shell history: `rm ~/.ssh/id_ed25519`,
  `rm -rf ~/.ssh`, `rm ~/.bash_history`, `history -c`
- Piping a download into a shell: `curl … | sh`, `wget -qO- … | bash`,
  `bash -c "$(curl …)"`
- Sending a file's contents out: `curl -d @notes.txt …`,
  `curl -F file=@x …`, `curl -T backup.tgz …`, `cat x | nc host port`,
  `scp x someone@host:/tmp/`, an rsync to another machine
- A detectable spend-shaped call: a mutating request to a payment host
  (`api.stripe.com`, PayPal, Square, …) or a charge/payment/checkout path
- Scraping pictures or pages with shell (Dec 30, after a local model ran a
  command to scrape an image): downloading a picture file or an
  image-search page with `curl`/`wget`, mirroring a site (`wget -r`/`-m`),
  or piping a fetch into `grep`/`sed`/`awk` extraction of `href`/`src`/`<img`.
  `image_search` shows pictures in chat and `web_get` reads pages; approving
  the card is still how a file the person asked to keep gets downloaded.
  A plain API `curl` stays ordinary
- The same shapes spelled other ways: `find / -delete`,
  `find . -type f -delete`, `ls | xargs rm`, `sudo rm …` (root is
  `root_command`, which cards), a fork bomb

The card and the timeline both carry the classification reason in plain
words ("Asked because deleting `*` takes everything in the folder, not
specific files (a scoped pattern like `*.log` is fine)").

## Who it applies to

- **Trusted tasks** (an owner's, its helpers and schedules, an owner's
  full-access seat, unless sandboxed was asked for): ordinary `shell` and
  `network_shell` card-free on the host with the network and real
  filesystem; a broad shape cards. `web_get`/`browse` including a made-up
  address, and `host_upkeep`, stay card-free.
- **Everybody else** (a non-owner, a plain agent seat, a sandboxed task):
  jailed as before. Ordinary `shell` in the jail needs no card; a broad
  shape cards there too; `network_shell` still cards for leaving the jail
  at all, broad or not.
- **Approve-all and YOLO waive the shell card — except in a small
  helper.** Dec 30, 2026 (local-model guardrails): neither mode lifts
  the root or broad-shell card for a child task on the local or light
  tier, where the refusal-removed local model works. The owner turning
  a mode on is a conscious choice for their own chat and orchestrator
  work, not a standing yes to whatever shape a small helper — possibly
  talked into it by a page it read — asks for; those two cards ask a
  person every time in that scope, and the card says so. Everything
  else the modes covered there, they still cover. An always-allow
  cannot cover the broad shape in any scope: a standing "always allow
  shell" from when every command carded does not wave `rm *` through,
  for a helper or anyone.
- **Dedicated tools and root are unchanged.** A pay, wipe/delete or send
  tool, `browse_act`, any other external-write tool, an unknown class, an
  unknown host tool, and `root_command` card every time (approve-all lifts
  root and YOLO waives all of these — in owner chat/orchestrator scope;
  in a local/light helper the root card stands whatever the mode).
  Signing in to Cloudflare still asks.

Every command is written in the record before it runs, exact text and all,
and shows on the task timeline, so card-free never means invisible.
Revoking full access or ownership mid-task still stops the next call that
only ran card-free because the task was trusted.

## Where it is enforced

`ShellCardReason` and `CallNeedsApproval` in `internal/core`, the reason
stamped on the approval in `internal/daemon` (`Approval.Why`) and shown on
the card, the human timeline and the programmatic timeline.
Regression-tested in `internal/core/shellrisk_test.go` (the ordinary and
broad tables) and `internal/core/trusted_test.go` (trusted/jailed
classification, approve-all/YOLO waiving, no always-allow for a broad
shape, dedicated tools and root unchanged) and
`internal/core/sensitive_test.go` / `internal/daemon/approveall_sensitive_test.go`
(the small-helper mode scope).
