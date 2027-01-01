# Providers

A provider is something that answers: a model server on your own hardware, an
account with an API key, or a Claude subscription. You add them under
**Providers**. Each is tested when you save it, with a request that costs
nothing; **Test** does it again, and so does `zmora providers --check`.
`zmora providers` lists how each one is doing.

Every provider has these settings:

| Setting | Default | |
|---|---|---|
| What to call it | the kind's name | To tell them apart |
| Tasks at the same time | 2 | More than the server or plan can take makes every task slower |
| Longest wait for one answer | 600 seconds | After that the next choice gets the work; up to 3600 |
| On or off | on | An off provider is never used |

## Kinds

| Kind | Costs | Who can add it |
|---|---|---|
| Local model server: llama.cpp, Ollama, LM Studio, vLLM and others | free | owners |
| Claude subscription, through Claude Code | your plan | owners set the sign-in folder |
| Anthropic API, OpenAI, OpenRouter, DeepSeek, Google Gemini, Mistral, Groq, xAI | by use | anyone |
| Any other API that speaks the OpenAI chat format | you say | owners |

Kinds that take an address are for owners only, because they reach into the network.

## A model server on your own hardware

Give its address; it usually ends in `/v1`. Ollama listens on port 11434, LM Studio
on 1234, llama.cpp on 8080, so for llama.cpp on the same machine that is
`http://127.0.0.1:8080/v1`. A key is optional.

Nothing it does is billed, so it needs no budget. Its temperature is 0.1 unless you
set another, from 0.1 to 0.2: small jobs from exact briefs only get more mistakes
from more, and at 0 a small model can repeat itself without end. A setting saved
before with less still works, and is refused the next time that order is saved.

For a server that is not always there:

- **Does it unload the model when idle?** If yes, it is never asked anything just
  to see whether it is there, because that would wake it.
- **Status address**, **Field to read there**, and the words that mean **in use
  elsewhere** or **asleep**: for a machine that is sometimes used for something
  else. The address has to answer with JSON; the field is named like
  `engine.mode`. While it is in use elsewhere, work on the board waits for it.

## An API key with a daily limit

Paste the key. It is kept in `~/.zmora/keys.json`, which only your user can read,
and it is never shown again.

Three things have to be there before anything that charges by use runs:

1. **A price** for each model you use, in dollars per million tokens, in and out.
   OpenRouter lists its prices and they are filled in for you. For the others you
   type them in the step of the tier. A step without a price is never used,
   because its cost could not be limited.
2. **A daily budget** for you: dollars a day across everything that charges by use.
   Setup asks for it; it is also on the Providers page.
3. Optionally **at most a day** for one tier, inside that budget.

Before every call, the most it can cost is set aside. If that does not fit in
what is left today, the next step of the tier is tried instead. `zmora costs` shows
tokens and list-price dollars by day, person and tier.

You are warned before the budget runs out, not only after: at four fifths
of the day's budget a notice says how much is used, once a day, and the
Costs and Health pages say "nearly used up" beside the meter. The Costs
page also adds the last 30 days up by person and by project, and both it
and the board's new-task form say what a task here usually costs — the
middle of the last month's finished tasks, helpers included — before you
start one. That is a guide from your own history, never a promise; the
daily budget is the hard limit, and only pay-per-use work is billed.

## A Claude subscription

This runs the `claude` program, Claude Code, under your own sign-in.

1. Install Claude Code on this machine and sign in with it, as yourself.
2. Under Providers, the owner sees the sign-ins found on this machine and adds one
   with a press. Or add a **Claude subscription** and give its **Claude Code
   settings folder**; empty means `~/.claude`.

How it is used:

- Zmora never reads the credentials. It runs `claude` with `CLAUDE_CONFIG_DIR` set
  to that folder, and first asks it who is signed in. Only a Claude.ai
  subscription sign-in is used, and only for the account it was set up with.
- Environment variables that start with `ANTHROPIC_` or `CLAUDE` are not passed on
  to `claude`: a key there would turn plan use into billed use.
- When Claude Code says the plan's limit is reached, the provider rests until the
  time it names, and the next step takes over. If a call would be billed as extra
  usage, it rests as well.
- A subscription is unshared by default. Its owner may explicitly share a team sign-in with people here, optionally with a daily list-price cap for each other person.
- Three days before a sign-in ends, its owner is told once. If Claude Code does not
  say when it ends, that is told once instead, and Health, Providers and
  `zmora doctor` say that the date is not known.
- Another `claude` program can be named with `claude_bin` in `config.json`.

Whether your plan allows this use is between you and Anthropic. Read their terms.

### A second Claude sign-in

Each sign-in needs a folder of its own. Make the second one by starting Claude Code
with another folder and signing in there with the other account:

    CLAUDE_CONFIG_DIR=$HOME/.claude-second claude

Then add it as a second Claude subscription with that folder, or from the list of
sign-ins found: folders in your home whose names start with `.claude` are looked
at. Two providers cannot use the same folder. Put both in a tier's order, and the
second takes over while the first rests.

## Tiers and the order of fallbacks

Each person chooses, for each tier, an order of steps: a provider, a model, and
optionally how hard it thinks (off, low, medium, high), how much it can take in,
the longest answer (at least 4096 tokens), a temperature, and prices.

| Tier | For |
|---|---|
| Orchestrator | Most of what you ask: decides, delegates to helpers and puts their work together |
| Helpers | Small, exact jobs in large numbers, mostly on your own hardware |
| Small | Many small questions that need a little judgement. Without one, the orchestrator takes them |
| Deep | Hard problems, used sparingly |

The tiers were renamed: what was `worker` is `orchestrator`, `local` is
`helpers` and `light` is `small`. The old names still work in briefs, on the
command line and in addresses, and a saved setup is renamed as it loads: the
old worker order becomes the orchestrator order.

A call goes to the first step that can be used now. A step is passed over while its
provider is off, signed out, resting after a plan limit or after failing again and
again, in use elsewhere, or over a budget, and while an account has not been tested
yet. One that will be back
within a minute is waited for instead. When the first step can be used again, it is
used again.

What happens when the work moves to a later step is set per tier:

| Choice | What happens |
|---|---|
| tell (default) | It goes on with the next step, records it and tells you. If that one charges by use, the notice says so |
| ask | The task waits until you allow it, on the task's page |
| stop | It does not move on. The task waits or stops, and you are told |

## The program's own work

Some work is done for the tasks rather than by them. Each kind can have models of
its own; until you choose some, it uses those of the tier it follows. Two are off
until you turn them on.

| Work | What it does | Without it |
|---|---|---|
| Memory reader | Reads finished tasks and notes the facts worth keeping | Nothing new is learned from tasks |
| Memory keeper | Finds facts that say the same in other words | Facts in the same words are still joined |
| Memory picker (off at first) | Keeps only what matters to a new task of what memory found | A task gets the five closest records |
| Search by meaning | Turns memory into numbers, to find records in other words. A small model built into Zmora does this on the machine by default; choose a model here only to use a different one | Memory is searched by words only |
| Long task summary | Shortens the earlier steps of a task that has become too long | The oldest steps are left out, and the model is told |
| Judge (off at first) | Reads a result no command can check, and sends it back if it is not what was asked | Such results are taken once the files exist and the report is complete |
| Title writer | Names a task you started without a title | The first line of what you wrote is the title |
| Task sorter | Reads a task that would start on the helpers tier and sends long work to the orchestrator tier instead | The local model begins and hands over once it has used what a small model gets |
| Problem finder | Looks at what keeps going wrong and suggests a fix | Repeated problems are counted, not explained |

With a local model and a small tier, the title writer, the long task summary, the
memory keeper and the memory picker use the local model first and then the small tier.
The task sorter stays on the small tier: a local model took long work for short.
The memory reader uses the local model only if it passed the test of this work, and
otherwise the small tier. Only on a local model does what is remembered stay on your machines. See [Memory](memory.md) for the test a memory
reader has to pass first.

## From the command line

Everything above can also be done from the command line on this machine. Each
change is checked by the same code as the form in the browser, and refused with
the same words. `--help` after any of these says what it takes.

    zmora providers add local --name "My box" --url http://127.0.0.1:8080/v1
    zmora providers add openai --name OpenAI --key-fd 0 < openai-key.txt
    zmora chain set orchestrator --step my-box/MODEL --step openai/MODEL,price_in=1.25,price_out=10
    zmora budget 5
    zmora chain show
    zmora providers remove my-box

A key is read from a file descriptor, never from an argument, so that it does not
end up in your shell history or in the list of processes: `--key-fd 0` reads it
from standard input, and on a terminal what you type is not shown. It is never
printed. Adding a provider also tests it, which costs nothing.

A step is `PROVIDER/MODEL`, with options after commas: `max_tokens`,
`temperature`, `effort`, `context`, `price_in` and `price_out`. What `chain set`
is not told stays as it was, the steps too; `--empty` takes them all away. A provider that charges by
use is used only with prices and a daily budget, exactly as in the browser.

`zmora rules show` and `zmora rules set` do what the Rules page does, for everyone
or, with `--for NAME`, for one person; `zmora rules common --for NAME` makes a
person's tasks follow everyone's rules again. `--json` shows any of these as JSON.

Changes are made as a person: `--as NAME`, or `ZMORA_PROFILE`, or the only person
there is. They may do what that person may do in the browser, and the record says
it was them. Whoever can use your user on this machine can act as anybody this way,
as with the rest of the command line.

Not here yet: changing a provider that exists, sharing it, and turning it off.
Those are done in the browser.
