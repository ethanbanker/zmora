# The browser of a task, used by a person through the page itself: watch, answer, take over,
# sign in with the keyboard of a computer or in the field for a phone, and give it back.
# Usage: browser.py REPO FOLDER    (FOLDER is made and has to be new)
import http.server, json, os, re, subprocess, sys, threading, time, urllib.parse
from playwright.sync_api import sync_playwright

repo, at = sys.argv[1:]
os.makedirs(at + "/work")
WORD, B = "open sesame 5521", "http://127.0.0.1:7798"
STYLE = """<meta charset="utf-8"><meta name="viewport" content="width=device-width"><style>body{font:17px sans-serif;margin:0;background:#f4f1ea;color:#222}header{background:#184d3b;color:#fff;padding:18px 24px;font-size:22px}
main{max-width:520px;margin:32px auto;padding:0 20px}label{display:block;margin:16px 0}input{display:block;width:100%;box-sizing:border-box;padding:12px;font:inherit;margin-top:6px}button{padding:13px 22px;font:inherit;background:#184d3b;color:#fff;border:0}.t{height:1500px}</style><header>Garden shop</header><main>"""
got = []

class Shop(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def page(self, s, *head, code=200):
        self.send_response(code); self.send_header("Content-Type", "text/html")
        for k, v in head: self.send_header(k, v)
        self.end_headers(); self.wfile.write((STYLE + s).encode())
    def do_GET(self):
        path = self.path.split("?")[0]
        if path == "/": self.page("<title>Garden shop</title><h1>Gravel, 1.2 cubic metres</h1><form action=/order><label>Your name<input name=n></label><button>Order</button></form>")
        elif path == "/order": self.page("<title>Sign in</title><h1>Sign in to go on</h1><form action=/in method=post><label>Password<input type=password name=p></label><button>Sign in</button></form>")
        elif path == "/mine": self.page("<title>Your orders</title><h1>Order 77 is on its way</h1><p>It comes on Tuesday.</p><button onclick=\"document.title=confirm('Cancel order 77?')?'Cancelled':'Kept'\">Cancel order</button><div class=t></div><p>The end</p>" if "in=yes" in self.headers.get("Cookie", "") else "<title>No</title><h1>That is not the password</h1>")
        else: self.send_error(404)
    def do_POST(self):
        p = urllib.parse.parse_qs(self.rfile.read(int(self.headers["Content-Length"])).decode()).get("p", [""])[0]
        got.append(p); self.page("", ("Location", "/mine"), *([("Set-Cookie", "in=yes")] if p == WORD else []), code=303)

shop = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Shop)
threading.Thread(target=shop.serve_forever, daemon=True).start()
host = "127.0.0.1:%d" % shop.server_port
exe = at + "/zmora"
subprocess.run(["go", "build", "-ldflags=-X zmora/internal/hand.testReach=" + host, "-o", exe, "./cmd/zmora"], cwd=repo, check=True)
log = open(at + "/log", "w")
def start(*a): return subprocess.Popen([exe, *a], stdout=log, stderr=log)
def wait(what, f, s=20):
    end = time.time() + s
    while not f():
        assert time.time() < end, "waited for " + what
        time.sleep(.05)
hand = start("hand", "--dir", at + "/hand", "--work", at + "/work", "--addr", "127.0.0.1:7728", "--browser", "auto")
wait("the hand", lambda: os.path.exists(at + "/hand/token") and open(at + "/log").read())
time.sleep(1)
up = start("daemon", "--data", at + "/data", "--hand", "http://127.0.0.1:7728", "--hand-token-file", at + "/hand/token", "--fake-model", "--web", B[7:])
wait("the daemon", lambda: os.path.exists(at + "/data/web-token") and os.path.exists(at + "/data/zmora.sock"))
time.sleep(1)

def call(method, path, body=None):
    r = subprocess.run(["curl", "-sS", "--unix-socket", at + "/data/zmora.sock", "-X", method, "http://zmora" + path] + (["--data-binary", json.dumps(body)] if body is not None else []), capture_output=True, text=True, check=True)
    return json.loads(r.stdout)
def tool(name, **v): return {"action": {"kind": "tool", "tool": name, "input": v}}
def task():
    turns = [tool("browse", url=f"http://{host}/"),
        tool("browse_act", site=host, steps=[{"do": "type", "at": 1, "says": "Your name", "text": "Ada"}, {"do": "press", "at": 2, "says": "Order"}]),
        {"action": {"kind": "blocked", "reason": "The shop wants you to sign in. Please do that in the browser."}},
        tool("browse"), {"sleep_ms": 3000, "action": {"kind": "complete", "summary": "Order 77 comes on Tuesday.", "evidence": {"ran": "x"}}}]
    return call("POST", "/tasks", {"profile": "ada", "spec": {"goal": f"Order gravel from http://{host}/", "brief": json.dumps({"turns": turns}), "tier": "orchestrator", "scope": ["."], "output": "read-only",
        "verification": "by eye", "capabilities": ["read", "work", "web-read", "external-write"]}})["id"]

try:
    with sync_playwright() as p:
        b = p.chromium.launch()
        kept = None
        for size, v in dict(d=dict(viewport=dict(width=1280, height=900)), m=dict(viewport=dict(width=390, height=844), device_scale_factor=2, is_mobile=True, has_touch=True)).items():
            cx = b.new_context(**v, storage_state=kept); g = cx.new_page(); bad = []
            g.on("pageerror", lambda e: bad.append(str(e))); g.on("console", lambda m: bad.append(m.text) if m.type == "error" else None)
            shown = lambda n: g.screenshot(path=f"{at}/{n}_{size}.png")
            try:
                if not kept:
                    g.goto(B + "/login"); g.locator("input[name=token]").first.fill(open(at + "/data/web-token").read().strip()); g.keyboard.press("Enter"); g.wait_for_url(lambda u: "/login" not in u); g.wait_for_timeout(500)
                    if g.locator("input[name=name]").count(): g.locator("input[name=name]").first.fill("Ada"); g.keyboard.press("Enter"); g.wait_for_timeout(1500)
                    kept = cx.storage_state()
                id = task(); g.goto(f"{B}/tasks/{id}")
                g.locator("#stale button").or_(g.get_by_text("Do this on")).locator("visible=true").first.wait_for(timeout=15000)
                if g.locator("#stale button").is_visible(): g.locator("#stale button").click()
                g.get_by_text("Do this on").first.wait_for(timeout=15000); g.wait_for_selector("[data-peek] img[src]", timeout=8000); shown("ask")
                g.get_by_role("button", name="Yes, do it").first.click()
                t = time.time(); g.goto(f"{B}/tasks/{id}/browser"); g.wait_for_selector("[data-ask]:not([hidden])", timeout=20000); g.wait_for_selector("[data-shot][src]"); shown("watch")
                g.get_by_role("button", name="Take over").click(); g.wait_for_selector(".is-held"); g.wait_for_timeout(1500)
                st = lambda: g.evaluate("async()=>(await fetch(location.pathname+'/state')).json()")
                box = g.locator("[data-shot]").bounding_box(); tall = size == "m"
                y = .285
                press = lambda x, y: (g.touchscreen.tap if tall else g.mouse.click)(box["x"] + box["width"] * x, box["y"] + box["height"] * y)
                press(.5, y); t = time.time()
                wait("the field", lambda: st().get("focus") == "secret", 6)
                g.wait_for_selector("input[data-text][type=password]"); shown("field")
                if tall: g.locator("input[data-text]").fill(WORD); g.get_by_role("button", name="Enter", exact=True).click()
                else: g.keyboard.type(WORD); g.keyboard.press("Enter")
                wait("signed in", lambda: st().get("title") == "Your orders", 8); print(size, "typed and signed in: %.1f s" % (time.time() - t))
                g.wait_for_timeout(1200); shown("in")
                n = 0
                while st().get("title") == "Your orders" and n < 40: # a question of the page itself
                    press(.33 if not tall else .2, .20 + n * .02); n += 1; g.wait_for_timeout(150)
                    if st().get("dialog"): break
                g.wait_for_selector("[data-dialog]:not([hidden])"); shown("dialog"); g.get_by_role("button", name="Cancel", exact=True).click()
                wait("the answer", lambda: st().get("title") == "Kept", 6)
                g.get_by_role("button", name="Done, carry on").click(); g.wait_for_url(re.compile(f"/tasks/{id}$"))
                g.get_by_text("Order 77 comes on Tuesday.").first.wait_for(timeout=20000); g.reload(); g.wait_for_timeout(500); g.screenshot(path=f"{at}/story_{size}.png", full_page=True)
                wide = g.evaluate("document.documentElement.scrollWidth-innerWidth")
                assert not bad and wide <= 0, (bad, wide)
            except BaseException:
                shown("failed"); print(g.url, bad, g.inner_text("body")[:1500]); raise
        b.close()
    assert got == [WORD, WORD], got
    print("ok: watched, answered, taken over and given back, on a computer and on a phone")
finally:
    for x in (up, hand): x.terminate(); x.wait()
