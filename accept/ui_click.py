# Clicks through the interface. Usage: ui_click.py chromium|firefox|webkit
# Needs `go run ./cmd/uidev -addr 127.0.0.1:7788` running, and Python with
# playwright and its browsers. Made-up data only.
import pathlib
SHOTS=str(pathlib.Path(__file__).resolve().parent.parent/".shots")+"/"; pathlib.Path(SHOTS).mkdir(exist_ok=True)

from playwright.sync_api import sync_playwright
import sys
B="http://127.0.0.1:7788"; res=[]
def ok(n,c,x=""): res.append(c); print("ok  " if c else "FAIL",n,x)
with sync_playwright() as p:
    E=sys.argv[1]; b=getattr(p,E).launch(); c=b.new_context(viewport=dict(width=1440,height=900),service_workers="block"); pg=c.new_page(); errs=[]
    pg.on("pageerror",lambda e:errs.append(str(e))); pg.on("console",lambda m:errs.append(m.text) if m.type=="error" and "favicon" not in m.text else None)
    api=c.request
    def go(st,path): pg.goto(B+"/as/"+st); pg.goto(B+path)
    vis=lambda s: pg.locator(s).first.is_visible()
    # live refresh keeps typed text and swaps lists
    go("quiet","/board"); ok("quiet has no running rows", pg.locator("#live-work .row").count()==0)
    pg.click(".new summary"); pg.fill("[name=goal]","half typed"); 
    api.get(B+"/become/busy"); pg.wait_for_selector("#live-work .row",timeout=8000)
    ok("lists refreshed in place",True); ok("typed text kept", pg.input_value("[name=goal]")=="half typed")
    ok("new decision is offered, not inserted", vis("#stale") and pg.locator(".ask").count()==0, pg.inner_text("#stale"))
    # halted while typing
    api.get(B+"/become/halted"); pg.wait_for_timeout(3500)
    ok("halt while typing: offered", "stopped" in pg.inner_text("#stale") and pg.input_value("[name=goal]")=="half typed", pg.inner_text("#stale"))
    pg.click("[data-reload]"); pg.wait_for_selector(".halted-bar"); pg.evaluate("document.fonts.ready.then(()=>1)")
    ok("reload shows stop, draft kept", pg.input_value("[name=goal]")=="half typed")
    # halt with nothing typed reloads itself
    go("busy","/costs"); api.get(B+"/become/halted"); 
    try: pg.wait_for_selector(".halted-bar",timeout=8000); ok("halt shows by itself",True)
    except Exception as e: ok("halt shows by itself",False)
    # answered elsewhere: the buttons go away
    go("busy","/board"); n=pg.locator(".ask.is-gone").count(); api.get(B+"/become/quiet"); pg.wait_for_selector(".ask.is-gone",timeout=8000)
    ok("answered elsewhere loses its buttons", n==0 and not vis(".yes-btn") and vis(".gone"))
    # edited cannot be approved as asked
    go("busy","/board"); a=pg.locator(".ask").first; a.locator(".edit summary").click(); t=a.locator("textarea").first; was=a.locator(".yes-btn").inner_text(); t.fill("something else")
    ok("edited disables approve", a.locator(".yes-btn").is_disabled(), a.locator(".yes-btn").inner_text()); t.evaluate("e=>{e.value=e.defaultValue;e.dispatchEvent(new Event('input',{bubbles:true}))}")
    ok("undone edit enables it", a.locator(".yes-btn").is_enabled() and a.locator(".yes-btn").inner_text()==was)
    # what is posted
    posts=[]; pg.on("request",lambda r:posts.append((r.url,r.post_data)) if r.method=="POST" else None)
    with pg.expect_navigation(): a.locator(".yes-btn").click()
    ok("approve posts", "decision=approve" in posts[-1][1] and "shown=" in posts[-1][1] and "decide" in posts[-1][0], str(posts[-1])[:230])
    go("busy","/board"); pg.locator(".deny input").first.fill("wrong list"); 
    with pg.expect_navigation(): pg.keyboard.press("Enter")
    ok("enter in reason denies, never approves","decision=deny" in posts[-1][1] and "reason=wrong" in posts[-1][1],str(posts[-1])[:200])
    # keyboard
    go("busy","/board"); pg.keyboard.press("j"); pg.keyboard.press("j"); ok("j/k moves", pg.evaluate("document.activeElement.matches('.ask>summary,a[data-row]')"))
    # emergency stop takes two steps
    ok("stop form hidden first", not vis(".top [name=reason]")); pg.click(".stop-btn"); ok("then shown", vis(".top [name=reason]")); pg.keyboard.press("Escape"); ok("escape closes", not vis(".top [name=reason]"))
    # the last hours, and the theme
    go("busy","/board"); ok("strip has bars in every tier", pg.locator(".lane").count()==3 and pg.locator(".nb").count()>8, str(pg.locator(".nb").count()))
    bx=pg.locator(".nb").evaluate_all("l=>{const w=l[0].closest('.lane-in').getBoundingClientRect();return l.every(e=>{const r=e.getBoundingClientRect();return r.left>=w.left-1&&r.right<=w.right+1})}"); ok("no bar leaves the strip", bx)
    bgc=lambda: pg.evaluate("getComputedStyle(document.body).backgroundColor"); d0=bgc(); pg.click(".top [data-light]"); l0=bgc(); pg.reload(); ok("light is kept after a reload", d0!=l0 and bgc()==l0, d0+" "+l0); pg.click(".top [data-light]"); ok("and dark comes back", bgc()==d0)
    pg.click(".q-pop summary"); ok("queue controls open", vis(".q-pop[open] button"))
    # the server goes away and comes back
    go("busy","/board"); ok("no lost notice while it answers", not vis("#lost")); c.route("**/seq",lambda r:r.abort()); pg.wait_for_selector("#lost:not([hidden])",timeout=20000); ok("lost connection is said", ":" in pg.inner_text("#lost"), pg.inner_text("#lost")[:60])
    pg.screenshot(path=SHOTS+"lost.desktop.dark.png"); c.unroute("**/seq"); pg.wait_for_selector("#lost",state="hidden",timeout=20000); ok("and goes away when it answers",True); errs[:]=[e for e in errs if "Failed to load" not in e and "ERR_FAILED" not in e and "access control" not in e and "/seq" not in e]
    # chain
    go("busy","/providers"); pg.click("#chain-worker .chain-edit"); f=pg.locator("#edit-worker"); names=lambda: f.locator(".steps select[name=provider]").evaluate_all("l=>l.map(e=>e.value)")
    ok("order", names()==["plan","pc","api"]); f.locator("button[value='down:0']").click(); ok("down", names()==["pc","plan","api"])
    ok("focus follows", pg.evaluate("document.activeElement.value")=="down:1"); 
    f.scroll_into_view_if_needed(); g=f.locator("[data-grip]").nth(2).bounding_box(); h=f.locator(".step").nth(0).bounding_box()
    pg.mouse.move(g["x"]+8,g["y"]+8); pg.mouse.down(); pg.mouse.move(g["x"]+8,h["y"]+200,steps=6); pg.mouse.move(g["x"]+8,h["y"]+20,steps=6); pg.mouse.up(); ok("drag last to first", names()==["api","pc","plan"], names())
    f.locator("button[value=add]").click(); ok("add", len(names())==4); f.locator("button[value='remove:3']").click(); ok("remove", len(names())==3)
    
    with pg.expect_navigation(): f.locator("[name=max_tokens]").first.evaluate("e=>e.closest('form').requestSubmit()")
    ok("enter saves", "op=" not in posts[-1][1] and posts[-1][1].count("max_tokens=")==3, posts[-1][1][:120])
    ok("no script errors", not errs, errs); c.close()
    # without JavaScript, on a phone
    c=b.new_context(viewport=dict(width=390,height=844),java_script_enabled=False,has_touch=True,**({} if E=="firefox" else {"is_mobile":True})); pg=c.new_page()
    pg.goto(B+"/as/busy"); pg.goto(B+"/providers"); pg.click("#chain-worker .chain-edit"); f=pg.locator("#edit-worker"); ok("no JS: editor opens", f.is_visible())
    
    with pg.expect_navigation(): f.locator("button[value='down:0']").click()
    v=pg.locator("#edit-worker .steps select[name=provider]").all(); ok("no JS: moved and still open", pg.locator("#edit-worker").is_visible() and [x.input_value() for x in v]==["pc","plan","api"])
    
    with pg.expect_navigation(): pg.locator("#edit-worker button[value=add]").click()
    ok("no JS: add", pg.locator("#edit-worker .step").count()==4)
    pg.goto(B+"/board"); pg.tap(".stop-btn"); ok("no JS: stop confirm", pg.locator(".top .btn.danger").is_visible()); pg.goto(B+"/board"); pg.tap(".more summary"); ok("no JS: all pages reachable", pg.locator(".more-body a[href='/people']").is_visible())
    pg.screenshot(path=SHOTS+"more-open.phone.nojs.png")
    b.close()
print(sum(res),"of",len(res))
