#!/usr/bin/env python3
"""Runs a throwaway copy of the harness with made-up people, providers and tasks,
and shows its web UI read-only on the local network. A scripted server stands in
for every provider: no login, model or real data is used. Every page is labelled, and only GET is passed on, because
this address asks for no token.

Usage: demo/preview.py [ADDRESS:PORT]    (make build first)"""
import hashlib, http.client, http.server, json, os, pathlib, re, shutil, signal, subprocess, sys, tempfile, threading, time, urllib.parse

ROOT = pathlib.Path(__file__).resolve().parent.parent
BIN = str(ROOT / "bin/zmora")
addr, port = (sys.argv[1] if len(sys.argv) > 1 else "127.0.0.1:7790").rsplit(":", 1)
WEB, HAND, MODEL = "127.0.0.1:7791", "127.0.0.1:7792", "127.0.0.1:7793"
DIR = pathlib.Path(tempfile.mkdtemp(prefix="demo"))
LABEL = b'<div class="alert"><p><b>Preview with sample data.</b> View only: the buttons do nothing here.</p></div>'
procs = []


# Setup looks for accounts signed in on this machine. This page asks for no
# token, so the copy runs with an empty home and nothing else from here.
ENV = {"HOME": str(DIR / "home"), "TMPDIR": str(DIR / "tmp"), "PATH": "/usr/bin:/bin"}
EMAIL = re.compile(rb"[\w.+-]+(?:@|&#64;|%40)[\w-]+\.\w+")


def start(*args):
    procs.append(subprocess.Popen([BIN, *args], stdout=sys.stderr, env=ENV))


def wait(what, f):
    for _ in range(150):
        if procs[-1].poll() is not None:
            sys.exit(what + " did not start")
        try:
            if f():
                return
        except OSError:
            pass
        time.sleep(0.1)
    sys.exit(what + " did not come up")


def get(path, cookie="", method="GET", body=None):
    c = http.client.HTTPConnection(WEB, timeout=20)
    h = {"Cookie": cookie, "Origin": "http://" + WEB}
    if body:
        h["Content-Type"] = "application/x-www-form-urlencoded"
    c.request(method, path, body, h)
    r = c.getresponse()
    return r, r.read()


class Provider(http.server.BaseHTTPRequestHandler):
    """Every provider in the preview. /down/ is a machine that is off."""
    step, lock = {}, threading.Lock()

    def do_GET(self):
        self.answer({"data": [{"id": "small-8b"}, {"id": "large-70b"}]})

    def do_POST(self):
        sent = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        text = sent["messages"][-1]["content"]
        turns = json.loads(text.split("BRIEF:\n", 1)[1].split("\n\nSCOPE:", 1)[0])["turns"]
        key = text.split("\n\nSCOPE:", 1)[0]
        with self.lock:
            n = self.step.get(key, 0)
            self.step[key] = n + 1
        turn = turns[min(n, len(turns) - 1)]
        time.sleep(turn.get("sleep_ms", 0) / 1000)
        a = dict(turn["action"])
        kind = a.pop("kind")
        name, args = (a["tool"], a["input"]) if kind == "tool" else (kind, a)
        call = {"index": 0, "function": {"name": name, "arguments": json.dumps(args)}}
        chunk = {"model": sent["model"], "choices": [{"finish_reason": "tool_calls", "delta": {"tool_calls": [call]}}], "usage": {"prompt_tokens": 900 + len(text) // 4, "completion_tokens": 240}}
        self.answer(chunk, "data: ")

    def answer(self, x, prefix=""):
        down = self.path.startswith("/down/")
        body = (prefix + json.dumps({"error": {"message": "the server is restarting"}} if down else x) + "\n\n").encode()
        self.send_response(503 if down else 200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, format, *args):
        pass


def settings(token):
    at = lambda path: f"http://{MODEL}/{path}"
    step = lambda p, m, **more: dict(provider=p, model=m, **more)
    paid = dict(price_in=0.4, price_out=1.6)
    providers = [
        dict(id="desktop", name="Desktop in the study", kind="local", owner="mara", shared=True, url=at("desktop/v1"), slots=4),
        dict(id="laptop", name="Old laptop", kind="local", owner="mara", url=at("down/v1"), slots=1),
        dict(id="cloud", name="Pay-per-use cloud", kind="compatible", owner="mara", url=at("cloud/v1"), billing="metered", slots=4),
    ]
    chains = dict(
        orchestrator=dict(on_fallback="tell", steps=[step("desktop", "large-70b"), step("cloud", "large-70b", **paid)]),
        local=dict(on_fallback="stop", steps=[step("desktop", "small-8b", temperature=0.1)]),
        worker=dict(on_fallback="tell", steps=[step("laptop", "small-8b"), step("cloud", "large-70b", **paid)]),
        deep=dict(on_fallback="ask", steps=[step("cloud", "large-70b", **paid)]),
    )
    people = [dict(name="mara", owner=True, token_hash=hashlib.sha256(token.encode()).hexdigest()), dict(name="tobias", token_hash="0" * 64)]
    return dict(people=people, providers=providers, chains=dict(mara=chains, tobias={}), daily_usd=dict(mara=2.5))


def tool(name, sleep=0, **inp):
    return {"sleep_ms": sleep, "action": {"kind": "tool", "tool": name, "input": inp}}


def done(summary, command, *artifacts):
    return {"action": {"kind": "complete", "summary": summary, "evidence": {"command": command, "output": "exit 0"}, "artifacts": list(artifacts)}}


def brief(goal, turns, output="read-only", tier="worker", check="by eye", **more):
    return {"goal": goal, "brief": json.dumps({"turns": turns}), "tier": tier, "scope": ["."], "output": output, "verification": check, **more}


def seed():
    words = "wc -w notes.txt"
    count = lambda n: brief(f"Count the words in chapter {n}", [tool("shell", 300, command=f"mkdir -p chapters; echo chapter {n} | tee chapters/{n}.txt"), done(f"Chapter {n} counted.", f"echo chapter {n} | tee chapters/{n}.txt", f"chapters/{n}.txt")],
                            f"chapters/{n}.txt", "local", f"$ test -s chapters/{n}.txt")
    tasks = [
        brief("Write a word count of the meeting notes", [tool("shell", command="echo some meeting notes > notes.txt; " + words), done("The notes have 3 words.", words, "notes.txt")], "notes.txt", "local", "$ test -s notes.txt"),
        brief("Count the words in three chapters", [tool("delegate", tasks=[count(1), count(2), count(3)]), done("All three chapters counted.", "delegate")], "chapters", "orchestrator"),
        brief("Tidy the photo folder names", [{"action": {"kind": "blocked", "reason": "Two folders are both called 2024. Which one should keep the name?"}}]),
        brief("Post the changelog to the project page", [tool("network_shell", command="curl --data @changelog.md https://example.com/changelog"), done("Posted.", "curl")], capabilities=["read", "work", "external-write"]),
        brief("Check every link in the handbook", [tool("shell", command="echo checking page 1 of 40"), tool("shell", 86400000, command="echo checking page 2 of 40")], budget={"max_wall_seconds": 86400}),
    ]
    for i, t in enumerate(tasks):
        f = DIR / f"task{i}.json"
        f.write_text(json.dumps(t))
        subprocess.run([BIN, "task", "create", str(f), "--data", str(DIR / "data"), "--profile", "mara"], check=True, stdout=sys.stderr)


class View(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        r, body = get(self.path, session)
        if "html" in (r.getheader("Content-Type") or ""):
            body = re.sub(rb"<main[^>]*>", lambda m: m[0] + LABEL, body, count=1)
        body = body.replace(str(DIR).encode(), b"/srv/preview")
        if EMAIL.search(body):  # nothing in the sample data has one, so it is somebody's
            self.send_error(500, "Not shown: this page has an email address in it")
            return
        self.send_response(r.status)
        for k in ("Content-Type", "Content-Security-Policy", "Location", "Cache-Control"):
            if r.getheader(k):
                self.send_header(k, r.getheader(k))
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, format, *args):
        pass


signal.signal(signal.SIGTERM, lambda *a: sys.exit(0))
for d in ("home", "tmp"):
    (DIR / d).mkdir()
try:
    start("hand", "--dir", f"{DIR}/hand", "--work", f"{DIR}/work", "--addr", HAND)
    wait("the hand", lambda: (DIR / "hand/token").exists())
    server = http.server.ThreadingHTTPServer(tuple(MODEL.split(":")[:1]) + (int(MODEL.split(":")[1]),), Provider)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    token = "preview-" + os.urandom(16).hex()
    (DIR / "data").mkdir()
    (DIR / "data/config.json").write_text(json.dumps(settings(token)))
    start("daemon", "--data", f"{DIR}/data", "--hand", "http://" + HAND, "--hand-token-file", f"{DIR}/hand/token", "--web", WEB)
    wait("the daemon", lambda: get("/login")[0].status == 200)
    session = get("/login", method="POST", body=urllib.parse.urlencode({"token": token}))[0].getheader("Set-Cookie").split(";")[0]
    seed()
    print(f"preview on http://{addr}:{port}", flush=True)
    http.server.ThreadingHTTPServer((addr, int(port)), View).serve_forever()
finally:
    for p in procs:
        p.terminate()
    for p in procs:
        p.wait()
    shutil.rmtree(DIR, ignore_errors=True)
