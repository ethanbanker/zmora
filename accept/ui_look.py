# Pictures of every page in both themes and both sizes, and a check of contrast,
# touch targets and sideways scrolling. Usage: ui_look.py [page ...]
# Needs `go run ./cmd/uidev -addr 127.0.0.1:7788` running, and Python with
# playwright and its browsers. Made-up data only.
import pathlib
SHOTS=str(pathlib.Path(__file__).resolve().parent.parent/".shots")+"/"; pathlib.Path(SHOTS).mkdir(exist_ok=True)

import sys, json
from playwright.sync_api import sync_playwright
OUT=SHOTS+""
import os
B=os.environ.get("UIDEV","http://127.0.0.1:7788") # UIDEV: another address
P=[("chat","busy","/"),("chat-fresh","fresh","/"),("chat-halted","halted","/"),("talk","busy","/c/x"),("phone","busy","/phone"),("phone-fresh","fresh","/phone"),
("board","busy","/board"),("board-fresh","fresh","/board"),("board-quiet","quiet","/board"),("board-halted","halted","/board"),("board-resting","resting","/board"),("board-trouble","trouble","/board"),("board-hostile","hostile","/board"),("board-many","many","/board"),("board-member","member","/board"),
("task","busy","/tasks/t-70"),("task-approval","busy","/tasks/t-91"),("task-stopped","busy","/tasks/t-88"),("task-done","busy","/tasks/t-60"),("task-hostile","hostile","/tasks/t-66"),
("costs","busy","/costs"),("costs-fresh","fresh","/costs"),("health","busy","/health"),("health-trouble","trouble","/health"),("health-fresh","fresh","/health"),
("schedules","busy","/schedules"),("schedules-fresh","fresh","/schedules"),("skills","busy","/skills"),("skills-fresh","fresh","/skills"),("memory","busy","/memory"),("memory-none","busy","/memory?q=nothing"),("memory-fresh","fresh","/memory"),
("providers","busy","/providers"),("providers-trouble","trouble","/providers"),("providers-edit","busy","/providers#edit-worker"),("providers-role","busy","/providers#edit-memory"),("providers-role-off","busy","/providers#edit-summary"),("providers-fresh","fresh","/providers"),("provider-new-plan","fresh","/providers/new?kind=claude-plan"),("provider-new-local","fresh","/providers/new?kind=local"),("provider-new-key","busy","/providers/new?kind=openai"),("provider","busy","/providers/api"),("provider-trouble","trouble","/providers/plan"),
("people","busy","/people"),("people-link","trouble","/people"),("people-fresh","fresh","/people"),("rules","busy","/rules"),("setup-1-account","fresh","/setup?step=account"),("setup-2-provider","fresh","/setup?step=provider"),("setup-3-models","fresh","/setup?step=models"),("setup-4-budget","fresh","/setup?step=budget"),("setup-5-done","fresh","/setup?step=done"),("door-in","busy","/door/in"),("door-near","busy","/door/in-near"),("door-join","busy","/door/join"),("door-who","busy","/door/join-who"),("door-only","busy","/door/join-only"),("door-new","busy","/door/join-new"),("door-passkey","busy","/door/passkey"),("door-codes","busy","/door/codes"),("me","busy","/me"),("me-fresh","fresh","/me"),("me-reset","trouble","/me"),("access","busy","/access"),("access-fresh","fresh","/access"),("access-new","quiet","/access"),
("door-lost-key","busy","/door/back"),("door-found","busy","/door/back-you"),("door-wait","busy","/door/reset-waiting"),("door-sure","busy","/door/sure"),
("login","fresh","/login?error=That+token+is+not+known+here")]
want=set(sys.argv[1:]) 
AUD=r"""()=>{const W=document.documentElement.clientWidth,o=[];
if(document.documentElement.scrollWidth>W)o.push('HSCROLL '+document.documentElement.scrollWidth);
const vis=e=>e.checkVisibility({visibilityProperty:true})&&e.getClientRects().length;
if(W<500){for(const e of document.querySelectorAll('button,summary,select,input:not([type=hidden]):not([type=radio]):not([type=checkbox]),textarea,a.btn,nav a')){if(!vis(e)||e.closest('.vh')||e.classList.contains('vh')||e.classList.contains('skip'))continue;const r=e.getBoundingClientRect();if(r.height<43.5)o.push('small '+e.tagName+' '+e.textContent.trim().slice(0,24)+' '+Math.round(r.height))}}
const P=c=>{const m=c.match(/[\d.]+/g).map(Number);if(c.startsWith('color(')){return [m[0]*255,m[1]*255,m[2]*255,m[3]??1]}return [m[0],m[1],m[2],m[3]??1]};
const L=c=>{const f=c.slice(0,3).map(v=>{v/=255;return v<=.04045?v/12.92:((v+.055)/1.055)**2.4});return .2126*f[0]+.7152*f[1]+.0722*f[2]};
const seen=new Set();const tw=document.createTreeWalker(document.body,4);let n;
while(n=tw.nextNode()){if(!n.data.trim())continue;const e=n.parentElement;if(!vis(e)||e.closest('svg,.vh,script,template,:disabled,option'))continue;
let bg=null,x=e,stack=[];while(x){const c=P(getComputedStyle(x).backgroundColor);if(c[3]>0){stack.push(c);if(c[3]>=1)break}x=x.parentElement}
let b=[255,255,255];for(const c of stack.reverse())b=b.map((v,i)=>v*(1-c[3])+c[i]*c[3]);
const f=P(getComputedStyle(e).color);const a=L(f),d=L(b),r=(Math.max(a,d)+.05)/(Math.min(a,d)+.05);
if(r<4.5){const k=e.className+r.toFixed(1);if(!seen.has(k)){seen.add(k);o.push('contrast '+r.toFixed(2)+' '+e.tagName+'.'+e.className+' '+n.data.trim().slice(0,30))}}}
return o}"""
with sync_playwright() as p:
    b=p.chromium.launch()
    safari=p.webkit.launch() # what an iPhone lays pages out with, at the narrowest width there is
    for size,vw,b in (("desktop",(1440,900),b),("phone",(390,844),b),("small",(320,568),safari)):
        for th in ("dark","light") if size!="small" else ("dark",):
            c=b.new_context(viewport=dict(width=vw[0],height=vw[1]),color_scheme=th,device_scale_factor=1 if size=="desktop" else 2,has_touch=size!="desktop",is_mobile=size!="desktop",reduced_motion="reduce")
            c.add_init_script(f"try{{localStorage.setItem(\"theme\",\"{th}\")}}catch{{}}"); pg=c.new_page(); errs=[]
            pg.on("console",lambda m:errs.append(m.text) if m.type in("error","warning") else None); pg.on("pageerror",lambda e:errs.append(str(e)))
            for name,st,path in P:
                if want and name not in want: continue
                c.add_cookies([dict(name="as",value=st,url=B)])
                pg.goto("about:blank"); pg.goto(B+path); pg.wait_for_load_state("networkidle") if False else pg.evaluate("document.fonts.ready.then(()=>1)")
                pg.screenshot(path=f"{OUT}{name}.{size}.{th}.png",full_page="#" not in path)
                for a in pg.evaluate(AUD): print(name,size,th,a)
                for e in errs: print(name,size,th,"CONSOLE",e)
                errs.clear()
    safari.close(); b=p.chromium.launch()
    # The bar at the top at every width that shows it: nothing may lie on anything.
    if not want or "bar" in want:
        for st in ("busy","trouble","halted","member"):
            pg=b.new_page(viewport=dict(width=1440,height=600)); pg.context.add_cookies([dict(name="as",value=st,url=B)]); pg.goto(B+"/people"); pg.evaluate("document.fonts.ready.then(()=>1)")
            for x in range(1440,1040,-10):
                pg.set_viewport_size(dict(width=x,height=600))
                gap=pg.evaluate("()=>{const l=[...document.querySelectorAll('.nav a,.nav summary')].filter(z=>z.checkVisibility({visibilityProperty:true})&&!z.closest('details:not([open])>:not(summary)')).pop()?.getBoundingClientRect()??{right:-99},e=document.querySelector('.top-end');return Math.round(Math.min(...[...e.querySelectorAll('a,summary,button,.me')].filter(z=>z.checkVisibility()&&!z.closest('.pop-body')).map(z=>z.getBoundingClientRect().left))-l.right)}")
                if gap<4: print("bar",st,x,"overlap",gap)
    b.close()
