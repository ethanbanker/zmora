// The only file that talks to the daemon. Every call the setup flow makes is listed in ENDPOINTS
// and described in CONTRACT.md. The integrator maps these to the daemon's real handlers.
const meta = (n) => document.querySelector(`meta[name="${n}"]`)?.getAttribute('content') || '';
const BASE = (meta('zmora-api') || '/api/v1').replace(/\/$/, '');

export const ENDPOINTS = [
  'GET /setup/state',
  'PUT /setup/steps/{step}',
  'POST /setup/owner/claim',
  'POST /setup/owner/passkey/options',
  'POST /setup/owner/passkey',
  'GET /setup/providers/catalog',
  'POST /setup/providers/test',
  'POST /setup/providers',
  'POST /setup/providers/signin',
  'POST /setup/providers/signin/{id}',
  'POST /setup/providers/adopt',
  'PUT /setup/models',
  'POST /setup/models/try',
  'POST /setup/knowledge/check',
  'POST /setup/knowledge',
  'POST /setup/knowledge/{id}/import',
  'PUT /setup/memory',
  'GET /setup/connections/catalog',
  'POST /setup/connections/{id}/start',
  'PUT /setup/agents',
  'PUT /setup/approvals',
  'POST /setup/first-task',
  'GET /tasks/{id}',
  'POST /setup/finish',
];

async function http(method, path, body) {
  const headers = { Accept: 'application/json' };
  const csrf = meta('csrf-token');
  if (csrf) headers['X-CSRF-Token'] = csrf;
  let payload;
  if (body instanceof FormData) payload = body;
  else if (body !== undefined) { headers['Content-Type'] = 'application/json'; payload = JSON.stringify(body); }
  let res;
  try {
    res = await fetch(BASE + path, { method, headers, body: payload, credentials: 'same-origin', cache: 'no-store' });
  } catch {
    throw new Error("Zmora isn't answering. Check that it's still running, then try again.");
  }
  let data = null;
  try { data = await res.json(); } catch { /* empty body */ }
  if (!res.ok) throw new Error((data && data.error) || `Zmora answered ${res.status}. Try again.`);
  return data || {};
}

const enc = encodeURIComponent;
export const api = {
  request: http,
  state: () => api.request('GET', '/setup/state'),
  step: (step, status, data) => api.request('PUT', `/setup/steps/${enc(step)}`, { status, data: data || {} }),
  claim: (code, name) => api.request('POST', '/setup/owner/claim', { code, name }),
  passkeyOptions: (claim_token) => api.request('POST', '/setup/owner/passkey/options', { claim_token }),
  passkey: (claim_token, credential) => api.request('POST', '/setup/owner/passkey', { claim_token, credential }),
  catalog: () => api.request('GET', '/setup/providers/catalog'),
  testProvider: (p) => api.request('POST', '/setup/providers/test', p),
  addProvider: (p) => api.request('POST', '/setup/providers', p),
  signIn: () => api.request('POST', '/setup/providers/signin', {}),
  endSignIn: (id, code) => api.request('POST', `/setup/providers/signin/${enc(id)}`, { code }),
  adopt: (dir) => api.request('POST', '/setup/providers/adopt', { dir }),
  saveModels: (m) => api.request('PUT', '/setup/models', m),
  tryModel: (model) => api.request('POST', '/setup/models/try', { model }),
  checkPath: (path) => api.request('POST', '/setup/knowledge/check', { path }),
  addKnowledge: (k) => api.request('POST', '/setup/knowledge', k),
  importFiles: (id, files) => {
    const fd = new FormData();
    for (const f of files) fd.append('files', f, f.name);
    return api.request('POST', `/setup/knowledge/${enc(id)}/import`, fd);
  },
  saveMemory: (m) => api.request('PUT', '/setup/memory', m),
  connections: () => api.request('GET', '/setup/connections/catalog'),
  startConnection: (id) => api.request('POST', `/setup/connections/${enc(id)}/start`, {}),
  saveAgents: (agents) => api.request('PUT', '/setup/agents', { agents }),
  saveApprovals: (a) => api.request('PUT', '/setup/approvals', a),
  firstTask: (agent, text) => api.request('POST', '/setup/first-task', { agent, text }),
  task: (id) => api.request('GET', `/tasks/${enc(id)}`),
  finish: () => api.request('POST', '/setup/finish', {}),
};
