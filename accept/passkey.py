#!/usr/bin/env python3
"""Invites, services and passkeys in a real browser: python3 accept/passkey.py [SHOTS]

Builds a copy that asks a stand-in instead of Apple, Discord and Google, opens it
to the internet over HTTPS under a name, and walks the way in with Chromium's own
passkey code and a virtual authenticator. HTTPS matters: Apple's answer comes as a
form from another site, and browsers bring no cookie along with that otherwise.
Needs Go, openssl, and Python with playwright."""
import base64, hashlib, os, re, shutil, socket, subprocess, sys, tempfile, time, urllib.parse, urllib.request
from playwright.sync_api import sync_playwright

SHOTS = sys.argv[1] if len(sys.argv) > 1 else ""
if SHOTS:
    os.makedirs(SHOTS, exist_ok=True)
bad = 0


def check(what, ok, more=""):
    global bad
    bad += not ok
    print(("pass " if ok else "FAIL ") + what + (f"  {more}" if more and not ok else ""), flush=True)


def free():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); n = s.getsockname()[1]; s.close()
    return n


d = tempfile.mkdtemp(prefix="passkey")
port, fake, BIN = free(), f"127.0.0.1:{free()}", d + "/zmora"
subprocess.run(["go", "build", "-ldflags", f"-X zmora/internal/sso.testBase=http://{fake}", "-o", BIN, "./cmd/zmora"], check=True)
subprocess.run(["go", "build", "-o", d + "/serve", "./internal/sso/mock/serve"], check=True)
os.mkdir(d + "/work")
subprocess.run(["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-days", "2", "-subj", "/CN=zmora.test",
                "-addext", "subjectAltName=DNS:zmora.test", "-keyout", d + "/key.pem", "-out", d + "/cert.pem"], check=True, capture_output=True)


def pin(file):
    """What makes this one certificate, and those it signs, count as good."""
    der = subprocess.run(["openssl", "x509", "-in", file, "-pubkey", "-noout"], check=True, capture_output=True).stdout
    der = subprocess.run(["openssl", "pkey", "-pubin", "-outform", "der"], input=der, check=True, capture_output=True).stdout
    return base64.b64encode(hashlib.sha256(der).digest()).decode()


PIN = pin(d + "/cert.pem")
log = open(d + "/log", "w")
run = [subprocess.Popen([d + "/serve", fake, d + "/apple.p8"], stdout=log, stderr=log),
       subprocess.Popen([BIN, "up", "--data", d + "/data", "--work", d + "/work", "--web", f"127.0.0.1:{port}", "--cert", d + "/cert.pem", "--key", d + "/key.pem", "--hand", f"127.0.0.1:{free()}"], stdout=log, stderr=log)]
URL = f"https://zmora.test:{port}"
PHONE = dict(viewport={"width": 390, "height": 844}, is_mobile=True, has_touch=True, device_scale_factor=2, color_scheme="dark")


def cli(*a):
    p = subprocess.run([BIN, *a, "--data", d + "/data"], capture_output=True, text=True)
    return p.returncode, p.stdout + p.stderr


def link(*a):
    code, out = cli("invite", *a)
    m = re.search(r"http\S+/join#\S+", out)
    assert code == 0 and m, out
    return m.group(0)


def shot(page, name):
    if SHOTS:
        page.screenshot(path=f"{SHOTS}/{name}.png")


def device(b, **kw):
    """A browser with a place to keep passkeys, as a phone has."""
    c = b.new_context(**(kw or PHONE))
    page = c.new_page()
    page.on("console", lambda m: errors.append(m.text) if m.type == "error" else None)
    page.on("pageerror", lambda e: errors.append(str(e)))
    cdp = c.new_cdp_session(page)
    cdp.send("WebAuthn.enable")
    page.auth = cdp.send("WebAuthn.addVirtualAuthenticator", {"options": dict(protocol="ctap2", transport="internal", hasResidentKey=True, hasUserVerification=True, isUserVerified=True, automaticPresenceSimulation=True)})["authenticatorId"]
    page.cdp = cdp
    return page


def is_(kind, **who):
    urllib.request.urlopen(f"http://{fake}/{kind}/is?" + urllib.parse.urlencode(who)).read()


INSIDE = {  # windows inside apps, where passkeys do not work
    "Discord on an iPhone": "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148",
    "an iPad app": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko)",
    "an Android app": "Mozilla/5.0 (Linux; Android 15; Pixel 9; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/140.0.0.0 Mobile Safari/537.36",
    "Instagram": "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 Instagram 390.0.0.0",
}
SAFARI = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1"
BROWSERS = {
    "Safari, and what iMessage opens": SAFARI,
    "Chrome on an iPhone": SAFARI.replace("Version/18.5", "CriOS/140.0.0.0"),
    "Chrome on Android": INSIDE["an Android app"].replace("; wv", "").replace("Version/4.0 ", ""),
    "Firefox on Android": "Mozilla/5.0 (Android 15; Mobile; rv:140.0) Gecko/140.0 Firefox/140.0",
}


def inside(b):
    """Links opened inside another app: nothing begins there, and the link stays whole."""
    to, posts = link(), []

    def opens(ua, **kw):
        p = device(b, **PHONE, user_agent=ua, **kw)
        p.on("request", lambda r: posts.append(r.url) if r.method == "POST" else None)
        return p
    for app, ua in INSIDE.items():
        p = opens(ua)
        p.goto(to); p.wait_for_selector("[data-away]:not([hidden])", timeout=5000)
        text, want = p.inner_text("main"), "Chrome" if "Android" in ua else "Safari"
        check(f"{app}: it says to open {want}, and keeps the whole link", f"Open this in {want}" in text and p.inner_text("[data-away] code") == to == p.url and "not used up" in text, text)
        check(f"{app}: no service and no passkey is offered", not p.is_visible("[data-join]") and "Continue with" not in text)
        shot(p, "inside-" + want.lower())
        p.goto(URL + "/login")
        check(f"{app}: the same at sign-in", p.is_visible("[data-away]") and not p.is_visible("[data-pass=in]") and not p.locator(".svc").first.is_visible())
        p.context.close()
    check("inside an app nothing was sent", not posts, posts)
    for name, ua in BROWSERS.items():
        p = opens(ua)
        p.goto(to); p.wait_for_url("**/join/you", timeout=5000)
        check(f"{name}: goes straight on", p.locator("text=Continue with").count() == 3)
        p.context.close()
    # The app on the home screen of an iPhone calls itself what a window inside an app does.
    p = opens(INSIDE["Discord on an iPhone"])
    p.add_init_script("Object.defineProperty(navigator, 'standalone', {value: true})")
    p.goto(URL + "/login")
    check("the app on the home screen may sign in", p.is_visible("[data-pass=in]") and not p.is_visible("[data-away]"))
    p.context.close()
    # If the guess was wrong, one tap goes on, and it is not asked again.
    p = opens(INSIDE["Discord on an iPhone"])
    p.goto(to); p.click("[data-anyway]"); p.wait_for_url("**/join/you")
    check("trying it anyway goes on with the invite", p.locator("text=Continue with").count() == 3)
    # Giving up at the passkey, and an answer that never arrives.
    p.click("text=Go on without one"); p.wait_for_selector("input[name=name]"); p.fill("input[name=name]", "Finn")
    p.evaluate("() => { navigator.credentials.create = () => Promise.reject(new DOMException('no', 'NotAllowedError')); }")
    p.click("text=Make my passkey"); p.wait_for_selector("[data-says]:not([hidden])")
    check("giving up says that nothing was made", "No passkey was made" in p.inner_text("[data-says]"), p.inner_text("[data-says]"))
    p.context.close()
    p = opens(SAFARI)
    p.goto(to); p.click("text=Go on without one"); p.fill("input[name=name]", "Finn")
    p.route("**/pass/keep", lambda r: r.abort())
    p.click("text=Make my passkey"); p.wait_for_selector("[data-says]:not([hidden])")
    check("a broken connection says to try signing in", "may be saved already" in p.inner_text("[data-says]"), p.inner_text("[data-says]"))
    p.context.close()
    # The link copied out of the app, in a real browser, after all of that.
    p = opens(SAFARI)
    p.goto(to); p.click("text=Go on without one"); p.fill("input[name=name]", "Finn"); p.click("text=Make my passkey"); p.wait_for_url("**/codes")
    check("the same link then works in the browser", p.goto(URL + "/me").status == 200 and "/login" not in p.url, p.url)
    p.context.close()
    # Refused at the last moment: the device forgets the passkey it just made.
    late = link()
    p = opens(SAFARI)
    p.goto(late); p.click("text=Go on without one"); p.fill("input[name=name]", "Gus")
    p.route("**/pass/keep", lambda r: (cli("invite", "revoke", newest()), r.continue_()))
    p.click("text=Make my passkey"); p.wait_for_selector("[data-says]:not([hidden])")
    left = p.cdp.send("WebAuthn.getCredentials", {"authenticatorId": p.auth})["credentials"]
    check("taken back at the last moment: refused, and no dead passkey is left", "does not work" in p.inner_text("[data-says]") and not left, (p.inner_text("[data-says]"), len(left)))
    p.context.close()


def newest():
    """The invite made last."""
    import json
    return [i for i in json.load(open(d + "/data/accounts.json"))["invites"] if not i.get("used")][-1]["id"]


def home():
    """At home, without a domain: a .local name, Zmora's own certificate, and the number."""
    data, at = d + "/home", free()
    os.mkdir(d + "/homework")
    run.append(subprocess.Popen([BIN, "up", "--data", data, "--work", d + "/homework", "--web", f"127.0.0.1:{at}", "--hand", f"127.0.0.1:{free()}"], stdout=log, stderr=log))
    for _ in range(150):
        try:
            socket.create_connection(("127.0.0.1", at), 2).close(); break
        except OSError:
            time.sleep(0.1)
    url = f"https://zmora-home.local:{at}"
    z = lambda *a: subprocess.run([BIN, *a, "--data", data], capture_output=True, text=True)
    out = z("site", url)
    check("home: the address is taken after the certificate was made", out.returncode == 0, out.stdout + out.stderr)
    with sync_playwright() as pw:
        b = pw.chromium.launch(args=["--host-resolver-rules=MAP zmora-home.local 127.0.0.1", "--ignore-certificate-errors-spki-list=" + pin(data + "/phone-ca.pem")])
        p = device(b)
        p.goto(url + "/login"); shot(p, "home-login")
        p.click("text=Ask to sign in")  # nobody has a passkey yet, so the other ways are open
        out = z("allow", p.inner_text("[data-wait]").strip())
        check("home: the machine lets it in by number", out.returncode == 0, out.stdout + out.stderr)
        p.wait_for_selector("input[name=name]", timeout=10000)
        p.fill("input[name=name]", "Ada"); p.click("text=Continue")
        p.goto(url + "/")
        check("home: the first thing asked is a passkey", p.locator("text=Make my passkey").count() == 1, p.inner_text("body"))
        shot(p, "home-passkey")
        p.click("text=Make my passkey"); p.wait_for_url("**/codes"); p.click("text=I have saved them"); p.wait_for_load_state()
        p.goto(url + "/me"); p.click("text=Sign out here"); p.wait_for_selector("text=Sign in with your passkey")
        p.click("text=Sign in with your passkey"); p.wait_for_url(lambda u: "/login" not in u)
        check("home: signs in with the passkey", p.goto(url + "/me").status == 200 and "/login" not in p.url, p.url)
        b.close()


errors = []
try:
    for _ in range(150):
        try:
            socket.create_connection(("127.0.0.1", port), 2).close(); break
        except OSError:
            time.sleep(0.1)
    code, out = cli("site", URL, "--open")
    check("the site opens", code == 0, out)
    with sync_playwright() as pw:
        b = pw.chromium.launch(args=["--host-resolver-rules=MAP zmora.test 127.0.0.1", "--ignore-certificate-errors-spki-list=" + PIN])
        # The owner comes in from the machine's invite.
        ada = device(b, viewport={"width": 1200, "height": 850}, color_scheme="dark")
        ada.goto(link("--owner"))
        ada.wait_for_selector("input[name=name]")
        check("the secret of the link is gone from the address bar", "#" not in ada.url, ada.url)
        ada.fill("input[name=name]", "Ada"); ada.click("text=Make my passkey")
        ada.wait_for_url("**/codes")
        codes = re.findall(r"[A-Z2-7]{4}(?:-[A-Z2-7]{4}){3}", ada.inner_text("body"))
        check("a passkey is made, and ten recovery codes are shown", len(codes) == 10, ada.inner_text("body"))
        ada.click("text=I have saved them"); ada.wait_for_load_state()
        check("the owner is in", ada.goto(URL + "/access").status == 200)

        # Services are set up on the page.
        for kind, secret in (("apple", open(d + "/apple.p8").read()), ("discord", "the-secret"), ("google", "the-secret")):
            ada.goto(URL + "/access")
            form = f"form[action='/access/services/{kind}']"
            ada.click(f"details[data-key=svc-{kind}] > summary")
            ada.fill(form + " [name=id]", "zmora-client")
            if kind == "apple":
                ada.fill(form + " [name=team]", "TEAM123456"); ada.fill(form + " [name=key_id]", "KEY1234567")
            ada.fill(form + " [name=secret]", secret)
            ada.click(form + " button:not([type=button])"); ada.wait_for_load_state()
        body = ada.inner_text("body")
        check("three services are set up", body.count(": on") == 3, body)
        shot(ada, "access")

        for kind, name in (("apple", "Apple"), ("discord", "Discord"), ("google", "Google")):
            is_(kind, id=kind + "-7", email=f"{kind}@example.com", name="Cleo " + name)
            # The invite is made on the page, by an owner.
            ada.goto(URL + "/access"); ada.click("text=Make an invite link"); ada.wait_for_selector("code.long")
            to = re.search(r"http\S+/join#[\w-]+", ada.inner_text("body")).group(0)
            shot(ada, "invite-made")
            cleo = device(b)
            cleo.goto(to); cleo.wait_for_selector("text=Continue with")
            first = cleo.locator(".svc").first.inner_text()
            check(f"{name}: the invite asks who it is, Apple first", "Apple" in first, first)
            shot(cleo, "join")
            cleo.click(f"text=Continue with {name}")
            cleo.wait_for_selector("input[name=name]")
            check(f"{name}: comes back, and is not in without a passkey", "Make my passkey" in cleo.inner_text("body") and cleo.evaluate("fetch('/me').then(r => r.redirected)"))
            shot(cleo, "join-passkey")
            cleo.fill("input[name=name]", "Cleo-" + kind); cleo.click("text=Make my passkey")
            cleo.wait_for_url("**/codes"); shot(cleo, "codes")
            cleo.click("text=I have saved them"); cleo.wait_for_load_state()
            check(f"{name}: in, with a passkey", cleo.goto(URL + "/me").status == 200 and "/login" not in cleo.url and f"{kind}@example.com" in cleo.inner_text("body"), cleo.inner_text("body"))
            shot(cleo, "me")
            # Out, and in again with the passkey alone.
            cleo.click("text=Sign out here"); cleo.wait_for_selector("text=Sign in with your passkey")
            shot(cleo, "login")
            cleo.click("text=Sign in with your passkey"); cleo.wait_for_url(lambda u: "/login" not in u)
            check(f"{name}: signs in with the passkey", cleo.goto(URL + "/me").status == 200 and "/login" not in cleo.url, cleo.url)
            # Another device knows only the service: found, not let in.
            other = device(b)
            other.goto(URL + "/login"); other.click(f"text=Continue with {name}")
            other.wait_for_selector("text=Found your account")
            other.goto(URL + "/me")
            check(f"{name}: the service alone lets nobody in", "/login" in other.url, other.url)
            other.context.close(); cleo.context.close()

        inside(b)

        # A finger that is not recognised, and a passkey that is not there.
        eve = device(b)
        eve.goto(URL + "/login"); eve.click("text=Sign in with your passkey")
        eve.wait_for_selector("[data-says]:not([hidden])", timeout=70000)
        check("without a passkey it says what to do", len(eve.inner_text("[data-says]")) > 20 and "/login" in eve.url, eve.inner_text("[data-says]"))
        shot(eve, "no-passkey")
        # A recovery code leads to a new passkey and puts the old device out.
        eve.goto(URL + "/recover"); eve.fill("input[name=code]", codes[0].lower()); eve.click("text=Use the code")
        eve.wait_for_selector("text=Make my passkey"); eve.click("text=Make my passkey")
        eve.wait_for_url(lambda u: "/recover" not in u and "/passkey" not in u)
        check("a recovery code leads to a new passkey", eve.goto(URL + "/me").status == 200 and "/login" not in eve.url, eve.url)
        ada.goto(URL + "/me")
        check("the old device is out", "/login" in ada.url, ada.url)
        # The old passkey still opens its own device, until it is removed.
        ada.click("text=Sign in with your passkey"); ada.wait_for_url(lambda u: "/login" not in u)
        ada.goto(URL + "/me"); n = ada.locator("text=Remove").count()
        check("both passkeys are listed", n >= 2, n)
        shot(ada, "me-two")
        b.close()
    home()
    real = [e for e in errors if "status of 4" not in e and "ERR_FAILED" not in e]
    check("no errors in the browser", not real, real)
finally:
    for p in run:
        p.terminate()
    for p in run:
        p.wait()
    if bad:
        print("kept:", d)
    else:
        shutil.rmtree(d)
print("FAILED" if bad else "all passed")
sys.exit(bool(bad))
