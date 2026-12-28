// Zmora first-run setup: owner -> AI models -> knowledge -> memory -> agents -> approvals -> first task.
// Progress lives on the daemon (GET /setup/state), so a reload or another device resumes where it stopped.
// No HTML strings: every element is built with h() and text goes in as textContent.
import { api } from './api.js';

const STEPS = [
  { id: 'owner', short: 'Owner', title: 'Claim this Zmora', required: true },
  { id: 'models', short: 'AI models', title: 'Choose your AI', required: true },
  { id: 'knowledge', short: 'Knowledge', title: 'Add your knowledge' },
  { id: 'memory', short: 'Memory', title: 'What Zmora should know about you' },
  { id: 'agents', short: 'Agents', title: 'Agents and connections' },
  { id: 'approvals', short: 'Approvals', title: 'Approvals and budgets' },
  { id: 'first_task', short: 'First task', title: 'Give Zmora its first task' },
];
const DONE = (s) => s === 'done' || s === 'skipped';
const $ = (id) => document.getElementById(id);

let S = { steps: {}, data: {} }; // server state
let cur = 'owner';

function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k === 'text') el.textContent = v;
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (['value', 'checked', 'disabled', 'hidden', 'selected', 'multiple', 'required'].includes(k)) el[k] = v;
    else el.setAttribute(k, v === true ? '' : String(v));
  }
  for (const c of kids.flat()) if (c !== null && c !== undefined && c !== false) el.append(c.nodeType ? c : String(c));
  return el;
}
const field = (label, input, hint) => h('label', { class: 'ob-field' }, h('span', { text: label }), input, hint ? h('small', { class: 'ob-hint', text: hint }) : null);
const msg = () => h('p', { class: 'ob-msg', role: 'status' });
function say(el, text, kind) { el.textContent = text || ''; if (kind) el.dataset.k = kind; else delete el.dataset.k; if (text) $('ob-live').textContent = text; }
const money = (v) => (v === null || v === undefined || v === '' ? '' : `$${Number(v).toFixed(Number(v) < 0.01 && Number(v) > 0 ? 4 : 2)}`);
const num = (el) => (el.value.trim() === '' ? null : Math.max(0, Number(el.value)));

async function busy(btn, fn) {
  const label = btn.textContent; btn.disabled = true; btn.setAttribute('aria-busy', 'true');
  try { return await fn(); } finally { btn.disabled = false; btn.removeAttribute('aria-busy'); btn.textContent = label; }
}
async function save(step, status, data) {
  S = await api.step(step, status, data);
  const next = STEPS.find((s) => !DONE(S.steps[s.id]));
  go(next ? next.id : 'finish');
}
function actions(primary, step, extra) {
  const row = h('div', { class: 'ob-actions' }, primary);
  if (extra) row.append(extra);
  if (!step.required) row.append(h('button', { class: 'ob-link', type: 'button', text: 'Skip for now', onclick: (e) => busy(e.target, () => save(step.id, 'skipped')) }));
  return row;
}

// ---------- checklist ----------
function nav() {
  const list = $('ob-list'); list.replaceChildren();
  const ownerDone = DONE(S.steps.owner);
  STEPS.forEach((s, i) => {
    const st = S.steps[s.id] || 'todo';
    const reachable = s.id === 'owner' || (ownerDone && (DONE(st) || STEPS.slice(0, i).every((p) => DONE(S.steps[p.id]) || !p.required)));
    list.append(h('li', {}, h('button', {
      class: 'ob-step', type: 'button', 'data-s': st, disabled: !reachable,
      'aria-current': s.id === cur ? 'step' : null,
      onclick: () => { go(s.id); $('ob-nav').dataset.open = 'false'; $('ob-navtoggle').setAttribute('aria-expanded', 'false'); },
    }, h('span', { class: 'ob-dot', 'aria-hidden': 'true' }), h('span', { text: s.short }),
      st === 'done' ? h('span', { class: 'ob-live', text: ' (done)' }) : st === 'skipped' ? h('span', { class: 'ob-opt', text: 'skipped' }) : s.required ? null : h('span', { class: 'ob-opt', text: 'optional' }))));
  });
  const idx = STEPS.findIndex((s) => s.id === cur);
  const doneCount = STEPS.filter((s) => DONE(S.steps[s.id])).length;
  $('ob-navnow').textContent = idx < 0 ? 'Setup complete' : `Step ${idx + 1} of ${STEPS.length} · ${STEPS[idx].short}`;
  $('ob-barfill').style.width = `${Math.round((doneCount / STEPS.length) * 100)}%`;
}

function go(id) {
  cur = id;
  const main = $('ob-main');
  const step = STEPS.find((s) => s.id === id);
  const view = step ? VIEWS[id](step, (S.data && S.data[id]) || {}) : finishView();
  main.replaceChildren(view);
  nav();
  main.focus({ preventScroll: true });
  window.scrollTo(0, 0);
  if (history.replaceState) history.replaceState(null, '', `#${id}`);
}
const head = (step, lead) => [h('h1', { text: step.title }), h('p', { class: 'ob-lead', text: lead })];

// ---------- base64url for passkeys ----------
const b64u = {
  dec: (s) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((s.length + 3) % 4)), (c) => c.charCodeAt(0)),
  enc: (buf) => btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, ''),
};
function creationOptions(o) {
  const pk = structuredClone(o.publicKey || o);
  pk.challenge = b64u.dec(pk.challenge);
  pk.user.id = b64u.dec(pk.user.id);
  for (const c of pk.excludeCredentials || []) c.id = b64u.dec(c.id);
  return { publicKey: pk };
}
function credentialJSON(c) {
  const r = c.response;
  return {
    id: c.id, rawId: b64u.enc(c.rawId), type: c.type,
    response: { clientDataJSON: b64u.enc(r.clientDataJSON), attestationObject: b64u.enc(r.attestationObject), transports: r.getTransports ? r.getTransports() : [] },
    clientExtensionResults: c.getClientExtensionResults ? c.getClientExtensionResults() : {},
  };
}

// ---------- steps ----------
const VIEWS = {
  owner(step, d) {
    if (S.steps.owner === 'done') {
      return h('section', {}, ...head(step, 'This Zmora already has an owner. Only the owner can change setup.'),
        h('div', { class: 'ob-card' }, h('h2', { text: d.name ? `Owner: ${d.name}` : 'Owner is set' }), h('p', { text: d.passkey === false ? 'Signed in with the setup code. Make a passkey later under Settings, once this Zmora has a site address.' : 'Signed in with a passkey on this device.' })),
        actions(h('button', { class: 'ob-btn ob-primary', type: 'button', text: 'Continue', onclick: () => go(STEPS.find((s) => !DONE(S.steps[s.id]))?.id || 'finish') }), step));
    }
    const code = h('input', { type: 'text', autocomplete: 'one-time-code', inputmode: 'text', spellcheck: 'false', required: true });
    // A link from the installer carries the code after #code=, which never reaches a server log.
    const given = /^#code=([A-Za-z0-9-]{4,64})$/.exec(location.hash);
    if (given) { code.value = given[1]; history.replaceState(null, '', location.pathname + location.search); }
    const name = h('input', { type: 'text', autocomplete: 'name', required: true });
    const m = msg();
    const supported = S.passkeys === false || !!(window.PublicKeyCredential && navigator.credentials && navigator.credentials.create);
    // Recovery codes are shown once, here: they let the owner in when every passkey is lost.
    const showCodes = (codes) => new Promise((resolve) => {
      const ok = h('button', { class: 'ob-btn ob-primary', type: 'button', text: 'I have written them down', onclick: () => resolve() });
      $('ob-main').replaceChildren(h('section', {}, h('h1', { text: 'Your recovery codes' }),
        h('p', { class: 'ob-lead', text: 'If you lose every passkey, one of these gets you back in. Each works once. Keep them somewhere safe, away from this device. They are not shown again.' }),
        h('div', { class: 'ob-card' }, h('ul', { class: 'ob-items', 'aria-label': 'Recovery codes' }, ...codes.map((c) => h('li', { class: 'ob-item', text: c })))),
        h('div', { class: 'ob-actions' }, ok)));
      ok.focus();
    });
    const go1 = h('button', { class: 'ob-btn ob-primary', type: 'button', text: S.passkeys === false ? 'Claim this Zmora' : 'Create my passkey', disabled: !supported });
    go1.addEventListener('click', () => busy(go1, async () => {
      if (!code.value.trim() || !name.value.trim()) return say(m, 'Fill in the setup code and your name first.', 'bad');
      try {
        say(m, 'Checking the setup code…');
        const claimed = await api.claim(code.value.trim(), name.value.trim());
        const claim_token = claimed.claim_token;
        let done;
        if (claimed.passkey === false) {
          done = await api.passkey(claim_token, null); // no site address yet, so no passkey can work here
        } else {
          say(m, 'Your device will ask you to make a passkey.');
          const opts = await api.passkeyOptions(claim_token);
          let cred;
          try { cred = await navigator.credentials.create(creationOptions(opts)); } catch (e) {
            return say(m, e && e.name === 'NotAllowedError' ? 'The passkey was cancelled. Try again when ready.' : "This device couldn't make a passkey. Try another browser or your phone.", 'bad');
          }
          done = await api.passkey(claim_token, credentialJSON(cred));
        }
        if (done && done.codes && done.codes.length) await showCodes(done.codes);
        await save('owner', 'done', { name: name.value.trim(), passkey: claimed.passkey !== false });
      } catch (e) { say(m, e.message, 'bad'); }
    }));
    return h('section', {}, ...head(step, S.passkeys === false ? 'Prove you own this instance with the setup code. Passkeys come later, once this Zmora has a site address.' : 'Prove you own this instance, then sign in with a passkey. There is no password to remember or leak.'),
      h('div', { class: 'ob-card' },
        field('Setup code', code, 'The installer printed one. It works for 15 minutes; running the installer again prints a new one, as does zmora code.'),
        field('Your name', name),
        supported ? null : h('p', { class: 'ob-msg', 'data-k': 'bad', text: "This browser can't make passkeys. Open this page in a current browser or on your phone." }),
        m),
      actions(go1, step));
  },

  models(step, d) {
    const providers = [...(d.providers || [])]; // {id,label,kind,models:[{id,label,price_in,price_out,local}]}
    let catalog = { kinds: [], found: [] };
    const kind = h('select', { 'aria-label': 'Provider' });
    const url = h('input', { type: 'url', spellcheck: 'false', placeholder: 'http://localhost:8080/v1' });
    const key = h('input', { type: 'password', autocomplete: 'off', spellcheck: 'false' });
    const label = h('input', { type: 'text', placeholder: 'Optional name' });
    const urlF = field('Server address', url, 'Where the model server answers.');
    const keyF = field('API key', key, 'Sent to Zmora only and kept on this instance. Never stored in the browser.');
    const found = h('div', { class: 'ob-chips', role: 'group', 'aria-label': 'Found on this computer' });
    const pm = msg();
    const list = h('ul', { class: 'ob-items', 'aria-label': 'Added providers' });
    const main = h('select', { 'aria-label': 'Main model' });
    const fbList = h('ul', { class: 'ob-items', 'aria-label': 'Fallback order' });
    const fbAdd = h('select', { 'aria-label': 'Add a fallback model' });
    const fallbacks = [...(d.fallbacks || [])];
    const capTask = h('input', { type: 'number', min: '0', step: '0.01', inputmode: 'decimal', value: d.caps?.task_usd ?? '' , placeholder: '1.00' });
    const capDay = h('input', { type: 'number', min: '0', step: '0.01', inputmode: 'decimal', value: d.caps?.day_usd ?? '', placeholder: '10.00' });
    const tm = msg();
    const reply = h('div', { class: 'ob-reply', hidden: true });
    let tried = !!d.tried;

    const allModels = () => providers.flatMap((p) => (p.models || []).map((x) => ({ ...x, provider: p.label || p.kind, pid: p.id })));
    const labelOf = (id) => { const x = allModels().find((m) => m.id === id); return x ? `${x.label || x.id} · ${x.provider}` : id; };
    function fillSelect(sel, placeholder, skip) {
      const keep = sel.value; sel.replaceChildren(h('option', { value: '', text: placeholder }));
      for (const p of providers) {
        const g = h('optgroup', { label: p.label || p.kind });
        for (const x of p.models || []) if (!skip.includes(x.id)) {
          const price = x.local ? 'free, runs here' : x.plan ? 'in your subscription' : x.price_in != null ? `$${x.price_in}/$${x.price_out} per M tokens` : '';
          g.append(h('option', { value: x.id, text: price ? `${x.label || x.id} (${price})` : x.label || x.id }));
        }
        if (g.children.length) sel.append(g);
      }
      sel.value = keep;
      if (sel.value !== keep) sel.value = '';
    }
    function drawProviders() {
      list.replaceChildren(...providers.map((p) => h('li', { class: 'ob-item' },
        h('span', { class: 'ob-grow', text: `${p.label || p.kind} · ${(p.models || []).length} models` }), h('span', { class: 'ob-tag', 'data-k': 'ok', text: 'connected' }))));
      list.hidden = !providers.length;
      fillSelect(main, providers.length ? 'Pick a model' : 'Add a provider first', []);
      if (!main.value && d.main) main.value = d.main;
      if (!main.value) { const first = allModels()[0]; if (first) main.value = first.id; }
      drawFallbacks();
    }
    function drawFallbacks() {
      fbList.replaceChildren(...fallbacks.map((id, i) => h('li', { class: 'ob-item' },
        h('span', { class: 'ob-tag', text: String(i + 1) }), h('span', { class: 'ob-grow', text: labelOf(id) }),
        h('button', { class: 'ob-btn ob-small', type: 'button', text: '↑', 'aria-label': 'Move up', disabled: i === 0, onclick: () => { [fallbacks[i - 1], fallbacks[i]] = [fallbacks[i], fallbacks[i - 1]]; drawFallbacks(); } }),
        h('button', { class: 'ob-btn ob-small', type: 'button', text: 'Remove', onclick: () => { fallbacks.splice(i, 1); drawFallbacks(); } }))));
      fbList.hidden = !fallbacks.length;
      fillSelect(fbAdd, 'Add a fallback…', [main.value, ...fallbacks]);
    }
    function onKind() {
      const k = catalog.kinds.find((x) => x.id === kind.value) || {};
      urlF.hidden = !k.needs_url; keyF.hidden = !k.needs_key;
      if (k.needs_url && !url.value) url.value = k.default_url || '';
    }
    kind.addEventListener('change', () => { url.value = ''; onKind(); });
    main.addEventListener('change', () => { tried = false; drawFallbacks(); });
    fbAdd.addEventListener('change', () => { if (fbAdd.value) { fallbacks.push(fbAdd.value); fbAdd.value = ''; drawFallbacks(); } });

    // A subscription is signed in to, not given a key: the machine's own program shows a
    // link, you sign in there and paste back the code it shows. Each account signed in to
    // is one more provider; when one reaches its limit the next takes over.
    const sub = h('div', { class: 'ob-plan', hidden: true });
    const subMsg = msg();
    const added = (t) => {
      providers.push({ id: t.id, kind: t.kind, label: t.label, models: t.models || [] });
      drawProviders();
      if (!main.value && (t.models || []).length) { main.value = t.models[0].id; main.dispatchEvent(new Event('change')); }
      const n = (t.models || []).length;
      say(subMsg, `Signed in as ${t.account}. ${n === 1 ? '1 model' : `${n} models`} found. You can sign in to another account too; they take turns when one reaches its limit.`, 'ok');
      drawSub();
    };
    function drawSub() {
      const si = catalog.signin;
      if (!si) { sub.hidden = true; return; }
      sub.hidden = false;
      const mine = providers.filter((p) => p.kind === si.kind).length;
      const kids = [h('h3', { text: si.label }), h('p', { text: 'Sign in with your own account. No key needed, and nothing is billed per use.' })];
      if (!si.available) { kids.push(h('p', { class: 'ob-msg', 'data-k': 'bad', text: si.missing || '' })); sub.replaceChildren(...kids); return; }
      for (const f of si.found || []) {
        kids.push(h('div', { class: 'ob-row ob-found' }, h('span', { class: 'ob-grow', text: `${f.account} is signed in on this machine already.` }),
          h('button', { class: 'ob-btn', type: 'button', text: 'Use it', onclick: (ev) => busy(ev.currentTarget, async () => {
            try {
              say(subMsg, 'Adding it…');
              const t = await api.adopt(f.dir);
              if (!t.ok) return say(subMsg, t.error, 'bad');
              si.found = si.found.filter((x) => x !== f);
              added(t);
            } catch (e) { say(subMsg, e.message, 'bad'); }
          }) })));
      }
      const go = h('button', { class: mine ? 'ob-btn' : 'ob-btn ob-primary', type: 'button', text: mine ? 'Sign in to another account' : 'Sign in' });
      const steps = h('div', { class: 'ob-steps', hidden: true });
      go.addEventListener('click', () => busy(go, async () => {
        try {
          say(subMsg, 'Getting a sign-in link…');
          const s = await api.signIn();
          const code = h('input', { type: 'text', autocomplete: 'off', spellcheck: 'false', autocapitalize: 'off', placeholder: 'Paste the code here' });
          const done = h('button', { class: 'ob-btn ob-primary', type: 'button', text: 'Finish signing in' });
          done.addEventListener('click', () => busy(done, async () => {
            if (!code.value.trim()) return say(subMsg, 'Paste the code the sign-in page shows.', 'bad');
            try {
              say(subMsg, 'Signing in…');
              const t = await api.endSignIn(s.id, code.value.trim());
              code.value = '';
              if (!t.ok) { steps.hidden = true; go.hidden = false; return say(subMsg, `${t.error} Press Sign in to try again.`, 'bad'); }
              steps.hidden = true; added(t);
            } catch (e) { say(subMsg, e.message, 'bad'); }
          }));
          code.addEventListener('keydown', (ev) => { if (ev.key === 'Enter') done.click(); });
          steps.replaceChildren(
            h('p', {}, '1. ', h('a', { href: s.url, target: '_blank', rel: 'noopener noreferrer', class: 'ob-btn', text: 'Open the sign-in page' }), ' and sign in. Any device works, your phone too.'),
            h('p', { text: '2. Copy the code it shows you, and paste it here:' }),
            field('Code', code), done);
          steps.hidden = false; go.hidden = true;
          say(subMsg, '');
          code.focus();
        } catch (e) { say(subMsg, e.message, 'bad'); }
      }));
      kids.push(go, steps);
      sub.replaceChildren(...kids);
    }

    const testBtn = h('button', { class: 'ob-btn', type: 'button', text: 'Test and add' });
    testBtn.addEventListener('click', () => busy(testBtn, async () => {
      const p = { kind: kind.value, url: urlF.hidden ? '' : url.value.trim(), key: keyF.hidden ? '' : key.value, label: label.value.trim() };
      if (!p.kind) return say(pm, 'Pick a provider first.', 'bad');
      try {
        say(pm, 'Connecting…');
        const t = await api.testProvider(p);
        if (!t.ok) return say(pm, t.error || "That didn't connect. Check the address and key.", 'bad');
        const { id } = await api.addProvider(p);
        const k = catalog.kinds.find((x) => x.id === p.kind) || {};
        providers.push({ id, kind: p.kind, label: p.label || k.label || p.kind, models: t.models || [] });
        key.value = ''; label.value = '';
        const n = (t.models || []).length;
        say(pm, `Connected. ${n === 1 ? '1 model' : `${n} models`} found.`, 'ok');
        drawProviders();
        if (!main.value && n) { main.value = t.models[0].id; main.dispatchEvent(new Event('change')); }
      } catch (e) { say(pm, e.message, 'bad'); }
    }));

    const tryBtn = h('button', { class: 'ob-btn', type: 'button', text: 'Send a test message' });
    tryBtn.addEventListener('click', () => busy(tryBtn, async () => {
      if (!main.value) return say(tm, 'Pick a main model first.', 'bad');
      try {
        say(tm, 'Asking the model…');
        const r = await api.tryModel(main.value);
        if (!r.ok) { tried = false; return say(tm, r.error || 'The model did not answer.', 'bad'); }
        tried = true;
        reply.hidden = false; reply.textContent = r.reply || '';
        say(tm, `It answered in ${(r.ms / 1000).toFixed(1)} s${r.usd ? `, cost ${money(r.usd)}` : ', no cost'}.`, 'ok');
      } catch (e) { say(tm, e.message, 'bad'); }
    }));

    const next = h('button', { class: 'ob-btn ob-primary', type: 'button', text: 'Save and continue' });
    next.addEventListener('click', () => busy(next, async () => {
      if (!main.value) return say(tm, 'Pick a main model to continue.', 'bad');
      if (!tried) return say(tm, 'Send a test message first, so you know the model answers.', 'bad');
      const caps = { task_usd: num(capTask), day_usd: num(capDay) };
      try {
        await api.saveModels({ main: main.value, fallbacks, caps });
        await save('models', 'done', { providers: providers.map(({ id, kind: k, label: l, models }) => ({ id, kind: k, label: l, models })), main: main.value, fallbacks, caps, tried: true });
      } catch (e) { say(tm, e.message, 'bad'); }
    }));

    api.catalog().then((c) => {
      catalog = c || catalog;
      const opt = (k) => h('option', { value: k.id, text: k.label });
      const plain = (catalog.kinds || []).filter((k) => !k.advanced), adv = (catalog.kinds || []).filter((k) => k.advanced);
      kind.replaceChildren(h('option', { value: '', text: 'Pick a provider' }), ...plain.map(opt),
        ...(adv.length ? [h('optgroup', { label: 'Advanced: with an API key, billed by use' }, ...adv.map(opt))] : []));
      drawSub();
      found.replaceChildren(...(catalog.found || []).map((f) => h('button', { class: 'ob-chip', type: 'button', text: `Found: ${f.label}`, onclick: () => { kind.value = f.kind; onKind(); url.value = f.url || ''; key.value = ''; label.value = f.label || ''; testBtn.focus(); } })));
      found.hidden = !(catalog.found || []).length;
      onKind();
    }).catch((e) => say(pm, e.message, 'bad'));
    drawProviders();

    return h('section', {}, ...head(step, 'Connect at least one AI provider, cloud or running on your own computer. Zmora lists the models it finds so you can pick from them.'),
      h('div', { class: 'ob-card' }, h('h2', { text: 'Providers' }), h('p', { text: 'Add as many as you like. Local servers on this computer show up below when Zmora finds them.' }),
        list, sub, subMsg, h('h3', { text: 'Or connect another provider' }),
        found, h('div', { class: 'ob-row' }, field('Provider', kind), field('Name', label)), urlF, keyF, testBtn, pm),
      h('div', { class: 'ob-card' }, h('h2', { text: 'Models' }), h('p', { text: 'The main model does most work. When it fails or hits a limit, Zmora tries the fallbacks in order.' }),
        field('Main model', main), h('div', { class: 'ob-field' }, h('span', { text: 'Fallbacks' }), fbList, fbAdd),
        h('div', { class: 'ob-row' }, field('Most per task ($)', capTask, 'Zmora stops and asks past this.'), field('Most per day ($)', capDay)),
        tryBtn, reply, tm),
      actions(next, step));
  },

  knowledge(step, d) {
    let mode = d.mode || 'path';
    const radios = [['path', 'Use a folder', 'Point Zmora at notes or docs you already have.'], ['import', 'Import files', 'Upload documents from this device.'], ['create', 'Start empty', 'Zmora makes a new, empty knowledge base.']];
    const path = h('input', { type: 'text', spellcheck: 'false', placeholder: '/path/to/your/notes', value: d.path || '' });
    const files = h('input', { type: 'file', multiple: true });
    const kname = h('input', { type: 'text', placeholder: 'Knowledge', value: d.name || '' });
    const pathF = h('div', {}, h('div', { class: 'ob-row' }, field('Folder on the Zmora computer', path, 'Zmora reads it; it does not move or change your files.'), h('button', { class: 'ob-btn', type: 'button', text: 'Check folder', onclick: (e) => busy(e.target, check) })));
    const fileF = field('Files to import', files, 'Text, Markdown, PDF and office files.');
    const m = msg();
    let checked = null;
    async function check() {
      if (!path.value.trim()) return say(m, 'Type a folder path first.', 'bad');
      try {
        const r = await api.checkPath(path.value.trim());
        checked = r.ok ? path.value.trim() : null;
        say(m, r.ok ? `Found ${r.files} files Zmora can read.` : r.error || "Zmora can't read that folder.", r.ok ? 'ok' : 'bad');
      } catch (e) { say(m, e.message, 'bad'); }
    }
    const show = () => { pathF.hidden = mode !== 'path'; fileF.hidden = mode !== 'import'; say(m, ''); };
    const choice = h('div', { class: 'ob-choice', role: 'radiogroup', 'aria-label': 'Knowledge source' },
      radios.map(([v, t, s]) => h('label', {}, h('input', { type: 'radio', name: 'ob-kb', value: v, checked: mode === v, onchange: () => { mode = v; show(); } }), h('b', { text: t }), h('small', { text: s }))));
    const next = h('button', { class: 'ob-btn ob-primary', type: 'button', text: 'Save and continue' });
    next.addEventListener('click', () => busy(next, async () => {
      try {
        const name = kname.value.trim() || 'Knowledge';
        if (mode === 'path') {
          if (checked !== path.value.trim()) { await check(); if (checked !== path.value.trim()) return; }
          await api.addKnowledge({ mode, name, path: checked });
          return save('knowledge', 'done', { mode, name, path: checked });
        }
        const { id } = await api.addKnowledge({ mode: 'create', name });
        let count = 0;
        if (mode === 'import') {
          if (!files.files.length) return say(m, 'Pick at least one file, or choose Start empty.', 'bad');
          say(m, `Uploading ${files.files.length} files…`);
          count = (await api.importFiles(id, files.files)).files || 0;
        }
        await save('knowledge', 'done', { mode, name, id, files: count });
      } catch (e) { say(m, e.message, 'bad'); }
    }));
    show();
    return h('section', {}, ...head(step, 'Give Zmora something to work from. You can add more sources later.'),
      h('div', { class: 'ob-card' }, choice, field('Name', kname), pathF, fileF, m), actions(next, step));
  },

  memory(step, d) {
    const callMe = h('input', { type: 'text', value: d.call_me ?? (S.data.owner && S.data.owner.name) ?? '' });
    const about = h('textarea', { placeholder: 'For example: what you do, what you are working on, and anything Zmora should keep in mind.' });
    about.value = d.about || '';
    const style = h('select', {}, ['Short and direct', 'Balanced', 'Detailed'].map((t) => h('option', { value: t.toLowerCase().split(' ')[0], text: t })));
    style.value = d.reply_style || 'balanced';
    const keepPrefs = h('input', { type: 'checkbox', checked: d.keep ? !!d.keep.preferences : true });
    const keepFacts = h('input', { type: 'checkbox', checked: d.keep ? !!d.keep.facts : true });
    const m = msg();
    const next = h('button', { class: 'ob-btn ob-primary', type: 'button', text: 'Save and continue' });
    next.addEventListener('click', () => busy(next, async () => {
      const v = { call_me: callMe.value.trim(), about: about.value.trim(), reply_style: style.value, keep: { preferences: keepPrefs.checked, facts: keepFacts.checked } };
      try { await api.saveMemory(v); await save('memory', 'done', v); } catch (e) { say(m, e.message, 'bad'); }
    }));
    return h('section', {}, ...head(step, "This is the first page of Zmora's memory. Everything here is yours to change or delete later in Settings."),
      h('div', { class: 'ob-card' },
        field('What should Zmora call you?', callMe), field('About you', about, 'Optional. A few lines is plenty.'), field('How should replies read?', style),
        h('label', { class: 'ob-check' }, keepPrefs, h('span', { text: 'Remember how I like things done' })),
        h('label', { class: 'ob-check' }, keepFacts, h('span', { text: 'Remember facts about my work and projects' })), m),
      actions(next, step));
  },

  agents(step, d) {
    const models = (S.data.models && S.data.models.providers || []).flatMap((p) => p.models || []);
    const mainModel = (S.data.models && S.data.models.main) || '';
    const agents = (d.agents && d.agents.length ? d.agents : [{ name: 'Assistant', role: 'General helper for everyday work', model: mainModel }]).map((a) => ({ ...a }));
    const box = h('div', {});
    const modelSel = (a) => {
      const s = h('select', { 'aria-label': 'Model', onchange: (e) => { a.model = e.target.value; } }, h('option', { value: mainModel, text: 'Main model' }),
        models.filter((x) => x.id !== mainModel).map((x) => h('option', { value: x.id, text: x.label || x.id })));
      s.value = a.model || mainModel; return s;
    };
    function draw() {
      box.replaceChildren(...agents.map((a, i) => h('div', { class: 'ob-card' },
        field('Agent name', h('input', { type: 'text', value: a.name, oninput: (e) => { a.name = e.target.value; } })),
        field('What it does', h('input', { type: 'text', value: a.role, oninput: (e) => { a.role = e.target.value; } })),
        i ? h('button', { class: 'ob-link', type: 'button', text: 'Remove this agent', onclick: () => { agents.splice(i, 1); draw(); } }) : null)));
    }
    draw();
    const conns = h('ul', { class: 'ob-items' }, h('li', { class: 'ob-hint', text: 'Loading connections…' }));
    const cm = msg();
    async function loadConns() {
      try {
        const c = await api.connections();
        const rows = (c.connections || []).map((x) => {
          const b = h('button', { class: 'ob-btn ob-small', type: 'button', text: x.connected ? 'Connected' : 'Connect', disabled: !!x.connected });
          b.addEventListener('click', () => busy(b, async () => {
            try {
              const { url } = await api.startConnection(x.id);
              if (url && /^https:\/\//.test(url)) { window.open(url, '_blank', 'noopener'); say(cm, `Finish connecting ${x.label} in the new tab, then press Refresh.`); }
              else say(cm, `${x.label} is connecting.`);
            } catch (e) { say(cm, e.message, 'bad'); }
          }));
          return h('li', { class: 'ob-item' }, h('span', { class: 'ob-grow' }, h('b', { text: x.label }), x.about ? h('span', { class: 'ob-hint', text: ` · ${x.about}` }) : null), b);
        });
        conns.replaceChildren(...(rows.length ? rows : [h('li', { class: 'ob-hint', text: 'No connections are available on this instance yet.' })]));
      } catch (e) { say(cm, e.message, 'bad'); }
    }
    loadConns();
    const m = msg();
    const next = h('button', { class: 'ob-btn ob-primary', type: 'button', text: 'Save and continue' });
    next.addEventListener('click', () => busy(next, async () => {
      const list = agents.map((a) => ({ name: a.name.trim(), role: a.role.trim(), model: a.model || mainModel }));
      if (list.some((a) => !a.name)) return say(m, 'Every agent needs a name.', 'bad');
      try { await api.saveAgents(list); await save('agents', 'done', { agents: list }); } catch (e) { say(m, e.message, 'bad'); }
    }));
    return h('section', {}, ...head(step, 'Zmora starts with one general agent. Add more for separate jobs, and connect the apps they may use.'),
      h('p', { class: 'ob-hint', text: 'Every agent works on the models you chose in step 2. A name and what it does help you tell your tasks apart.' }),
      box, h('button', { class: 'ob-btn', type: 'button', text: 'Add another agent', onclick: () => { agents.push({ name: '', role: '', model: mainModel }); draw(); } }),
      h('div', { class: 'ob-card' }, h('h2', { text: 'Connections' }), h('p', { text: 'Optional. Each one asks you to sign in on its own site, and you can remove it any time.' }), conns,
        h('button', { class: 'ob-btn ob-small', type: 'button', text: 'Refresh', onclick: (e) => busy(e.target, loadConns) }), cm),
      m, actions(next, step));
  },

  approvals(step, d) {
    const ASK = [['send', 'Sends a message or email'], ['spend', 'Spends money'], ['delete', 'Deletes files'], ['shell', 'Runs a command in its workspace'], ['push', 'Pushes code or changes a repository'], ['install', 'Installs software']];
    // Only running commands can go without a yes; the rest always ask, whatever is set here.
    const ask = Object.fromEntries(ASK.map(([k]) => [k, k === 'shell' ? h('input', { type: 'checkbox', checked: d.ask ? d.ask[k] !== false : true }) : h('input', { type: 'checkbox', checked: true, disabled: true })]));
    const caps = (S.data.models && S.data.models.caps) || {};
    const b = d.budgets || {};
    const nIn = (v, ph) => h('input', { type: 'number', min: '0', step: '0.01', inputmode: 'decimal', value: v ?? '', placeholder: ph });
    const task = nIn(b.task_usd ?? caps.task_usd, '1.00');
    const day = nIn(b.day_usd ?? caps.day_usd, '10.00');
    const month = nIn(b.month_usd, '100.00');
    const warn = h('input', { type: 'number', min: '1', max: '100', step: '1', value: b.warn_pct ?? 80 });
    const m = msg();
    const next = h('button', { class: 'ob-btn ob-primary', type: 'button', text: 'Save and continue' });
    next.addEventListener('click', () => busy(next, async () => {
      const v = { ask: Object.fromEntries(ASK.map(([k]) => [k, ask[k].checked])), budgets: { task_usd: num(task), day_usd: num(day), month_usd: num(month), warn_pct: num(warn) } };
      try { await api.saveApprovals(v); await save('approvals', 'done', v); } catch (e) { say(m, e.message, 'bad'); }
    }));
    return h('section', {}, ...head(step, 'Decide what Zmora must ask you about first, and how much it may spend. Everything starts on the safe side.'),
      h('div', { class: 'ob-card' }, h('h2', { text: 'Ask me before Zmora…' }), ASK.map(([k, t]) => h('label', { class: 'ob-check' }, ask[k], h('span', { text: t }))),
        h('p', { class: 'ob-hint', text: 'Sending, spending, deleting, pushing and installing always ask. Only commands in its own workspace can go without a yes.' })),
      h('div', { class: 'ob-card' }, h('h2', { text: 'Budgets' }), h('p', { text: 'Leave a box empty for no limit. Local models cost nothing.' }),
        h('div', { class: 'ob-row' }, field('Per task ($)', task), field('Per day ($)', day))),
      m, actions(next, step));
  },

  first_task(step, d) {
    const agents = (S.data.agents && S.data.agents.agents) || [{ name: 'Assistant' }];
    const who = h('select', { 'aria-label': 'Agent' }, agents.map((a) => h('option', { value: a.name, text: a.name })));
    const text = h('textarea', { placeholder: 'Ask for something small you would like done.' });
    const kb = S.steps.knowledge === 'done';
    const ideas = ['Tell me what you can do with this setup', kb ? 'Summarize what is in my knowledge base' : 'Make a short checklist for my week', 'Explain what you will ask me before doing'];
    const chips = h('div', { class: 'ob-chips' }, ideas.map((t) => h('button', { class: 'ob-chip', type: 'button', text: t, onclick: () => { text.value = t; text.focus(); } })));
    const m = msg();
    const out = h('div', { class: 'ob-reply', hidden: true });
    const start = h('button', { class: 'ob-btn ob-primary', type: 'button', text: 'Start the task' });
    start.addEventListener('click', () => busy(start, async () => {
      if (!text.value.trim()) return say(m, 'Write the task first, or tap an idea.', 'bad');
      try {
        const { task_id } = await api.firstTask(who.value, text.value.trim());
        say(m, `${who.value} is working on it…`);
        for (let i = 0; i < 400; i++) {
          const t = await api.task(task_id);
          if (t.status === 'done') {
            out.hidden = false; out.textContent = t.summary || 'Done.';
            say(m, `Done${t.cost_usd ? `, cost ${money(t.cost_usd)}` : ''}.`, 'ok');
            return save('first_task', 'done', { task_id, text: text.value.trim() });
          }
          if (t.status === 'needs_person' || t.status === 'needs_answer') {
            say(m, 'It needs your answer. Finish setup and open the task from the home page.', 'ok');
            return save('first_task', 'done', { task_id, text: text.value.trim(), waiting: true });
          }
          if (t.status === 'failed' || t.status === 'stopped') return say(m, t.summary || 'The task stopped. Try again or pick another model.', 'bad');
          await new Promise((r) => setTimeout(r, 1500));
        }
        say(m, 'Still working. You can finish setup and watch it from the home page.');
      } catch (e) { say(m, e.message, 'bad'); }
    }));
    return h('section', {}, ...head(step, 'Hand Zmora something small to see the whole setup work end to end.'),
      h('div', { class: 'ob-card' }, field('Who does it', who), chips, field('Task', text), out, m), actions(start, step));
  },
};

function finishView() {
  const started = S.data && S.data.started_at ? Date.parse(S.data.started_at) : NaN;
  const secs = Number.isFinite(started) ? Math.max(0, Math.round((Date.now() - started) / 1000)) : null;
  const m = msg();
  const btn = h('button', { class: 'ob-btn ob-primary', type: 'button', text: 'Go to Zmora' });
  btn.addEventListener('click', () => busy(btn, async () => {
    try { const r = await api.finish(); window.location.assign(r.home || '/'); } catch (e) { say(m, e.message, 'bad'); }
  }));
  const skipped = STEPS.filter((s) => S.steps[s.id] === 'skipped').map((s) => s.short);
  return h('section', { class: 'ob-done' }, h('h1', { text: 'Zmora is ready' }),
    secs !== null ? h('p', { class: 'ob-time', text: `${Math.floor(secs / 60)}:${String(secs % 60).padStart(2, '0')}` }) : null,
    h('p', { class: 'ob-lead', text: secs !== null ? 'Setup time, from the setup code to your first task.' : 'Setup is complete.' }),
    skipped.length ? h('p', { class: 'ob-lead', text: `Skipped for now: ${skipped.join(', ')}. You can set these up any time in Settings.` }) : null,
    h('div', { class: 'ob-actions' }, btn), m);
}

let wired = false;
async function boot() {
  if (!wired) {
    wired = true;
    $('ob-navtoggle').addEventListener('click', () => {
      const open = $('ob-nav').dataset.open !== 'true';
      $('ob-nav').dataset.open = String(open); $('ob-navtoggle').setAttribute('aria-expanded', String(open));
    });
  }
  try { S = await api.state(); } catch (e) {
    $('ob-main').replaceChildren(h('h1', { text: "Can't reach Zmora" }), h('p', { class: 'ob-lead', text: e.message }), h('button', { class: 'ob-btn', type: 'button', text: 'Try again', onclick: boot }));
    return;
  }
  if (S.fresh === false && !S.steps) { window.location.assign('/'); return; }
  S.steps = S.steps || {}; S.data = S.data || {};
  const want = location.hash.slice(1);
  const first = STEPS.find((s) => !DONE(S.steps[s.id]));
  const reachable = want && STEPS.some((s) => s.id === want) && (DONE(S.steps[want]) || (first && first.id === want));
  go(reachable ? want : first ? first.id : 'finish');
}
boot();
