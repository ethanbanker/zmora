"""Checks night.css and night.html, the background of the home page. usage: python3 night/check.py [FOLDER]"""
import os, re, sys
from html.parser import HTMLParser

D = sys.argv[1] if len(sys.argv) > 1 else os.path.dirname(os.path.abspath(__file__))
bad = []


def need(ok, why):
    if not ok:
        bad.append(why)


def read(name, most):
    p = os.path.join(D, name)
    if not os.path.isfile(p):
        bad.append(f"{name} is missing")
        return ""
    b = open(p, "rb").read()
    need(len(b) <= most, f"{name} has {len(b)} bytes, at most {most}")
    return b.decode("utf-8")


css, page = read("night.css", 10_000), read("night.html", 6_000)

# The fragment
VOID = {"path", "circle", "ellipse", "rect", "line", "polygon", "polyline", "use", "stop", "br"}
MAY = {"div", "span", "i", "svg", "g", "defs", "symbol", "lineargradient", "radialgradient", "mask", "clippath"} | VOID


class Tree(HTMLParser):
    n = depth = roots = 0

    def handle_starttag(self, tag, attrs, closed=False):
        a = dict(attrs)
        self.n += 1
        need(tag in MAY, f"night.html: <{tag}> is not for a picture")
        if self.depth == 0:
            self.roots += 1
            need("night" in (a.get("class") or "").split() and a.get("aria-hidden") == "true", 'night.html: the outermost element needs class="night" and aria-hidden="true"')
        for k, v in attrs:
            need(not k.startswith("on") and k not in ("style", "src", "tabindex"), f"night.html: no {k}")
            if k.endswith("href"):
                need((v or "").startswith("#"), "night.html: links only to its own symbols")
            if k == "id":
                need((v or "").startswith("night-"), "night.html: every id begins with night-")
            if k in ("fill", "stroke", "stop-color"):
                need(v in ("none", "currentColor") or (v or "").startswith(("url(#night-", "var(--")), f"night.html: {k} is none, currentColor, a var() or its own gradient")
        if not closed and tag not in VOID:
            self.depth += 1

    def handle_startendtag(self, tag, attrs):
        self.handle_starttag(tag, attrs, True)

    def handle_endtag(self, tag):
        if tag not in VOID:
            self.depth -= 1

    def handle_data(self, data):
        need(not data.strip(), "night.html: no words")


t = Tree()
t.feed(page)
t.close()
need(t.roots == 1 and t.depth == 0, "night.html: exactly one outermost element, closed")
need(t.n <= 40, f"night.html: {t.n} elements, at most 40")

# The style sheet
css = re.sub(r"/\*.*?\*/", "", css, flags=re.S)
need(css.count("{") == css.count("}"), "night.css: braces do not match")
for w in ("url(", "@import", "@font-face", "http", "</", "expression", "backdrop-filter", "mix-blend-mode", "will-change", "!important"):
    need(w not in css, f"night.css: no {w}")
need(not re.search(r"#[0-9a-fA-F]{3,8}\b(?=[^{}]*[;}])", css), "night.css: no colours of its own; use var(--run) and the others")
need(not re.search(r"\b(rgba?|hsla?|oklch|oklab|lab|lch)\(", css), "night.css: no colours of its own; use color-mix with the variables")
need(not re.search(r"var\(--(needs|bad|act|focus)", css), "night.css: --needs, --bad, --act and --focus mean something else")


def blocks(s):
    out, i = [], 0
    while (a := s.find("{", i)) >= 0:
        d, j = 1, a + 1
        while j < len(s) and d:
            d += {"{": 1, "}": -1}.get(s[j], 0)
            j += 1
        out.append((s[i:a].strip(), s[a + 1:j - 1]))
        i = j
    return out


def walk(s, moving=False):
    for head, body in blocks(s):
        if head.startswith("@keyframes"):
            need(head.split()[1].startswith("night-"), "night.css: names of keyframes begin with night-")
            for _, b in blocks(body):
                for p in re.findall(r"([\w-]+)\s*:", b):
                    need(p in ("transform", "opacity", "translate", "rotate", "scale", "animation-timing-function"), f"night.css: {p} may not be animated, only transform and opacity")
        elif head.startswith("@media"):
            walk(body, moving or bool(re.search(r"prefers-reduced-motion:\s*no-preference", head)))
        elif head.startswith("@"):
            need(False, f"night.css: no {head.split()[0]}")
        else:
            for one in re.split(r",(?![^()]*\))", head):
                need(".night" in one, f"night.css: {one.strip()} reaches past the background")
            for p, v in re.findall(r"([\w-]+)\s*:\s*([^;]+)", body):
                need(p != "transition" and not p.startswith("transition-") or moving, "night.css: transitions only inside prefers-reduced-motion: no-preference")
                stops = p == "animation-play-state" or v.strip() == "none"
                if p.startswith("animation") and not stops:
                    need(moving, "night.css: animation only inside @media (prefers-reduced-motion: no-preference)")
                if p in ("animation", "animation-duration") and not stops:
                    for a in re.split(r",(?![^()]*\))", v):
                        ts = [float(x) * (0.001 if u == "ms" else 1) for x, u in re.findall(r"(?<![\w.-])(\d*\.?\d+)(ms|s)\b", a)]
                        need(ts and ts[0] >= 12, f"night.css: {a.strip()} is too quick; a round takes 12 s or more, written as a number")


walk(css)
flat = re.sub(r"\s+", "", css).replace('"', "").replace("'", "")
need("pointer-events:none" in flat, "night.css: .night needs pointer-events: none")
need("position:fixed" in flat and "z-index:-1" in flat, "night.css: .night needs position: fixed and z-index: -1")
need("prefers-reduced-motion:no-preference" in flat, "night.css: nothing lives; put the motion inside prefers-reduced-motion: no-preference")
need("animation-play-state:paused" in flat, "night.css: it has to be able to stand still (animation-play-state: paused)")
need("[data-night=still]" in flat, 'night.css: it has to stand still under :root[data-night="still"]')
need("#decisions:not([hidden])" in flat, "night.css: it has to stand still while #decisions:not([hidden]) is on the page")
need("[data-theme=light]" in flat, "night.css: say how it looks under :root[data-theme=light]")
need("max-width" in flat or "min-width" in flat, "night.css: say how it looks on a phone")

if bad:
    print("\n".join(dict.fromkeys(bad)))
    sys.exit(1)
print("night.css and night.html keep the rules")
