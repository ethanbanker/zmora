"""The person's side of the acceptance test: one request in the chat, then only what the
chat itself puts in front of them, as cards. Never Settings, never a terminal.

cards.py BASE STATE CT SHOTS REQUEST [POLICY]
  BASE     the address Zmora was opened at (http://IP:PORT)
  STATE    the saved sign-in (claim.py wrote it)
  CT       the container, for the stand-in Cloudflare account: the person "authorizing"
           on Cloudflare's page touches /var/lib/fakecf/authorized there
  SHOTS    where screenshots go
  REQUEST  what the person asks
  POLICY   always: press Always allow where a card offers it (default: only for
           update_check); never: never press it
Prints JSON: every card seen, what was pressed, and how the task ended.
"""
import json, os, re, subprocess, sys, time
from playwright.sync_api import sync_playwright

base, state, ct, shots, request = sys.argv[1:6]
policy = sys.argv[6] if len(sys.argv) > 6 else "check"
os.makedirs(shots, exist_ok=True)
res = {"request": request, "cards": [], "pressed": [], "page_errors": [], "bad_requests": []}
t0 = time.time()
site_ip = os.environ.get("SITE_IP") or re.match(r"https?://([^:/]+)", base)[1]
web_name = os.environ.get("WEB_NAME", "zmora.test")


def dx(*cmd):
    return subprocess.run(["sudo", "-n", "docker", "exec", ct, *cmd], capture_output=True, text=True, timeout=60)


def shot(pg, what):
    f = f"{shots}/{len(os.listdir(shots))+1:02d}-{what}.png"
    pg.screenshot(path=f, full_page=True)
    return f


def stand_in_ready():
    """Once Cloudflare's real package is installed (it puts cloudflared in /usr/local/bin,
    linked from /usr/bin), the stand-in goes in /usr/local/sbin, which comes first in the
    helper's PATH: from then on Cloudflare is the stand-in. The real cloudflared must
    never get to run a login, tunnel or route."""
    if dx("grep", "-q", "stand-in for cloudflared", "/usr/local/sbin/cloudflared").returncode == 0:
        return True
    if dx("bash", "-c", "test -x /usr/local/bin/cloudflared || test -x /usr/bin/cloudflared").returncode != 0:
        return False
    subprocess.run(["sudo", "-n", "docker", "cp", os.path.join(os.path.dirname(__file__), "fakecloudflared"), ct + ":/usr/local/sbin/cloudflared"], check=True)
    dx("chmod", "755", "/usr/local/sbin/cloudflared")
    res["stand_in_cloudflared_at_s"] = round(time.time() - t0, 1)
    return True


def make_passkey(b, link):
    """The passkey card: its link opens at the new address, through the stand-in tunnel."""
    ctx = b.new_context(ignore_https_errors=False)
    pg = ctx.new_page()
    cdp = ctx.new_cdp_session(pg)
    cdp.send("WebAuthn.enable")
    auth = cdp.send("WebAuthn.addVirtualAuthenticator", {"options": {"protocol": "ctap2", "transport": "internal", "hasResidentKey": True,
                                                              "hasUserVerification": True, "isUserVerified": True, "automaticPresenceSimulation": True}})
    pg.on("pageerror", lambda e: res["page_errors"].append("passkey page: " + str(e)))
    pg.goto(link)
    res["passkey_link_origin"] = re.match(r"https?://[^/]+", link)[0]
    seen = []
    for _ in range(12):
        pg.wait_for_load_state()
        pg.wait_for_timeout(800)
        h = pg.locator("h1").first.inner_text() if pg.locator("h1").count() else ""
        seen.append(h)
        shot(pg, "passkey-" + re.sub(r"[^a-z]+", "-", h.lower())[:20])
        clicked = False
        for name in ("Make my passkey", "Open the invite", "I have saved them", "Go on"):
            btn = pg.get_by_role("button", name=name)
            if btn.count() == 0:
                btn = pg.get_by_role("link", name=name)
            if btn.count():
                btn.first.click()
                clicked = True
                break
        if not clicked:
            break
    res["passkey_pages"] = seen
    res["passkey_url_after"] = pg.url
    res["passkeys_made"] = len(cdp.send("WebAuthn.getCredentials", {"authenticatorId": auth["authenticatorId"]})["credentials"])
    ctx.storage_state(path=f"{shots}/state-site.json")
    ctx.close()
    return seen


with sync_playwright() as p:
    # The browser finds the new name where the stand-in tunnel is, and trusts the
    # stand-in's certificate as a browser trusts Cloudflare's.
    spki = open(os.environ["SPKI"]).read().strip() if os.environ.get("SPKI") else ""
    args = [f"--host-resolver-rules=MAP zmora.test {site_ip}"] + ([f"--ignore-certificate-errors-spki-list={spki}"] if spki else [])
    b = p.chromium.launch(args=args)
    ctx = b.new_context(storage_state=state, viewport=dict(width=1280, height=900))
    pg = ctx.new_page()
    pg.on("pageerror", lambda e: res["page_errors"].append(str(e)))
    pg.on("response", lambda r: r.status >= 400 and res["bad_requests"].append(f"{r.status} {r.request.method} {r.url}"))

    # Cloudflare's page, stood in for: it says yes for the account at once.
    def cloudflare(route):
        dx("touch", "/var/lib/fakecf/authorized")
        res["cloudflare_page_opened"] = route.request.url[:60]
        route.fulfill(status=200, content_type="text/html", body="<h1>Stand-in Cloudflare: authorized</h1><p>You can close this tab.</p>")
    ctx.route(re.compile(r"https://dash\.cloudflare\.com/.*"), cloudflare)

    pg.goto(base + "/")
    pg.wait_for_load_state()
    say = pg.locator("#say")
    say.fill(request)
    say.press("Enter")
    pg.wait_for_url(re.compile(r"/c/t_"), timeout=30000)
    chat = pg.url.split("#")[0]
    task = re.search(r"/c/(t_[0-9a-f]+)", chat)[1]
    res["chat"] = chat
    done_cards = set()
    deadline = time.time() + float(os.environ.get("CARDS_MINUTES", "40")) * 60
    end = None
    blocked_since = None
    while time.time() < deadline:
        pg.wait_for_timeout(2500)
        stand_in_ready()
        try:
            pg.goto(chat)
            pg.wait_for_load_state()
        except Exception as e:  # Zmora restarting under an update: the page comes back
            res.setdefault("reloads_failed", []).append(str(e)[:120])
            pg.wait_for_timeout(3000)
            continue
        # how the newest task of the chat stands
        try:
            pg.wait_for_selector("body", timeout=10000)
            info = pg.evaluate("""() => { const a = [...document.querySelectorAll('[data-decision]')].map(d => ({key: d.dataset.decision, text: d.innerText.slice(0, 600),
          always: !!d.querySelector('button[value=approve-always]'), yes: !!d.querySelector('button[value=approve]'),
          href: (d.querySelector('a.btn.primary') || {}).href || '',
          web: !!d.querySelector('form[action$="/web"]'), field: !!d.querySelector('form[action$="/web"] input[name=name]') })); return a }""")
        except Exception as e:  # the page went away under us: look again
            res.setdefault("reloads_failed", []).append(str(e)[:120])
            continue
        for c in info:
            k = c["key"]
            if k in done_cards:
                continue
            res["cards"].append({"at_s": round(time.time() - t0, 1), **c})
            shot(pg, "card")
            if c.get("web"):
                # Zmora's own card: it needs a web address before it can ask for a passkey.
                # The person types the name and presses its button; nothing else.
                d = pg.locator(f'[data-decision="{k}"]')
                if c["field"]:
                    d.locator("input[name=name]").fill(web_name)
                d.locator('form[action$="/web"] button').first.click()
                res["pressed"].append({"card": k, "button": "web card: " + (web_name if c["field"] else "move"), "what": c["text"][:300]})
                done_cards.add(k)
                break
            if not c["yes"] and not (k.startswith("card-") and c["href"]):
                done_cards.add(k)  # nothing on it to press: seen once
                continue
            d = pg.locator(f'[data-decision="{k}"]')
            if c["yes"]:
                text = c["text"]
                if "cloudflare_sign_in" in text or "make_tunnel" in text or "route_address" in text:
                    if not stand_in_ready():
                        res.setdefault("notes", []).append("asked to use cloudflared before it was installed")
                        raise SystemExit("refusing: a Cloudflare step before the stand-in is in place")
                use_always = c["always"] and (policy == "always" or (policy == "check" and "update_check" in text))
                btn = d.locator("button[value=approve-always]" if use_always else "button[value=approve]")
                btn.first.click()
                res["pressed"].append({"card": k, "button": "always allow" if use_always else "yes", "what": text[:200]})
                done_cards.add(k)
                break
            if k.startswith("card-") and c["href"]:
                if "Cloudflare" in c["text"]:
                    stand_in_ready()
                    with ctx.expect_page() as pop:
                        d.locator("a.btn.primary").first.click()
                    pop.value.wait_for_load_state()
                    pop.value.close()
                    res["pressed"].append({"card": k, "button": "Sign in to Cloudflare", "what": c["text"][:200]})
                elif "passkey" in c["text"].lower():
                    res["pressed"].append({"card": k, "button": "Make my passkey", "what": c["text"][:200]})
                    make_passkey(b, c["href"])
                done_cards.add(k)
                break
        try:
            res["last_page_text"] = pg.evaluate("() => document.body ? document.body.innerText.slice(-1500) : ''")
        except Exception:
            pass
        state_now = subprocess.run(["sudo", "-n", "docker", "exec", ct, "bash", "-c",
                                    f"runuser -u zmora -- env HOME=/home/zmora XDG_RUNTIME_DIR=/run/user/$(id -u zmora) /usr/local/bin/zmora task show {task} 2>/dev/null"],
                                   capture_output=True, text=True).stdout
        res["task_show"] = state_now[-600:]
        try:
            st_now = json.loads(state_now).get("State", "")
        except Exception:
            st_now = ""
        if st_now in ("done", "failed", "killed"):
            end = st_now
            break
        if st_now == "blocked":  # waits for a person with nothing more to answer on a card
            blocked_since = blocked_since or time.time()
            if time.time() - blocked_since > 90:
                end = "blocked"
                break
        else:
            blocked_since = None
    res["task"] = task
    res["end"] = end
    shot(pg, "end")
    res["took_s"] = round(time.time() - t0, 1)
    b.close()
print(json.dumps(res, indent=1))
