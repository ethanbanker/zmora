"""Walks setup from nothing but the link the installer printed, as a person would.
claim.py LINK MODELURL SHOTS -> JSON on stdout. The code is never typed: the link carries it."""
import sys, json, time, re, os
from playwright.sync_api import sync_playwright, expect

link, murl, shots = sys.argv[1], sys.argv[2], sys.argv[3]
os.makedirs(shots, exist_ok=True)
base = re.match(r"https?://[^/]+", link)[0]
res = {"steps": [], "page_errors": [], "bad_requests": []}
t0 = time.time()


def mark(pg, what):
    pg.wait_for_timeout(300)
    f = f"{shots}/{len(res['steps'])+1:02d}-{what}.png"
    pg.screenshot(path=f)
    res["steps"].append({"step": what, "at_s": round(time.time() - t0, 1)})


def wait_ok(pg, timeout):
    pg.wait_for_function("() => [...document.querySelectorAll('.ob-msg')].some(m => m.dataset.k === 'ok' || m.dataset.k === 'bad')", timeout=timeout)
    bad = pg.evaluate("() => [...document.querySelectorAll('.ob-msg')].filter(m => m.dataset.k === 'bad').map(m => m.textContent).join(' | ')")
    if bad:
        raise SystemExit("page said: " + bad)


import atexit
atexit.register(lambda: print(json.dumps(res, indent=1)))
with sync_playwright() as p:
    b = p.chromium.launch()
    pg = b.new_context(viewport=dict(width=1280, height=900)).new_page()
    pg.on("pageerror", lambda e: res["page_errors"].append(str(e)))
    pg.on("response", lambda r: r.status >= 400 and res["bad_requests"].append(f"{r.status} {r.request.method} {r.url}"))
    pg.goto(link)
    expect(pg.get_by_role("heading", name="Claim this Zmora")).to_be_visible()
    res["code_filled_from_link"] = bool(pg.get_by_label("Setup code").input_value())
    res["hash_left_in_address"] = "#code=" in pg.url
    mark(pg, "owner")
    pg.get_by_label("Your name").fill("Ada")
    pg.get_by_role("button", name="Claim this Zmora").click()
    expect(pg.get_by_role("heading", name="Choose your AI")).to_be_visible(timeout=20000)
    res["claimed_at_s"] = round(time.time() - t0, 1)
    pg.wait_for_timeout(1500)
    res["provider_options"] = pg.evaluate("() => [...document.querySelectorAll('select[aria-label=Provider] option')].map(o => o.value)")
    res["found_text"] = pg.locator("#ob-main").inner_text()[:900]
    mark(pg, "models")
    if os.environ.get("SIGNIN_PROBE"):
        # The Claude subscription sign-in: a link from the machine's Claude Code, then a
        # wrong code on purpose, which must be refused in plain words. Nothing is signed in to.
        plan = pg.locator(".ob-plan")
        res["signin_box"] = plan.inner_text()[:400]
        plan.get_by_role("button", name="Sign in").click()
        a = pg.get_by_role("link", name="Open the sign-in page")
        expect(a).to_be_visible(timeout=40000)
        href = a.get_attribute("href")
        res["signin_link"] = href[:34] + "...(%d chars)" % len(href)
        mark(pg, "signin-link")
        pg.get_by_label("Code", exact=True).fill("not-a-real-code#nothing")
        pg.get_by_role("button", name="Finish signing in").click()
        pg.wait_for_function("() => [...document.querySelectorAll('.ob-msg')].some(m => m.dataset.k === 'bad')", timeout=90000)
        res["signin_wrong_code"] = pg.evaluate("() => [...document.querySelectorAll('.ob-msg')].filter(m => m.dataset.k === 'bad').map(m => m.textContent).join(' | ')")[:300]
        mark(pg, "signin-refused")
        pg.evaluate("() => document.querySelectorAll('.ob-msg').forEach(m => { if (m.dataset.k === 'bad') { m.dataset.k = ''; m.textContent = ''; } })")
    # A note shown before anything was done (such as: Claude Code is not installed) is not
    # what the provider test answers.
    pg.evaluate("() => document.querySelectorAll('.ob-msg').forEach(m => { if (m.dataset.k === 'bad') { m.dataset.k = ''; m.textContent = ''; } })")
    pg.get_by_label("Provider", exact=True).select_option(value="local")
    pg.get_by_label("Server address").fill(murl)
    pg.get_by_label("Name", exact=True).fill("home-gpu")
    pg.get_by_role("button", name="Test and add").click()
    wait_ok(pg, 60000)
    pg.get_by_role("button", name="Send a test message").click()
    pg.wait_for_function("() => [...document.querySelectorAll('.ob-msg')].some(m => /answered in/.test(m.textContent) || m.dataset.k === 'bad')", timeout=240000)
    res["test_message"] = pg.evaluate("() => [...document.querySelectorAll('.ob-msg')].map(m => m.textContent).filter(Boolean).join(' | ')")[:300]
    pg.get_by_role("button", name="Save and continue").click()
    expect(pg.get_by_role("heading", name="Add your knowledge")).to_be_visible(timeout=20000)
    if len(sys.argv) > 4:
        pg.get_by_text("Import files").click()
        pg.get_by_label("Files to import").set_input_files([sys.argv[4]])
    else:
        pg.get_by_text("Start empty").click()
    pg.get_by_role("button", name="Save and continue").click()
    expect(pg.get_by_role("heading", name="What Zmora should know about you")).to_be_visible(timeout=20000)
    pg.get_by_label("What should Zmora call you?").fill("Ada")
    pg.get_by_label("About you").fill("I like short answers. My favourite test word is heliotrope.")
    pg.get_by_role("button", name="Save and continue").click()
    expect(pg.get_by_role("heading", name="Agents and connections")).to_be_visible(timeout=20000)
    pg.wait_for_timeout(800)
    pg.get_by_role("button", name="Save and continue").click()
    expect(pg.get_by_role("heading", name="Approvals and budgets")).to_be_visible(timeout=20000)
    pg.get_by_role("button", name="Save and continue").click()
    expect(pg.get_by_role("heading", name="Give Zmora its first task")).to_be_visible(timeout=20000)
    pg.get_by_role("button", name="Tell me what you can do with this setup").click()
    pg.get_by_role("button", name="Start the task").click()
    pg.wait_for_function("() => document.querySelector('h1')?.textContent === 'Zmora is ready' || [...document.querySelectorAll('.ob-msg')].some(m => m.dataset.k === 'bad')", timeout=600000)
    mark(pg, "finish")
    res["finish_text"] = pg.locator("#ob-main").inner_text()[:500]
    pg.get_by_role("button", name="Go to Zmora").click()
    pg.wait_for_load_state()
    pg.wait_for_timeout(1500)
    res["after_finish_url"] = pg.url
    mark(pg, "home")
    # The cookie is what keeps this browser signed in after a restart of the machine.
    pg.context.storage_state(path=f"{shots}/state.json")
    res["walk_s"] = round(time.time() - t0, 1)
    b.close()
