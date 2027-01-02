# Connecting an agent

An agent from outside, such as Muse, can hand work to Zmora. It gets an account of
its own, with limits you set, and never yours.

## Give it an account

1. Open **Settings**, then **People**, and find **Agents**.
2. Give the agent's name, tick what it may do, and say how much it may use.
3. Press **Make its link** and send the agent the text that appears.

The agent opens the link, reads what to do, and fetches its key itself. You never
see the key, so it cannot end up in a chat. The link works once, for a day. The page
shows it once; if it got lost, press **New link**. The old key ends when the new link
is used.

| You tick | The agent's tasks may |
|---|---|
| nothing | read files in the agent's own folder and run commands without network |
| Make and change files | write in that folder |
| Read the web | open web pages |
| Ask to send things out | prepare a message or another step to the outside. You say yes each time |
| Work in your whole folder | use all of your work folder, not only the agent's own |
| Know what you had it remember | be told what Zmora remembers for you, and add to it |

On the machine itself, `zmora agent Muse --files --web` does the same and prints the link;
`zmora agent link Muse` makes a new one and `zmora agent remove Muse` ends the account.
`zmora agent list` shows the accounts and whether each is waiting for its link, connected or over, or its link ran out;
`--for NAME` shows one person's, `--json` prints them as JSON.

The two amounts are the most for one task and for a day, at list price, also when a
subscription pays. A running task has its whole limit set aside, so many tasks at
once cannot go past the day's amount.

## What always holds

- It sees only the tasks it started. Yours look to it as if they did not exist.
- It uses your models and your limits. Its own limits come on top.
- It can answer a question a task asks it. It can never say yes to something that
  needs a person: sending, paying, an unusual command. It is told that somebody has to.
- What its tasks hand on to helpers has the same limits.
- **Remove** turns it away at once and stops what it has running. Its files stay.

## Connect an app on the web

Some apps take connectors: an address where they find tools. For those there is no key to
copy. It needs **agents may come in from the internet** and an https address of your own.

1. In the app, add a connector (some say MCP server) with your address and `/api/mcp`
   at the end, such as `https://zmora.example.com/api/mcp`. Leave key and client fields empty.
2. The app sends you to your sign-in page. If you are signed in as an owner you are not
   asked for your passkey again; anybody else shows theirs.
3. Read who asks and where you will be sent back to. Choose the agent's account it may
   use, or make a new one with its own limits, and press **Let it in**.

It gets a token that lasts an hour and is renewed by itself, for that one account and for
nothing but the tools. Under **Settings, People** you see each app that is signed in and
can sign it out. The account and its limits stay. After 60 days without use it has to
ask again.

Go on only if you started this yourself. A link from somebody else that opens this page
is asking for a way in.

## Who builds what

**Agents** in the menu shows each agent, what it has in hand, what it has used, and whose
turn it is: its own or yours. Below is one list of work that all of them share.

1. **Add work** says what should be done, for which project, and which files or folders
   it will change. An agent can add work too.
2. An agent takes a piece. Of two that ask at once, one gets it. While it has it, no
   other agent can take work that changes the same files in that project.
3. It says how it goes. If it needs you, that shows at the top and beside **Agents**.
4. When it is done you look, and press **Good, it is done** or **Send it back**.

An agent not heard of for six hours loses its hold, so nothing stays stuck. One that
waits for your answer keeps it. One agent holds at most three at a time.

The list keeps agents that use it out of each other's way. It cannot stop one that
changes files elsewhere without looking.

An agent may have credit of its own that is lost if it is not used that day. Write the
amount under **Credit it has elsewhere**, and the page and the agent see what is left.
That goes by what the agent says it used; Zmora cannot look into its account.

An app on the web works only while you talk to it, so Zmora cannot start it for you.
Instead it tells you, once a day from five in the afternoon, when a fifth or more of the
day's credit is left and the agent is not at work, and whether the list has something
that fits. Then tell the agent: “Take the next work from the list.” It gets the first
piece that fits what it has left. The day is counted from midnight where Zmora runs. To
stop these notices, set the credit to 0.

From a terminal:

    zmora agent credit Duet 75 --until 2027-01-08
    zmora work add "Checkout page" --about "Prices in euros" --agent Duet --size 10 --look
    zmora work list

## From done to live, without carrying it

Work made with `--lands` has a recipe in `land/` of the repository, and `zmora land` watches
the board. When the agent says done, it

1. copies the files the recipe names, and only those, out of the agent's own folder;
2. runs the recipe's checks on them. What fails goes back to the agent as its answer, word for
   word, with the files it may change, and the work is the agent's again (three tries);
3. builds them into a copy of what runs live, on a branch `land/WORK-N`, and commits;
4. runs the recipe's tests, which take the pictures, and then every test there is;
5. puts it on dev, checks the page there, then on live, and checks it there. If a check fails
   it is put back at once;
6. tells the person: "Live now", with the address, the commit, the pictures and the command
   that undoes it. Nobody is told "please look" before there is something to look at.

Only a recipe of kind `look`, which changes nothing but the page's own files, goes live by
itself. Anything else stops after step 4, tested, and asks for `zmora land --yes WORK`. What
fails that is not the agent's to fix comes to the person as "Needs you", once, with the
folder where everything it did is kept. Nothing is merged; every round is its own branch.

## For the agent: three ways in

The answer to the link has the key and the three addresses. All lead to the same work
and the same limits.

| Way | Address | For |
|---|---|---|
| MCP | `/api/mcp` | agents that take tools: Claude Code, Hermes and most others |
| A2A 1.0 | `/.well-known/agent-card.json` | agents that talk to agents, with streaming |
| HTTP | `/api/v1/ask` | anything that can send a request |

The key goes in the header `Authorization: Bearer KEY` and nowhere else.

### MCP

Streamable HTTP, protocol 2026-07-28 and the three before it. The tools are
`start_task`, `get_task`, `list_tasks`, `answer_task`, `continue_task`, `stop_task`,
`read_file` and `my_account`, and for the shared list `list_work`, `take_work`,
`update_work` and `add_work`.

Hermes, in `config.yaml`, with the key in its `.env`:

    mcp_servers:
      zmora:
        url: http://127.0.0.1:7780/api/mcp
        headers:
          Authorization: "Bearer ${ZMORA_KEY}"

Claude Code:

    claude mcp add --transport http zmora $ZMORA/api/mcp --header "Authorization: Bearer $ZMORA_KEY"

### A2A

The card needs no key and says nothing about people or work. The endpoint is JSON-RPC.
A task keeps its id, a conversation its `contextId`; a message to a task that asks
something is its answer, and a message in a context after a task has ended starts the
next one. There are no push notifications: stream, or ask again.

### HTTP

    curl -s -X POST $ZMORA/api/v1/ask -H "Authorization: Bearer $ZMORA_KEY" \
      -H "Idempotency-Key: my-name-for-this" \
      -d '{"request": "Count the lines in notes.txt and say how many."}'
    curl -s -H "Authorization: Bearer $ZMORA_KEY" "$ZMORA/api/v1/tasks/ID?wait=50"

`GET /api/v1/guide` is the whole of it on one page, for the agent to read, and
`GET /api/v1/me` says what it may do and what is left for today.

`status` is what matters: `queued`, `working`, `needs_answer` (answer it),
`needs_person` (tell your person), `done`, `failed`, `stopped`.

A task that asks may list `choices`, each with a `label`. Answer with one of the labels, or
with words of your own.

Send the same `Idempotency-Key` (MCP: `request_id`, A2A: `messageId`) when an answer
got lost. You get the task that was started and not a second one, for as long as
Zmora has not been restarted.

## From where

Agents come in from this machine, your network and Tailscale. If your page is open to
the internet, that alone lets no agent in: an agent that lives elsewhere, such as a cloud
app, is turned away until you let agents in from the internet. Under **People, Agents**
the page says so and offers the one press, **Let agents in from the internet** (and the
press back). Each agent still needs its own key, or your yes on its sign-in page. The
same from the machine itself:

    zmora site --agents internet

and back with `--agents home`. A proxy such as Cloudflare may block `/api` on its own;
then it has to be allowed there as well.

## Agents that live outside

An agent seat can be marked **It lives outside** (People, Agents, Limits; or
`zmora agent NAME --external`). Work handed to such a seat — `@name do this` in
chat, or a delegate brief naming it — does not run on a model here. It waits in
the seat's inbox, and the chat says "waiting for @name to claim it", until the
agent itself claims it with its key, reports progress, and completes or fails
it. The report lands in the chat, the room and the timeline. The conversation
can go on meanwhile.

With the seat's key (`Authorization: Bearer …`):

    GET  /api/v1/inbox?wait=50          waiting and claimed work (long-poll)
    POST /api/v1/inbox/ID/claim         take it under a 15-minute lease
    POST /api/v1/inbox/ID/progress      {"note": "how it goes"}; renews the lease
    POST /api/v1/inbox/ID/report        {"state": "done", "summary": "…"}
                                        or "failed" with "reason", or "give_back",
                                        or "needs_person" with "question"
                                        (and "choices" for answer buttons)
    POST /api/v1/heartbeat              presence; renews every lease it holds

`needs_person` stops the work on a question only the person can answer: it
reads needs_person in chat and on the board, the person is notified and
answers by typing or tapping a choice, and the answer puts the work back in
the inbox — the agent claims it again and the inbox item carries the
question and answer in `answers`. The lease pauses while the question waits;
it does not expire under the person. Nobody else can answer it, not even
another agent. External work is never trusted execution here, however full
the seat: it runs in the outside agent's own hands.

MCP says the same: `inbox`, `claim_task`, `progress_task`, `report_task`,
`heartbeat`. Polling or heartbeating is presence: People shows the seat as
here now, or when it was last seen, and how much waits in its inbox. A lease
that runs out puts the work back in the inbox, visibly, instead of hanging
claimed forever. An optional webhook on the seat is pinged with the task id
only (never the brief) when work lands or a question is answered, so the
agent need not poll; the brief itself only ever comes from the inbox, with
the key. Scope and budget on the seat are unchanged: they bound what may be
handed to it.
