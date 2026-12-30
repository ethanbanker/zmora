"""Judges parts of accept/phase4.sh: phase4_check.py b9|c4|c5 FOLDER JSON..."""
import datetime, json, os, re, sys

what, D, data = sys.argv[1], sys.argv[2], [json.loads(x) for x in sys.argv[3:]]


def read(p):
    try:
        return open(os.path.join(D, "work", p)).read()
    except OSError:
        return ""


def done(ok, name):
    print(("PASS " if ok else "FAIL ") + name)
    sys.exit(not ok)


if what == "b9":
    calls, states = data
    spans = []
    for c in calls:  # ts is when it was asked
        a = datetime.datetime.fromisoformat(c["ts"].replace("Z", "+00:00")).timestamp()
        spans.append((a, a + c["ms"] / 1000, c["out"]))
    # Tokens per second while all four were being answered, spreading each
    # answer's tokens evenly over its time, and over the whole run.
    marks = sorted({x for a, b, _ in spans for x in (a, b)})
    full = tok = 0
    for x, y in zip(marks, marks[1:]):
        on = [(a, b, n) for a, b, n in spans if a <= x and b >= y]
        if len(on) == 4:
            full += y - x
            tok += sum(n / (b - a) * (y - x) for a, b, n in on)
    wall = max(b for _, b, _ in spans) - min(a for a, _, _ in spans)
    total = sum(n for *_, n in spans)
    rate = tok / full if full else 0
    print(f"   {total} tokens written in {wall:.0f} s = {total / wall:.0f} tok/s; {rate:.0f} tok/s in the {full:.0f} s with all 4 busy (reading the prompt included)")
    names, bad = ["AMBER", "COBALT", "JASPER", "ONYX"], []
    for i, n in enumerate(names, 1):
        t = read(f"s{i}/page.md")
        here = [x for x in names if x.lower() in t.lower()]
        port = 7000 + i * 111
        facts = [n, str(port), f"team-{n.lower()}", f"2026-0{i}-1{i}", f"{i * 13} TB", f"zone-{i}"]
        lost = [f for f in facts if f.lower() not in t.lower()]
        print(f"   s{i}: {len(t.split())} words, own facts {6 - len(lost)}/6{' missing ' + str(lost) if lost else ''}, others' names {[x for x in here if x != n]}")
        if here != [n] or lost:
            bad.append(i)
    print("   " + ", ".join(states))
    done(not bad and all(s == "done local" for s in states) and rate >= 130, "B9 isolation and speed (at least 130 tok/s with 4 busy, 70% of 186)")

if what == "c4":
    calls, (state, tier, detail) = data
    t = read("summary.md")
    facts = json.load(open(D + "/c4-facts.json"))
    kept = [f for f in facts if all(x in t for x in f)]
    secs = sum(c["ms"] or 0 for c in calls) / 1000
    print(f"   {state} at {tier} {detail[:200]}; {len(calls)} calls, {secs:.0f} s, first prompt {calls[0]['in']} tokens; {len(t.split())} words, {len(kept)}/{len(facts)} decisions kept, lost {[f for f in facts if f not in kept]}")
    caps = all(c["cap"] and (c["out"] or 0) <= c["cap"] for c in calls)
    done(state == "done" and tier == "helpers" and len(kept) >= 9 and secs <= 90 and caps and len(t.split()) <= 300, "C4 at least 9 of 10 decisions, at most 90 s (Glimmer took 310), cap held")

if what == "c5":
    ev = data[0]
    empty = [e for e in ev if not isinstance(e, dict) or not any(v not in ("", None, [], {}) for v in e.values())]
    print(f"   {len(ev)} completed, {len(empty)} with empty evidence; one of them: {json.dumps(ev[0])[:200] if ev else '-'}")
    done(len(ev) >= 5 and not empty, "C5 evidence is there")
