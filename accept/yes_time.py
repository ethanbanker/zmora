# How long a yes takes on a phone, from a tap on the notice. For each request that waits
# on the board: the page its notice opens is loaded from nothing over a slow mobile line, and
# this counts what lies between the person and the button.
# Usage: UIDEV=http://127.0.0.1:7788 yes_time.py    (with cmd/uidev running there)
import os, re, statistics, time
from playwright.sync_api import sync_playwright

B = os.environ.get("UIDEV", "http://127.0.0.1:7788")
SLOW = dict(offline=False, latency=150, downloadThroughput=1.6e6 / 8, uploadThroughput=750e3 / 8)
SEEN = """()=>{const b=[...document.querySelectorAll('.yes-btn')].find(e=>e.checkVisibility());if(!b)return null;
const r=b.getBoundingClientRect(),bar=[...document.querySelectorAll('body *')].filter(e=>getComputedStyle(e).position==='fixed'&&e.checkVisibility()&&!e.contains(b)).map(e=>e.getBoundingClientRect()).filter(x=>x.top>innerHeight/2&&x.height>20).map(x=>x.top);
const low=Math.min(innerHeight,...bar);const mid=document.elementFromPoint(r.x+r.width/2,Math.min(r.y+r.height/2,innerHeight-1));
return {text:b.textContent.trim(),y:Math.round(r.y),low:Math.round(low),hidden:Math.max(0,Math.round(r.bottom-low)),onTop:mid===b||b.contains(mid),
shown:(()=>{const f=[...document.querySelectorAll('.ask[open] .fieldset .code, .ask[open] .fieldset pre')].filter(e=>e.checkVisibility()&&!e.parentElement.closest('.code'));const stick=document.querySelector('.ask[open] .answer').getBoundingClientRect().top;let all=0,seen=0;for(const e of f){const q=e.getBoundingClientRect();all+=q.height;seen+=Math.max(0,Math.min(q.bottom,stick,low)-Math.max(q.top,56))}return Math.round(100*seen/Math.max(1,all))+'% of what is asked'})(),
words:document.querySelector('.ask[open] .ask-body')?.innerText.trim().split(/\\s+/).length,sideways:document.documentElement.scrollWidth>innerWidth}}"""
with sync_playwright() as p:
    b = p.chromium.launch()
    first = b.new_context(); first.add_cookies([dict(name="as", value="busy", url=B)])
    pg = first.new_page(); pg.goto(B + "/board")
    tasks = sorted(set(re.findall(r'action="(/tasks/[^/"]+)/decide"', pg.content())))
    for path in tasks:
        times = []
        for _ in range(5):
            c = b.new_context(viewport=dict(width=390, height=664), device_scale_factor=3, has_touch=True, is_mobile=True)
            c.add_cookies([dict(name="as", value="busy", url=B)]); pg = c.new_page()
            s = c.new_cdp_session(pg); s.send("Network.enable"); s.send("Network.emulateNetworkConditions", SLOW); s.send("Emulation.setCPUThrottlingRate", dict(rate=4))
            t = time.time(); pg.goto(B + path + "#ask", wait_until="commit")
            pg.wait_for_selector(".yes-btn", state="visible"); times.append(time.time() - t)
            pg.wait_for_load_state("load"); see = pg.evaluate(SEEN)
            pg.screenshot(path=os.path.join(os.path.dirname(__file__), "..", ".shots", "yes" + path.replace("/", "-") + ".png")); c.close()
        print(f"{path}: button there after {statistics.median(times):.2f} s; {see}")
    b.close()
