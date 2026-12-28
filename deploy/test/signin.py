"""After an update, on a Zmora that is set up already: the owner, signed in with the
browser's saved session, adds a Claude subscription from the Models page, as a person
would. It goes as far as a real sign-in link from the machine's Claude Code, then gives
a wrong code on purpose, which must be refused in plain words. Nothing is signed in to.
signin.py BASE STATE SHOTS -> JSON on stdout. BASE is like http://ip:port"""
import json
import sys
import time

from playwright.sync_api import expect, sync_playwright

base, state, shots = sys.argv[1].rstrip("/"), sys.argv[2], sys.argv[3]
res = {"steps": [], "page_errors": [], "bad_requests": []}
t0 = time.time()


def mark(pg, what):
    res["steps"].append({"step": what, "at_s": round(time.time() - t0, 1)})
    pg.screenshot(path=f"{shots}/{len(res['steps']):02d}-{what}.png", full_page=True)


with sync_playwright() as p:
    b = p.chromium.launch()
    pg = b.new_context(storage_state=state, ignore_https_errors=True).new_page()
    pg.on("pageerror", lambda e: res["page_errors"].append(str(e)[:200]))
    pg.on("response", lambda r: r.status >= 500 and res["bad_requests"].append(f"{r.status} {r.url[:80]}"))
    pg.goto(base + "/providers")
    expect(pg.get_by_role("heading", name="Add a provider")).to_be_visible(timeout=20000)
    res["signed_in_as_owner"] = "/login" not in pg.url
    mark(pg, "models")
    pg.get_by_role("link", name="Claude subscription").first.click()
    btn = pg.get_by_role("button", name="Sign in")
    expect(btn).to_be_visible(timeout=20000)
    res["box"] = pg.locator("section.signin").inner_text()[:400]
    mark(pg, "subscription")
    btn.click()
    a = pg.get_by_role("link", name="Open the sign-in page")
    expect(a).to_be_visible(timeout=60000)
    href = a.get_attribute("href") or ""
    res["link_host"] = href.split("/")[2] if href.count("/") >= 2 else href[:20]
    res["link_len"] = len(href)
    res["steps_shown"] = pg.locator("section.signin ol").inner_text()[:300]
    mark(pg, "link")
    pg.get_by_label("Code", exact=True).fill("not-a-real-code#nothing")
    pg.get_by_role("button", name="Finish signing in").click()
    pg.wait_for_load_state("load", timeout=90000)
    alert = pg.locator("section.signin .alert")
    expect(alert).to_be_visible(timeout=90000)
    res["wrong_code"] = alert.inner_text()[:300]
    res["providers_after"] = [x.inner_text()[:60] for x in pg.locator(".chain li, .plist li").all()][:10]
    mark(pg, "refused")
    b.close()
print(json.dumps(res, indent=1))
