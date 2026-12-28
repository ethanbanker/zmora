# Choosing a model from what a provider really has, in a real browser against a real
# daemon. Usage: ui_models.py PROGRAM chromium|firefox|webkit [URL OF A MODEL SERVER]
# Without an address a small stand-in answers. Uses a data folder of its own.
import http.server, json, os, pathlib, socket, subprocess, sys, tempfile, threading, time

from playwright.sync_api import sync_playwright

H, E = os.path.abspath(sys.argv[1]), sys.argv[2]
SHOTS = pathlib.Path(__file__).resolve().parent.parent / ".shots"
SHOTS.mkdir(exist_ok=True)
res = []


def ok(n, c, x=""):
    res.append(bool(c))
    print("ok  " if c else "FAIL", n, x)


def port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class Stand(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        b = json.dumps({"data": [{"id": f"m-{i}", "context_length": 200000} for i in range(12)] + [{"id": "text-embedding-1"}]}).encode()
        self.send_response(200); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)

    def log_message(self, *a): pass


url = sys.argv[3] if len(sys.argv) > 3 else ""
if not url:
    s = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Stand)
    threading.Thread(target=s.serve_forever, daemon=True).start()
    url = f"http://127.0.0.1:{s.server_port}/v1"
with tempfile.TemporaryDirectory(prefix="um") as d, sync_playwright() as p:
    os.mkdir(d + "/home"); hp, wp = port(), port()
    log = open(d + "/log", "w")
    pr = subprocess.Popen([H, "up", "--data", d + "/data", "--work", d + "/work", "--hand", f"127.0.0.1:{hp}", "--web", f"127.0.0.1:{wp}"], stdout=log, stderr=log, env={**os.environ, "HOME": d + "/home"})
    try:
        end = time.time() + 30
        while not os.path.exists(d + "/data/web-token"):
            if time.time() > end or pr.poll() is not None: sys.exit(open(d + "/log").read()[-2000:])
            time.sleep(.1)
        base = f"http://127.0.0.1:{wp}"
        c = getattr(p, E).launch().new_context(viewport=dict(width=1280, height=950)); c.set_default_timeout(6000); pg = c.new_page(); errs = []
        pg.on("pageerror", lambda e: errs.append(str(e)))
        for _ in range(50):
            try: pg.goto(base + "/"); break
            except Exception: time.sleep(.2)
        pg.evaluate("document.querySelectorAll('details').forEach(d=>d.open=true)"); pg.fill("[name=token]", open(d + "/data/web-token").read().strip()); pg.keyboard.press("Enter")
        pg.wait_for_selector("[name=name]"); pg.fill("[name=name]", "Ada")
        with pg.expect_navigation(): pg.keyboard.press("Enter")
        pg.goto(base + "/providers/new?kind=local")
        pg.screenshot(path=str(SHOTS / "models-new.png"), full_page=True)
        pg.fill("#f-name", "home-gpu"); pg.fill("#f-url", url)
        with pg.expect_navigation(): pg.locator("form:has(#f-url) button.primary").last.click()
        print("    now at", pg.url.replace(base, ""))
        pg.goto(base + "/providers"); pg.screenshot(path=str(SHOTS / "models-page.png"), full_page=True)
        print(pg.inner_text("main")[:1500])
        pg.click("#chain-worker .chain-edit"); f = pg.locator("#edit-worker")
        if not f.locator(".step").count(): f.locator("button[value=add]").click()
        st = f.locator(".step").first
        opts = st.locator("[name=provider] option").evaluate_all("l=>l.map(o=>[o.value,o.textContent])"); print("   ", opts)
        st.locator("[name=provider]").select_option([v for v, t in opts if "steam" in t][0])
        st.locator(".pick-btn").click(); pg.wait_for_timeout(1500)
        names = st.locator("[role=option] b").all_inner_texts(); ok("the list is what the server has", len(names) > 0, names)
        pg.screenshot(path=str(SHOTS / "models-open.png"))
        pg.keyboard.press("Enter"); ok("a model is chosen", st.locator("[name=model]").input_value() != "", st.locator(".pick-btn").inner_text())
        st.locator(".more-set > summary").click(); st.locator("[name=typed]").fill("no-such-model")
        ok("a name it does not have is warned about", st.locator(".pick-warn").is_visible(), st.locator(".pick-warn").inner_text())
        pg.screenshot(path=str(SHOTS / "models-warn.png")); st.locator("[name=typed]").fill("")
        ok("and not when it is taken back", not st.locator(".pick-warn").is_visible())
        with pg.expect_navigation(): f.locator("button.primary").click()
        ok("saved", "home-gpu" in pg.locator("#chain-worker").inner_text(), pg.locator("#chain-worker").inner_text()[:200])
        ok("no script errors", not errs, errs)
    finally:
        pr.terminate(); pr.wait(20)
print(sum(res), "of", len(res)); sys.exit(not all(res))
