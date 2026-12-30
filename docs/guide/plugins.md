# Plugins

A plugin is code your agent builds for itself: one Python 3 file, standard
library only, that gives later tasks new tools. When the agent finds itself
building the same tool twice, `plugin_write` keeps it as a plugin instead.

## How one is made

The agent writes a manifest (name, description, tools with their classes,
permissions) and the code. The protocol is the whole format: the code runs
jailed as `python3 plugin.py TOOL`, takes JSON input on stdin, prints its
result, and exits non-zero on error.

Before anything is installed, one tool is run in the sandbox as a test, and
the evidence (input, output, exit code) is kept with the plugin. A failing
test installs nothing.

## When you are asked

Pure local compute — read or work tools, no permissions — from a trusted
owner's task installs by itself, recorded in the record. Anything that
needs the network, sends, spends or can destroy gets a card in the chat
first, showing the permissions, the tools and the test evidence. Permissions
are exactly `network`, `send` and `spend`, and they must match the tool
classes exactly; an unused or undeclared permission is refused.

After install, per-call approvals still apply by tool class: a send or spend
tool asks every time, whatever the install card said.

## How they run

Always jailed, trusted task or not: the code was written by an agent and is
reused by other tasks, so the jail is the boundary. The network is on only
with the approved permission, and credential paths are never shown. Only
work-class tools may write in the workspace scope; other writes are thrown
away. Plugins live on this machine only and are never sent to another hand.

## Seeing and revoking them

Under **Accounts**, "Plugins your agent built" lists every version: on or
off, permissions, tools, who installed it and when, whether a card was
asked, and the test evidence. Switching one off revokes it at once — calls
re-check at call time and refuse. Removing deletes every version. Writing
the same name again makes a new version and switches it on; switching an
older version back on is the rollback. The code is kept with your settings
and shown there, so no secrets belong in it: a plugin that needs a key
should be a [connector](connectors.md) instead.

Zmora ships with no plugins. Yours are yours. When an agent looks and
finds none, it is shown starter ideas — a CSV summariser, a unit
converter, text statistics, a JSON field picker — as things it can build
with `plugin_write` when the same small job keeps coming back. They are
ideas, not code that ships.
