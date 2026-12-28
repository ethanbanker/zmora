#!/usr/bin/env python3
"""Signing in on a private network, in real browsers: python3 accept/signin.py ZMORA_BINARY [SHOTS]

A phone asks and shows a number; the machine lets the first one in, and then that
one lets in the next. No token or code is typed anywhere."""
import os, shutil, socket, subprocess, sys, tempfile, time, urllib.request
from playwright.sync_api import sync_playwright

BIN = os.path.abspath(sys.argv[1])
SHOTS = sys.argv[2] if len(sys.argv) > 2 else ""
bad = 0


def check(what, ok, more=""):
    global bad
    bad += not ok
    print(("pass " if ok else "FAIL ") + what + (f"  {more}" if more and not ok else ""), flush=True)


def free():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); n = s.getsockname()[1]; s.close()
    return n


d = tempfile.mkdtemp(prefix="signin")
port = free()
os.mkdir(d + "/work")
log = open(d + "/log", "w")
p = subprocess.Popen([BIN, "up", "--data", d + "/data", "--work", d + "/work", "--web", f"0.0.0.0:{port}", "--hand", f"127.0.0.1:{free()}"], stdout=log, stderr=log)
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.connect(("192.0.2.1", 9)); host = s.getsockname()[0]; s.close()
URL = f"http://{host}:{port}"
PHONE = dict(viewport={"width": 390, "height": 844}, is_mobile=True, has_touch=True, device_scale_factor=2, color_scheme="dark",
             user_agent="Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Mobile/15E148 Safari/604.1")


def shot(page, name):
    if SHOTS:
        page.screenshot(path=f"{SHOTS}/{name}.png")


try:
    for _ in range(100):
        try:
            urllib.request.urlopen(URL + "/login", timeout=2).read(); break
        except OSError:
            time.sleep(0.1)
    with sync_playwright() as pw:
        b = pw.chromium.launch()
        first = b.new_context(**PHONE).new_page()
        first.goto(URL)
        shot(first, "signin")
        first.click("text=Ask to sign in")
        number = first.inner_text("[data-wait]").strip()
        check("the phone shows a number and what to do with it", len(number) == 7 and "allow " + number in first.inner_text("body"), number)
        shot(first, "asking-first")
        out = subprocess.run([BIN, "allow", number, "--data", d + "/data"], capture_output=True, text=True)
        check("the machine lets it in and says which device it is", out.returncode == 0 and "Safari on iPhone" in out.stdout, out.stdout + out.stderr)
        first.wait_for_selector("input[name=name]", timeout=10000)
        check("the waiting page goes on by itself, to the first step", True)
        first.fill("input[name=name]", "Ada"); first.click("text=Continue")
        first.goto(URL + "/setup?step=done")

        second = b.new_context(viewport={"width": 1200, "height": 850}, color_scheme="dark").new_page()
        second.goto(URL); second.click("text=Ask to sign in")
        number = second.inner_text("[data-wait]").strip()
        shot(second, "asking")
        first.goto(URL + "/phone")
        shot(first, "phone-page")
        first.fill("input[name=number]", number); first.click("#home >> text=Continue")
        first.wait_for_selector("text=Let this device in?")
        check("the first is asked, with the number and the device", number in first.inner_text("body") and "Chrome on Linux" in first.inner_text("body"))
        shot(first, "let-in")
        first.click("text=Yes, let it in")
        second.wait_for_url(lambda u: "/login" not in u, timeout=10000)
        check("the second is signed in", second.locator("form[action='/login']").count() == 0, second.url)

        third = b.new_context().new_page()
        third.goto(URL); third.click("text=Ask to sign in")
        number = third.inner_text("[data-wait]").strip()
        first.goto(URL + "/phone"); first.fill("input[name=number]", number); first.click("#home >> text=Continue"); first.click("text=No, turn it away")
        third.wait_for_selector("text=Turned away", timeout=10000)
        check("the third is turned away", True)
        b.close()
finally:
    p.terminate(); p.wait(20)
    shutil.rmtree(d, ignore_errors=True)
sys.exit(bad > 0)
