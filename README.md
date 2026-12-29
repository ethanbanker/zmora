# Zmora

Zmora runs AI agents on your own Linux machine. You give it a task; it picks a
model for it, runs the commands in a sandbox, checks the result, and asks you
before anything is sent out or paid for. One program, one SQLite file.

It works with a model server on your own machine or network, with API keys that
have a daily spending limit, and with a Claude subscription. It starts with none
of them; you add what you have in the browser.

On a fresh Debian or Ubuntu machine, or a Proxmox container, as root:

    bash -c "$(curl -fsSL https://github.com/ethanbanker/zmora/releases/latest/download/install.sh)"

To check the installer's signature against the release key before it runs (the same
key every later update is checked with), use this instead; it stops on any mismatch:

    bash -c 'set -e; u=https://github.com/ethanbanker/zmora/releases/latest/download; d=$(mktemp -d); trap "rm -rf $d" EXIT; cd $d; for f in install.sh SHA256SUMS SHA256SUMS.sig; do curl -fsSL -o $f $u/$f; done; printf "%s\n" "-----BEGIN PUBLIC KEY-----" MCowBQYDK2VwAyEAFUuc/pNesNTGRzdoTut9aMscM3hCwKEHa4gVbnSgfyw= "-----END PUBLIC KEY-----" > key.pem; base64 -d SHA256SUMS.sig > sig; openssl pkeyutl -verify -pubin -inkey key.pem -rawin -in SHA256SUMS -sigfile sig; grep "  install.sh$" SHA256SUMS | sha256sum -c; bash install.sh'

On a Proxmox VE host, one command makes the container too (community-scripts
style; `--advanced` asks, `--dry-run` only prints the plan):

    bash -c "$(curl -fsSL https://github.com/ethanbanker/zmora/releases/latest/download/proxmox-install.sh)"

It creates an unprivileged Debian container (4 cores, 6 GB, 20 GB), mounts
`/srv/zmora` from the host at `/mnt/zmora` so notes and backups outlive the
container, installs the signed release inside, sets a nightly `vzdump`, and
prints the setup link. The same script does `update`, `rollback`, `backup`
and `uninstall` for a container id.

Add `ZMORA_CHANNEL=dev ` in front of either command for test releases.

It sets up the program, a service that comes back after a reboot, daily backups and
memory, then prints the address and a one-use setup link. Running it again is safe.
Updates are signed and checked before anything changes: `zmora-ctl update check`,
`zmora-ctl update`, `zmora-ctl rollback`; automatic once a day with `zmora-ctl auto on`.
[Backup and upgrade](docs/guide/backup-and-upgrade.md) has the details.

From the source instead:

    make build
    ./bin/zmora up

Open the address it prints and sign in with the short code it shows.
Setup leads you through the rest. The machine needs Linux 5.12 or newer, with
unprivileged user namespaces allowed; [Getting started](docs/guide/getting-started.md)
says how to check.

Programs and agents can start, follow and stop tasks there too, with a key a
person makes on the People page. See [For programs](docs/guide/api.md).

`zmora doctor` checks the machine and says how to fix each problem. The first time
a new version starts on your data, it makes a backup and says where.

## What a command may do

| | |
|---|---|
| Write | the task's own folders and its own `/tmp`; anything else is undone and recorded. Tools and MCP servers you add yourself run with your rights, not in this box |
| Read | the work folder and the system; not your home folder, keys or other processes |
| Network | none, unless you said yes to that command |
| Use | limited processes, memory, file size and `/tmp`; see `--max-*` of `zmora up` |
| Git | cannot leave a hook or setting that would run when you use git there later; [what this does not cover](docs/guide/safety.md) |

Sending something out and spending always need a yes for that exact action. Files
a task may change, it may also delete. A setting that says otherwise is refused. This stops accidents and
invented side effects; it is not a defence against someone with a kernel exploit.
[Safety](docs/guide/safety.md) has the details.

## More

- [The guide](docs/guide/index.md): providers, tasks, your own tools, skills,
  memory, several people, backup, troubleshooting.
- [Examples](examples/): briefs, a tools file, a schedule and a skill, all
  checked by a test.
- [Contributing](CONTRIBUTING.md), [security](SECURITY.md),
  [changes](CHANGELOG.md).

## Licence

[Apache License 2.0](LICENSE). You may use, change and pass on Zmora, also in
something you sell, if you keep the licence and the [notice](NOTICE). What is linked
in has its own licences, all in [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES).
