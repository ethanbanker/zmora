# The browser of a task

Some pages only work in a real browser, want a sign-in, or have a form to fill in. For those
a task can use one, and you can watch it, take it over and give it back.

## What you see

While a task has a page open, a small live picture of it stands in the chat and on the
task's page. Press it, or **Watch its browser**, for the large one.

- **Take over** gives you the mouse and the keyboard. The task waits. On a phone you tap the
  picture and type in the field below it.
- **Done, carry on** gives the page back and tells the task to look at it again.
- **Give it back** returns it without an answer to what the task asked.
- **Close it** ends the browser, and with it every sign-in made there.

A task never takes the browser back by itself. If it needs the page while you have it, it
waits ten minutes, then stops and asks you.

## Signing in

The task never types a password, a code or a card number, and does not see one: it reads
only that the field is there and whether it is filled. It stops and asks you. Take over, sign
in, press **Done, carry on**.

What you type goes to the page and is written down nowhere. The record of the task says that
you took over and gave back, and when.

In a chat the sign-in lasts from one message to the next, until half an hour passes without
use. Outside a chat the browser ends with the task. Then its folder is deleted, cookies and
all.

## What it may do

| | Right it takes | Needs a yes |
|---|---|---|
| Open a page, follow a link, look again | `web-read` | Only for an address nobody gave it |
| Type, choose, press | `external-write` | Each time, for the whole list of steps |

You are shown the steps in plain words, such as *Type "Ada" into "Your name"*. If the page
says something else at that place when the time comes, nothing is done. If it cannot be told
whether a step went through, the task is told just that.

Once you took over, the task asks before it opens an address nobody gave it, even where an
owner switched that rule off.

## What it needs

Chrome or Chromium on the machine that runs the commands. `zmora up` looks for one by itself;
`--browser PATH` names one and `--browser none` goes without. A command runner started with
`zmora hand` has none unless you give it `--browser auto` or a path. Ubuntu's snap of Chromium
does not work, because a snap cannot run shut in.

Two browsers can be open at once. One took about 400 MB with a simple
page; heavy sites take more.

## What this does not protect against

- **A link can change something.** On a site where you are signed in, some links do things.
  Following one does not ask. Take the browser back, or close it, where that matters.
- **What a page shows after you signed in, the task reads**, and so does the provider of its
  model. If an agent from outside started the task, it can read the result.
- **A page can try to give orders.** That cannot widen what the task may do.
- **A press does what the page made of it.** You approve "Press Order"; what the shop does
  then is up to the shop.
- **Frames from other sites** inside a page are not read out to the task. You see them.
- **A site may turn away a browser run by a program.** Zmora does nothing to hide that it is
  one, and does not get past a "prove you are human" for you.
