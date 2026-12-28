# Signs in with an installer link, asks one thing in the chat as a person would,
# and prints the task it became. Usage: ask.py LINK QUESTION SHOTS [STATE]
# With STATE (a saved browser cookie), LINK is the plain address: no code is used.
import json, sys, time
from playwright.sync_api import sync_playwright, expect

link, question, shots = sys.argv[1], sys.argv[2], sys.argv[3]
res = {}
with sync_playwright() as p:
    b = p.chromium.launch()
    pg = b.new_context(ignore_https_errors=True, storage_state=sys.argv[4] if len(sys.argv) > 4 else None).new_page()
    errors = []
    pg.on("pageerror", lambda e: errors.append(str(e)))
    pg.goto(link)
    pg.wait_for_load_state()
    btn = pg.get_by_role("button", name="Sign in", exact=True)
    if btn.count():
        btn.click()
        pg.wait_for_load_state()
    pg.wait_for_timeout(1000)
    res["after_sign_in"] = pg.url
    pg.screenshot(path=f"{shots}/signed-in.png", full_page=True)
    if pg.locator("#say").count() == 0:
        pg.goto(link.split("/login")[0] + "/")
        pg.wait_for_load_state()
    pg.screenshot(path=f"{shots}/home.png", full_page=True)
    say = pg.locator("#say")
    expect(say).to_be_visible(timeout=20000)
    say.fill(question)
    say.press("Enter")
    pg.wait_for_url("**/c/**", timeout=20000)
    res["conversation"] = pg.url
    pg.screenshot(path=f"{shots}/asked.png", full_page=True)
    res["page_errors"] = errors
    b.close()
print(json.dumps(res))
