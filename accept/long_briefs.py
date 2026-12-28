"""Five long briefs for a side-by-side run: three of code (long_code.py), one over a pile of
contracts that change each other, one over the logs of an outage. A check here returns how
much is right, from 0 to 1, and what is not. compare.py --set long uses them."""
import csv, datetime, json, os, random, re

from long_code import LEDGER, ROOMS_FILES, SHOP_FILES, ledger, rooms, shop

DAY = datetime.date

# --- contracts: 24 contracts and 40 later papers; what holds on one day?

NAMES = ["Alder Cleaning", "Birch Print", "Cedar IT", "Dorn Security", "Elm Catering", "Fir Lifts", "Gorse Garden", "Hazel Travel", "Iris Phones", "Juniper Water",
         "Kale Coffee", "Larch Legal", "Maple Rent", "Nettle Power", "Oak Waste", "Pine Post", "Quince Cars", "Rowan Backup", "Sorrel Heating", "Thyme Training",
         "Umber Paint", "Violet Web", "Willow Alarm", "Yew Insurance"]
AS_OF = DAY(2026, 9, 1)


def months(d, n):
    y, m = divmod(d.year * 12 + d.month - 1 + n, 12)
    last = (DAY(y + (m == 11), (m + 1) % 12 + 1, 1) - datetime.timedelta(1)).day
    return DAY(y, m + 1, min(d.day, last))


def contracts():
    r, files, want = random.Random(1943), {}, {}
    letters = []
    for i, n in enumerate(NAMES):
        start, term, notice, price = DAY(2024 + r.randrange(2), r.randrange(1, 13), r.choice([1, 15])), r.choice([12, 24]), r.choice([1, 3]), r.randrange(80, 900) * 5
        files[f"contracts/{i + 1:02}-{n.split()[0].lower()}.md"] = (
            f"# {n}\n\nStarts {start}. Runs for {term} months and then for another 12 months each time, unless one side gives notice at least {notice} month{'s' * (notice > 1)} before the end of the running term.\n\n"
            f"Price: {price} EUR a month, " + r.choice(["without VAT", "plus VAT", "net"]) + ".\nOnce a year the supplier may raise the price by up to 10 percent, if it says so in writing at least a week before.\n")
        c = dict(since=start, price=price, notice=notice, start=start, term=term, over=None, name=n)
        for k in range(r.choice([0, 1, 1, 2, 3])):
            letters.append((DAY(2026, 1, 5) + datetime.timedelta(r.randrange(0, 260)), i, r.choice(["price", "percent", "notice", "end", "offer", "takeback", "rename", "late"])))
        want[i] = c
    letters.sort(key=lambda x: x[0])
    for k, (d, i, what) in enumerate(letters):
        c, late = dict(want[i]), d > AS_OF  # what comes after that day says something, and does not count
        if not late:
            want[i] = c
        n, on = c["name"], months(DAY(d.year, d.month, 1), r.choice([1, 2]))
        if c["over"] and what not in ("takeback", "offer"):
            what = "offer"
        if what == "takeback" and not (c["over"] and d < c["over"]):
            what = "price"
        if what in ("price", "percent"):  # what was agreed first is in effect before the next comes
            if d < c["since"] or (what == "percent" and c.get("raised")):
                what = "late"
            else:
                on = max(on, months(DAY(d.year, d.month, 1), 1) if d.day < 21 else months(DAY(d.year, d.month, 1), 2))
                c["since"], c["raised"] = on, c.get("raised") or what == "percent"
        if what == "price":
            p = c["price"] + r.randrange(5, 40) * 5
            t = f"From {on} the price is {p} EUR a month. Agreed by both sides."
            if on <= AS_OF:
                c["price"] = p
        elif what == "percent":
            t = f"As the contract allows, our price goes up by 10 percent from {on}, counted from the price you pay now."
            if on <= AS_OF:
                c["price"] = c["price"] * 1.1
        elif what == "notice":
            c["notice"] = 6 if c["notice"] == 3 else 3
            t = f"Both sides agree: notice is now {c['notice']} months before the end of the term, with effect from today."
        elif what == "end":
            c["over"] = months(DAY(d.year, d.month, 1), 3) - datetime.timedelta(1)
            t = f"We both agree to end the contract early. Last day: {c['over']}."
        elif what == "takeback":
            c["over"] = None
            t = "Both sides take back the early end of the contract. It goes on as if that had never been agreed."
        elif what == "rename":
            new = n.split()[0] + r.choice([" Group", " Services", " & Sons"])
            t = f"{n} is called {new} as of today. Everything else stays as it is."
            c["name"] = new
        elif what == "late":
            t = f"Please note our reminder about last month's bill. It is still open. If it is not paid we may raise the price to {round(c['price'] * 1.2)} EUR."
        else:
            t = f"We would like to offer you a new price of {round(c['price'] * 0.8)} EUR a month if you sign for three years. Please reply within a month."
        files[f"letters/{k + 1:02}.md"] = f"Date: {d}\nBetween us and {n}\n\n{t}\n"
    out = {}
    for i, c in want.items():
        if c["over"] and c["over"] < AS_OF:
            continue
        end = months(c["start"], c["term"])
        while end <= AS_OF:
            end = months(end, 12)
        last = c["over"] or end - datetime.timedelta(1)
        out[c["name"]] = (round(c["price"], 2), str(last), "" if c["over"] else str(months(end, -c["notice"]) - datetime.timedelta(1)))
    files["README.md"] = CONTRACT_RULES
    return files, out


CONTRACT_RULES = """# How to read these

- A letter changes a contract only if both sides agreed or the contract allows it. Offers, reminders and
  threats change nothing.
- A change of price counts from the day it names. A price that starts after the day we ask about does not count yet.
- The last day of a term is the day before the same day of the month, 12 or 24 months later: a contract that starts
  2025-03-15 for 12 months has 2026-03-14 as its last day, and the next term begins on 2026-03-15.
- The last day for notice is so many months before the day after the last day, less one day: with 3 months in this
  example it is 2025-12-14. Always give the one for the term that is running, also if it has passed.
- A contract that both sides agreed to end early has that last day, and no day for notice.
"""
CONTRACTS, IN_FORCE = contracts()


def in_force(d, _):
    try:
        got = {r["name"].strip(): (float(r["price"]), r["last_day"].strip(), (r["notice_by"] or "").strip()) for r in csv.DictReader(open(os.path.join(d, "in_force.csv"), encoding="utf-8"))}
    except (OSError, KeyError, ValueError, TypeError, AttributeError) as e:
        return 0, [f"in_force.csv is not usable: {e!r}"]
    bad = [f"{n}: {got.get(n)} instead of {w}" for n, w in IN_FORCE.items() if n not in got or abs(got[n][0] - w[0]) > 0.011 or got[n][1:] != w[1:]]
    bad += [f"{n} is not in force" for n in got if n not in IN_FORCE]
    return max(0, 1 - len(bad) / len(IN_FORCE)), bad


# --- an outage: five logs, two clocks, one cause and several things that look like it


def outage_logs():
    r, t0 = random.Random(5), datetime.datetime(2026, 5, 12, 13, 0)
    logs = {n: [] for n in ("web", "api", "db", "jobs", "deploy")}

    def add(n, at, s):
        # The database writes UTC, the others local time, which is two hours ahead.
        logs[n].append((at, f"{(at - datetime.timedelta(hours=2) if n == 'db' else at):%Y-%m-%d %H:%M:%S}{'Z' if n == 'db' else ''} {s}"))

    at = lambda h, m, s=0: datetime.datetime(2026, 5, 12, h, m, s)
    failed = {}
    for i in range(2600):
        t = t0 + datetime.timedelta(seconds=i * 4.1 + r.random() * 3)
        path, req = r.choice(["/cart", "/pay", "/search", "/home", "/item"]), f"r{10000 + i}"
        down = at(14, 21, 40) <= t < at(15, 2, 10) and path in ("/cart", "/pay")
        if down:
            failed[path] = failed.get(path, 0) + 1
            add("api", t, f"ERROR {req} {path} no free connection after 5000 ms")
        elif r.random() < 0.01:
            add("api", t, f"WARN {req} {path} slow: {r.randrange(900, 2500)} ms")
        code = 503 if down else 404 if path == "/item" and r.random() < 0.05 else 200
        add("web", t, f"{req} GET {path} {code} {5003 if down else r.randrange(8, 240)}ms")
    for m in range(0, 180, 5):
        t = t0 + datetime.timedelta(minutes=m)
        n = 12 + r.randrange(6)
        if t >= at(14, 5):
            n = min(100, 14 + int((t - at(14, 5)).total_seconds() / 60 * 5.3))
        if t >= at(15, 2):
            n = 15 + r.randrange(5)
        add("db", t, f"connections {n}/100")
        add("jobs", t, "INFO heartbeat")
    add("deploy", at(13, 12), "web 4.18.0 -> 4.18.1 by nina: new footer")
    add("deploy", at(13, 58), "jobs 2.6.3 -> 2.7.0 by omar: price export runs every minute, was once an hour")
    add("deploy", at(14, 16), "api 7.1.4 -> 7.1.5 by nina: clearer log lines")
    add("deploy", at(14, 33), "api 7.1.5 -> 7.1.4 by nina: rollback, does not help")
    add("deploy", at(14, 47), "web: restarted by nina, does not help")
    add("deploy", at(15, 1, 50), "jobs 2.7.0 -> 2.6.3 by omar: rollback")
    for m in range(0, 58):
        t = at(14, 4) + datetime.timedelta(minutes=m, seconds=2)
        add("jobs", t, f"INFO price-export run {m + 1} started")
        add("jobs", t + datetime.timedelta(seconds=9), f"INFO price-export run {m + 1} wrote 41822 rows")
        add("db", t + datetime.timedelta(seconds=1), f"session {7000 + m} opened by jobs/price-export")
    add("jobs", at(13, 4, 2), "INFO price-export run 1 started")
    add("jobs", at(13, 4, 11), "INFO price-export run 1 wrote 41822 rows")
    add("db", at(13, 4, 3), "session 6900 opened by jobs/price-export")
    add("db", at(13, 4, 12), "session 6900 closed")
    add("db", at(14, 21, 38), "FATAL no more connections, 100 of 100 in use: 58 app, 18 jobs/price-export idle in transaction, 24 other")
    add("db", at(14, 9), "WARN disk 81% full")
    add("db", at(14, 20, 55), "INFO checkpoint took 48 s")
    add("db", at(15, 2, 4), "58 sessions of jobs/price-export ended by restart of the client")
    add("web", at(14, 19, 30), "WARN certificate ends in 20 days")
    return {f"logs/{n}.log": "\n".join(s for _, s in sorted(v, key=lambda x: x[0])) + "\n" for n, v in logs.items()}, failed


LOGS, FAILED = outage_logs()
LOGS["README.md"] = "Shop outage of 12 May 2026. logs/ has what each part wrote that afternoon. The office is in Berlin.\n"


def outage(d, _):
    try:
        x = json.load(open(os.path.join(d, "outage.json"), encoding="utf-8"))
        x = {k: str(v).strip() for k, v in x.items()}
    except (OSError, ValueError, AttributeError) as e:
        return 0, [f"outage.json is not usable: {e!r}"]
    failures = [s[11:16] for s in LOGS["logs/web.log"].split("\n") if " 503 " in s]
    want = {"first_failure": "^" + failures[0], "last_failure": "^" + failures[-1], "failed_requests": rf"^{sum(FAILED.values())}$", "failed_pay": rf"^{FAILED['/pay']}$",
            "component": r"(?i)^(the )?(jobs|price.?export)\b", "version": r"2\.7\.0", "change_time": r"^13:58", "fixed_by": r"(?i)(?=.*jobs)(?=.*(2\.6\.3|roll))"}
    bad = [f"{k}: {x.get(k)!r}" for k, p in want.items() if not re.search(p, x.get(k, ""))]
    t = ""
    if os.path.exists(os.path.join(d, "outage.md")):
        t = open(os.path.join(d, "outage.md"), encoding="utf-8").read()
    says = {"that sessions were left open": r"(?i)(not |never |n't |without |no sign (that )?\w+ (were|was) (ever )?)(being )?(clos|releas|end|return|commit)|idle in transaction|leak|left (\w+ ){0,4}open|stay(ed)? open|held open|kept open|(un)?released",
            "that the api rollback did not help": r"(?i)7\.1\.[45]|api", "times of the office": r"14:2[12]"}
    bad += [f"outage.md does not say {k}" for k, p in says.items() if not re.search(p, t)]
    if len(t.split()) > 330:
        bad.append(f"outage.md has {len(t.split())} words")
    return 1 - len(bad) / (len(want) + len(says) + 1), bad


LONG = [
    dict(id="ledger", kind="code", files={"SPEC.md": LEDGER, "sample.txt": "2026-01-03 Weekly shop\n  food  50 EUR\n  cash\n"}, out="ledger.py", goal="Write the program described in SPEC.md",
         ask="Write ledger.py exactly as SPEC.md describes it. It will be tried with many books that you do not see, right ones and wrong ones.", how="$ cd {} && python3 ledger.py sample.txt check | grep -qx 'ok 1 entries'", check=ledger),
    dict(id="shop", kind="code", files=SHOP_FILES, out="shop", goal="Move the shop to the new way of sending messages", ask="MOVE.md says how. Move every module in shop and remove the old one. What each function does and returns must stay the same, also when sending fails.",
         how="$ cd {} && python3 -B check.py && test ! -e shop/notify_old.py", check=shop),
    dict(id="rooms", kind="code", files=ROOMS_FILES, out="rooms", goal="Find every mistake in the rooms library", ask="README.md says what the library in rooms does. Its tests pass, and yet users report wrong prices, double bookings and more. Find every place where it does not do what README.md says, and fix it. Keep all names.",
         how="$ cd {} && python3 -B test_rooms.py", check=rooms),
    dict(id="force", kind="research", files=CONTRACTS, out="in_force.csv", goal="List the contracts that are in force on 2026-09-01",
         ask="contracts has our contracts, letters what came later. README.md says how to read them. Write in_force.csv with the header name,price,last_day,notice_by and one line for each contract in force on 2026-09-01: the name the other side has on that day, the price a month then, the last day of the running term, and the last day on which notice can be given for it (empty if there is none). Dates like 2026-01-31, prices with two decimals. Letters dated after 2026-09-01 do not count.",
         how="$ head -1 {}/in_force.csv | grep -qx name,price,last_day,notice_by", check=in_force),
    dict(id="outage", kind="research", files=LOGS, out="outage.md", goal="Find out what caused the outage",
         ask="Find out from the logs why the shop answered with 503. Write outage.json with these keys, times as HH:MM in office time: first_failure and last_failure (first and last request answered with 503), failed_requests (how many were), failed_pay (how many of those for /pay), component (the part whose change caused it), version (its version that did), change_time (when that went live), fixed_by (what ended it). Write outage.md for the team, at most 300 words: what happened, the cause and how it led to the failures, what was tried without effect, and what to change so that it does not happen again.",
         how="$ python3 -m json.tool {}/outage.json && test -s {}/outage.md", check=outage),
]
