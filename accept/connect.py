# Signing in to a connector as a person does it, in a real browser, at a service made with the
# SDK the protocol publishes: say no, say yes, choose a tool, let a task use it, remove it.
# Usage: connect.py REPO FOLDER PYTHON    (FOLDER is made and has to be new; PYTHON has mcp 2.x)
import json, os, subprocess, sys, time, urllib.error, urllib.request
from playwright.sync_api import sync_playwright

repo, at, py = sys.argv[1:]
os.makedirs(at + "/work")
B, S = "http://127.0.0.1:7798", "http://localhost:7799" # two sites, for the browser too
exe = at + "/zmora"
subprocess.run(["go", "build", "-o", exe, "./cmd/zmora"], cwd=repo, check=True)
log, said = open(at + "/log", "w"), open(at + "/service", "w")
def start(*a): return subprocess.Popen([exe, *a], stdout=log, stderr=log)
def wait(what, f, s=20):
    end = time.time() + s
    while not f():
        assert time.time() < end, "waited for " + what
        time.sleep(.05)
def up_at(url):
    try: urllib.request.urlopen(url, timeout=1)
    except urllib.error.HTTPError: pass
    except OSError: return False
    return True
service = subprocess.Popen([py, "-I", repo + "/accept/connect_service.py", "7799"], stdout=said, stderr=said)
hand = start("hand", "--dir", at + "/hand", "--work", at + "/work", "--addr", "127.0.0.1:7728", "--browser", "none")
wait("the hand", lambda: os.path.exists(at + "/hand/token")); time.sleep(1)
up = start("daemon", "--data", at + "/data", "--hand", "http://127.0.0.1:7728", "--hand-token-file", at + "/hand/token", "--fake-model", "--web", B[7:])

def task(words):
    turns = [{"action": {"kind": "tool", "tool": "orders_find_order", "input": {"words": words}}}, {"action": {"kind": "complete", "summary": "It comes on Tuesday.", "evidence": {"ran": "x"}}}]
    r = subprocess.run(["curl", "-sS", "--unix-socket", at + "/data/zmora.sock", "http://zmora/tasks", "--data-binary", json.dumps({"profile": "ada", "spec": {"goal": "Find the order", "brief": json.dumps({"turns": turns}),
        "tier": "orchestrator", "scope": ["."], "output": "read-only", "verification": "by eye", "capabilities": ["read", "work", "accounts"]}})], capture_output=True, text=True, check=True)
    return json.loads(r.stdout)["id"]
service_said = lambda w: open(at + "/service").read().count(w)

try:
    wait("the daemon", lambda: os.path.exists(at + "/data/zmora.sock") and up_at(B)); wait("the service", lambda: up_at(S))
    with sync_playwright() as p:
        b = p.chromium.launch(); kept = None
        for size, v in dict(d=dict(viewport=dict(width=1280, height=900)), m=dict(viewport=dict(width=390, height=844), device_scale_factor=2, is_mobile=True, has_touch=True)).items():
            cx = b.new_context(**v, storage_state=kept); g = cx.new_page(); g.set_default_timeout(12000); bad = []
            g.on("pageerror", lambda e: bad.append(str(e))); g.on("console", lambda m: bad.append(m.text) if m.type == "error" and "409" not in m.text and "favicon" not in m.location.get("url", "") else None)
            def shown(n):
                g.screenshot(path=f"{at}/{n}_{size}.png")
                w = g.evaluate("document.documentElement.scrollWidth-innerWidth"); assert w <= 0, (n, w)
            try:
                if not kept:
                    g.goto(B + "/login"); g.locator("input[name=token]").first.fill(open(at + "/data/web-token").read().strip()); g.keyboard.press("Enter"); g.wait_for_url(lambda u: "/login" not in u); g.wait_for_timeout(500)
                    if g.locator("input[name=name]").count(): g.locator("input[name=name]").first.fill("Ada"); g.keyboard.press("Enter"); g.wait_for_timeout(1500)
                    kept = cx.storage_state()
                def ask():
                    g.goto(B + "/accounts")
                    f = g.locator("form:has(input[name=speaks][value=mcp])")
                    if not f.locator("input[name=name]").is_visible(): g.locator("details:has(input[name=speaks][value=mcp]) > summary").last.click()
                    f.locator("input[name=name]").fill("Orders"); f.locator("input[name=base]").fill(S + "/mcp"); f.locator("input[name=local]").check()
                    f.locator("button").last.click(); l = g.get_by_role("link", name="Sign in at"); l.wait_for(); return l
                ask().click(); g.get_by_role("button", name="No", exact=True).click(); g.get_by_text("Not connected").first.wait_for(); shown("no")
                g.get_by_role("link", name="Back to your accounts").click(); g.wait_for_url(B + "/accounts")
                l = ask(); l.scroll_into_view_if_needed(); shown("ask"); l.click(); g.get_by_role("button", name="Allow").click(); g.wait_for_url(B + "/accounts"); g.get_by_text("Nothing is switched on yet").first.wait_for(); shown("tools")
                g.get_by_role("button", name="Use these").first.click(); g.get_by_text("1 tool by itself").first.wait_for(); shown("on")
                was = service_said("renewed"); id = task("gravel " + size); wait("the task", lambda: service_said("found gravel " + size) == 1)
                assert service_said("renewed") == was + 1, "its token lasts half a minute, so it is renewed first"
                g.goto(f"{B}/tasks/{id}"); g.get_by_text("It comes on Tuesday.").first.wait_for(timeout=20000)
                g.goto(B + "/accounts"); g.locator("details:has(form[action='/accounts/orders/remove']) > summary").last.click(); shown("remove")
                was = service_said("revoked"); g.locator("form[action='/accounts/orders/remove'] button").click(); wait("the end at the service", lambda: service_said("revoked") > was)
                assert not bad, bad
                print(size, "ok")
            except BaseException:
                g.screenshot(path=f"{at}/failed_{size}.png"); print(g.url, bad, g.inner_text("body")[:1500]); raise
        b.close()
    left = [f for f in ("keys.json", "config.json", "zmora.db", "zmora.db-wal") if os.path.exists(at + "/data/" + f) and any(w in open(at + "/data/" + f, "rb").read() for w in (b"signed-", b"again-"))]
    assert not left, left
    print("ok: refused, signed in, used, renewed and removed, on a computer and on a phone")
finally:
    for x in (up, hand, service): x.terminate(); x.wait()
