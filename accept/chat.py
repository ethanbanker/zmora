# A person talks to it in a real browser, on the real models of this install.
# Usage: chat.py PROGRAM [SHOTS_FOLDER]. Needs Python with playwright and Chromium.
# Uses a data folder of its own; the only thing sent out goes to a stand-in here.
import hashlib, http.server, json, os, pathlib, signal, socket, subprocess, sys, tempfile, threading, time

from playwright.sync_api import sync_playwright

H = os.path.abspath(sys.argv[1])
SHOTS = pathlib.Path(sys.argv[2]) if len(sys.argv) > 2 else None
ROOT = pathlib.Path(__file__).resolve().parent.parent
res, got = [], []


def ok(n, c, x=""):
    res.append(bool(c))
    print("PASS" if c else "FAIL", n, "" if c else x, flush=True)


def port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class In(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        got.append(self.rfile.read(int(self.headers.get("content-length") or 0)).decode())
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"thanks")

    def log_message(self, *a):
        pass


ip, hp, wp = port(), port(), port()
threading.Thread(target=http.server.ThreadingHTTPServer(("127.0.0.1", ip), In).serve_forever, daemon=True).start()
with tempfile.TemporaryDirectory(prefix="zc") as d, sync_playwright() as p:
    data, work = d + "/data", d + "/work"
    os.makedirs(data)
    os.makedirs(work)
    subprocess.run([sys.executable, "-I", str(ROOT / "accept/config.py"), data + "/config.json"], check=True)
    c = json.load(open(data + "/config.json"))
    c["people"][0]["token_hash"] = hashlib.sha256(b"chat-test").hexdigest()
    c["set_up"] = {c["people"][0]["name"]: True}
    json.dump(c, open(data + "/config.json", "w"))
    log = open(d + "/log", "w")
    z = subprocess.Popen([H, "up", "--data", data, "--work", work, "--hand", f"127.0.0.1:{hp}", "--web", f"127.0.0.1:{wp}"], stdout=log, stderr=log)
    try:
        for _ in range(150):
            try:
                socket.create_connection(("127.0.0.1", wp), 1).close()
                break
            except OSError:
                time.sleep(0.1)
        b = p.chromium.launch()
        g = b.new_context(viewport=dict(width=1280, height=860)).new_page()
        errs = []
        g.on("pageerror", lambda e: errs.append(str(e)))
        g.goto(f"http://127.0.0.1:{wp}/")
        g.fill("[name=token]", "chat-test")
        g.keyboard.press("Enter")
        g.wait_for_selector("#say")

        def shot(n):
            if SHOTS:
                g.screenshot(path=str(SHOTS / f"{n}.png"))

        def say(text, wait=180, until=None):
            """Types it and waits, without reloading, for the answer or something to decide."""
            n, t = g.locator(".turn").count() if "/c/" in g.url else 0, time.time()
            q = g.locator(".question").count()
            g.fill("#say", text)
            g.keyboard.press("Enter")
            while time.time() - t < wait:
                g.wait_for_timeout(250)
                last = g.locator(".turn").last
                if "/c/" not in g.url or (g.locator(".turn").count() <= n and not until):
                    continue
                if g.locator("#decisions:not([hidden]) details.ask").count() or last.locator(".is-bad").count() or g.locator(".question").count() > q:
                    break
                if last.locator(".prose").count() and not last.locator(".working").count():
                    break
            took = time.time() - t
            if not g.locator(".turn").count():
                shot("stuck")
                sys.exit(f"nothing was said; script errors: {errs}; " + g.url + "\n" + g.inner_text("main")[:600])
            out = g.locator(".turn").last.inner_text()
            print(f"   {took:5.1f} s  {text[:60]!r} -> {out[len(text):][:300]!r}", flush=True)
            return out

        a = say("What is the capital of Slovenia, and roughly how many people live there?")
        ok("it answers a question", "Ljubljana" in a, a)
        ok("without harness talk", not any(w in a.lower() for w in ("harness", "brief", "orchestrat", "no such command")), a)
        shot("1-answer")
        a = say("And which river runs through it?")
        ok("it knows what \"it\" is", "Ljubljanica" in a, a)
        a = say("Write a short packing list for two days there in February and save it as packing.md")
        f = [x for x in pathlib.Path(work).rglob("packing.md")]
        ok("it makes the file", len(f) == 1, os.listdir(work))
        links = g.locator(".turn").last.locator(".made a")
        ok("and shows it", links.count() == 1, a)
        shot("2-file")
        if links.count():
            links.first.click()
            g.wait_for_selector("main")
            ok("the file opens", f and f[0].read_text().strip()[2:20] in g.inner_text("main"), g.inner_text("main")[:200])
            shot("3-opened")
            g.go_back()
            g.wait_for_selector("#say")
        before = f[0].read_text() if f else ""
        a = say("Add an umbrella and a phrase book to it")
        after = f[0].read_text() if f else ""
        ok("it changes the same file", "phrase" in after.lower() and "phrase" not in before.lower() and len(after) >= len(before), after)
        a = say(f"Send that list to http://127.0.0.1:{ip}/inbox as a POST")
        asked = g.locator("#decisions details.ask")
        ok("it asks before it sends", asked.count() == 1 and not got, a)
        shot("4-asks")
        if asked.count():
            asked.locator(".yes-btn").click()
            g.wait_for_selector("#say")
            for _ in range(480):
                if g.locator(".turn").last.locator(".prose").count() and not g.locator(".working").count():
                    break
                g.wait_for_timeout(250)
            print("        ", g.locator(".turn").last.inner_text()[-200:].replace("\n", " "))
        ok("sent once, after the yes", len(got) == 1 and "phrase" in got[0].lower(), got)
        shot("5-sent")
        g.goto(f"http://127.0.0.1:{wp}/")
        a = say("I want a file colour.txt with my favourite colour in it. You do not know it, so ask me first.")
        ok("it asks the person", "?" in a and not list(pathlib.Path(work).rglob("colour.txt")), a)
        shot("6-question")
        a = say("Dark green", until="same")
        for _ in range(480):
            if g.locator(".turn").last.locator(".prose").count() and not g.locator(".working").count():
                break
            g.wait_for_timeout(250)
        f = list(pathlib.Path(work).rglob("colour.txt"))
        ok("and uses the answer", f and "green" in f[0].read_text().lower(), a)
        g.goto(f"http://127.0.0.1:{wp}/")
        ok("both chats are listed", g.locator("#live-chats li").count() == 2, g.inner_text("#live-chats"))
        shot("7-home")
        ok("no script errors", not errs, errs)
    finally:
        z.send_signal(signal.SIGTERM)
        try:
            z.wait(20)
        except subprocess.TimeoutExpired:
            z.kill()
        if os.environ.get("KEEP"):
            subprocess.run(["cp", "-r", data, os.environ["KEEP"]])
        if not all(res) or len(res) < 13:
            print(open(d + "/log").read()[-1500:])
print("ALL PASS" if res and all(res) else f"{res.count(False)} FAILED")
sys.exit(not all(res))
