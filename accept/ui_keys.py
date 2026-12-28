# Every page without a mouse: Tab reaches each control, shows where it is and gets out
# again, and each control has a name to read out. With AXE=/path/to/axe.min.js (from the
# npm package axe-core) its rules run as well. Usage: ui_keys.py [page ...]
# Needs `go run ./cmd/uidev -addr 127.0.0.1:7788` running, and Python with playwright and
# its browsers. Made-up data only.
import ast, os, pathlib, re, sys
from playwright.sync_api import sync_playwright

B = "http://127.0.0.1:7788"
look = (pathlib.Path(__file__).parent / "ui_look.py").read_text()
PAGES = ast.literal_eval(re.search(r"^P=(\[.*?\)\])$", look, re.M | re.S)[1])
AXE = os.environ.get("AXE")
want, bad = set(sys.argv[1:]), []

WANTED = r"""()=>{let n=0;const vis=e=>e.checkVisibility({visibilityProperty:true})&&e.getClientRects().length&&!e.closest('[inert]');
const seen=new Set(),o=[];
for(const e of document.querySelectorAll('a[href],button,summary,input:not([type=hidden]),select,textarea,[tabindex]')){
 if(!vis(e)||e.disabled||e.tabIndex<0)continue;
 if(e.type==='radio'){const k=(e.form?.action||'')+e.name;if(seen.has(k))continue;seen.add(k)}
 e.dataset.k=++n;o.push([n,e.type==='radio'?'radio:'+(e.form?.action||'')+e.name:'',e.tagName+' '+(e.getAttribute('aria-label')||e.textContent||e.name||'').trim().slice(0,40)])}
return o}"""
HERE = r"""()=>{const e=document.activeElement;if(!e||e===document.body)return null;const s=getComputedStyle(e);
const around=[...[e,...(e.labels||[]),e.parentElement].filter(Boolean).map(x=>getComputedStyle(x)),getComputedStyle(e,'::after')];
const shown=around.some(s=>(s.outlineStyle!=='none'&&parseFloat(s.outlineWidth)>=1)||(s.boxShadow!=='none'));
const r=e.getBoundingClientRect();
return {k:+e.dataset.k||0,radio:e.type==='radio'?'radio:'+(e.form?.action||'')+e.name:'',shown,off:r.bottom<=0||r.top>=innerHeight,what:e.tagName+' '+(e.getAttribute('aria-label')||e.textContent||e.name||'').trim().slice(0,40)}}"""


def say(name, text):
    bad.append(name)
    print("FAIL", name, text, flush=True)


def left(todo, got, radios):
    return [w for n, (radio, w) in todo.items() if n not in got and (not radio or radio in radios)]


with sync_playwright() as p:
    b = p.chromium.launch()
    for size in (dict(width=1440, height=900), dict(width=390, height=844)):
        pg = b.new_context(viewport=size, reduced_motion="reduce", bypass_csp=bool(AXE)).new_page()
        for name, state, path in PAGES:
            if want and name not in want:
                continue
            who = f"{name} {size['width']}"
            pg.context.add_cookies([dict(name="as", value=state, url=B)])
            pg.goto("about:blank")
            pg.goto(B + path.split("#")[0])
            todo = {n: (radio, what) for n, radio, what in pg.evaluate(WANTED)}
            radios = {radio for radio, _ in todo.values() if radio}
            got, dull, off, ends, was = set(), [], [], 0, None
            for i in range(len(todo) + 60):
                pg.keyboard.press("Tab")
                at = pg.evaluate(HERE)
                if at is None:
                    ends += 1
                    if ends == 2 or not left(todo, got, radios):
                        break
                    continue  # it began in the middle, at a field that takes the focus by itself
                if at["k"] == was:
                    continue  # a field for a time has several places of its own
                if at["k"] in got and not at["radio"]:
                    break
                was = at["k"]
                got.add(at["k"])
                radios.discard(at["radio"])
                if not at["shown"]:
                    dull.append(at["what"])
                if at["off"]:
                    off.append(at["what"])
            else:
                say(who, "Tab does not get out again")
            for what, l in (("not reached by Tab", left(todo, got, radios)), ("focus is not shown", dull), ("focus is out of sight", off)):
                if l:
                    say(who, f"{what}: {len(l)}: {l[:4]}")
            tree = pg.context.new_cdp_session(pg).send("Accessibility.getFullAXTree")["nodes"]
            for x in tree:
                role = x.get("role", {}).get("value")
                if not x.get("ignored") and role in ("button", "link", "textbox", "searchbox", "combobox", "checkbox", "radio", "spinbutton", "image", "DisclosureTriangle") and not x.get("name", {}).get("value", "").strip():
                    say(who, f"a {role} without a name")
            if AXE:
                pg.add_script_tag(path=AXE)
                for v in pg.evaluate("async()=>(await axe.run()).violations.map(v=>[v.id,v.impact,v.nodes.length,v.nodes[0].html.slice(0,160)])"):
                    say(who, "axe: " + " | ".join(map(str, v)))
    if not want or "arrives" in want:
        # A decision arrives while the page is open: said aloud, and counted at the top.
        # The board offers to show it; a conversation shows it, and says so.
        for path, mark in (("/board", "#stale:not([hidden])"), ("/", "#arrived:not(:empty)")):
            pg = b.new_context(viewport=dict(width=1440, height=900)).new_page()
            pg.context.add_cookies([dict(name="as", value="quiet", url=B)])
            pg.goto(B + path)
            before = pg.locator("[data-needs]").count()
            pg.context.add_cookies([dict(name="as", value="busy", url=B)])
            pg.route("**/seq", lambda r: r.fulfill(body="999999"))
            try:
                pg.wait_for_selector(mark, timeout=8000, state="attached")
                pg.wait_for_selector(".nav a [data-needs]", timeout=2000)
            except Exception:
                pass
            said = pg.inner_text(mark) if pg.locator(mark).count() else ""
            if before or "decision" not in said or pg.locator(".nav a [data-needs]").count() != 1:
                say("arrives", f"{path}: before {before}, said {said!r}, {pg.locator('.nav a [data-needs]').count()} counts at the top")
    b.close()
print("ALL PASS" if not bad else f"{len(bad)} FAILED on {len({x.split()[0] for x in bad})} pages")
sys.exit(bool(bad))
