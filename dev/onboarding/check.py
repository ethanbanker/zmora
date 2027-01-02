#!/usr/bin/env python3
"""Checks the onboarding layer against its rules, as it ships in Zmora:
   python3 -I dev/onboarding/check.py      Exit code 0 means every rule holds.
Duet's checker, changed for where the files went: the page is read from internal/daemon/web/ui/onboarding,
the stand-in daemon from here, the calls from docs/ONBOARDING.md (Duet's CONTRACT.md). Two rules changed with
the page: it may load Zmora's own theme script, and the shipped page must not load the stand-in at all."""
import os, re, sys
HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
WHERE = {'mock.js': HERE, 'preview-theme.css': HERE, 'CONTRACT.md': os.path.join(ROOT, 'docs')}
NAME = {'CONTRACT.md': 'ONBOARDING.md'}
SHIP = ['index.html', 'onboarding.css', 'onboarding.js', 'api.js']          # production files
PREVIEW = ['mock.js', 'preview-theme.css']                                  # preview only, dropped when integrating
DOCS = ['CONTRACT.md']
LIMITS = {'index.html': 4000, 'onboarding.css': 12000, 'onboarding.js': 48000, 'api.js': 6000, 'mock.js': 12000, 'preview-theme.css': 1500}
STEPS = ['owner', 'models', 'knowledge', 'memory', 'agents', 'approvals', 'first_task']
# A fresh customer instance must not inherit one person's stack.
PERSONAL = [r'\bethan\b', r'hermes', r'glimmer', r'tailscale', r'tailnet', r'\bnas\b', r'qwen', r'deepseek', r'exodia', r'\bmuse\b',
            r'courser', r'bunkr', r'duo-engine', r'lazzyfair', r'7800', r'1080', r'radeon', r'\bcotw\b', r'192\.168\.', r'\b10\.\d+\.\d+\.\d+',
            r'100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7])\.', r'/home/(?!you/)\w+', r'claude-', r'gpt-', r'llama', r'ollama', r'anthropic', r'openai\.com']
bad = []
def fail(msg): bad.append(msg)
def read(n):
    p = os.path.join(WHERE.get(n, os.path.join(ROOT, 'internal', 'daemon', 'web', 'ui', 'onboarding')), NAME.get(n, n))
    if not os.path.isfile(p): fail(f'{n}: missing'); return ''
    s = open(p, encoding='utf-8').read()
    if n in LIMITS and len(s.encode()) > LIMITS[n]: fail(f'{n}: {len(s.encode())} bytes, limit {LIMITS[n]}')
    return s
src = {n: read(n) for n in SHIP + PREVIEW + DOCS}

for n in SHIP + PREVIEW:
    s = src[n]
    for pat in PERSONAL:
        for m in re.finditer(pat, s, re.I): fail(f'{n}: personal or stack-specific text "{m.group(0)}" at line {s[:m.start()].count(chr(10)) + 1}')
    for m in re.finditer(r'https?://[^\s\'"`)]+', s):
        if not re.match(r'https?://(127\.0\.0\.1|localhost)(:\d+)?(/|$)', m.group(0)): fail(f'{n}: outside address {m.group(0)}')

h = src['index.html']
if re.search(r'<script(?![^>]*\bsrc=)[^>]*>', h, re.I): fail('index.html: inline <script>')
for m in re.finditer(r'<script[^>]*\bsrc="([^"]+)"', h, re.I):
    if not m.group(1).startswith('./') and m.group(1) != '/ui/theme.js': fail(f'index.html: script from {m.group(1)}')
if re.search(r'\son[a-z]+\s*=', h, re.I): fail('index.html: inline event handler')
if re.search(r'\sstyle\s*=', h, re.I): fail('index.html: style attribute (blocked by the security policy)')
for need in ['id="ob-main"', 'id="ob-list"', 'id="ob-nav"', 'id="ob-navtoggle"', 'id="ob-live"', 'name="viewport"']:
    if need not in h: fail(f'index.html: missing {need}')

css = re.sub(r'/\*.*?\*/', '', src['onboarding.css'], flags=re.S)
if re.search(r'#[0-9a-f]{3,8}\b|\brgba?\(|\bhsla?\(|\boklch\(', css, re.I): fail('onboarding.css: colour literal; use the theme variables')
if re.search(r'@import|url\(', css, re.I): fail('onboarding.css: loads something')
for sel in re.findall(r'([^{}]+){', css):
    sel = sel.strip()
    if sel.startswith('@'): continue
    for part in sel.split(','):
        if '.ob' not in part: fail(f'onboarding.css: selector not scoped to .ob: {part.strip()}')
for v in sorted(set(re.findall(r'var\((--[\w-]+)', css))):
    # Theme variables as ui.css defines them now (pixel UI added --paper/--edge/
    # --act-ink and the font stacks); anything else is still unknown.
    if v not in ['--bg', '--paper', '--sunk', '--line', '--edge', '--local', '--run', '--quiet', '--ink', '--needs', '--bad', '--act-ink', '--sans', '--mono', '--name']: fail(f'onboarding.css: unknown variable {v}')

for n in ['onboarding.js', 'api.js', 'mock.js']:
    s = src[n]
    for pat, why in [(r'\.innerHTML|\.outerHTML|insertAdjacentHTML|document\.write', 'HTML string'), (r'\beval\(|new Function', 'eval'),
                     (r'setTimeout\(\s*[\'"`]', 'string timer'), (r'localStorage', 'localStorage (keys must never land in the browser)')]:
        if re.search(pat, s): fail(f'{n}: {why}')
if re.search(r'\bfetch\(', src['onboarding.js'] + src['mock.js']): fail('only api.js may call fetch')
if 'sessionStorage' in src['onboarding.js']: fail('onboarding.js: sessionStorage')
js = src['onboarding.js']
for st in STEPS:
    if f"id: '{st}'" not in js: fail(f'onboarding.js: step {st} missing')
    if not re.search(rf'\n  {st}\(step, d\)', js): fail(f'onboarding.js: view for {st} missing')
if 'mock' in js: fail('onboarding.js: the shipped page must not load the stand-in')
if "type: 'password'" not in js: fail('onboarding.js: API key field must be a password field')

eps = re.findall(r"'((?:GET|PUT|POST|DELETE) /[^']+)'", src['api.js'])
if len(eps) < 20: fail(f'api.js: only {len(eps)} endpoints listed')
for e in eps:
    if f'`{e}`' not in src['CONTRACT.md']: fail(f'CONTRACT.md: endpoint {e} not described')

if bad:
    print('FAIL'); [print(' -', b) for b in bad]; sys.exit(1)
print(f'OK: {len(SHIP)} production files, {len(PREVIEW)} preview files, {len(eps)} endpoints, {len(STEPS)} steps')
