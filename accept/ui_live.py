# Live output of a running command, in a real browser against a real daemon with a
# scripted model. Usage: ui_live.py PROGRAM chromium|firefox|webkit
# Needs Python with playwright and its browsers. Uses a data folder of its own.
import json, os, pathlib, re, signal, socket, subprocess, sys, tempfile, time

from playwright.sync_api import sync_playwright

H, E = os.path.abspath(sys.argv[1]), sys.argv[2]
SHOTS = pathlib.Path(__file__).resolve().parent.parent / ".shots"
SHOTS.mkdir(exist_ok=True)
res = []


def ok(n, c, x=""):
    res.append(bool(c))
    print("ok  " if c else "FAIL", n, "" if c else x)


def port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def until(f, s=15):
    end = time.time() + s
    while time.time() < end:
        try:
            if f():
                return True
        except Exception:
            pass
        time.sleep(0.1)
    return False


with tempfile.TemporaryDirectory(prefix="ul") as d, sync_playwright() as p:
    data, hd, work = d + "/data", d + "/hand", d + "/work"
    os.mkdir(work)
    hp, wp = port(), port()
    log = open(d + "/log", "w")
    ps = [subprocess.Popen([H, "hand", "--dir", hd, "--work", work, "--addr", f"127.0.0.1:{hp}"], stdout=log, stderr=log)]
    try:
        until(lambda: os.path.exists(hd + "/token"))
        ps.append(subprocess.Popen([H, "daemon", "--data", data, "--hand", f"http://127.0.0.1:{hp}", "--hand-token-file", hd + "/token", "--fake-model", "--web", f"127.0.0.1:{wp}"], stdout=log, stderr=log))
        if not until(lambda: os.path.exists(data + "/web-token") and socket.create_connection(("127.0.0.1", wp), 1).close() is None):
            sys.exit("it did not start:\n" + open(d + "/log").read()[-2000:])
        base = f"http://127.0.0.1:{wp}"
        b = getattr(p, E).launch()
        c = b.new_context(viewport=dict(width=1280, height=900))
        pg, errs = c.new_page(), []
        pg.on("pageerror", lambda e: errs.append(str(e)))
        pg.goto(base + "/")
        pg.fill("[name=token]", open(data + "/web-token").read().strip())
        pg.keyboard.press("Enter")
        pg.wait_for_selector("[name=name]")
        pg.fill("[name=name]", "Ada")
        pg.keyboard.press("Enter")
        pg.wait_for_selector("[name=name]", state="detached")

        def task(cmd):
            turns = [dict(action=dict(kind="tool", tool="shell", input=dict(command=cmd, timeout_s=120))), dict(action=dict(kind="complete", summary="done", evidence=dict(ran="all steps")))]
            f = d + "/brief.json"
            json.dump(dict(goal="Count slowly", brief=json.dumps(dict(turns=turns)), tier="orchestrator", scope=["."], output="read-only", verification="by eye"), open(f, "w"))
            out = subprocess.run([H, "task", "create", f, "--data", data], capture_output=True, text=True)
            m = re.search(r"t_[0-9a-f]+", out.stdout)
            return m.group(0) if m else sys.exit("no task: " + out.stdout + out.stderr)

        # Four lines a second. A running command does not see what others write, so it ends by the clock.
        go = "seq 1 200; for n in $(seq 201 %d); do echo $n; sleep .25; done; echo the very end"
        pg.goto(base + "/tasks/" + task(go % 360))
        pre = "[data-tail] pre"
        pg.wait_for_selector(pre, timeout=15000)
        text = lambda: pg.inner_text(pre)
        last = lambda: int(text().split()[-1])
        atend = lambda: pg.evaluate("(()=>{const c=document.querySelector('[data-tail] pre');return c.scrollHeight-c.scrollTop-c.clientHeight<8})()")
        ok("it scrolls", pg.evaluate("(()=>{const c=document.querySelector('[data-tail] pre');return c.scrollHeight>c.clientHeight+100})()"))
        a = last()
        ok("new lines come by themselves", until(lambda: last() > a + 4), text()[-60:])
        ok("it follows the end", atend())
        pg.screenshot(path=str(SHOTS / "live.desktop.dark.png"))

        # Reading further up: nothing moves, and it says so.
        pg.evaluate("document.querySelector('[data-tail] pre').scrollTop=300")
        pg.wait_for_timeout(2500)
        a, t = last(), pg.evaluate("document.querySelector('[data-tail] pre').scrollTop")
        pg.wait_for_timeout(3000)
        ok("scrolled up: the text stays", last() == a and t == 300 and pg.evaluate("document.querySelector('[data-tail] pre').scrollTop") == 300, (a, last(), t))
        ok("and says so", pg.locator("[data-held]").is_visible())
        pg.evaluate("(()=>{const c=document.querySelector('[data-tail] pre');c.scrollTop=c.scrollHeight})()")
        ok("back at the end it follows again", until(lambda: last() > a + 8 and atend() and not pg.locator("[data-held]").is_visible()))

        # Selecting: the selection lives.
        pg.evaluate("(()=>{const n=document.querySelector('[data-tail] pre').firstChild,r=document.createRange();r.setStart(n,0);r.setEnd(n,11);const s=getSelection();s.removeAllRanges();s.addRange(r)})()")
        want = pg.evaluate("getSelection().toString()")
        pg.wait_for_timeout(3500)
        ok("a selection is kept", want and pg.evaluate("getSelection().toString()") == want, pg.evaluate("getSelection().toString()"))
        ok("and it says why nothing moves", pg.locator("[data-held]").is_visible())
        pg.evaluate("getSelection().removeAllRanges()")

        # By keyboard: the box takes the focus and keeps it.
        pg.focus(pre)
        a = last()
        until(lambda: last() > a + 4)
        ok("focus is kept", pg.evaluate("document.activeElement.matches('[data-tail] pre')"))

        # It ends while somebody looks.
        ok("the result takes its place", until(lambda: pg.locator("[data-tail]").count() == 0 and "the very end" in pg.inner_text("main"), 45))
        out = "details.out pre"
        ok("open, and at its end", pg.locator(out).first.is_visible() and pg.evaluate("(()=>{const c=document.querySelector('details.out pre');return c.scrollHeight-c.scrollTop-c.clientHeight<8})()"))
        ok("no script errors", not errs, errs)
        c.close()

        # Without JavaScript: what it was at load.
        c = b.new_context(java_script_enabled=False, storage_state=None)
        pg = c.new_page()
        pg.goto(base + "/login")
        tok = subprocess.run([H, "token", "ada", "--data", data], capture_output=True, text=True).stdout
        pg.fill("[name=token]", re.search(r"\S{24,}", tok).group(0))
        pg.keyboard.press("Enter")
        pg.wait_for_selector("[name=token]", state="detached")
        i = task(go % 240)
        ok("without JavaScript it is shown at load", until(lambda: (pg.goto(base + "/tasks/" + i), pg.locator(pre).count() == 1)[1]))
        c.close()
        b.close()
    finally:
        for x in reversed(ps):
            x.send_signal(signal.SIGTERM)
        for x in ps:
            try:
                x.wait(10)
            except subprocess.TimeoutExpired:
                x.kill()
print(E, sum(res), "of", len(res))
sys.exit(0 if res and all(res) else 1)
