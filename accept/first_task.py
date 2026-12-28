# From nothing to a first finished task, as somebody new does it: build with empty caches,
# start, and go through the pages in a browser. It prints how long each part took, and what
# a person has to do in it: clicks, fields, words on the page. The time a person needs to
# read is not in it.
# Usage: first_task.py REPO FOLDER MODEL_URL MODEL    (FOLDER is made and has to be new)
import os, re, subprocess, sys, time
from playwright.sync_api import sync_playwright

repo, at, url, model = sys.argv[1:]
os.makedirs(at + "/work")
exe, B = at + "/zmora", "http://127.0.0.1:7797"
rows, last = [], time.time()
did = dict(clicks=0, fields=0, words=0)
def part(name):
    global last
    rows.append((name, time.time() - last, dict(did))); did.update(clicks=0, fields=0, words=0); last = time.time()

if os.environ.get("BUILD", "1") == "1":
    env = dict(os.environ, GOCACHE=at + "/cache", CGO_ENABLED="0")
    subprocess.run(["go", "build", "-trimpath", "-ldflags=-s -w", "-o", exe, "./cmd/zmora"], cwd=repo, env=env, check=True)
    part("build, nothing compiled before")
else:
    exe = repo + "/bin/zmora"
log = open(at + "/log", "w")
up = subprocess.Popen([exe, "up", "--data", at + "/data", "--work", at + "/work", "--web", B[7:], "--hand", "127.0.0.1:7727"], stdout=log, stderr=log)
try:
    while "web UI on" not in open(at + "/log").read() or not os.path.exists(at + "/data/zmora.sock"):
        assert up.poll() is None and time.time() - last < 60, open(at + "/log").read()
        time.sleep(.05)
    code = re.search(r"[A-Z0-9]{4}-[A-Z0-9]{4}", subprocess.run([exe, "code", "--data", at + "/data"], capture_output=True, text=True).stdout).group()
    part("start, and the code")
    with sync_playwright() as p:
        b = p.chromium.launch(); g = b.new_context(viewport=dict(width=1280, height=900)).new_page()
        def see(): g.wait_for_load_state(); did["words"] += len(g.inner_text("main").split())
        def fill(sel, text): g.locator(sel).locator("visible=true").first.fill(text); did["fields"] += 1
        def click(name, role="button"):
            g.locator("main").get_by_role(role, name=name).locator("visible=true").first.click(); did["clicks"] += 1; see()
        try:
            g.goto(B); see(); fill("input[name=token]", code); click("Begin"); part("sign in")
            fill("input[name=name]", "Mara"); click("Continue"); part("a name")
            click(re.compile("^Local model server"), "link"); fill("[name='field:url']", url); click(re.compile("^(Test|Add|Save|Connect|Check)")); part("what does the thinking")
            if not g.locator("select[name=most]").count(): click(re.compile("^Continue"), "link")
            assert model in g.locator("select[name=most]").input_value(), g.locator("select[name=most]").input_value()
            click("Use these"); part("which model")
            if g.get_by_text("How much may it spend?").count(): click(re.compile("^(Skip|Continue)"), "link")
            click("Start your first chat"); part("budget, skipped")
            fill("textarea", "Look at the folder and make a file hello.txt in it with one friendly sentence for my sister Ida, who turns 40 today.")
            g.keyboard.press("Enter"); did["clicks"] += 1
            end = time.time() + 300
            while not os.path.exists(at + "/work/mara/hello.txt") and not os.path.exists(at + "/work/hello.txt") and time.time() < end:
                time.sleep(.25)
            see(); part("the first task: the file is there")
            g.wait_for_timeout(3000); g.screenshot(path=at + "/end.png")
        except BaseException:
            g.screenshot(path=at + "/failed.png"); print(g.url, g.inner_text("main")[:3000]); raise
        finally: b.close()
finally:
    up.terminate(); up.wait()
for n, s, d in rows: print(f"{s:7.1f} s  {d['clicks']} clicks, {d['fields']} fields, {d['words']} words  {n}")
print(f"{sum(s for _, s, _ in rows):7.1f} s  {sum(d['clicks'] for *_, d in rows)} clicks, {sum(d['fields'] for *_, d in rows)} fields, {sum(d['words'] for *_, d in rows)} words  in all")
print(subprocess.run(f"find {at}/work -type f | head; find {at}/work -name hello.txt -exec cat {{}} +", shell=True, capture_output=True, text=True).stdout)
