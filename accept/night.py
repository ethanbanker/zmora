# The night behind the home page, measured as a browser draws it: how light or dark it
# gets behind text at many moments of its movement, that text on it stays readable, that
# it stands still when it has to, and that it is on no other page.
# Usage: night.py [folder for pictures]
# Needs `go run ./cmd/uidev -addr 127.0.0.1:7788` running (UIDEV: another address), and
# Python with playwright and its browsers. Made-up data only.
import base64, os, pathlib, sys
from playwright.sync_api import sync_playwright

B = os.environ.get("UIDEV", "http://127.0.0.1:7788")
OUT = pathlib.Path(sys.argv[1] if len(sys.argv) > 1 else pathlib.Path(__file__).resolve().parent.parent / ".shots")
OUT.mkdir(parents=True, exist_ok=True)
bad = 0
def say(ok, what, more=""):
    global bad
    bad += not ok
    print("PASS" if ok else "FAIL", what, more)

lin = [(v / 255 / 12.92 if v / 255 <= .04045 else ((v / 255 + .055) / 1.055) ** 2.4) for v in range(256)]
def light(px): return .2126 * lin[px[0]] + .7152 * lin[px[1]] + .0722 * lin[px[2]]
def ratio(a, b): return (max(a, b) + .05) / (min(a, b) + .05)
def grey(l): return next((v for v in range(256) if lin[v] >= l - 1e-9), 255)
# The darkest and the lightest point and the number of colours in parts of a picture; an
# empty page of the browser does the counting.
COUNT = """async([png,boxes])=>{const l=Array.from({length:256},(_,v)=>(v/=255)<=.04045?v/12.92:((v+.055)/1.055)**2.4);
const i=await createImageBitmap(await(await fetch('data:image/png;base64,'+png)).blob()),x=new OffscreenCanvas(i.width,i.height).getContext('2d');x.drawImage(i,0,0);
return boxes.map(([a,b,c,d])=>{const p=x.getImageData(a,b,c-a,d-b).data,s=new Set();for(let k=0;k<p.length;k+=4)s.add(p[k]<<16|p[k+1]<<8|p[k+2]);
let lo=1,hi=0;for(const v of s){const y=.2126*l[v>>16]+.7152*l[v>>8&255]+.0722*l[v&255];lo=Math.min(lo,y);hi=Math.max(hi,y)}return[lo,hi,s.size]})}"""
def ends(pg, *boxes): return counter.evaluate(COUNT, [base64.b64encode(pg.screenshot()).decode(), boxes])

# Everything but the night away, so that only the night is measured.
ALONE = "body>*:not(.night){visibility:hidden!important}"
AT = "t=>{for(const a of document.getAnimations())if(a.animationName?.startsWith('night-')){a.pause();a.currentTime=t}}"
RUNS = "()=>document.getAnimations().filter(a=>a.animationName?.startsWith('night-')).map(a=>a.playState)"
LIMIT = {"dark": (0x1e, 0x37), "light": (0xd9, 0xc1)}
TEXT = {"dark": ("#e6e1ea", "#a49cb0"), "light": ("#1a1523", "#554c62")}
SIZES = {"desktop": (1440, 900), "wide": (2560, 1300), "middle": (1024, 768), "tablet": (820, 1180), "phone": (390, 844), "small": (320, 568)}

with sync_playwright() as p:
    counter = p.chromium.launch().new_page()
    for engine, sizes in ((p.chromium, SIZES), (p.webkit, {"desktop": SIZES["desktop"], "phone": SIZES["phone"]})):
        b = engine.launch()
        for size, (w, h) in sizes.items():
            for theme in ("dark", "light"):
                name = f"{engine.name} {size} {theme}"
                c = b.new_context(viewport=dict(width=w, height=h), reduced_motion="no-preference")
                c.add_init_script(f"localStorage.setItem('theme','{theme}')")
                c.add_cookies([dict(name="as", value="quiet", url=B)])
                pg = c.new_page(); errs = []
                pg.on("console", lambda m: errs.append(m.text) if m.type in ("error", "warning") else None)
                pg.on("pageerror", lambda e: errs.append(str(e)))
                pg.goto(B + "/"); pg.evaluate("document.fonts.ready.then(()=>1)")
                pg.evaluate("document.querySelector('#decisions').hidden=true")
                n = pg.evaluate(RUNS)
                say(0 < len(n) <= 8 and set(n) == {"running"}, name, f"moves, {len(n)} things at once")
                say(pg.evaluate("document.documentElement.scrollWidth<=innerWidth"), name, "no sideways scrolling")
                pg.wait_for_timeout(300)
                pg.screenshot(path=str(OUT / f"night.{engine.name}.{size}.{theme}.png"))
                pg.evaluate("s=>{const e=new CSSStyleSheet();e.replaceSync(s);document.adoptedStyleSheets=[e]}", ALONE)
                mid, out = [], []
                for t in range(0, 72000, 4000 if engine.name == "chromium" else 12000):
                    pg.evaluate(AT, t)
                    if w < 1000: mid += ends(pg, (0, 0, w, h))
                    else:
                        a, *o = ends(pg, (w // 2 - 400, 0, w // 2 + 400, h), (0, 0, w // 2 - 400, h), (w // 2 + 400, 0, w, h))
                        mid.append(a); out += o
                pick = (lambda l: max(x[1] for x in l)) if theme == "dark" else (lambda l: min(x[0] for x in l))
                m = pick(mid); lm = lin[LIMIT[theme][0]]
                say(m <= lm if theme == "dark" else m >= lm, name, f"behind text at worst #{grey(m):02x}, limit #{LIMIT[theme][0]:02x}")
                if out:
                    o = pick(out); lo = lin[LIMIT[theme][1]]
                    say(o <= lo if theme == "dark" else o >= lo, name, f"in the margins at worst #{grey(o):02x}, limit #{LIMIT[theme][1]:02x}")
                ink, quiet = (ratio(light(tuple(int(x[i:i + 2], 16) for i in (1, 3, 5))), m) for x in TEXT[theme])
                say(min(ink, quiet) >= 4.5, name, f"text {ink:.1f}, quiet text {quiet:.1f} to 1")
                for e in errs: say(False, name, "console: " + e[:200])
                c.close()
        b.close()

    b = p.chromium.launch()
    def page(state, path, motion="no-preference", w=1440, h=900):
        c = b.new_context(viewport=dict(width=w, height=h), reduced_motion=motion)
        c.add_cookies([dict(name="as", value=state, url=B)]); pg = c.new_page(); pg.goto(B + path); return pg
    pg = page("quiet", "/", "reduce")
    pg.evaluate("document.querySelector('#decisions').hidden=true")
    say(pg.evaluate("document.getAnimations().length") == 0, "reduced motion", "nothing moves")
    say(not pg.locator("[data-night-hold]").is_visible(), "reduced motion", "no button for what does not move")
    pg.evaluate("s=>{const e=new CSSStyleSheet();e.replaceSync(s);document.adoptedStyleSheets=[e]}", ALONE)
    pg.screenshot(); pg.wait_for_timeout(1500); a = pg.screenshot(); pg.wait_for_timeout(1500)
    say(a == pg.screenshot(), "reduced motion", "two pictures 1.5 s apart are the same")
    say(ends(pg, (1120, 0, 1440, 900))[0][2] > 20, "reduced motion", "and the picture is there")

    pg = page("busy", "/")
    say(pg.locator("#decisions").is_visible(), "something waits", "(the page has it)")
    say(set(pg.evaluate(RUNS)) == {"paused"}, "something waits", "the night stands still")
    pg.wait_for_timeout(3300)
    say(float(pg.evaluate("getComputedStyle(document.querySelector('.night')).opacity")) == .4, "something waits", "and is dimmed")
    pg.screenshot(path=str(OUT / "night.waiting.desktop.dark.png"))

    pg = page("quiet", "/"); pg.evaluate("document.querySelector('#decisions').hidden=true")
    k = pg.locator("[data-night-hold]"); k.click()
    say(set(pg.evaluate(RUNS)) == {"paused"} and k.get_attribute("aria-pressed") == "true", "the button", "holds it still")
    pg.reload(); pg.evaluate("document.querySelector('#decisions').hidden=true")
    say(set(pg.evaluate(RUNS)) == {"paused"} and k.get_attribute("aria-pressed") == "true", "the button", "also after a reload")
    k.click(); say(set(pg.evaluate(RUNS)) == {"running"}, "the button", "lets it go again")
    c = b.new_context(viewport=dict(width=1440, height=900), reduced_motion="no-preference"); c.add_cookies([dict(name="as", value="quiet", url=B)])
    q = c.new_page(); q.clock.install(); q.goto(B + "/"); q.evaluate("document.querySelector('#decisions').hidden=true")
    q.clock.run_for(50000); one = set(q.evaluate(RUNS)); q.clock.run_for(11000); two = set(q.evaluate(RUNS)); q.mouse.move(700, 600); q.mouse.move(705, 605)
    say((one, two, set(q.evaluate(RUNS))) == ({"running"}, {"paused"}, {"running"}), "left alone for a minute", "it rests, and goes on when somebody is back")
    say(pg.evaluate("()=>{const r=document.querySelector('#say').getBoundingClientRect();return !document.elementFromPoint(r.x+20,r.y+20).closest('.night')&&getComputedStyle(document.querySelector('.night')).pointerEvents==='none'}"), "clicks", "go to the page")
    say(pg.locator(".night").get_attribute("aria-hidden") == "true" and not pg.locator(".night").inner_text().strip(), "screen readers", "do not hear of it")
    for path in ("/c/x", "/board", "/memory", "/tasks/t-70", "/setup?step=account", "/login"):
        pg = page("busy", path)
        say(pg.locator(".night, .night-moth").count() == 0 and "night.css" not in pg.content(), path, "has no night")
    b.close()
print("ALL PASS" if not bad else f"{bad} FAILED")
sys.exit(bad > 0)
