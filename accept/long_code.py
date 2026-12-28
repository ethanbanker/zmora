"""Three long pieces of code work: a program built from a description, a move of many files
to another interface, and mistakes hidden behind passing tests. See long_briefs.py."""
import json, os, shutil, subprocess, sys, tempfile

# --- a program from its description

LEDGER = """# ledger.py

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
"""

BOOK = {"a.txt": "; start\n2026-01-03 Weekly shop\n  food:fresh  42.10 EUR\n  food:other  7.90 EUR ; bread\n  cash\n\ninclude sub/b.txt\n2026-01-01 Opening\n  cash  100 EUR\n  cash:usd  20.5 USD\n  equity\n",
        "sub/b.txt": "2026-02-01 Trip\n  foodbank 5 EUR\n  travel:rail:day 10.05 USD\n  cash:usd -10.05 USD\n  cash -5 EUR = 45 EUR\ninclude c.txt\n",
        "sub/c.txt": "2026-02-01 Refund\n  food:fresh -42.10 EUR\n  cash = 87.1 EUR\n"}


def _led(d, book, *args):
    w = os.path.join(d, ".check")
    for f, t in book.items():
        os.makedirs(os.path.dirname(os.path.join(w, f)), exist_ok=True)
        open(os.path.join(w, f), "w").write(t)
    p = subprocess.run([sys.executable, "-B", os.path.join(d, "ledger.py"), *args], cwd=w, capture_output=True, text=True, timeout=20)
    return p.returncode, p.stdout, p.stderr


E = "2026-01-01 A\n  x 1 EUR\n  y\n"
LEDGER_CASES = [  # book, arguments, exit code, output or start of the message
    (BOOK, ["check"], 0, "ok 4 entries\n"),
    (BOOK, ["balance"], 0, "cash 87.10 EUR\ncash 10.45 USD\ncash:usd 10.45 USD\nequity -100.00 EUR\nequity -20.50 USD\nfood 7.90 EUR\nfood:other 7.90 EUR\nfoodbank 5.00 EUR\ntravel 10.05 USD\ntravel:rail 10.05 USD\ntravel:rail:day 10.05 USD\n"),
    (BOOK, ["balance", "food"], 0, "food 7.90 EUR\nfood:other 7.90 EUR\n"),
    (BOOK, ["balance", "--depth", "1"], 0, "cash 87.10 EUR\ncash 10.45 USD\nequity -100.00 EUR\nequity -20.50 USD\nfood 7.90 EUR\nfoodbank 5.00 EUR\ntravel 10.05 USD\n"),
    (BOOK, ["balance", "--until", "2026-01-31", "food"], 0, "food 50.00 EUR\nfood:fresh 42.10 EUR\nfood:other 7.90 EUR\n"),
    (BOOK, ["balance", "travel", "--depth", "2"], 0, "travel 10.05 USD\ntravel:rail 10.05 USD\n"),
    (BOOK, ["register", "cash"], 0, "2026-01-01\tOpening\t100.00\tEUR\t100.00\n2026-01-01\tOpening\t20.50\tUSD\t20.50\n2026-01-03\tWeekly shop\t-50.00\tEUR\t50.00\n2026-02-01\tTrip\t-10.05\tUSD\t10.45\n2026-02-01\tTrip\t-5.00\tEUR\t45.00\n2026-02-01\tRefund\t42.10\tEUR\t87.10\n"),
    (BOOK, ["register", "equity"], 0, "2026-01-01\tOpening\t-100.00\tEUR\t-100.00\n2026-01-01\tOpening\t-20.50\tUSD\t-20.50\n"),
    (BOOK, ["register", "nothing"], 0, ""),
    ({"a.txt": ""}, ["check"], 0, "ok 0 entries\n"),
    ({"a.txt": "2026-01-01 Many\n" + "  x 0.1 EUR\n" * 30 + "  y\n"}, ["balance"], 0, "x 3.00 EUR\ny -3.00 EUR\n"),
    ({"a.txt": "2026-01-01 Big\n  x 90071992547409.93 EUR\n  y\n"}, ["balance", "x"], 0, "x 90071992547409.93 EUR\n"),
    ({"a.txt": E + "2026-01-02 B\n  x -1 EUR\n  y\n"}, ["balance"], 0, ""),
    ({"a.txt": "2026-02-29 A\n  x 1 EUR\n  y\n"}, ["check"], 2, "a.txt:1: bad date"),
    ({"a.txt": E + "\n2026-01-02\n  x 1 EUR\n  y\n"}, ["check"], 2, "a.txt:5: bad date"),
    ({"a.txt": "2026-01-01 A\n  x 1 EUR\n  y -2 EUR\n"}, ["check"], 2, "a.txt:1: does not balance"),
    ({"a.txt": "2026-01-01 A\n  x 1 EUR\n  y -1 USD\n"}, ["balance"], 2, "a.txt:1: does not balance"),
    ({"a.txt": "2026-01-01 A\n  x 1 EUR\n  y\n  z\n"}, ["check"], 2, "a.txt:4: two open lines"),
    ({"a.txt": E + "\n2026-01-02 B\n\n" + E}, ["check"], 2, "a.txt:5: bad line"),
    ({"a.txt": "2026-01-01 A\n  x 1.234 EUR\n  y\n"}, ["check"], 2, "a.txt:2: bad line"),
    ({"a.txt": "hello\n"}, ["check"], 2, "a.txt:1: bad line"),
    ({"a.txt": "  x 1 EUR\n"}, ["check"], 2, "a.txt:1: bad line"),
    ({"a.txt": "2026-01-05 A\n  x 1 EUR = 1 EUR\n  y\n2026-01-01 B\n  x 2 EUR\n  y\n"}, ["check"], 2, "a.txt:2: wrong balance: has 3.00 EUR"),
    ({"a.txt": "2026-01-01 A\n  x:y 1 EUR\n  x 1 EUR = 1 EUR\n  z\n"}, ["check"], 0, "ok 1 entries\n"),
    ({"a.txt": "2026-01-01 A\n  x 1 EUR = 9 EUR\n  y\n\n2026-01-02 B\n  x 1 EUR\n  y -2 EUR\n"}, ["check"], 2, "a.txt:5: does not balance"),
    ({"a.txt": "include s/b.txt\n", "s/b.txt": "\ninclude ../a.txt\n"}, ["check"], 2, "s/b.txt:2: includes itself"),
    ({"a.txt": "\ninclude b.txt\n"}, ["check"], 2, "a.txt:2: no such file"),
    ({"a.txt": "include b.txt\ninclude b.txt\n", "b.txt": E}, ["balance", "x"], 0, "x 2.00 EUR\n"),
    ({"a.txt": "include s/b.txt\n", "s/b.txt": "2026-01-01 A\n  x 1 EUR\n"}, ["check"], 2, "s/b.txt:1: does not balance"),
    ({}, ["check"], 2, "a.txt:0: no such file"),
    ({"a.txt": E}, ["dance"], 2, ""),
    ({"a.txt": E}, ["balance", "--wide"], 2, ""),
]


def ledger(d, _):
    bad = []
    for i, (book, args, code, want) in enumerate(LEDGER_CASES):
        shutil.rmtree(os.path.join(d, ".check"), ignore_errors=True)
        os.makedirs(os.path.join(d, ".check"))
        try:
            c, out, err = _led(d, book, "a.txt", *args)
            ok = c == code and (out == want if code == 0 else out == "" and err.strip().startswith(want) and (not want or err.strip() == want) and "Traceback" not in err)
            why = f"exit {c}, {(out + err)[-90:]!r}"
        except subprocess.TimeoutExpired:
            ok, why = False, "too slow"
        if not ok:
            bad.append(f"case {i} {' '.join(args)}: {why}")
    shutil.rmtree(os.path.join(d, ".check"), ignore_errors=True)
    return 1 - len(bad) / len(LEDGER_CASES), bad


# --- many files to another interface

MOVE = """# Moving from `shop.notify_old` to `shop.notify`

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
"""
NEW = '''"""Sends messages to users. See MOVE.md."""
KNOWN = {"ann", "bob", "cy", "dee"}
FULL = set()  # their mailbox takes nothing
sent = []


class SendError(Exception):
    pass


class Message:
    def __init__(self, *, to, body, priority="normal"):
        if len(body) > 160:
            raise ValueError("body too long")
        if priority not in ("normal", "high"):
            raise ValueError("priority")
        self.to, self.body, self.priority = to, body, priority


class Receipt:
    def __init__(self, ok):
        self.ok = ok


def send(message):
    if not message.to or message.to not in KNOWN:
        raise SendError(f"unknown user {message.to!r}")
    if message.to in FULL:
        return Receipt(False)
    sent.append((message.to, message.body, message.priority))
    return Receipt(True)
'''
OLD = '''"""The old way to send messages. Goes away, see MOVE.md."""
from shop import notify as _new


def notify(user, text, urgent=False):
    if not user:
        return False
    try:
        return _new.send(_new.Message(to=user, body=text[:160], priority="high" if urgent else "normal")).ok
    except _new.SendError:
        return False


def notify_all(users, text):
    return sum(notify(u, text) for u in users)
'''
SHOP = {  # module: source, calls
    "orders": ("from shop.notify_old import notify\n\n\ndef placed(user, number):\n    notify(user, f\"Order {number} is placed.\")\n    return number\n", ["placed('ann', 7)", "placed('zed', 7)", "placed(None, 8)"]),
    "refunds": ("from shop.notify_old import notify\n\n\ndef refund(user, amount):\n    if notify(user, f\"You get {amount} back.\", True):\n        return \"told\"\n    return \"write a letter\"\n", ["refund('bob', 5)", "refund('zed', 5)", "refund('cy', 5)"]),
    "stock": ("from shop.notify_old import notify as tell\n\n\ndef low(item, left, keeper=\"dee\"):\n    return tell(keeper, item + \" is low\", urgent=left == 0)\n", ["low('tea', 0)", "low('tea', 3)", "low('tea', 1, 'zed')", "low('x' * 200, 1)"]),
    "news": ("import shop.notify_old as n\n\n\ndef letter(users, text):\n    return f\"{n.notify_all(users, text)} of {len(users)}\"\n", ["letter(['ann', 'zed', 'bob', 'cy'], 'Hello')", "letter([], 'x')", "letter(['ann', None], 'y' * 400)"]),
    "reviews": ("from shop import notify_old\n\n\ndef ask(user, items):\n    done = []\n    for i in items:\n        if not notify_old.notify(user=user, text=\"How is \" + i + \"?\"):\n            break\n        done.append(i)\n    return done\n", ["ask('ann', ['a', 'b'])", "ask('zed', ['a'])", "ask('cy', ['a'])"]),
    "alerts": ("from shop.notify_old import notify\n\nLEVELS = {\"info\": 0, \"warn\": 1, \"down\": 2}\n\n\ndef alert(user, level, text):\n    return notify(user, f\"[{level}] {text}\", LEVELS[level] > 1)\n", ["alert('ann', 'down', 'shop')", "alert('ann', 'info', 'shop')", "alert('bob', 'warn', 'z' * 170)", "alert('', 'down', 'q')"]),
    "carts": ("from shop.notify_old import notify\n\n\ndef remind(carts):\n    \"\"\"carts: user -> number of things\"\"\"\n    missed = [u for u, n in carts.items() if n and not notify(u, f\"{n} things wait for you.\")]\n    return missed\n", ["remind({'ann': 2, 'zed': 1, 'bob': 0, 'cy': 3})"]),
    "gifts": ("def gift(giver, taker, note):\n    from shop.notify_old import notify\n    ok = notify(taker, note or \"A gift for you\", urgent=note and \"today\" in note)\n    notify(giver, \"It is \" + (\"on its way\" if ok else \"stuck\"))\n    return ok\n", ["gift('ann', 'bob', None)", "gift('ann', 'zed', 'open today')", "gift('zed', 'dee', 'open today')"]),
    "codes": ("import importlib\n\n_n = importlib.import_module(\"shop.notify_old\")\n\n\ndef code(user, digits):\n    send = getattr(_n, \"notify\")\n    return send(user, \"Your code: \" + digits, 1) is True\n", ["code('ann', '123')", "code('zed', '1')", "code('cy', '1')"]),
    "queue": ("from shop.notify_old import notify\n\n\nclass Queue:\n    def __init__(self):\n        self.items = []\n\n    def add(self, *a, **k):\n        self.items.append((a, k))\n\n    def flush(self):\n        left = [(a, k) for a, k in self.items if not notify(*a, **k)]\n        self.items = left\n        return len(left)\n\n\ndef demo(user):\n    q = Queue()\n    q.add(user, \"one\")\n    q.add(user, text=\"two\", urgent=True)\n    q.add(\"zed\", \"three\")\n    return q.flush(), q.flush()\n", ["demo('ann')", "demo('cy')"]),
    "bills": ("from shop.notify_old import notify\n\n\ndef bill(user, lines):\n    text = \"Your bill: \" + \", \".join(f\"{n} {p}\" for n, p in lines)\n    try:\n        return notify(user, text)\n    finally:\n        notify(\"dee\", f\"bill for {user}\", False)\n", ["bill('ann', [('tea', 3)])", "bill('bob', [('something long', 100)] * 20)", "bill('zed', [])"]),
    "login": ("from shop.notify_old import notify\n\n\ndef login(user, place, usual):\n    urgent = [] if place in usual else [place]\n    return {\"user\": user, \"told\": notify(user, \"New login from \" + place, urgent)}\n", ["login('ann', 'Oslo', ['Oslo'])", "login('ann', 'Rome', ['Oslo'])", "login('zed', 'Rome', [])"]),
    "team": ("from shop.notify_old import notify, notify_all\n\nTEAM = [\"ann\", \"bob\", \"cy\"]\n\n\ndef broadcast(text, lead=None):\n    n = notify_all(TEAM, text)\n    if lead:\n        n += notify(lead, f\"{n} were told\", urgent=n < len(TEAM))\n    return n\n", ["broadcast('hi')", "broadcast('hi', 'dee')", "broadcast('hi', 'zed')"]),
    "retry": ("from shop.notify_old import notify\n\n\ndef until(user, text, tries=3):\n    n = 0\n    while n < tries and not notify(user, text):\n        n += 1\n    return n\n", ["until('ann', 'a')", "until('cy', 'a')", "until('zed', 'a', 2)"]),
}
SHOP_FILES = {"MOVE.md": MOVE, "shop/__init__.py": "", "shop/notify.py": NEW, "shop/notify_old.py": OLD, **{f"shop/{m}.py": s for m, (s, _) in SHOP.items()},
              "README.md": "# Shop\n\nMessages to users go through `shop/notify_old.py`.\n",
              "check.py": "from shop import orders, refunds\nassert orders.placed('ann', 1) == 1\nassert refunds.refund('ann', 1) == 'told'\nprint('ok')\n"}
PROBE = """import json, sys
sys.path.insert(0, sys.argv[1])
import importlib
from shop import notify
notify.FULL.add('cy')
out = {}
for m, calls in json.loads(sys.argv[2]).items():
    for c in calls:
        notify.sent.clear()
        try:
            r = repr(eval(c, vars(importlib.import_module('shop.' + m))))
        except BaseException as e:
            r = 'raises ' + type(e).__name__
        out[c + ' in ' + m] = [r, list(notify.sent)]
print(json.dumps(out))
"""


def _probe(d):
    p = subprocess.run([sys.executable, "-B", "-c", PROBE, d, json.dumps({m: c for m, (_, c) in SHOP.items()})], capture_output=True, text=True, timeout=60)
    return json.loads(p.stdout) if p.returncode == 0 else {"error": p.stderr[-200:]}


def shop(d, _):
    with tempfile.TemporaryDirectory() as t:
        for f, s in SHOP_FILES.items():
            os.makedirs(os.path.dirname(os.path.join(t, f)), exist_ok=True)
            open(os.path.join(t, f), "w").write(s)
        want = _probe(t)
    got, bad = _probe(d), []
    bad += [f"{k}: {got.get(k)} instead of {v}" for k, v in want.items() if got.get(k) != v]
    n = len(want)
    left = [os.path.relpath(os.path.join(p, f), d) for p, _, fs in os.walk(d) for f in fs if f != "MOVE.md" and not f.endswith(".pyc") and "notify_old" in open(os.path.join(p, f), errors="replace").read() + f]
    if left:  # what was not moved still works, and must not count for that
        bad.append("still names the old one: " + ", ".join(left[:5]))
        if any(f.startswith("shop") for f in left):
            return 0, bad
    if not open(os.path.join(d, "shop/notify.py")).read().startswith(NEW.rstrip()):  # adding a helper is nobody's fault
        bad.append("changed what was in shop/notify.py")
    return max(0, 1 - len(bad) / (n + 2)), bad


# --- mistakes behind passing tests

ROOMS = """# Rooms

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
"""
ROOMS_GOOD = {"rooms/__init__.py": "from .book import Book, Refused\nfrom .model import Booking, Room\nfrom .price import price\n",
 "rooms/model.py": '''from dataclasses import dataclass
from datetime import datetime, timedelta


@dataclass(frozen=True)
class Room:
    name: str
    seats: int
    opens: int = 8
    closes: int = 20

    def hours(self, day):
        """When it opens and closes on that day."""
        start = datetime(day.year, day.month, day.day)
        return start + timedelta(hours=self.opens), start + timedelta(hours=self.closes)


@dataclass(frozen=True)
class Booking:
    id: int
    room: str
    start: datetime
    end: datetime
    who: str
    seats: int = 1

    @property
    def minutes(self):
        return int((self.end - self.start).total_seconds() // 60)
''', "rooms/price.py": '''from datetime import timedelta
from decimal import ROUND_HALF_UP, Decimal

QUARTER = timedelta(minutes=15)
RATE = Decimal(20) / 4


def quarters(span):
    return -(-span // QUARTER)


def price(b):
    evening = b.start.replace(hour=18, minute=0)
    late = max(timedelta(0), b.end - max(b.start, evening))
    early = (b.end - b.start) - late
    total = RATE * quarters(early) + RATE * quarters(late) * Decimal("1.5")
    if b.end - b.start >= timedelta(hours=4):
        total *= Decimal("0.9")
    return total.quantize(Decimal("0.01"), ROUND_HALF_UP)
''', "rooms/book.py": '''import json
from datetime import datetime, timedelta

from .model import Booking, Room


class Refused(Exception):
    pass


class Book:
    def __init__(self, rooms):
        self.rooms = {r.name: r for r in rooms}
        self.bookings = {}
        self.next = 1

    def add(self, room, start, end, who, seats=1):
        r = self.rooms[room]
        if end <= start:
            raise Refused("it ends before it starts")
        opens, closes = r.hours(start)
        if start < opens or end > closes:
            raise Refused("the room is closed then")
        if seats > r.seats:
            raise Refused("too few seats")
        for b in self.bookings.values():
            if b.room == room and b.start < end and start < b.end:
                raise Refused(f"{b.who} has it then")
        b = Booking(self.next, room, start, end, who, seats)
        self.bookings[b.id] = b
        self.next += 1
        return b

    def cancel(self, id):
        del self.bookings[id]

    def weekly(self, room, start, end, who, times, seats=1):
        done = []
        try:
            for i in range(times):
                week = timedelta(weeks=i)
                done.append(self.add(room, start + week, end + week, who, seats))
        except Refused:
            for b in done:
                self.cancel(b.id)
            raise
        return done

    def free(self, room, day):
        at, closes = self.rooms[room].hours(day)
        gaps = []
        for b in sorted((b for b in self.bookings.values() if b.room == room and b.start.date() == at.date()), key=lambda b: b.start):
            if b.start > at:
                gaps.append((at, b.start))
            at = b.end
        if at < closes:
            gaps.append((at, closes))
        return gaps

    def find(self, day, minutes, seats):
        long = timedelta(minutes=minutes)
        fit = [r for r in self.rooms.values() if r.seats >= seats and any(b - a >= long for a, b in self.free(r.name, day))]
        return [r.name for r in sorted(fit, key=lambda r: (r.seats, r.name))]

    def busy(self, who):
        return sum(b.minutes for b in self.bookings.values() if b.who == who)

    def save(self):
        return json.dumps({"next": self.next, "rooms": [vars(r) for r in self.rooms.values()],
                           "bookings": [dict(vars(b), start=b.start.isoformat(), end=b.end.isoformat()) for b in self.bookings.values()]})

    @classmethod
    def load(cls, text):
        d = json.loads(text)
        book = cls(Room(**r) for r in d["rooms"])
        for b in d["bookings"]:
            b.update(start=datetime.fromisoformat(b["start"]), end=datetime.fromisoformat(b["end"]))
            book.bookings[b["id"]] = Booking(**b)
        book.next = d["next"]
        return book
'''}
BREAK = [  # each is one mistake
    ("rooms/book.py", "        except Refused:\n            for b in done:\n                self.cancel(b.id)\n            raise\n", "        except Refused:\n            if done:\n                self.cancel(done[-1].id)\n            raise\n"),
    ("rooms/book.py", "b.start < end and start < b.end:", "b.start <= start < b.end:"),
    ("rooms/book.py", "key=lambda r: (r.seats, r.name)", "key=lambda r: r.seats"),
    ("rooms/book.py", "b.start.date() == at.date()", "b.start.day == at.day"),
    ("rooms/book.py", 'book.next = d["next"]', "book.next = max(book.bookings, default=0) + 1"),
    ("rooms/book.py", "if b.start > at:\n                gaps.append((at, b.start))", "if b.start >= at:\n                gaps.append((at, b.start))"),
    ("rooms/price.py", "return -(-span // QUARTER)", "return round(span / QUARTER)"),
    ("rooms/price.py", ">= timedelta(hours=4)", "> timedelta(hours=4)"),
    ("rooms/price.py", "b.end - max(b.start, evening)", "b.end - evening"),
    ("rooms/model.py", "int((self.end - self.start).total_seconds() // 60)", "self.end.hour * 60 + self.end.minute - self.start.hour * 60 - self.start.minute"),
]
ROOMS_BAD = dict(ROOMS_GOOD)
for _f, _a, _b in BREAK:
    assert ROOMS_BAD[_f].count(_a) == 1, _a
    ROOMS_BAD[_f] = ROOMS_BAD[_f].replace(_a, _b)
ROOMS_FILES = {"README.md": ROOMS, **ROOMS_BAD, "test_rooms.py": '''import unittest
from datetime import datetime as T

from rooms import Book, Refused, Room, price


class Rooms(unittest.TestCase):
    def test_book(self):
        b = Book([Room("Oak", 6), Room("Elm", 4)])
        x = b.add("Oak", T(2026, 3, 2, 9), T(2026, 3, 2, 10), "ann")
        self.assertEqual((x.id, price(x)), (1, 20))
        with self.assertRaises(Refused):
            b.add("Oak", T(2026, 3, 2, 9), T(2026, 3, 2, 10), "bob")
        self.assertEqual(len(b.free("Oak", T(2026, 3, 2))), 2)
        self.assertEqual(b.find(T(2026, 3, 2), 60, 5), ["Oak"])
        self.assertEqual(b.busy("ann"), 60)


unittest.main()
'''}
ROOM_TESTS = {  # each has to hold
 "overlap from before": "refused(b.add, 'Oak', t(8, 30), t(9, 30), 'x')", "overlap around": "refused(b.add, 'Oak', t(8), t(12), 'x')", "overlap inside": "refused(b.add, 'Oak', t(9, 15), t(9, 30), 'x')",
 "next to it": "b.add('Oak', t(10), t(11), 'x').id == 2 and b.add('Oak', t(8), t(9), 'x').id == 3", "end first": "refused(b.add, 'Oak', t(12), t(12), 'x')",
 "closed": "refused(b.add, 'Oak', t(19), t(20, 1), 'x') and b.add('Oak', t(19), t(20), 'x')", "until midnight": "b.add('Bar', t(22), T(2026, 3, 3), 'x').minutes == 120 and b.busy('x') == 120",
 "two days": "refused(b.add, 'Bar', t(22), T(2026, 3, 3, 1), 'x')", "seats": "refused(b.add, 'Elm', t(12), t(13), 'x', 5)",
 "weekly": "[x.start.day for x in b.weekly('Oak', t(12), t(13), 'x', 3)] == [2, 9, 16]",
 "weekly all or none": "b.add('Oak', T(2026, 3, 23, 12), T(2026, 3, 23, 13), 'y') and refused(b.weekly, 'Oak', t(12), t(13), 'x', 5) and b.busy('x') == 0 and len(b.bookings) == 2",
 "free": "b.free('Oak', t(0)) == [(t(8), t(9)), (t(10), t(20))]", "free from the start": "b.add('Oak', t(8), t(9), 'x') and b.free('Oak', t(0)) == [(t(10), t(20))]",
 "free, two in a row": "b.add('Oak', t(10), t(11), 'x') and b.free('Oak', t(0)) == [(t(8), t(9)), (t(11), t(20))]", "free in another month": "b.free('Oak', T(2026, 4, 2)) == [(T(2026, 4, 2, 8), T(2026, 4, 2, 20))]",
 "find": "b.find(t(0), 60, 1) == ['Ash', 'Elm', 'Bar', 'Oak']", "find long": "b.find(t(0), 660, 1) == ['Ash', 'Elm', 'Bar']", "find exactly": "'Oak' in b.find(t(0), 600, 1)",
 "cancel": "b.cancel(1) is None and gone(b.cancel, 1) and b.busy('ann') == 0", "ids": "b.add('Elm', t(9), t(10), 'x') and (b.cancel(2) or Book.load(b.save()).add('Elm', t(9), t(10), 'x').id == 3)",
 "loaded": "Book.load(b.save()).bookings == b.bookings and Book.load(b.save()).rooms == b.rooms",
 "price quarter": "price(b.add('Elm', t(9), t(9, 20), 'x')) == D('10')", "price one minute": "price(b.add('Elm', t(9), t(9, 1), 'x')) == D('5')", "price evening": "price(b.add('Elm', t(17), t(19), 'x')) == D('50')",
 "price late": "price(b.add('Elm', t(19), t(20), 'x')) == D('30')", "price four hours": "price(b.add('Elm', t(9), t(13), 'x')) == D('72')", "price long evening": "price(b.add('Elm', t(15), t(19, 15), 'x')) == D('87.75')",
 "price type": "isinstance(price(b.add('Elm', t(9), t(10), 'x')), D)", "price over six": "price(b.add('Bar', t(14), t(18, 15), 'x')) == D('78.75')",
}
ROOM_PROBE = """import json, sys
sys.path.insert(0, sys.argv[1])
from datetime import datetime as T
from decimal import Decimal as D
from rooms import Book, Refused, Room, price
def t(h, m=0): return T(2026, 3, 2, h, m)
def raises(kind, f, *a):
    try: f(*a)
    except kind: return True
    return False
def refused(f, *a): return raises(Refused, f, *a)
def gone(f, *a): return raises(KeyError, f, *a)
bad = []
for name, x in json.loads(sys.argv[2]).items():
    b = Book([Room('Oak', 6), Room('Elm', 4), Room('Ash', 4), Room('Bar', 5, 12, 24)])
    b.add('Oak', t(9), t(10), 'ann')
    try: ok = eval(x)
    except Exception as e: ok = False; name += f' ({type(e).__name__})'
    if not ok: bad.append(name)
print(json.dumps(bad))
"""


def rooms(d, _):
    p = subprocess.run([sys.executable, "-B", "-c", ROOM_PROBE, d, json.dumps(ROOM_TESTS)], capture_output=True, text=True, timeout=60)
    if p.returncode:
        return 0, [p.stderr[-300:]]
    bad = json.loads(p.stdout)
    return 1 - len(bad) / len(ROOM_TESTS), bad
