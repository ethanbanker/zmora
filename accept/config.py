#!/usr/bin/env python3
"""Writes a throwaway configuration for an acceptance run, from the providers of
the install on this machine ($ZMORA_CONFIG, or ~/.zmora/config.json).

Usage: config.py OUT [--free-only] [--signed-out-first] [--claude BIN]
                 [--notify FILE] [--notes DIR] [--logins DIR DIR]"""
import argparse, json, os

a = argparse.ArgumentParser(usage=__doc__)
a.add_argument("out")
a.add_argument("--free-only", action="store_true", help="only servers of one's own")
a.add_argument("--signed-out-first", action="store_true", help="a login that does not work comes before each real one")
a.add_argument("--claude", help="run this instead of claude")
a.add_argument("--notify", help="program that is given each notice")
a.add_argument("--notes", help="notes folder for the person; People in it is private")
a.add_argument("--logins", nargs=2, help="only these two Claude folders, in this order")
o = a.parse_args()
c = json.load(open(os.environ.get("ZMORA_CONFIG") or os.path.expanduser("~/.zmora/config.json")))
me = next(p["name"] for p in c["people"] if p.get("owner"))
mine = {p["id"]: p for p in c["providers"] if p["owner"] == me and p["kind"] in ("claude-code", "local")}
if o.logins:
    found = [p for d in o.logins for p in mine.values() if os.path.realpath(p.get("login_dir", "")) == os.path.realpath(d)]
    if len(found) != 2:
        raise SystemExit("both folders have to be providers of this install")
    mine = {p["id"]: p for p in found}
if o.free_only:
    mine = {k: p for k, p in mine.items() if p["kind"] == "local"}
chains = {}
for tier, ch in c["chains"][me].items():
    steps = [s for s in ch["steps"] if s["provider"] in mine]
    if o.logins:
        steps.sort(key=lambda s: list(mine).index(s["provider"]))
    if o.signed_out_first and any(mine[s["provider"]]["kind"] == "claude-code" for s in steps):
        i = next(i for i, s in enumerate(steps) if mine[s["provider"]]["kind"] == "claude-code")
        steps.insert(i, dict(steps[i], provider="signed-out"))
    chains[tier] = dict(ch, steps=steps)
if o.signed_out_first:
    d = os.path.join(os.path.dirname(os.path.abspath(o.out)), "nobody")
    os.makedirs(d, exist_ok=True)
    mine["signed-out"] = dict(id="signed-out", name="Signed out", kind="claude-code", owner=me, account="nobody@example.com", login_dir=d, slots=1)
out = dict(people=[dict(name=me, owner=True, token_hash="0" * 64)], providers=list(mine.values()), chains={me: chains}, limits=c.get("limits", {}))
if o.notes:
    out["people"][0]["notes"] = dict(folder=o.notes, private=["People"], changelog="Changelog.md")
if o.claude:
    out["claude_bin"] = o.claude
if o.notify:
    out["notify"] = [o.notify]
json.dump(out, open(o.out, "w"))
