# What an agent may put on the screen

A task, a helper or an outside agent can show more than text. This is what each kind is,
what could go wrong with it, and what stops that. A new kind is added here first.

## The kinds

| Kind | State | What the agent gives | What the person can do |
|---|---|---|---|
| Text | built | Markdown, a small part of it | read |
| Files and pictures | built | a path in its folder | open, download |
| Choices | built | 2 to 6 answers to its own question, each a label of up to 80 letters and one line about it | press one, or type something else |
| Tables | built | a Markdown table | read |
| Cards of facts | built | a block that starts with ` ```facts `: a title, then up to 24 lines of `label \| value` | read, open a link |
| Charts | built | a block that starts with ` ```chart `: the same, and every value an amount in one unit | read; the number stands beside each bar |
| Places | built | a block that starts with ` ```places `: the same, and every value an address in words | read; press **Open in Maps** |
| A live browser | built | which page to open, and what to type and press there | watch it, take it over, give it back |
| Approval cards, with always-allow | built | nothing: Zmora draws them from the call that waits | say yes once, yes and always for the same thing, or no; take an always-allow back |
| Setup cards | built | which account to connect, or which step of putting this machine on the web | connect with a sign-in or a key, open a link, make a passkey, or say no; the task goes on with what happened |
| A page of its own, a map inside a page | not built | | |

## The rule

**An agent gives data, never markup, and Zmora draws it.** So there is one look, it works
on a phone and with a screen reader, and there is no code of a stranger in a page where
somebody is signed in.

**What is pressed is an answer, never a yes.** Approvals are drawn by Zmora from the
record of what is about to run, and an agent has no way to put anything there.

## What could go wrong

| Threat | What stops it | Proof |
|---|---|---|
| A label carries HTML or a script | Every label is escaped, and the page allows no script from inside itself | `TestAChoiceIsAnAnswerAndNothingMore` |
| A button says "Yes, send it" to get around an approval | Pressing it tells the task those words. Sending still stops and asks, and shows what | `TestAChoiceCannotStandForAYes` |
| Hidden letters make a label read differently from what is sent | Letters that cannot be seen are taken out, once, before it is recorded | `TestChoicesTakeOnlyWhatCanBeShown` |
| An old page answers a newer question | Each button names its question; an old one is refused with 409 | `TestAChoiceIsAnAnswerAndNothingMore` |
| A page is changed to send an answer that was not offered | The page sends a number. The words come from the record | the same |
| Twenty buttons, or two that read the same | Then there are none, and the question stands as text | `TestChoicesTakeOnlyWhatCanBeShown` |
| A card carries HTML, a form or a button | All of it is escaped; a card has no part that can be pressed but a link, which shows where it goes | `TestAHostileCardGetsNothing`, `FuzzCards` |
| A chart misleads | Bars start at nothing. Two units, a number that can be read in two ways or one below nothing are not drawn | `TestCardsThatDoNotFitStayText` |
| A place gives away where somebody looks, or points to a wrong spot | No map is loaded. The address stands there in words, and those words go to Apple Maps only when the link is pressed. Coordinates are not taken: a model makes them up | `TestCardsAreDrawnFromData` |
| A card leaves something out | What does not fit is shown whole, as it was written | the same |
| An agent answers for a person | It can answer the tasks it started itself, and nothing else | `TestAnAgentGetsTheChoices`, `agents_test.go` |

Still open: a label can lie about what it does ("Cancel" that means "go on"). Nothing can
check that. What limits it is that a choice never allows anything, and that the answer
stands in the chat afterwards in the words that were pressed.

## A live browser

A task can use a real browser: open a page, read it, and fill in and press things. Its
person sees it live, can take it over, and gives it back. While they have it the task waits.

**Reading** is opening an address, following a link, or looking again. It takes the right to
read the web. **Doing** is typing, choosing and pressing. It takes the right to send things
and a yes each time, for the whole list of steps at once.

The model gets the words of a page and a number for each thing on it, never a picture.

| Threat | What stops it |
|---|---|
| A page attacks the browser | It runs in the same sandbox as a command, with Chromium's own sandbox inside that: no home folder, no work folder, no other program |
| A page reaches the home network, or this machine | The browser has no network. All of it goes through a relay of ours that opens public addresses only, by the address a name really has |
| The model says "press Continue" and presses Pay | The step carries the words that stand on the thing. If the page says something else there, nothing is done |
| The page changes between the question and the yes | Site and words of every step are compared again before the first one |
| Something lies over the button | What is at that spot is looked at before it is pressed |
| The model asks for a password, or types one | Fields for passwords, codes and cards are typed in by the person alone. The model sees only whether they are filled |
| What a person types is kept somewhere | It goes to the page and to no record. The record says that they took over and gave back |
| Hidden words on a page give orders | What cannot be seen is not read out. What can be seen is still a stranger's text and widens no right |
| A task that saw a signed-in page carries it out in an address | An address nobody gave asks first; after a person took over that holds even if the rule is off |
| Somebody else watches | Picture and controls belong to the task's person, as the task does |
| A browser is left open, signed in | It ends with the task, with the emergency stop, and after half an hour of nothing. Its folder is deleted |
| It fills the machine | Two at once |

Still open: a link can change something on a site where one is signed in, and following a
link does not ask. A frame from another site inside a page is not read out to the model;
the person sees it.

## Approval cards and always-allow

An approval card shows what is about to run, drawn by Zmora from the record. Next to the yes,
when the call can have one, a second button says yes now and later: **Always allow pages
from example.com**, **Always allow installing signed updates**. The always-allow covers one
person's tasks, one tool, one risk, and one site or one action. Nothing else.

| Threat | What stops it | Proof |
|---|---|---|
| Always-allow becomes allow-everything | It is kept with its tool, risk, and site or action; a call that differs in any of them asks | `TestScopeIsNarrow`, `TestCovers` |
| Sending out, deleting or spending is always allowed | The button is not drawn, the daemon refuses it from a form or the API, and the core refuses a yes that names an always-allow for them, so a bug in the daemon still cannot let one through | `TestNothingAlwaysAllowsDeletingOrSpending`, `TestApplyRefusesAGrantForWhatAlwaysAsks` |
| Putting this machine on the web is always allowed | Tunnel, DNS and the public address are sending out: every step asks | `TestScopeIsNarrow` |
| A tool says it only looks after the machine | Only Zmora's own helper may have that risk; a configured tool cannot claim it | `TestScopeIsNarrow`, the hand refuses the class |
| An agent's task rides on a person's always-allow | It covers only tasks the person started; what an agent does is asked | `TestCovers` |
| Nobody knows what it let through | Who allowed what, when and where is an event; so is every use, with task and call, and taking it back | `TestAlwaysAllowIsScopedRevocableAndLogged` |
| It cannot be undone | Rules, Always allowed: **Take back** works at once, and the next call asks | the same |
| A helper or a stranger allows for somebody | Only the task's person or an owner; for this machine only an owner | `mayGrant` |

## Setup cards

Some things only a person can do: sign in somewhere, give a key, open a link, make a
passkey. A task that needs one does not send the person to Settings. It puts a card in
the chat, where the question came up, and waits. The person acts on the card; the task goes
on with what happened, and nothing is asked twice.

What the card shows is Zmora's: the name and address of the account, the step and what it
changes. A task gives only which account, or which step.

| Threat | What stops it | Proof |
|---|---|---|
| A key typed into a card ends up in the record or with the model | It goes to the account store, as in Settings. The record says connected, by whom and when; the model gets the same | `TestACardConnectsAndTheTaskGoesOn` |
| A card leads somewhere else than it says | The address on it is the one that is connected or opened, drawn by Zmora; a sign-in link comes from the service, or from Cloudflare's own program | the same |
| A card asks for a password for something unrelated | It names the account and its address; the person decides, and a key is only ever sent to that address | the same |
| The task forgets, or asks again | The card is part of the call: its answer is the call's result, kept in the log, and comes back after a restart | the same |
| A person waits and the task runs out of time | Time on a card counts as waiting, like an approval | the same |
| Somebody else answers | The task's person, or an owner, as for approvals | the same |


Any task that may ask may give choices; there is no right for it, because a choice can do
no more than a typed answer. The question, all its choices, which one was pressed, by whom
and when are in the task's record.

## How well models use it

Measured on 2026-12-27 with `TestLiveModelOffersChoices`, eight briefs: three with known
answers, three only the person can answer, two where nothing is missing.

| Model | Runs | Right | Buttons where they help |
|---|---|---|---|
| cascade-3, before the tool was described better | 1 | 3 of 8 | 0 of 3 |
| cascade-3, after | 4 | 23 of 32 | 6 of 12 |
| Haiku, after | 1 | 6 of 8 | 2 of 3 (the third got no answer: the account was at its limit) |

A model that gives none costs the person some typing and nothing else.

Cards and charts, with `TestLiveModelUsesCards`: four briefs where one helps, four where
it would be in the way.

| Model | Runs | Right | Drawn where they help | Drawn where they do not |
|---|---|---|---|---|
| Haiku | 1 | 7 of 8 (one got no answer: the account was at its limit) | 3 of 3 | 0 of 4 |
| cascade-3 | 4 | cards never drawn; it answers in sentences or a list | 0 of 16 | 0 of 16 |

Places came later the same day, with two briefs that ask for them, and the same eight.

| Model | Runs | Right | Notes |
|---|---|---|---|
| Sonnet | 1 | 9 of 10 | places 2 of 2, and none where they do not belong. The one counted wrong added a map link to an appointment |
| cascade-3, only the two briefs with places | 5 replies | 1 of 5 | 4 stop and ask for a map tool. With the words before it did the same in 6 of 8, so the block is not the cause |

So on the local model cards change nothing yet. The words about them did no harm there: of
32 first replies 9 could not be used, and 11 of 32 with the words before. A task tries again
after such a reply.
