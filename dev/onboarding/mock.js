// PREVIEW ONLY: a pretend daemon so the setup flow can be walked and tested without a real instance.
// Loaded only with ?mock=1. Delete this file in production builds; the page then says preview is unavailable.
// It keeps its state in sessionStorage, so a reload shows how resume works. The setup code is 2468-1357.
const KEY = 'zmora-setup-preview';
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const rnd = (n) => { const a = new Uint8Array(n); crypto.getRandomValues(a); return btoa(String.fromCharCode(...a)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, ''); };
const STEP_IDS = ['owner', 'models', 'knowledge', 'memory', 'agents', 'approvals', 'first_task'];

function load() {
  try { const s = JSON.parse(sessionStorage.getItem(KEY)); if (s) return s; } catch { /* fresh */ }
  return { fresh: true, steps: Object.fromEntries(STEP_IDS.map((k) => [k, 'todo'])), data: { started_at: new Date().toISOString() }, srv: { providers: 0, kb: 0, tasks: {} } };
}
let db = load();
const persist = () => sessionStorage.setItem(KEY, JSON.stringify(db));
const pub = () => ({ fresh: db.fresh, steps: db.steps, data: db.data });
const fail = (status, error) => { const e = new Error(error); e.status = status; throw e; };

const CATALOG = {
  kinds: [
    { id: 'openai_compatible', label: 'Local or self-hosted server (OpenAI-compatible)', needs_url: true, needs_key: false, default_url: 'http://127.0.0.1:8080/v1' },
    { id: 'cloud_a', label: 'Example Cloud AI', needs_url: false, needs_key: true },
    { id: 'cloud_b', label: 'Example Router', needs_url: false, needs_key: true },
  ],
  found: [{ kind: 'openai_compatible', label: 'Model server on this computer', url: 'http://127.0.0.1:8080/v1' }],
};
const MODELS = {
  openai_compatible: [{ id: 'local/general-small', label: 'General small', local: true }, { id: 'local/coder-medium', label: 'Coder medium', local: true }],
  cloud_a: [{ id: 'cloud-a/large', label: 'Large', price_in: 3, price_out: 15 }, { id: 'cloud-a/fast', label: 'Fast', price_in: 0.25, price_out: 1.25 }],
  cloud_b: [{ id: 'cloud-b/auto', label: 'Auto', price_in: 1, price_out: 4 }],
};
const CONNECTIONS = [
  { id: 'email', label: 'Email', about: 'read and draft mail', connected: false },
  { id: 'calendar', label: 'Calendar', about: 'see and plan events', connected: false },
  { id: 'files', label: 'Cloud files', about: 'read shared documents', connected: false },
];

async function route(method, path, body) {
  await wait(120 + Math.random() * 280);
  const owner = !!db.srv.passkey; // the real daemon signs the owner in when the passkey is saved
  const needOwner = () => { if (!owner && !path.startsWith('/setup/owner') && path !== '/setup/state') fail(401, 'Sign in as the owner first.'); };
  needOwner();
  let m;
  if (method === 'GET' && path === '/setup/state') return pub();
  if (method === 'PUT' && (m = path.match(/^\/setup\/steps\/(\w+)$/))) {
    if (!STEP_IDS.includes(m[1])) fail(404, 'No such step.');
    if (!['done', 'skipped', 'todo'].includes(body.status)) fail(400, 'Bad status.');
    if (m[1] === 'owner' && !db.srv.passkey) fail(403, 'Make the passkey first.');
    db.steps[m[1]] = body.status; db.data[m[1]] = body.data || {}; persist(); return pub();
  }
  if (path === '/setup/owner/claim') {
    if (owner) fail(409, 'This Zmora already has an owner.');
    if (String(body.code).replace(/\s/g, '') !== '2468-1357') fail(400, "That setup code doesn't match. Copy it again from the terminal.");
    db.srv.claim = rnd(16); persist(); return { claim_token: db.srv.claim };
  }
  if (path === '/setup/owner/passkey/options') {
    if (body.claim_token !== db.srv.claim) fail(403, 'Start again with the setup code.');
    db.srv.challenge = rnd(32); persist();
    return { publicKey: { challenge: db.srv.challenge, rp: { name: 'Zmora', id: location.hostname }, user: { id: rnd(16), name: 'owner', displayName: 'Owner' },
      pubKeyCredParams: [{ type: 'public-key', alg: -7 }, { type: 'public-key', alg: -257 }], timeout: 60000, attestation: 'none',
      authenticatorSelection: { residentKey: 'required', userVerification: 'preferred' } } };
  }
  if (path === '/setup/owner/passkey') {
    if (body.claim_token !== db.srv.claim) fail(403, 'Start again with the setup code.');
    const cd = JSON.parse(atob(body.credential.response.clientDataJSON.replace(/-/g, '+').replace(/_/g, '/')));
    if (cd.type !== 'webauthn.create' || cd.challenge !== db.srv.challenge) fail(400, "The passkey didn't check out. Try again.");
    db.srv.passkey = body.credential.id; persist(); return { ok: true };
  }
  if (method === 'GET' && path === '/setup/providers/catalog') return CATALOG;
  if (path === '/setup/providers/test') {
    await wait(500);
    const k = CATALOG.kinds.find((x) => x.id === body.kind);
    if (!k) fail(400, 'Unknown provider.');
    if (k.needs_key && String(body.key || '').length < 8) return { ok: false, error: 'That key was refused. Copy it again from the provider.' };
    if (k.needs_url && !/^https?:\/\/\S+$/.test(body.url || '')) return { ok: false, error: 'That address does not look right.' };
    return { ok: true, models: MODELS[body.kind] };
  }
  if (path === '/setup/providers') { db.srv.providers += 1; persist(); return { id: `p${db.srv.providers}` }; }
  if (path === '/setup/models') { if (!body.main) fail(400, 'Pick a main model.'); return { ok: true }; }
  if (path === '/setup/models/try') {
    await wait(700);
    const local = String(body.model).startsWith('local/');
    return { ok: true, reply: 'Hello. I can read your files, draft and plan, and I will ask before anything risky.', ms: local ? 1400 : 900, usd: local ? 0 : 0.0006 };
  }
  if (path === '/setup/knowledge/check') {
    if (!String(body.path).startsWith('/')) return { ok: false, error: 'Use a full path that starts with /.' };
    return { ok: true, files: 214, bytes: 18_400_000 };
  }
  if (path === '/setup/knowledge') { db.srv.kb += 1; persist(); return { id: `kb${db.srv.kb}` }; }
  if ((m = path.match(/^\/setup\/knowledge\/(\w+)\/import$/))) return { files: body instanceof FormData ? body.getAll('files').length : 0 };
  if (path === '/setup/memory' || path === '/setup/agents' || path === '/setup/approvals') return { ok: true };
  if (method === 'GET' && path === '/setup/connections/catalog') return { connections: CONNECTIONS };
  if ((m = path.match(/^\/setup\/connections\/(\w+)\/start$/))) return { url: '' };
  if (path === '/setup/first-task') {
    const id = `t${Date.now()}`; db.srv.tasks[id] = { at: Date.now(), text: body.text, agent: body.agent }; persist(); return { task_id: id };
  }
  if (method === 'GET' && (m = path.match(/^\/tasks\/(\w+)$/))) {
    const t = db.srv.tasks[m[1]]; if (!t) fail(404, 'No such task.');
    if (Date.now() - t.at < 3500) return { status: 'working' };
    return { status: 'done', summary: `${t.agent} finished: here is a short answer to "${t.text}". (Preview reply.)`, cost_usd: 0.002 };
  }
  if (path === '/setup/finish') { db.fresh = false; persist(); return { home: './index.html?mock=1&done=1' }; }
  fail(404, `Preview has no ${method} ${path}`);
}

export function install(api) {
  api.request = (method, path, body) => route(method, path.split('?')[0], body);
  window.zmoraPreviewReset = () => { sessionStorage.removeItem(KEY); db = load(); };
}
