// Walks the whole setup on the preview backend in headless Chromium, with a virtual passkey device.
// usage: node walk.mjs <onboarding dir> <screenshot dir> [paced]
// "paced" types like a person (about 6 characters a second, 2 s to read each screen) to time a realistic walk.
import c from '@sparticuz/chromium';
import { chromium } from 'playwright-core';
import http from 'http';
import fs from 'fs';
import path from 'path';

const [, , dir, shots, mode] = process.argv;
const paced = mode === 'paced';
fs.mkdirSync(shots, { recursive: true });
const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css' };
const csp = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'";
const srv = http.createServer((q, r) => {
  const f = path.join(dir, decodeURIComponent(new URL(q.url, 'http://x').pathname));
  if (!f.startsWith(path.resolve(dir)) || !fs.existsSync(f) || fs.statSync(f).isDirectory()) { r.writeHead(404); return r.end(); }
  r.writeHead(200, { 'Content-Type': types[path.extname(f)] || 'application/octet-stream', 'Content-Security-Policy': csp });
  fs.createReadStream(f).pipe(r);
}).listen(0, '127.0.0.1');
await new Promise((r) => srv.on('listening', r));
const base = `http://localhost:${srv.address().port}/index.html?mock=1`;

const b = await chromium.launch({ executablePath: await c.executablePath(), args: c.args, headless: true });
const problems = [];
const log = [];
async function session(w, hgt, name, theme) {
  const ctx = await b.newContext({ viewport: { width: w, height: hgt }, deviceScaleFactor: w < 600 ? 2 : 1, isMobile: w < 600, hasTouch: w < 600 });
  const p = await ctx.newPage();
  p.on('console', (m) => { if (m.type() === 'error') problems.push(`${name} console: ${m.text()}`); });
  p.on('pageerror', (e) => problems.push(`${name} pageerror: ${e.message}`));
  const cdp = await ctx.newCDPSession(p);
  await cdp.send('WebAuthn.enable');
  await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } });
  if (theme === 'light') await p.addInitScript(() => { const set = () => document.documentElement && (document.documentElement.dataset.theme = 'light'); set(); document.addEventListener('readystatechange', set); });
  return { ctx, p };
}
const think = (p) => p.waitForTimeout(paced ? 2000 : 150);
async function type(p, sel, text) { const el = p.locator(sel).first(); await el.click(); if (paced) { await el.fill(''); await el.pressSequentially(text, { delay: 160 }); } else await el.fill(text); }
async function shot(p, file) {
  const sw = await p.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  if (sw > 0) problems.push(`${file}: sideways scroll ${sw}px`);
  await p.evaluate(() => window.scrollTo(0, 0));
  await p.screenshot({ path: `${shots}/${file}.png`, fullPage: true });
}
const heading = (p) => p.locator('#ob-main h1').innerText();
async function expectHeading(p, t) { await p.waitForFunction((t) => document.querySelector('#ob-main h1')?.textContent === t, t, { timeout: 15000 }); }

async function walk(w, hgt, name, theme, take) {
  const { ctx, p } = await session(w, hgt, name, theme);
  const t0 = Date.now();
  await p.goto(base); await p.evaluate(() => sessionStorage.clear()); await p.goto(base);
  await expectHeading(p, 'Claim this Zmora'); if (take) await shot(p, `${name}-1-owner`); await think(p);
  // wrong code first
  await type(p, 'input[autocomplete=one-time-code]', '1111-2222'); await type(p, 'input[autocomplete=name]', 'Sam Rivera');
  await p.click('text=Create my passkey'); await p.waitForSelector('.ob-msg[data-k=bad]');
  if (take) await shot(p, `${name}-1-owner-wrongcode`);
  await type(p, 'input[autocomplete=one-time-code]', '2468-1357'); await p.click('text=Create my passkey');
  await expectHeading(p, 'Choose your AI'); if (take) await shot(p, `${name}-2-models-empty`); await think(p);
  // use the discovered local server
  await p.click('text=Found: Model server on this computer'); await think(p);
  await p.click('text=Test and add'); await p.waitForSelector('text=Connected. 2 models found.');
  // add a cloud provider with a bad key, then a good one
  await p.selectOption('select[aria-label=Provider]', 'cloud_a'); await type(p, 'input[type=password]', 'short');
  await p.click('text=Test and add'); await p.waitForSelector('text=That key was refused. Copy it again from the provider.');
  await type(p, 'input[type=password]', 'ex-key-0000000000'); await p.click('text=Test and add'); await p.waitForFunction(() => document.querySelectorAll('[aria-label="Added providers"] li').length === 2);
  await p.selectOption('select[aria-label="Add a fallback model"]', 'cloud-a/fast');
  await p.click('text=Save and continue'); await p.waitForSelector('text=Send a test message first, so you know the model answers.');
  await p.click('text=Send a test message'); await p.waitForSelector('.ob-reply:not([hidden])');
  if (take) await shot(p, `${name}-2-models-filled`); await think(p);
  await p.click('text=Save and continue');
  await expectHeading(p, 'Add your knowledge'); await think(p);
  await type(p, 'input[placeholder="/path/to/your/notes"]', '/home/you/notes'); await p.click('text=Check folder'); await p.waitForSelector('text=Found 214 files Zmora can read.');
  if (take) await shot(p, `${name}-3-knowledge`);
  await p.click('text=Save and continue');
  await expectHeading(p, 'What Zmora should know about you'); await think(p);
  // resume check: reload mid-walk lands on the same step with progress kept
  await p.reload(); await expectHeading(p, 'What Zmora should know about you');
  const doneDots = await p.locator('.ob-step[data-s=done]').count(); if (doneDots !== 3) problems.push(`${name}: after reload ${doneDots} steps done, wanted 3`);
  const nm = await p.locator('#ob-main input[type=text]').first().inputValue(); if (nm !== 'Sam Rivera') problems.push(`${name}: memory name not prefilled (${nm})`);
  await type(p, '#ob-main textarea', 'I run a small design studio.'); if (take) await shot(p, `${name}-4-memory`);
  await p.click('text=Save and continue');
  await expectHeading(p, 'Agents and connections'); await p.waitForSelector('text=Cloud files'); if (take) await shot(p, `${name}-5-agents`); await think(p);
  await p.click('text=Save and continue');
  await expectHeading(p, 'Approvals and budgets'); if (take) await shot(p, `${name}-6-approvals`); await think(p);
  await p.click('text=Save and continue');
  await expectHeading(p, 'Give Zmora its first task'); await think(p);
  await p.click('text=Tell me what you can do with this setup'); if (take) await shot(p, `${name}-7-first-task`);
  await p.click('text=Start the task');
  await expectHeading(p, 'Zmora is ready');
  const secs = (Date.now() - t0) / 1000;
  if (take) await shot(p, `${name}-8-ready`);
  if (take && w < 600) { await p.click('#ob-navtoggle'); await shot(p, `${name}-8-ready-checklist-open`); }
  const shown = await p.locator('.ob-time').innerText();
  log.push(`${name}${paced ? ' (paced)' : ''}: walked owner to first task in ${secs.toFixed(1)} s (page shows ${shown})`);
  await ctx.close();
  return secs;
}

if (paced) await walk(1440, 900, 'desktop-dark', 'dark', false);
else {
  await walk(1440, 900, 'desktop-dark', 'dark', true);
  await walk(390, 844, 'phone-dark', 'dark', true);
  await walk(1440, 900, 'desktop-light', 'light', true);
  await walk(390, 844, 'phone-light', 'light', true);
}
await b.close(); srv.close();
console.log(log.join('\n'));
console.log(problems.length ? `PROBLEMS:\n${problems.join('\n')}` : 'no problems');
process.exit(problems.length ? 1 : 0);
