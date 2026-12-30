# Troubleshooting

Start with `zmora doctor`. It checks the machine and the data folder, says how to
fix each problem, and changes nothing. It works while Zmora runs.

The messages below are the program's own words.

## It does not start

**the sandbox does not work on this machine, so this hand will not start**

Ordinary users cannot make user namespaces here, or the kernel is too old. See
[what the machine needs](getting-started.md#what-the-machine-needs). On Ubuntu:

    sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0

Inside a container, nesting has to be allowed.

**something else is on 127.0.0.1:7711**

Another program uses the port between the daemon and its hand. Start with another
one: `zmora up --hand 127.0.0.1:7712`. The same message comes when a hand of an
older version is still running after an upgrade: stop that process.

**the hand that is running already works in ...; stop it first**

A hand left over from an earlier start works in another work folder. Stop it, or
start with the same `--work`.

**another daemon is using ...** or **another hand is using ...**

It is running already, perhaps as the service: `systemctl --user status zmora`.

**data directory path is too long for a unix socket**

Choose a data folder with a shorter path.

**the skills folder (...) and the work folder (...) must be apart**

One is inside the other. Move one of them.

## The web page

**local network only**

The page answers only to this machine, the local network and Tailscale. Open it
from one of those.

**request from another site**

The browser sent the form from another address than the one it shows, as happens
behind some proxies. Open the page by the address `zmora up` printed.

**That is not a token anyone here uses.**

`zmora code` on the machine makes a short code that works for 15 minutes. For good:
before setup is finished, the token is the one in `~/.zmora/web-token`, and after that
each person has their own. A lost token: `zmora token NAME` on the machine makes a
new one.

## The command line

**daemon not reachable**

The daemon is not running, or it uses another data folder. Give the same
`--data DIR`, or set `ZMORA_DATA`.

**nobody is set up here yet** or **say whose it is with --profile**

Finish setup in the browser, or name the person: `--profile NAME`.

## Tasks

**brief refused: ...**

The brief has a mistake. Each field that is wrong is named, with why. See
[Tasks](tasks.md). A misspelt field is refused as an unknown field.

**nothing is set up for the orchestrator tier of NAME**

That person's tier has no model. Choose one under Providers.

**... is being written by t_...**

Another running task writes the same place. Wait for it, or give this one another
`output`.

A task that waits for a provider shows why on its page. Common reasons:

| It says | What to do |
|---|---|
| charges by use, and no daily budget is set | Set a daily budget under Providers |
| no price is set, so its cost cannot be limited | Give the model's prices in the tier's step |
| not tested yet | Press Test on the provider, or `zmora providers --check` |
| signed out | Sign in again with Claude Code, then `zmora providers --check` |
| not a subscription login | That folder is signed in with an API key; use a Claude.ai sign-in |
| signed in to a different account than it was set up for | Sign in with the account it was set up for, or add the other as a provider of its own |
| Claude Code is not installed on this machine | Install it, or name the program with `claude_bin` in `config.json` |
| busy, or not answering | The local server is in use elsewhere or down; work on the board waits for it |

**A command may or may not have run, please decide**

After a crash, nobody can tell whether a command ran. Look at what it would have
done, then answer on the task's page: `rerun` if it did not run or running it again
is safe, `ran` if it did. Or from the command line:

    zmora task resolve ID rerun
    zmora task resolve ID ran --note "it did run; the file is there"

**the emergency stop is on**

Nothing starts until `zmora resume`, or an owner resumes in the browser.

## Running as a service

**It stops when you sign out of this machine.**

Allow your user to keep services running: `loginctl enable-linger $USER`.

To see what it printed: `journalctl --user -u zmora`.

## Something else

`zmora events --task ID` shows every step of a task as it was recorded.
`zmora recovery` shows what the last start found after a crash.
