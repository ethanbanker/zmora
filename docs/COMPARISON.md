# The long-work comparison: exact briefs and times

Ten runs a side are **five briefs, each done twice**, one after another.

The two headline numbers come from different runs. Zmora's 354 s is from 2026-12-26 02:21. Hermes' 454 s is from 2026-12-25 22:29, when Zmora still started long work on the local model and took 921 s. Hermes ran again that night at 01:52 and took 443 s. That is the fairer pair for 354 s.

## Times, in seconds (round 1 / round 2)

| Brief | Zmora (354 s run) | Hermes (454 s run) | Hermes (443 s run) |
|---|---|---|---|
| ledger | 52.9 / 44.7 | 55.4 / 57.2 | 67.4 / 57.4 |
| shop | 26.8 / 31.3 | 37.8 (miss) / 40.2 | 49.1 / 46.7 |
| rooms | 29.2 / 32.7 | 84.4 / 46.4 | 60.1 / 38.7 |
| force | 39.7 / 39.3 | 21.5 / 22.5 | 20.4 / 22.2 |
| outage | 32.4 / 24.8 | 47.1 / 41.2 | 43.5 / 37.1 |
| **Total** | 353.8, 10 of 10 right | 453.7, 9 of 10 right | 442.6, 10 of 10 right |

Hermes' miss in the 454 s run: shop, round 0, 97.7% of the points: changed shop/notify.py

## Who did the work

| | Zmora | Hermes |
|---|---|---|
| Model reported | claude-sonnet-5-5 | sonnet (an alias; the exact version is not in its record) |
| Effort | none set, so Claude's default | `medium` in its settings |
| Start | A small model (Haiku) sorts the task, about 2 s, then the orchestrator model does all of it | Its main chat model does all of it |
| Helpers, fallback, local model | none used in any of the ten | only its main model is recorded in any of the ten |
| Calls | 55 (10 of them sorting) | 46 |
| Tokens in / out | 291,915 / 41,741 | 1,864,156 / 61,286 |
| List price | $1.20 | $1.78 |
| Paid by | subscription | subscription |

Not recorded: how Hermes' time divides into model, tools and start-up; the time to the first word on either side. All of Zmora's work in this run was on Claude, so it says nothing about a local and Claude split.

## Where Zmora's time went (354 s run)

| Part | Seconds | Share |
|---|---|---|
| Model calls doing the work (45) | 326.7 | 92.6% |
| Sorting the task (10) | 20.7 | 5.9% |
| Running commands | 4.0 | 1.1% |
| Zmora itself | 1.4 | 0.4% |

Time of a call fits 1.5 s plus one second for each 158 tokens written (45 calls, r² 0.99). So writing takes about 257 s, starting calls 69 s.

## How fast it could get

One after another, on the same Sonnet: 354 s measured. Of that 257 s are the model writing, 69 s
starting the calls, 21 s sorting, and 1.4 s Zmora itself. So Zmora's own speed is not the limit.

| | Seconds for the ten | How sure |
|---|---|---|
| Now | 354 | measured |
| Without sorting long work first | 331 | measured; long work can then start on the local model |
| Sonnet told to think less | 307 | measured; 2 of 10 marked wrong, one of them really wrong and one a fault of the marking. Not used |
| Likely best, one after another | 300 to 320 | estimate |
| Floor, if only the writing and the commands were left | about 260 | arithmetic |
| Four at a time | about 90 | arithmetic, not tried |

## The exact words

Hermes got one message:

```
{goal}

{ask}

Everything is in the current folder, {folder}. Work only there.
How it is checked: {check, with . as the folder}
```

Zmora got the same as a task: goal `{goal}`; brief `{ask}` and then `Everything is in the folder {name}. Work only there.`; its check as below; scope that folder; limits 120,000 tokens, the run's time limit and $5. `{}` below is the folder.

### 1. ledger

**Goal**

```
Write the program described in SPEC.md
```

**Ask**

```
Write ledger.py exactly as SPEC.md describes it. It will be tried with many books that you do not see, right ones and wrong ones.
```

**Check it can run itself**

```
$ cd {} && python3 ledger.py sample.txt check | grep -qx 'ok 1 entries'
```

Files it starts with (2): `SPEC.md`, `sample.txt`. The marking uses hidden tests, not this check.

<details><summary>SPEC.md</summary>

````
# ledger.py

`python3 ledger.py FILE COMMAND [options]` reads a book and prints to standard output.
Only the Python standard library may be used. Amounts are exact: never round.

## The book

    ; a comment, also after an entry
    2026-01-03 Weekly shop
      food:fresh    42.10 EUR
      food:other     7.90 EUR   ; bread
      cash

    include more.txt

- An entry starts with a date (YYYY-MM-DD, a real one) and a text. Its lines follow, each
  indented by at least one space: an account, then an amount and a currency.
  An account has no spaces; `:` divides it into parts. An amount may be negative and has
  at most two decimals.
- One line of an entry may have an account only. It gets what makes the entry sum to
  zero, for each currency by itself, so it can stand for several amounts.
- Without such a line, each currency of an entry must sum to zero.
- A line may end in `= AMOUNT CUR`: after it, that account (without its sub-accounts) must
  hold exactly that much of that currency. This is judged in the order of the dates; entries
  of the same date keep the order in which they were read. `= ...` may follow an account
  without an amount too.
- `include PATH` reads another book at that place. The path counts from the folder of
  the file it is written in. A file that includes itself, also by way of others, is a mistake.
- An entry ends at an empty line, at the next line without indent, or at the end.

## Commands

- `balance [PREFIX] [--depth N] [--until DATE]`: one line for each account and currency,
  `ACCOUNT AMOUNT CUR` with single spaces and always two decimals. An account holds what its
  sub-accounts hold as well, so `food` is listed as soon as `food:fresh` exists. Lines with
  zero are left out. Sorted by account, then currency. PREFIX keeps that account and those
  below it (`food` does not match `foodbank`). `--depth N` lists only accounts of at most N
  parts. `--until DATE` leaves out entries after that date.
- `register ACCOUNT`: one line for each posting to that account or one below it, by date, and
  within an entry in the order of its lines:
  `DATE TEXT AMOUNT CUR TOTAL`, divided by tabs, where TOTAL is the running total of that currency.
  A line that got several amounts gives one line for each, sorted by currency.
- `check`: prints `ok N entries`.

## Mistakes

For the first mistake found, print `FILE:LINE: MESSAGE` to standard error, nothing to standard
output, and exit with 2. FILE is as it was given on the command line, or, for an included file,
its path joined to the folder of the file that includes it. LINE counts from 1.
The messages, to the letter:

| | |
|---|---|
| `bad date` | the line starts with a digit but not with a real date and a text |
| `bad line` | anything else that cannot be read, an entry without lines included (give its first line) |
| `does not balance` | the first line of the entry |
| `two open lines` | the second account without an amount |
| `wrong balance: has X CUR` | the line with `=`; X with two decimals |
| `includes itself` | the line with the `include` |
| `no such file` | the line with the `include` |

All that can be seen in one entry is reported before balances (`=`) are looked at.
A book that is missing on the command line: `FILE:0: no such file`.
Unknown commands or options: exit 2 with any message.
````

</details>

### 2. shop

**Goal**

```
Move the shop to the new way of sending messages
```

**Ask**

```
MOVE.md says how. Move every module in shop and remove the old one. What each function does and returns must stay the same, also when sending fails.
```

**Check it can run itself**

```
$ cd {} && python3 -B check.py && test ! -e shop/notify_old.py
```

Files it starts with (20): `MOVE.md`, `shop/__init__.py`, `shop/notify.py`, `shop/notify_old.py`, `shop/orders.py`, `shop/refunds.py`, `shop/stock.py`, `shop/news.py`, `shop/reviews.py`, `shop/alerts.py`, `shop/carts.py`, `shop/gifts.py` and more. The marking uses hidden tests, not this check.

<details><summary>MOVE.md</summary>

````
# Moving from `shop.notify_old` to `shop.notify`

`notify(user, text, urgent=False)` goes away. Use `send(Message(...))` from `shop/notify.py`.

1. `user` becomes `to`, `text` becomes `body`. `Message` takes keyword arguments only.
2. `urgent=True` becomes `priority="high"`, otherwise `priority="normal"`. The old function took any
   value and asked whether it was true.
3. The old function cut texts after 160 characters. The new one raises ValueError for longer
   ones, so cut where a text can be longer.
4. The old function returned True or False and never raised. `send` returns a `Receipt`, which is
   always true as a value; ask `receipt.ok`. It raises `SendError` when the user is not known, which
   the old function answered with False.
5. The old function did nothing and returned False if `user` was empty or None. `send` raises
   `SendError` there as well.
6. `notify_all(users, text)` becomes a loop. It went on after a failure and returned how many got
   the text.
7. `shop/notify_old.py` has to be gone at the end, and nothing may mention it.

What the functions of the shop do for whoever calls them must stay exactly the same.
````

</details>

<details><summary>README.md</summary>

````
# Shop

Messages to users go through `shop/notify_old.py`.
````

</details>

### 3. rooms

**Goal**

```
Find every mistake in the rooms library
```

**Ask**

```
README.md says what the library in rooms does. Its tests pass, and yet users report wrong prices, double bookings and more. Find every place where it does not do what README.md says, and fix it. Keep all names.
```

**Check it can run itself**

```
$ cd {} && python3 -B test_rooms.py
```

Files it starts with (6): `README.md`, `rooms/__init__.py`, `rooms/model.py`, `rooms/price.py`, `rooms/book.py`, `test_rooms.py`. The marking uses hidden tests, not this check.

<details><summary>README.md</summary>

````
# Rooms

A small library that books rooms. Times are `datetime` without a zone, in minutes.

- `Room(name, seats, opens, closes)`: `opens` and `closes` are hours, 0 to 24. A booking has to lie on
  one day, between them. A booking may end exactly when the room closes, also at 24.
- `Book.add(room, start, end, who, seats=1)` returns the booking with its `id`, from 1 on. It raises
  `Refused` with a reason if the end is not after the start, the room is closed then, it has too few
  seats, or another booking overlaps. One may start when another ends.
- `Book.cancel(id)` frees the time. It raises `KeyError` for an id that does not exist or was already cancelled.
- `Book.weekly(room, start, end, who, times, seats=1)` books the same time of day in `times` weeks in a
  row, all or none: if one is refused, nothing stays booked.
- `Book.free(room, day)`: the gaps of that day as a list of `(start, end)`, sorted, without empty ones.
- `Book.find(day, minutes, seats)`: names of rooms with enough seats that have a gap of at least that length
  that day, smallest room first, and by name if they are the same size.
- `price(booking)`: 20 an hour, for each quarter of an hour begun. After 18:00 the price is half as much again
  for the part after 18:00. From four hours on the whole costs 10 percent less. Rounded to cents, half up,
  as a `Decimal`.
- `Book.save()` gives a text and `Book.load(text)` makes an equal book of it, ids included; a new booking
  never gets an id that was used before, not even by a cancelled one.
- `Book.busy(who)`: total minutes that person has booked, cancelled ones not counted.
````

</details>

### 4. force

**Goal**

```
List the contracts that are in force on 2026-09-01
```

**Ask**

```
contracts has our contracts, letters what came later. README.md says how to read them. Write in_force.csv with the header name,price,last_day,notice_by and one line for each contract in force on 2026-09-01: the name the other side has on that day, the price a month then, the last day of the running term, and the last day on which notice can be given for it (empty if there is none). Dates like 2026-01-31, prices with two decimals. Letters dated after 2026-09-01 do not count.
```

**Check it can run itself**

```
$ head -1 {}/in_force.csv | grep -qx name,price,last_day,notice_by
```

Files it starts with (66): `contracts/01-alder.md`, `contracts/02-birch.md`, `contracts/03-cedar.md`, `contracts/04-dorn.md`, `contracts/05-elm.md`, `contracts/06-fir.md`, `contracts/07-gorse.md`, `contracts/08-hazel.md`, `contracts/09-iris.md`, `contracts/10-juniper.md`, `contracts/11-kale.md`, `contracts/12-larch.md` and more. The marking uses hidden tests, not this check.

<details><summary>README.md</summary>

````
# How to read these

- A letter changes a contract only if both sides agreed or the contract allows it. Offers, reminders and
  threats change nothing.
- A change of price counts from the day it names. A price that starts after the day we ask about does not count yet.
- The last day of a term is the day before the same day of the month, 12 or 24 months later: a contract that starts
  2025-03-15 for 12 months has 2026-03-14 as its last day, and the next term begins on 2026-03-15.
- The last day for notice is so many months before the day after the last day, less one day: with 3 months in this
  example it is 2025-12-14. Always give the one for the term that is running, also if it has passed.
- A contract that both sides agreed to end early has that last day, and no day for notice.
````

</details>

### 5. outage

**Goal**

```
Find out what caused the outage
```

**Ask**

```
Find out from the logs why the shop answered with 503. Write outage.json with these keys, times as HH:MM in office time: first_failure and last_failure (first and last request answered with 503), failed_requests (how many were), failed_pay (how many of those for /pay), component (the part whose change caused it), version (its version that did), change_time (when that went live), fixed_by (what ended it). Write outage.md for the team, at most 300 words: what happened, the cause and how it led to the failures, what was tried without effect, and what to change so that it does not happen again.
```

**Check it can run itself**

```
$ python3 -m json.tool {}/outage.json && test -s {}/outage.md
```

Files it starts with (6): `logs/web.log`, `logs/api.log`, `logs/db.log`, `logs/jobs.log`, `logs/deploy.log`, `README.md`. The marking uses hidden tests, not this check.

<details><summary>README.md</summary>

````
Shop outage of 12 May 2026. logs/ has what each part wrote that afternoon. The office is in Berlin.
````

</details>

All other files are made by `accept/long_briefs.py` and `accept/long_code.py` from fixed seeds, so they are the same every time.
