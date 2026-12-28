#!/usr/bin/env python3
"""The page as an app on a phone: python3 accept/phone.py ZMORA_BINARY

Runs a throwaway install and drives it with a phone-sized Chromium (Playwright).
It checks everything except what only Apple's phone and push service can show:
that a real iPhone installs the certificate, and that a notice reaches it."""
import base64, hashlib, http.client, json, os, re, shutil, socket, ssl, subprocess, sys, tempfile, time, urllib.request
from playwright.sync_api import sync_playwright

BIN = os.path.abspath(sys.argv[1])
bad = 0


def check(what, ok, more=""):
    global bad
    bad += not ok
    print(("pass " if ok else "FAIL ") + what + (f"  {more}" if more and not ok else ""), flush=True)


d = tempfile.mkdtemp(prefix="phone")
s = socket.socket(); s.bind(("127.0.0.1", 0)); port = s.getsockname()[1]; s.close()
s = socket.socket(); s.bind(("127.0.0.1", 0)); hport = s.getsockname()[1]; s.close()
os.mkdir(d + "/work")
log = open(d + "/log", "w")
run = lambda: subprocess.Popen([BIN, "up", "--data", d + "/data", "--work", d + "/work", "--web", f"0.0.0.0:{port}", "--hand", f"127.0.0.1:{hport}"], stdout=log, stderr=log)
p = run()
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.connect(("192.0.2.1", 9)); host = s.getsockname()[0]; s.close()
plain, safe = f"http://{host}:{port}", f"https://{host}:{port}"  # as a phone sees it: this machine itself counts as safe


def up():
    for _ in range(100):
        try:
            return urllib.request.urlopen(plain + "/login", timeout=2).read()
        except OSError:
            time.sleep(0.1)
    sys.exit("it does not start: " + open(d + "/log").read())


try:
    up()
    # Before anybody signs in, over plain HTTP: the guide and the certificate.
    guide = urllib.request.urlopen(plain + "/phone").read().decode()
    check("the guide is there without signing in, with the certificate", "/phone/ca.crt" in guide and "Add to Home Screen" in guide)
    der = urllib.request.urlopen(plain + "/phone/ca.crt").read()
    text = subprocess.run(["openssl", "x509", "-inform", "DER", "-noout", "-text"], input=der, capture_output=True).stdout.decode()
    check("the certificate is limited to private networks", "Name Constraints: critical" in text and "192.168.0.0/255.255.0.0" in text and "PRIVATE" not in der.decode("latin1"))
    pem = ssl.DER_cert_to_PEM_cert(der)
    trust = ssl.create_default_context(cadata=pem)
    body = urllib.request.urlopen(safe + "/phone", context=trust).read().decode()
    check("a client that trusts it gets HTTPS on the same port", "Add to Home Screen" in body and "/phone/ca.crt" not in body)
    m = json.loads(urllib.request.urlopen(plain + "/manifest.webmanifest").read())
    check("the manifest makes it an app", m["display"] == "standalone" and m["start_url"] == "/" and {i["sizes"] for i in m["icons"]} == {"192x192", "512x512"})
    icons = [urllib.request.urlopen(plain + x) for x in [i["src"] for i in m["icons"]] + re.findall(r'apple-touch-icon" href="([^"]+)', guide)]
    check("every icon is there", len(icons) == 4 and all(i.headers["Content-Type"] == "image/png" for i in icons))

    raw = ssl.create_default_context(cadata=pem).wrap_socket(socket.create_connection((host, port)), server_hostname=host)
    leaf = raw.getpeercert(True); raw.close()
    pub = subprocess.run("openssl x509 -inform DER -noout -pubkey | openssl pkey -pubin -outform DER", shell=True, input=leaf, capture_output=True).stdout
    pin = base64.b64encode(hashlib.sha256(pub).digest()).decode()
    with sync_playwright() as pw:
        c = pw.chromium.launch_persistent_context(d + "/chrome", channel="chromium", headless=True, args=[f"--ignore-certificate-errors-spki-list={pin}"], viewport={"width": 390, "height": 844}, has_touch=True, is_mobile=True, permissions=["notifications"])
        g = c.pages[0]
        errs = []
        g.on("pageerror", lambda e: errs.append(str(e)))
        g.on("console", lambda m: errs.append(m.text) if m.type == "error" else None)
        # On the computer: first person, then a code.
        g.goto(plain + "/login"); g.fill("[name=token]", open(d + "/data/web-token").read().strip()); g.click("button.primary")
        g.fill("form[action='/people'] [name=name]", "Ada"); g.click("form[action='/people'] button.primary, form[action='/people'] button[type=submit], form[action='/people'] .btn")
        g.goto(plain + "/phone")
        check("without HTTPS the page says why there are no notices", "without HTTPS" in g.inner_text("[data-push-says]"))
        g.click("text=Make a sign-in code"); code = g.inner_text(".big-code")
        # On the phone: the code, typed as people type.
        g.goto(safe + "/login"); g.fill("[name=token]", code.lower().replace("-", " ")); g.click("button.primary")
        g.goto(safe + "/phone")
        check("the code signs in on the phone", g.locator("[data-push]").count() == 1, g.inner_text("body")[:200])
        g.wait_for_function("navigator.serviceWorker.ready.then(() => true)")
        g.reload(); g.wait_for_timeout(500)
        check("the service worker runs", g.evaluate("!!navigator.serviceWorker.controller"))
        check("it offers to turn on notices", g.locator("[data-push-on]").is_visible(), g.inner_text("[data-push-says]"))
        kept = g.evaluate("caches.keys().then(ks => Promise.all(ks.map(k => caches.open(k).then(c => c.keys())))).then(x => x.flat().map(r => new URL(r.url).pathname))")
        check("the phone keeps no page with content", kept and all(k == "/offline" or k.startswith("/ui/") for k in kept), kept)

        # A device enlists. The address is of the right service, but of no real device.
        sub = {"endpoint": "https://web.push.apple.com/not-a-real-device", "keys": {"p256dh": "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4", "auth": "BTBZMqHH6r4Tts7J_aSIgg"}}
        say = lambda x: g.evaluate("(s) => fetch('/phone/device', {method:'POST', body: new URLSearchParams({name:'iPhone', subscription: s})}).then(async r => r.status + ' ' + await r.text())", json.dumps(x))
        check("an address that is no push service is refused", say({**sub, "endpoint": "https://10.0.0.1/x"}).startswith("409"))
        got = say(sub)
        check("Apple's service reads our signature and key, and knows no such device", "BadDeviceToken" in got, re.sub(r"<[^>]+>|\s+", " ", got)[-300:])
        g.goto(safe + "/phone")
        check("the device is listed and can be removed", g.locator(".devs li").count() == 1)
        g.click(".devs button:has-text('Remove')")
        check("removed", g.locator(".devs li").count() == 0 and "not-a-real-device" not in open(d + "/data/keys.json").read())

        # What the phone does with a message.
        cdp = c.new_cdp_session(g); regs = []
        cdp.on("ServiceWorker.workerRegistrationUpdated", lambda e: regs.extend(e["registrations"]))
        cdp.send("ServiceWorker.enable"); g.wait_for_timeout(300)
        push = lambda data: (cdp.send("ServiceWorker.deliverPushMessage", {"origin": safe, "registrationId": regs[-1]["registrationId"], "data": data}), g.wait_for_timeout(500))
        push(json.dumps({"web_push": 8030, "notification": {"title": "Needs your yes or no", "body": "Pay the invoice", "navigate": safe + "/board", "tag": "t1", "app_badge": "2"}}))
        push("not json")
        shown = g.evaluate("navigator.serviceWorker.ready.then(r => r.getNotifications()).then(a => a.map(n => [n.title, n.body, n.data.to]))")
        check("a message is shown, and so is one that cannot be read", ["Needs your yes or no", "Pay the invoice", safe + "/board"] in shown and len(shown) == 2, shown)

        g.fill("[name=from]", "22:30"); g.check("[name=quiet]"); g.uncheck("[value=checks]"); g.click("form[action='/phone/notices'] .primary")
        check("choices are kept", g.input_value("[name=from]") == "22:30" and g.is_checked("[name=quiet]") and not g.is_checked("[value=checks]"))
        check("no errors in the browser", not [e for e in errs if "409" not in e], errs)

        # The machine is off.
        p.kill(); p.wait(); subprocess.run(["pkill", "-9", "-f", d + "/data"]); g.wait_for_timeout(300)
        g.goto(safe + "/")
        check("without a connection it says so", "cannot be reached" in g.inner_text("h1"), g.inner_text("body")[:200])
        p = run(); up()
        # This browser trusts one certificate, a phone trusts whoever signs them. So ask as a phone would.
        cookie = "; ".join(f"{x['name']}={x['value']}" for x in c.cookies(safe) if x["secure"])
        back = urllib.request.urlopen(urllib.request.Request(safe + "/", headers={"Cookie": cookie}), context=trust)
        check("back again, still trusted and still signed in", b"What can I do" in back.read() or b"Welcome" in back.read() or "/login" not in back.url, back.url)
        c.close()
finally:
    p.kill(); p.wait(); subprocess.run(["pkill", "-9", "-f", d + "/data"])
    if bad:
        print("log:", open(d + "/log").read()[-1500:])
    shutil.rmtree(d, ignore_errors=True)
print(f"{'FAIL' if bad else 'PASS'} phone, {bad} failed")
sys.exit(bool(bad))
