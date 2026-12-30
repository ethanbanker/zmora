# Connectors

A connector is a service on the web that says itself what it can do. The way it does that is
called MCP, the Model Context Protocol, and many services offer such a server. You choose
which of its tools your tasks may use.

## Connect one

1. Open **Settings, Accounts** and then **A connector (MCP server on the web)**.
2. Give it a short name and the address the service names for its MCP server. If you have a
   key for it, paste it in this form, never in a chat. Otherwise leave that empty.
3. If the service wants a sign-in, Zmora shows a button to its page. Look at the address on
   the button, sign in there and allow what you want tasks to reach. You then come back here.
4. Zmora asks the server what it offers and lists it. **Nothing is switched on yet.**
5. Say for each tool what tasks may do with it, and press **Use these**.

| | |
|---|---|
| Off | No task sees it |
| Ask me each time | A task can ask for it. You see what is sent and where, and say yes or no |
| By itself | It runs without asking. Choose this only for what really just reads |

The form fills in **By itself** where the server says that a tool only reads. That is the word
of the server, and nobody checked it, so look at each one before you press the button.

At most 40 tools of one connector can be on. Every step of a task that may use your accounts
reads what each of them is, so fewer is also cheaper.

## Who can use it

It is the same as with [your other accounts](accounts.md): a chat or task where **Use your
accounts** is ticked, or a brief with the `accounts` capability. A tool that asks also needs
the right to send things out. Tasks of other people here do not see your connectors, and
neither do agents from outside. They work on the first machine only.

The key goes to the address you gave and nowhere else. If the server sends a call on to
another address, the call ends there. If the key comes back in an answer, it is blotted out
before the task sees it.

## Signing in

Your password stays between you and the service. Zmora gets a token, which it keeps with the
other keys, renews by itself and never shows to a model. If the service ends the sign-in, the
Accounts page says so, tasks cannot use the connector, and **Sign in again** puts it right.
What you chose for its tools is kept.

- Do it at Zmora's own address, the one that starts with **https**, or on the machine Zmora
  runs on. Services send nobody back to an unencrypted page.
- Finish in the browser you began in, within a quarter of an hour.
- **Remove** deletes the token here and tells the service to end it. Not every service does,
  so look there too.

## When its tools change

A task sees the words you saw when you looked. **Look for new tools** asks the server again.
What is still the same stays as you set it, and what is new or changed is off until you
switch it on.

What the server does when a tool is called can change without anybody seeing it here. Connect
only services you trust with what a task might send them.

## What does not work yet

- **Services that only let in programs they know already**, and take no key either. Zmora says
  so when you try. GitHub and Asana sign in only such programs; GitHub also takes a key.
- Files, pictures and prompts that a server offers. Only tools are used, and of their answers
  only the text.
- A tool whose name has unusual characters or does not fit, or that takes something other
  than a JSON object. The page says how many were left out.

A server that is a program on your own machine is set up in the
[tools file](tools.md#mcp-servers) instead.

## An API that needs no key

Some public APIs need no key and only read: weather, exchange rates, public
data. In a trusted owner's task, the agent connects one of those by itself,
with no card: it reads the documentation, names a harmless read path, and
Zmora proves that path answers with no key before installing anything. The
install is written in the record, it only ever reads (the hand forces GET),
and you can remove it under **Accounts** like any other. If the proof fails,
nothing is installed and the usual card appears instead, with the reason on
it. Anything that takes a key, may change things, or sits on your own
network still gets a card, and so does a connector server: its tools are not
known until it lists them, and choosing them is yours.

You can also add one by hand: under **Accounts**, "Something else with an
API", tick **It needs no key**, leave the key empty, and give an address that
only reads. Zmora proves that address answers with no key before connecting
it; if it does not, nothing is connected. It only ever reads, like the
agent-connected kind.

## Ideas that need no key

Under **Accounts**, "Ideas that need no key" lists public data a task
often wants — weather, exchange rates, earthquakes, public holidays.
Nothing is connected until you press one, and the same no-key proof runs
first. A trusted owner's task can also connect one of these by itself
when work needs it; anything with a key, a sign-in or a change still
gets its card, and a task that may not ask for an account says so at
once instead of improvising through a web page.
