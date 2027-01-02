// Enhancements only: every page works without this file.
"use strict";
(() => {
  const body = document.body, $ = (s, e = document) => e.querySelector(s), $$ = (s, e = document) => [...e.querySelectorAll(s)];
  document.documentElement.classList.add("js");

  // A link from the installer carries a sign-in code after #code=, which never reaches a server log.
  // It is here, not in pass.js, because a sign-in page without passkeys loads only this file.
  const linked = /^#code=([A-Za-z0-9-]{4,64})$/.exec(location.hash);
  const field = linked && document.querySelector('form[action="/login"] input[name="token"]');
  if (field) {
    field.value = linked[1];
    field.closest("details")?.setAttribute("open", "");
    history.replaceState(null, "", location.pathname + location.search);
  }

  // Times. Same wording as uiSpan in render.go.
  const span = (s) => {
    s = Math.abs(s);
    if (s < 60) return Math.floor(s) + "s";
    if (s < 3600) return Math.floor(s / 60) + "m";
    if (s < 172800) { const m = Math.floor(s / 60) % 60; return Math.floor(s / 3600) + "h" + (m ? " " + m + "m" : ""); }
    return Math.floor(s / 86400) + " days";
  };
  const put = (e, t) => { if (e.textContent !== t) e.textContent = t; };
  const tick = () => {
    for (const e of $$("time[data-ago],time[data-until],time[data-for]")) {
      const s = (Date.now() - Date.parse(e.dateTime)) / 1000, d = e.dataset;
      if ("for" in d) { if (!body.classList.contains("halted") && $("#lost")?.hidden !== false) put(e, span(s)); }
      else if ("until" in d && s < 0) put(e, "in " + span(s));
      else put(e, span(s) + " ago");
    }
  };
  setInterval(() => { if (!document.hidden) tick(); }, 1000);

  // Dark unless this browser was told otherwise. theme.js applies it on load.
  for (const b of $$("[data-light]")) {
    b.hidden = false;
    b.addEventListener("click", () => {
      const light = document.documentElement.dataset.theme === "light";
      if (light) delete document.documentElement.dataset.theme; else document.documentElement.dataset.theme = "light";
      try { localStorage.setItem("theme", light ? "dark" : "light"); } catch {}
    });
  }

  for (const b of $$("[data-palette]")) {
    b.hidden = false;
    b.addEventListener("click", () => {
      const order = ["phosphor", "amber", "violet"];
      const now = document.documentElement.dataset.palette || "phosphor";
      const next = order[(order.indexOf(now) + 1) % order.length];
      if (next === "phosphor") delete document.documentElement.dataset.palette; else document.documentElement.dataset.palette = next;
      try { localStorage.setItem("palette", next); } catch {}
      b.title = "Palette: " + next;
    });
  }

  // A small picture of the browser of a task. A page that is drawn anew keeps the last one.
  const peeks = {};
  const peek = async () => {
    if (document.hidden) return;
    for (const a of $$("[data-peek]")) {
      const at = a.dataset.peek, img = $("img", a), was = peeks[at];
      if (was && !img.src) { img.src = was.src; img.hidden = false; }
      try {
        const r = await fetch(at + "/state");
        if (!r.ok) continue;
        const st = await r.json();
        if (!st.open) { img.hidden = true; delete peeks[at]; continue; }
        if (!st.picture || was?.id === st.picture) continue;
        const next = new Image();
        next.onload = () => { peeks[at] = { id: st.picture, src: next.src }; img.src = next.src; img.hidden = false; };
        next.src = at + "/picture?p=" + st.picture;
      } catch {}
    }
  };
  setInterval(peek, 2000); peek();

  // Waiting to be let in: ask again until there is an answer.
  if ($("[data-wait]")) setInterval(async () => {
    try {
      const r = await fetch("/login/ask", { redirect: "manual" });
      if (r.type === "opaqueredirect" || !(await r.text()).includes("data-wait")) location.href = r.type === "opaqueredirect" ? "/" : "/login/ask";
    } catch {}
  }, 2500);

  // Something to type gets a copy button.
  const dress = (root) => {
    for (const c of $$("code[data-copy]", root)) {
      if (c.nextElementSibling?.classList.contains("copy")) continue;
      const b = document.createElement("button");
      b.type = "button"; b.className = "btn copy"; b.textContent = "Copy"; b.setAttribute("aria-label", "Copy " + c.textContent);
      c.after(b);
    }
  };
  dress(document);
  const copy = async (b) => {
    const c = b.previousElementSibling;
    try { await navigator.clipboard.writeText(c.textContent); }
    catch { // plain http on a home network has no clipboard API
      getSelection().selectAllChildren(c);
      if (!document.execCommand("copy")) { b.textContent = "Selected"; return; }
      getSelection().removeAllRanges();
    }
    b.textContent = "Copied"; setTimeout(() => { b.textContent = "Copy"; }, 1600);
  };

  // What a person typed is never thrown away by a refresh.
  const changed = (e) => e.matches("input:not([type=hidden]):not([type=radio]),textarea") && e.value !== e.defaultValue && e.type !== "search";
  const typing = (root = document) => $$("input,textarea", root).some(changed) || !!root.querySelector("[data-dirty]");
  const draft = $("form[data-draft]");
  if (draft) {
    const key = "draft-" + draft.dataset.draft;
    try {
      const was = JSON.parse(sessionStorage.getItem(key) || "null");
      if (was) for (const n of ["goal", "brief", "text"]) if (was[n] && draft.elements[n] && !draft.elements[n].value) draft.elements[n].value = was[n];
    } catch {}
    draft.addEventListener("input", () => { try { sessionStorage.setItem(key, JSON.stringify(Object.fromEntries(["goal", "brief", "text"].map((n) => [n, draft.elements[n]?.value])))); } catch {} });
    draft.addEventListener("submit", () => { try { sessionStorage.removeItem(key); } catch {} });
  }

  // Files go up as soon as they are chosen, one after the other; the message names them.
  const list = $("[data-given]"), give = $("[data-give-in]"), sayForm = list?.closest("form");
  if (list && give) {
    let going = 0, next = Promise.resolve();
    $("[data-give]").hidden = false;
    const up = async (file, li) => {
      const say = $("small", li);
      try {
        if (file.size > 25 << 20) throw new Error("it is larger than 25 MB");
        const r = await fetch("/given?name=" + encodeURIComponent(file.name), { method: "POST", headers: { "Content-Type": "application/octet-stream" }, body: file });
        const a = await r.json().catch(() => ({}));
        if (!r.ok || !a.file) throw new Error(a.error || "it did not arrive");
        if (!li.isConnected) return;
        const i = document.createElement("input");
        i.type = "hidden"; i.name = "given"; i.value = a.file; li.append(i);
        say.textContent = a.note ? "Attached, but " + a.note : "";
      } catch (e) { say.textContent = "Not attached: " + (e instanceof TypeError ? "no connection" : e.message); li.classList.add("is-bad"); }
      finally { going--; }
    };
    const add = (files) => {
      for (const f of files) {
        const li = document.createElement("li"), n = document.createElement("span"), s = document.createElement("small"), b = document.createElement("button");
        n.textContent = f.name; s.textContent = "Sending"; b.type = "button"; b.className = "btn small quiet-btn"; b.dataset.ungive = ""; b.textContent = "Remove"; b.setAttribute("aria-label", "Remove " + f.name);
        li.append(n, s, b); list.append(li); going++;
        next = next.then(() => up(f, li));
      }
    };
    give.addEventListener("change", () => { add([...give.files]); give.value = ""; });
    list.addEventListener("click", (e) => { const b = e.target.closest("[data-ungive]"); if (b) { b.closest("li").remove(); $("textarea", sayForm).focus(); } });
    sayForm.addEventListener("dragover", (e) => { if ([...e.dataTransfer.types].includes("Files")) e.preventDefault(); });
    sayForm.addEventListener("drop", (e) => { if (e.dataTransfer.files.length) { e.preventDefault(); add([...e.dataTransfer.files]); } });
    sayForm.addEventListener("paste", (e) => { if (e.clipboardData.files.length && !e.clipboardData.getData("text")) { e.preventDefault(); add([...e.clipboardData.files]); } });
    // A message without the file it speaks of would be answered wrongly.
    sayForm.addEventListener("submit", (e) => {
      if (!going) return;
      e.preventDefault(); e.stopImmediatePropagation();
      next.then(() => { if (!going && !$(".is-bad", list)) sayForm.requestSubmit(); });
    }, true);
  }

  // Live refresh. Lists are swapped in place. Decisions and forms are not:
  // a bar offers the new state, and answered decisions lose their buttons.
  // The bar is an offer, not a nag: it can be waved away ("Not now"), the
  // same news is never offered twice in one sitting, news that settles by
  // itself within a few seconds never becomes a bar at all, and the bar
  // goes away by itself once the page has caught up.
  const stale = $("#stale");
  let down = false, seen = body.dataset.seq, busy = false, refreshing = false;
  let offered = "", pendingKey = "", pendingSince = 0, pendingTimer = 0, refreshFails = 0;
  const waved = new Set();
  let wavedChangedAt = 0;
  try {
    for (const k of JSON.parse(sessionStorage.getItem("stale-waved:" + location.pathname) || "[]")) waved.add(k);
    wavedChangedAt = Number(sessionStorage.getItem("stale-waved-at:" + location.pathname)) || 0;
  } catch {}
  const rememberWaved = () => {
    try {
      sessionStorage.setItem("stale-waved:" + location.pathname, JSON.stringify([...waved].slice(-40)));
      sessionStorage.setItem("stale-waved-at:" + location.pathname, String(wavedChangedAt));
    } catch {}
  };
  const wave = () => {
    if (offered) {
      waved.add(offered);
      // Decisions are waved one by one, so one being answered does not
      // bring the rest back as if they were new.
      if (offered.startsWith("decision:")) for (const d of offered.slice(9).split(",")) waved.add("decision:" + d);
      if (offered.startsWith("changed:")) wavedChangedAt = Date.now();
      rememberWaved();
    }
    offered = ""; pendingKey = ""; clearTimeout(pendingTimer); pendingTimer = 0; if (stale) stale.hidden = true;
  };
  if (stale) $("[data-wave]", stale)?.addEventListener("click", wave);
  const caughtUp = () => { pendingKey = ""; clearTimeout(pendingTimer); pendingTimer = 0; if (stale && offered) { offered = ""; stale.hidden = true; } };
  const offer = (text, key, now) => {
    if (!stale) return;
    // Waving away one "newer information" bar quiets that kind for a while;
    // a decision waiting for a person is never quieted by it. Quieted news
    // also takes down a bar whose own news is no longer there.
    if (waved.has(key) || key.startsWith("changed:") && Date.now() - wavedChangedAt < 600000) {
      if (offered && offered !== key) { offered = ""; stale.hidden = true; }
      return;
    }
    if (!now) {
      if (pendingKey !== key) { pendingKey = key; pendingSince = Date.now(); }
      if (Date.now() - pendingSince < 4000) {
        // Look again once the news has had time to settle: if it is still
        // there then, it is worth a bar; if it went away, none appears.
        if (!pendingTimer) pendingTimer = setTimeout(() => { pendingTimer = 0; refresh(seen); }, 4200);
        return;
      }
    }
    offered = key; put($("[data-text]", stale), text); stale.hidden = false;
  };
  const hash = (s) => { let h = 5381; for (let i = 0; i < s.length; i++) h = (h * 33 ^ s.charCodeAt(i)) >>> 0; return h.toString(36); };
  const badge = () => { if (navigator.setAppBadge && body.dataset.seq) { const n = Number($("[data-needs]")?.firstChild?.data) || 0; (n ? navigator.setAppBadge(n) : navigator.clearAppBadge()).catch(() => {}); } };
  addEventListener("pointerdown", () => { down = true; }, true);
  for (const e of ["pointerup", "pointercancel"]) addEventListener(e, () => { setTimeout(() => { down = false; }, 400); }, true);
  // Live output changes all the time; it alone is no reason to redraw a part.
  // Neither are ticking clocks, ages, money or shares: a part whose only
  // change is one of those is not news worth a bar, and it is redrawn with
  // the next real change anyway.
  const plain = (e) => {
    if ($("[data-tail]", e)) { e = e.cloneNode(true); for (const t of $$("[data-tail]", e)) t.remove(); }
    return e.textContent.replace(/\s+/g, " ")
      .replace(/\b(in )?(\d+h \d+m|\d+[smh]|\d+ days?)( ago)?/g, "~")
      .replace(/\b\d{1,2}:\d{2}(:\d{2})?\b/g, "~")
      .replace(/\$\d[\d,]*(\.\d+)?/g, "~")
      .replace(/\b\d+(\.\d+)?%/g, "~")
      .replace(/\b(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) \d{1,2}(, \d{4})?/g, "~");
  };
  const selecting = (e) => { const s = getSelection(); return !!s && !s.isCollapsed && (e.contains(s.anchorNode) || e.contains(s.focusNode)); };
  // The end of a conversation: what waits for a person, or else the last words.
  const toLast = () => { const a = $("#decisions:not([hidden]) > .ask:not(.is-gone)"); if (a) a.scrollIntoView({ block: "start" }); else scrollTo(0, document.documentElement.scrollHeight); };
  const atEnd = (c) => c.scrollHeight - c.scrollTop - c.clientHeight < 8;
  const toEnd = (root) => { for (const c of $$("[data-tail] pre", root)) c.scrollTop = c.scrollHeight; };
  toEnd(document);
  const inUse = (e) => e.contains(document.activeElement) && document.activeElement.matches("input,textarea,select") || typing(e) || $("details.pop[open],.chat-menu[open],.chat-row.is-open,.chat-row.is-sliding", e) || selecting(e);
  const swap = (old, now) => {
    if (old.innerHTML === now.innerHTML) return;
    const open = new Map($$("details[data-key]", old).map((d) => [d.dataset.key, d.open]));
    const at = document.activeElement, key = old.contains(at) ? at.getAttribute("href") : null;
    const scrolled = $$(".code.long", old).map((c) => c.scrollTop);
    const tails = new Map($$("[data-tail]", old).map((t) => [t.id, !$("pre", t) || atEnd($("pre", t))]));
    const watched = $$("[data-tail]", old).filter((t) => $("pre", t)).map((t) => [t.id, t.parentElement.querySelector("details.adv")?.dataset.key]);
    old.replaceChildren(...now.childNodes);
    for (const d of $$("details[data-key]", old)) if (open.has(d.dataset.key)) d.open = open.get(d.dataset.key);
    $$(".code.long", old).forEach((c, i) => { if (scrolled[i]) c.scrollTop = scrolled[i]; });
    for (const t of $$("[data-tail]", old)) if (tails.get(t.id) !== false) toEnd(t);
    // It ended while somebody watched: its result stays open, at the same end.
    for (const [id, key] of watched) {
      const d = key && !old.querySelector("#" + CSS.escape(id)) && $$("details.adv", old).find((d) => d.dataset.key === key), c = d && [...d.children].filter((x) => x.matches("pre")).at(-1);
      if (d) d.open = true;
      if (c && tails.get(id)) c.scrollTop = c.scrollHeight;
    }
    if (key) $$("a", old).find((a) => a.getAttribute("href") === key)?.focus({ preventScroll: true });
    dress(old);
  };
  const refresh = async (seq) => {
    if (refreshing) return;
    refreshing = true;
    try { await refreshNow(seq); } finally { refreshing = false; }
  };
  const refreshNow = async (seq) => {
    let r;
    try { r = await fetch(location.href, { headers: { Accept: "text/html" } }); } catch { r = null; }
    if (!r || !r.ok || r.redirected && new URL(r.url).pathname !== location.pathname) {
      // A restart or a dropped connection is not news. Only a page that
      // stays unreachable through several tries earns a bar, and a later
      // success takes it away again.
      if (++refreshFails >= 3) offer("This page could not be brought up to date. Reload it", "unreachable", true);
      return;
    }
    refreshFails = 0; waved.delete("unreachable");
    const doc = new DOMParser().parseFromString(await r.text(), "text/html");
    if (down) return; // next time
    if (body.classList.contains("halted") !== doc.body.classList.contains("halted")) {
      if (!typing()) return location.reload();
      offer(doc.body.classList.contains("halted") ? "Everything was stopped. Show it" : "Work was resumed. Show it",
        "halted:" + doc.body.classList.contains("halted"), true);
      seen = seq; return;
    }
    const ids = (d) => new Set($$("[data-decision]", d).map((e) => e.dataset.decision));
    const now = ids(doc), was = ids(document);
    for (const e of $$("[data-decision]")) if (!now.has(e.dataset.decision) && !e.classList.contains("is-gone")) e.classList.add("is-gone");
    const low = $("[data-follow]") && innerHeight + scrollY > document.documentElement.scrollHeight - 80;
    // In a conversation a new one goes below what is there, so nothing moves.
    const add = $("[data-decisions=add]");
    if (add) for (const e of $$("[data-decisions=add] > [data-decision]", doc)) if (!was.has(e.dataset.decision)) { $$(".is-gone", add).forEach((g) => { if (!typing(g)) g.remove(); }); add.append(e); add.hidden = false; put($("#arrived"), "A new decision is waiting for you."); }
    if (add && !now.size && !typing(add) && $$("[data-decision]", add).every((e) => e.classList.contains("is-gone"))) { add.hidden = true; $$(".is-gone", add).forEach((g) => g.remove()); }
    const here = add ? ids(document) : was;
    const fresh = [...now].filter((d) => !here.has(d) && !waved.has("decision:" + d)).sort();
    let left = false;
    const held = [];
    for (const e of $$("[data-live]")) {
      const to = e.id && doc.getElementById(e.id);
      if (!to) continue;
      const statusMoved = e.querySelector(".now,[data-live-status]") && e.querySelector(".now,[data-live-status]").textContent !== to.querySelector(".now,[data-live-status]")?.textContent;
      if (!statusMoved && plain(e) === plain(to) && e.children.length === to.children.length) continue;
      if (e.dataset.live === "hold") held.push(e.id + ":" + hash(plain(to)));
      else if (inUse(e)) { left = true; held.push(e.id + ":" + hash(plain(to))); }
      else swap(e, to);
    }
    if (low) toLast();
    const place = (n) => { const a = n.closest("a,summary"); return (a.closest(".tabs") ? "tabs " : "nav ") + (a.getAttribute("href") || "more"); };
    const counts = new Map($$("[data-needs]", doc).map((n) => [place(n), n]));
    for (const e of $$("[data-needs]")) e.remove();
    for (const a of $$(".nav a,.tabs a,.tabs .more > summary")) { const n = counts.get(place(a)); if (n) a.append(n.cloneNode(true)); }
    document.title = doc.title;
    badge();
    // One bar at most, for the most important news there is. Nothing left
    // over means the page has caught up, so any bar still showing goes away.
    // A part left because it is in use keeps `seen` behind, so the next
    // tries swap it in by themselves once it is free.
    if (fresh.length) offer("A decision is waiting for you. Show it", "decision:" + fresh.join(","));
    else if (held.length) offer("Newer information is ready. Show it", "changed:" + held.sort().join(","));
    else caughtUp();
    if (!left) seen = seq;
  };
  // An old page must not look like a current one.
  const lost = $("#lost");
  let heard = new Date(), misses = 0;
  const answered = (ok) => {
    if (ok) { heard = new Date(); misses = 0; } else misses++;
    if (!lost || lost.hidden === (misses < 3)) return;
    put($("[data-lost]", lost), "at " + heard.toTimeString().slice(0, 5)); lost.hidden = misses < 3;
  };
  // What a running command printed so far is only its own small part of the page.
  // The text stays as it is while somebody selects in it or has scrolled up in it.
  const follow = async (e) => {
    const r = await fetch(e.dataset.tail, { headers: { Accept: "text/html" }, signal: AbortSignal.timeout(8000) });
    if (!r.ok || r.redirected) return;
    const to = new DOMParser().parseFromString(await r.text(), "text/html").querySelector("[data-tail]");
    if (!to || to.id !== e.id || !e.isConnected) return; // ended: the page shows the result soon
    const pre = $("pre", e), next = $("pre", to), note = $(".tail-note", e), held = $("[data-held]", e);
    if (selecting(e)) { if (held) held.hidden = false; return; }
    if (!note) { e.replaceChildren(...to.childNodes); toEnd(e); return; }
    if (note.innerHTML !== $(".tail-note", to).innerHTML) note.innerHTML = $(".tail-note", to).innerHTML;
    if (!pre || !next) { if (pre || next) { e.replaceChildren(...to.childNodes); toEnd(e); } return; }
    held.hidden = atEnd(pre);
    if (!held.hidden || pre.textContent === next.textContent) return;
    pre.textContent = next.textContent;
    pre.scrollTop = pre.scrollHeight;
  };
  let asked = 0, refreshedAt = Date.now();
  const poll = async () => {
    if (document.hidden || busy || seen === undefined) return;
    if (!$("[data-tail]") && Date.now() - asked < 2400) return;
    busy = true; asked = Date.now();
    try {
      const r = await fetch("/seq", { signal: AbortSignal.timeout(8000) });
      answered(r.ok);
      const seq = r.ok && !r.redirected ? (await r.text()).trim() : seen;
      // A status line ages on its own: how long something has waited,
      // when an outside agent was last seen. No event fires for that,
      // so redraw it on a slow clock while one is showing.
      if (seq !== seen) { await refresh(seq); refreshedAt = Date.now(); }
      else if ($(".now,[data-live-status]") && Date.now() - refreshedAt > 20000) { await refresh(seen); refreshedAt = Date.now(); }
      for (const e of $$("[data-tail]")) await follow(e);
    } catch { answered(false); } finally { busy = false; }
  };
  if (body.dataset.page !== "login" && body.dataset.page !== "setup") { setInterval(poll, 1000); document.addEventListener("visibilitychange", poll); }

  // Fallback order: the same buttons, without a round trip, and by dragging.
  const number = (form) => {
    const steps = $$(".step", form);
    steps.forEach((s, i) => {
      put($("[data-n]", s), i ? "Fallback " + i : "First choice");
      for (const b of $$("button[name=op]", s)) {
        const op = b.value.split(":")[0]; b.value = op + ":" + i;
        b.disabled = op === "up" && i === 0 || op === "down" && i === steps.length - 1;
      }
    });
    form.dataset.dirty = "";
  };
  const chainOp = (b, form) => {
    const [op] = b.value.split(":"), li = b.closest(".step"), list = $(".steps", form);
    if (op === "add") {
      list.append($("template[data-blank]", form).content.cloneNode(true)); dressPicks(list);
      number(form); $("select", list.lastElementChild).focus(); return;
    }
    if (op === "up" && li.previousElementSibling) li.previousElementSibling.before(li);
    if (op === "down" && li.nextElementSibling) li.nextElementSibling.after(li);
    if (op === "remove") { const next = li.nextElementSibling || li.previousElementSibling; li.remove(); number(form); (next ? $("select", next) : $("button[value=add]", form)).focus(); return; }
    number(form); (b.disabled ? $("button[name=op]:not(:disabled)", li) : b).focus();
  };
  // Choosing a model: a list to look through instead of a name to know. The select
  // underneath keeps the value, so the form is the same without this.
  let lists;
  const book = () => lists ||= JSON.parse($("[data-models]")?.dataset.models || "[]");
  const make = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text) e.textContent = text; return e; };
  const isRow = (m, name) => { name = name.split("[")[0]; return name && (m.id === name || m.also === name); };
  let pickN = 0;
  const dressPick = (sel) => {
    if (sel.dataset.dressed || !$("[data-models]")) return;
    sel.dataset.dressed = "1";
    const li = sel.closest(".step"), tier = sel.closest("[data-pick]")?.dataset.tier, id = "pick-" + ++pickN;
    const label = sel.closest("label"), btn = make("button", "pick-btn"), panel = make("div", "pick-panel");
    btn.type = "button"; btn.setAttribute("aria-haspopup", "listbox"); btn.setAttribute("aria-expanded", "false"); btn.setAttribute("aria-controls", id);
    panel.id = id; panel.hidden = true; sel.hidden = true; sel.required = false;
    sel.after(btn); label.after(panel);
    const typed = li && $("[name=typed]", li), warn = li && $(".pick-warn", li);
    const lead = label.firstChild.textContent.trim();
    // What may be chosen: [value, model, provider].
    const all = () => {
      if (li) { const p = book().find((x) => x.id === $("select[name=provider]", li).value); return p ? p.models.map((m) => [m.id, m, p]) : []; }
      return book().flatMap((p) => p.models.filter((m) => !m.use).map((m) => [p.id + "|" + m.id, m, p]));
    };
    const fits = (m) => tier === "embedding" ? m.use === "embed" : !m.use;
    const chosen = () => li ? all().find(([, m]) => isRow(m, typed.value.trim() || sel.value)) : all().find(([v]) => v === sel.value);
    const show = () => {
      const c = chosen(), name = li && typed.value.trim() || sel.value, prov = li && $("select[name=provider]", li);
      btn.replaceChildren(make("b", "", c ? c[1].name : li ? name || (prov.value ? "Choose a model" : "Choose a provider first") : sel.options[0]?.value === "" ? sel.options[0].textContent : "Choose a model"));
      if (c) btn.append(make("small", "", (li ? "" : c[2].name + " · ") + c[1].facts));
      else if (li && name) btn.append(make("small", "", "Name typed by hand"));
      btn.setAttribute("aria-label", lead + ": " + btn.innerText.replace(/\n+/g, ", "));
      btn.disabled = !!li && !prov.value;
      if (!li) return;
      const p = book().find((x) => x.id === prov.value);
      let says = "";
      if (p?.asked && name) {
        if (!c) says = `${p.name} does not list a model called ${name}. Unless you know that it takes this name, choose one from its list.`;
        else if (c[1].use === "other") says = `${c[1].name} is not made for text. It cannot do this work.`;
        else if (!fits(c[1])) says = tier === "embedding" ? `${c[1].name} writes text. This work needs a model that turns text into numbers; those usually have “embed” in their name.` : `${c[1].name} turns text into numbers for a search. It cannot do this work.`;
      }
      warn.hidden = !says; put($("span", warn), says);
      for (const [n, had] of [["price_in"], ["price_out"]]) $(`[name=${n}]`, li).placeholder = c?.[1].price ? "As listed" : "None";
      if (li.dataset.billing === "metered" && c && !c[1].price && !$("[name=price_in]", li).value) $(".more-set", li).open = true;
    };
    const close = (back) => { panel.hidden = true; panel.replaceChildren(); btn.setAttribute("aria-expanded", "false"); if (back) btn.focus(); };
    const choose = (v, m) => {
      if (li && sel.value !== v) $("[name=context]", li).value = m?.small || ""; // it belonged to the other model
      if (![...sel.options].some((o) => o.value === v)) sel.add(new Option(m.name, v));
      sel.value = v; if (typed) typed.value = "";
      if (li) li.closest("form").dataset.dirty = "";
      show(); close(true);
    };
    const open = (says) => {
      const rows = all(), find = make("input", "pick-find"), list = make("ul", "pick-list"), foot = make("p", "pick-foot"), note = make("span", "quiet");
      find.type = "search"; find.placeholder = "Search " + rows.length + " models"; find.autocomplete = "off"; find.setAttribute("aria-label", "Search the models"); find.hidden = rows.length <= 8;
      list.setAttribute("role", "listbox"); list.tabIndex = -1; list.id = id + "-l"; list.setAttribute("aria-label", lead);
      let at = -1, shown = [];
      const mark = (n) => {
        shown[at]?.classList.remove("at"); at = Math.max(0, Math.min(n, shown.length - 1));
        const e = shown[at]; if (!e) return;
        e.classList.add("at"); e.scrollIntoView({ block: "nearest" });
        for (const x of [find, list]) x.setAttribute("aria-activedescendant", e.id);
      };
      const fill = () => {
        const q = find.value.toLowerCase().split(/\s+/).filter(Boolean), now = chosen()?.[0];
        shown = []; list.replaceChildren();
        const put1 = (v, m, prov) => {
          const o = make("li"); o.setAttribute("role", "option"); o.id = id + "-" + shown.length; o.setAttribute("aria-selected", String(v === (now ?? sel.value)));
          const h = make("span", "p-name"); h.append(make("b", "", m.name)); if (m.id && m.id !== m.name) h.append(make("code", "", m.id));
          o.append(h); if (m.about) o.append(make("span", "", m.about)); if (m.facts) o.append(make("span", "quiet", m.facts));
          o.addEventListener("click", () => choose(v, m)); list.append(o); shown.push(o);
        };
        if (!li && sel.options[0]?.value === "" && !q.length) put1("", { name: sel.options[0].textContent });
        const hit = rows.filter(([, m, p]) => q.every((w) => (m.name + " " + m.id + " " + (m.also || "") + " " + p.name).toLowerCase().includes(w)));
        let head = "";
        for (const good of [true, false]) for (const [v, m, p] of hit) {
          if (fits(m) !== good) continue;
          const h = !good ? "Not for this kind of work" : li ? "" : p.name + " (" + p.bill + ")";
          if (h !== head) { const e = make("li", "p-head", h); e.setAttribute("role", "presentation"); list.append(e); head = h; }
          put1(v, m, p);
        }
        if (!shown.length) list.append(make("li", "p-none", rows.length ? "No model matches that." : "It has not said yet which models it has."));
        at = -1; mark(Math.max(0, q.length ? 0 : shown.findIndex((e) => e.getAttribute("aria-selected") === "true")));
      };
      find.addEventListener("input", fill);
      panel.onkeydown = (e) => {
        const step = { ArrowDown: at + 1, ArrowUp: at - 1, PageDown: at + 8, PageUp: at - 8 }[e.key];
        if (step !== undefined) { e.preventDefault(); mark(step); }
        else if (e.key === "Enter" && !e.target.closest("button")) { e.preventDefault(); shown[at]?.click(); }
        else if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close(true); }
      };
      const p = li && book().find((x) => x.id === $("select[name=provider]", li).value);
      foot.append(note);
      if (li) {
        const again = make("button", "btn small", "Refresh and test"), hand = make("button", "btn small quiet-btn", "Type a name instead");
        again.type = hand.type = "button";
        again.addEventListener("click", async () => {
          again.disabled = true; put(note, "Asking " + p.name + "…");
          try {
            const r = await fetch("/providers/" + encodeURIComponent(p.id) + "/models", { method: "POST" }), a = await r.json();
            if (!r.ok) throw new Error(a.error);
            book()[book().findIndex((x) => x.id === p.id)] = a.list;
            for (const s of $$("select[data-dressed]")) s.showPick();
            if (!panel.hidden) open(a.ok ? a.detail || `It works. ${a.list.models.length === 1 ? "1 model" : a.list.models.length + " models"}, answered in ${a.took_ms < 1000 ? a.took_ms + " ms" : (a.took_ms / 1000).toFixed(1) + " s"}.` : "It did not work. " + (a.detail || ""));
          } catch (e) { put(note, "It could not be asked. " + (e.message || e)); again.disabled = false; }
        });
        hand.addEventListener("click", () => { close(); $(".more-set", li).open = true; typed.focus(); typed.scrollIntoView({ block: "center" }); });
        put(note, says || (p?.asked ? "Asked " + span((Date.now() - Date.parse(p.asked)) / 1000) + " ago" : "These are the usual names. Refresh to see what it has."));
        foot.append(again, hand);
        if (!says && p && !p.models.length) again.click();
      }
      panel.replaceChildren(find, list, foot); panel.hidden = false; btn.setAttribute("aria-expanded", "true");
      fill(); (find.hidden ? list : find).focus({ preventScroll: true });
      if (panel.getBoundingClientRect().bottom > innerHeight) panel.scrollIntoView({ block: "nearest" });
    };
    btn.addEventListener("click", () => panel.hidden ? open() : close(true));
    typed?.addEventListener("input", show);
    sel.showPick = show; sel.closePick = close;
    show();
  };
  const dressPicks = (root) => { for (const s of $$("[data-pick] select,select[data-pick-all]", root)) dressPick(s); };
  dressPicks(document);
  document.addEventListener("click", (e) => { for (const s of $$("select[data-dressed]")) { const w = s.closest("label").parentElement; if (!$("#" + $(".pick-btn", w).getAttribute("aria-controls"))?.hidden && !w.contains(e.target)) s.closePick(); } });
  const bill = (li) => {
    const s = $("select[name=provider]", li), o = s.selectedOptions[0], m = $("select[name=model]", li);
    li.dataset.billing = o?.dataset.billing || "";
    m.value = ""; $("[name=context]", li).value = "";
    const own = book().find((p) => p.id === s.value)?.models.filter((x) => !x.use) || [];
    if (own.length === 1 && li.closest("form").dataset.tier !== "embedding") { if (![...m.options].some((x) => x.value === own[0].id)) m.add(new Option(own[0].name, own[0].id)); m.value = own[0].id; $("[name=context]", li).value = own[0].small || ""; }
    m.showPick?.();
  };
  document.addEventListener("change", (e) => {
    const f = e.target.closest(".chain-form");
    if (f) f.dataset.dirty = "";
    if (e.target.name === "provider" && f) bill(e.target.closest(".step"));
  });
  document.addEventListener("pointerdown", (e) => {
    const g = e.target.closest?.("[data-grip]");
    if (!g) return;
    e.preventDefault();
    const li = g.closest(".step"), form = li.closest("form");
    li.classList.add("dragging"); g.setPointerCapture(e.pointerId);
    // The neighbours move, not the held one: moving it would drop the capture.
    const middle = (e) => { const r = e.getBoundingClientRect(); return r.top + r.height / 2; };
    const move = (m) => {
      let o;
      if ((o = li.previousElementSibling) && m.clientY < middle(o)) {
        do li.after(o); while ((o = li.previousElementSibling) && m.clientY < middle(o));
      } else while ((o = li.nextElementSibling) && m.clientY > middle(o)) li.before(o);
    };
    const end = () => { li.classList.remove("dragging"); g.removeEventListener("pointermove", move); number(form); };
    g.addEventListener("pointermove", move);
    g.addEventListener("lostpointercapture", end, { once: true });
  });

  document.addEventListener("click", (e) => {
    const t = e.target;
    if (t.closest("[data-reload]")) return location.reload();
    if (t.closest(".copy")) return copy(t.closest(".copy"));
    const op = t.closest(".chain-form button[name=op]");
    if (op) { e.preventDefault(); chainOp(op, op.closest("form")); }
    for (const d of $$("details.pop[open]:not(.inline),details.more[open]")) if (!d.contains(t)) d.open = false;
  });

  // An edited request cannot be approved as it was asked.
  document.addEventListener("input", (e) => {
    const f = e.target.closest("form.yes");
    const b = f && $(`button[form="${f.id}"][value=approve]`);
    if (!b) return;
    b.dataset.was ||= b.textContent;
    b.disabled = $$("textarea", f).some(changed);
    put(b, b.disabled ? "You changed it above" : b.dataset.was);
  });

  // The app on a phone, and its notices. All of it needs HTTPS.
  const sw = navigator.serviceWorker;
  if (sw && isSecureContext) sw.register("/sw.js").catch(() => {});
  badge();
  const mark = async (s) => [...new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(s))).slice(0, 8)].map((b) => b.toString(16).padStart(2, "0")).join("");
  const kept = { get: () => { try { return localStorage.getItem("notices"); } catch { return null; } }, set: (v) => { try { localStorage.setItem("notices", v); } catch {} } };
  const enlist = async (sub) => {
    const ua = navigator.userAgent, what = /iPhone/.test(ua) ? "iPhone" : /iPad/.test(ua) || /Macintosh/.test(ua) && navigator.maxTouchPoints > 1 ? "iPad" : /Android/.test(ua) ? "Android" : /Windows/.test(ua) ? "Windows" : /Mac/.test(ua) ? "Mac" : "Computer";
    const via = /Firefox/.test(ua) ? "Firefox" : /Edg\//.test(ua) ? "Edge" : /Chrome/.test(ua) ? "Chrome" : "";
    const r = await fetch("/phone/device", { method: "POST", body: new URLSearchParams({ name: via ? via + " on " + what : what, subscription: JSON.stringify(sub) }) });
    if (!r.ok) throw new Error($(".wrongly,.login-in,main p", new DOMParser().parseFromString(await r.text(), "text/html"))?.textContent.trim() || "It did not answer.");
    kept.set(await mark(sub.endpoint));
  };
  const known = async () => sw && isSecureContext && self.PushManager ? (await sw.getRegistration())?.pushManager.getSubscription() : null;
  // A browser changes its address now and then. The new one is handed in on the next visit.
  known().then(async (s) => { if (s && kept.get() && kept.get() !== await mark(s.endpoint)) await enlist(s); }).catch(() => {});
  const push = $("[data-push]");
  if (push) (async () => {
    const says = (t) => put($("[data-push-says]", push), t), on = $("[data-push-on]", push);
    const apple = /iPhone|iPad/.test(navigator.userAgent) || /Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1;
    const app = matchMedia("(display-mode: standalone)").matches || navigator.standalone;
    const zone = $("[data-zone]"); if (zone && !zone.value) zone.value = zone.defaultValue = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (!isSecureContext) return says("This page was opened without HTTPS, and browsers give notices only to pages opened with it. The steps below take care of that.");
    if (apple && !app) return says("A tab in Safari cannot get notices. Put this on your Home Screen first, as shown below, and open it from there.");
    if (!sw || !self.PushManager || !self.Notification) return says("This browser cannot get notices. On an iPhone it takes iOS 16.4 or newer.");
    if (Notification.permission === "denied") return says(apple ? "Notices are switched off for this app. Turn them on in the Settings app, under Notifications." : "You blocked notices for this page. Allow them in the browser, next to the address.");
    const s = await known().catch(() => null), li = s && $(`[data-mark="${await mark(s.endpoint)}"]`);
    if (li) { $("[data-here]", li).hidden = false; return says("This device gets notices."); }
    says("This device gets no notices yet."); on.hidden = false;
    on.addEventListener("click", async () => {
      on.disabled = true;
      try {
        if (await Notification.requestPermission() !== "granted") { says("You did not allow it, so nothing was turned on."); return; }
        const reg = await sw.ready, old = await reg.pushManager.getSubscription();
        const key = Uint8Array.from(atob(push.dataset.push.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
        if (old) await old.unsubscribe(); // it may be bound to an older key
        await enlist(await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key }));
        location.reload();
      } catch (e) { says("That did not work. " + (e.message || e)); } finally { on.disabled = false; }
    });
  })();

  // One press, one request.
  document.addEventListener("submit", (e) => {
    if (e.target.method !== "post") return;
    if (e.target.dataset.sent) return e.preventDefault();
    e.target.dataset.sent = "1";
    (e.target.closest(".ask") || e.target).classList.add("busy");
  });
  addEventListener("pageshow", (e) => { if (e.persisted) location.reload(); });



  // Swipe right on a chat row (home/sidebar) reveals Hide and Archive.
  // Hide: off home and out of search. Archive: off home, still in search,
  // restorable from the archived list. Desktop/keyboard: the ... menu on
  // each row posts the same endpoint. Undo toast either way.
  const setVis = async (chat, state) => {
    const r = await fetch("/c/" + encodeURIComponent(chat) + "/visibility", {
      method: "POST", headers: { "Content-Type": "application/x-www-form-urlencoded", "X-Requested-With": "fetch" },
      body: "state=" + encodeURIComponent(state),
    });
    if (!r.ok) throw new Error("not done");
  };
  let toastTimer = 0;
  const visToast = (chat, state, title) => {
    document.querySelector(".chat-toast")?.remove();
    const t = document.createElement("div");
    t.className = "chat-toast"; t.setAttribute("role", "status");
    const words = document.createElement("span");
    words.textContent = (state === "archived" ? "Archived " : "Hidden ") + (title || "chat");
    const undo = document.createElement("button");
    undo.type = "button"; undo.textContent = "Undo";
    undo.addEventListener("click", async () => {
      try { await setVis(chat, ""); location.reload(); } catch { words.textContent = "Could not undo"; }
    });
    t.append(words, undo); document.body.append(t);
    clearTimeout(toastTimer); toastTimer = setTimeout(() => t.remove(), 7000);
  };
  const visDone = async (row, state) => {
    const chat = row.dataset.chat, title = row.querySelector(".chat-t")?.textContent.trim();
    try {
      await setVis(chat, state);
      row.remove();
      visToast(chat, state, title);
    } catch { row.classList.remove("is-open"); }
  };
  document.addEventListener("click", (e) => {
    const b = e.target.closest("[data-vis]");
    if (b) { const row = b.closest("[data-chat-row]"); if (row) visDone(row, b.dataset.vis); return; }
    if (!e.target.closest("[data-chat-row]")) for (const r of $$(".chat-row.is-open")) r.classList.remove("is-open");
  });
  document.addEventListener("submit", (e) => {
    const f = e.target.closest(".chat-menu form");
    if (!f) return;
    e.preventDefault();
    const row = f.closest("[data-chat-row]");
    const state = e.submitter?.value || "";
    if (row && state) visDone(row, state);
  });
  // iOS PWA: a plain link drag / callout / scroll takeover can steal a
  // horizontal gesture before pointermove gets going, so the gesture is
  // claimed three ways: touch-action:pan-y in CSS, pointer capture, and a
  // non-passive touchmove fallback that preventDefaults once the move is
  // clearly horizontal. Vertical movement still scrolls the list.
  let swipe = null;
  const swipeStart = (id, x, y, target) => {
    if (swipe) return;
    const a = target.closest?.("[data-chat-row] > a");
    if (!a) return;
    const row = a.closest("[data-chat-row]");
    swipe = { id, row, a, x, y, base: row.classList.contains("is-open") ? 152 : 0, dx: 0, at: 0, live: false };
  };
  const swipeMove = (id, x, y, e) => {
    if (!swipe || swipe.id !== id) return;
    const dx = x - swipe.x, dy = y - swipe.y;
    if (!swipe.live) {
      if (Math.abs(dy) > 12 && Math.abs(dy) > Math.abs(dx)) { swipe = null; return; } // vertical scroll wins
      if (Math.abs(dx) < 8) return;
      swipe.live = true; swipe.row.classList.add("is-sliding");
      for (const r of $$(".chat-row.is-open")) if (r !== swipe.row) r.classList.remove("is-open");
      for (const d of $$(".chat-menu[open]")) d.removeAttribute("open");
    }
    if (e?.cancelable) e.preventDefault(); // claim it: no scroll, no link drag
    swipe.at = Math.max(0, Math.min(152, swipe.base + dx));
    swipe.dx = swipe.at;
    swipe.a.style.transform = "translateX(" + swipe.at + "px)";
  };
  const swipeEnd = (id) => {
    if (!swipe || swipe.id !== id) return;
    const { row, a, at, live } = swipe; swipe = null;
    a.style.transform = ""; row.classList.remove("is-sliding");
    if (!live) return;
    row.dataset.swiped = "1"; setTimeout(() => delete row.dataset.swiped, 400);
    row.classList.toggle("is-open", at > 48);
  };
  document.addEventListener("pointerdown", (e) => {
    if (e.pointerType === "mouse" || e.pointerType === "touch" || e.isPrimary === false) return; // touch uses touch events below: pointercancel on iOS would kill the gesture mid-swipe
    swipeStart("p" + e.pointerId, e.clientX, e.clientY, e.target);
    if (swipe) { try { swipe.a.setPointerCapture(e.pointerId); } catch {} }
  }, { passive: true });
  document.addEventListener("pointermove", (e) => swipeMove("p" + e.pointerId, e.clientX, e.clientY, e), { passive: false });
  document.addEventListener("pointerup", (e) => swipeEnd("p" + e.pointerId), { passive: true });
  document.addEventListener("pointercancel", (e) => swipeEnd("p" + e.pointerId), { passive: true });
  document.addEventListener("touchstart", (e) => {
    const t = e.changedTouches[0];
    if (t) swipeStart("t" + t.identifier, t.clientX, t.clientY, e.target);
  }, { passive: true });
  document.addEventListener("touchmove", (e) => {
    const t = [...e.changedTouches].find((t) => swipe && swipe.id === "t" + t.identifier);
    if (t) swipeMove(swipe.id, t.clientX, t.clientY, e);
  }, { passive: false });
  for (const name of ["touchend", "touchcancel"]) document.addEventListener(name, (e) => {
    for (const t of e.changedTouches) swipeEnd("t" + t.identifier);
  }, { passive: true });
  // No link drag preview, no long-press callout on a swipeable row.
  document.addEventListener("dragstart", (e) => { if (e.target.closest?.("[data-chat-row]")) e.preventDefault(); });
  document.addEventListener("contextmenu", (e) => { if (e.target.closest?.("[data-chat-row] > a")) e.preventDefault(); });
  document.addEventListener("click", (e) => {
    const row = e.target.closest("[data-chat-row]");
    if (row && (row.dataset.swiped || (row.classList.contains("is-open") && e.target.closest("a")))) {
      e.preventDefault(); e.stopPropagation();
      if (!row.dataset.swiped) row.classList.remove("is-open");
    }
  }, true);
  // The ... menu: never clipped by the row (CSS :has lifts overflow), flips
  // above the row near the bottom of the screen, one open at a time, and a
  // tap elsewhere closes it.
  document.addEventListener("toggle", (e) => {
    const d = e.target;
    if (!d.classList?.contains("chat-menu") || !d.open) return;
    for (const o of $$(".chat-menu[open]")) if (o !== d) o.removeAttribute("open");
    const r = d.getBoundingClientRect();
    d.classList.toggle("flip", innerHeight - r.bottom < 150);
  }, true);
  document.addEventListener("click", (e) => {
    if (!e.target.closest(".chat-menu")) for (const d of $$(".chat-menu[open]")) d.removeAttribute("open");
  });

  // Slash commands: typing / in the composer offers what can be run, filtered
  // as you type. /models (or /model ) offers every model that can run, from
  // any provider; choosing one locks the chat to it. The menu is an
  // enhancement: every command also works typed out and sent.
  const slashMenu = $("[data-slash-menu]");
  const slashForm = slashMenu?.closest("form");
  if (slashForm) {
    const box = $("textarea", slashForm), menu = slashMenu;
    // Fetched the first time / is typed, so the page stays light and the
    // model list is fresh. Compact arrays: commands [name,args,what,fill,
    // models], models [provider,providerName,model,kind,facts,slots,locked].
    let book = null, loading = false;
    const load = async () => {
      if (book || loading) return;
      loading = true;
      try {
        const inChat = slashForm.elements.in?.value || "";
        const r = await fetch("/slash-book" + (inChat ? "?in=" + encodeURIComponent(inChat) : ""));
        const [cs, ms, as] = await r.json();
        book = {
          commands: cs.map(([name, args, what, fill, models]) => ({ name, args, what, fill, models })),
          models: ms.map(([provider, provider_name, model, kind, facts, slots, locked]) =>
            ({ provider, provider_name, model, kind, facts, slots, locked })),
          agents: (as || []).map(([name, what, task_usd, day_usd]) => ({ name, what, task_usd, day_usd })),
        };
      } catch { book = { commands: [], models: [], agents: [] }; }
      loading = false;
      refresh();
    };
    const argOptions = {
      "/approve": [["all", "Files, web reading and upkeep stop asking"], ["ask", "Ask again for what needs a yes"], ["status", "How approvals stand now"]],
      "/yolo": [["on", "Everything stops asking, for 12 hours"], ["off", "Ask again"], ["status", "How approvals stand now"]],
      "/local": [["on", "Only free models on your own hardware"], ["off", "Usual routing again"], ["status", "Whether local only is on"]],
      "/budget": [["off", "Clear this chat's per-task cap"], ["status", "This chat's cap and today's spend"]],
    };
    let items = [], sel = 0, open = false;
    box.setAttribute("aria-controls", "slash-menu");
    menu.setAttribute("role", "listbox"); menu.setAttribute("aria-label", "Commands");
    menu.id = "slash-menu";
    const close = () => { open = false; menu.hidden = true; box.setAttribute("aria-expanded", "false"); box.removeAttribute("aria-activedescendant"); };
    // Keyboard-aware: never taller than the space above the composer in the
    // visible viewport (PWA/iOS keyboard shrinks it). The menu scrolls
    // itself; overscroll-behavior keeps the page behind still.
    const fitMenu = () => {
      if (!open) return;
      const top = slashForm.getBoundingClientRect().top;
      const room = Math.max(120, Math.min(288, top - 12));
      menu.style.maxHeight = room + "px";
    };
    if (window.visualViewport) {
      visualViewport.addEventListener("resize", fitMenu);
      visualViewport.addEventListener("scroll", fitMenu);
    }
    menu.addEventListener("touchmove", (e) => e.stopPropagation(), { passive: true });
    menu.addEventListener("wheel", (e) => e.stopPropagation(), { passive: true });
    const show = (list) => {
      items = list; sel = 0;
      if (!items.length) return close();
      menu.replaceChildren(...items.map((it, i) => {
        const b = document.createElement("button");
        b.type = "button"; b.className = "slash-item"; b.id = "slash-item-" + i;
        b.setAttribute("role", "option"); b.setAttribute("aria-selected", i === sel ? "true" : "false");
        const name = document.createElement("b"), what = document.createElement("small");
        name.textContent = it.label; what.textContent = it.what || "";
        b.append(name, what);
        b.addEventListener("mousedown", (e) => e.preventDefault());
        b.addEventListener("click", () => choose(i));
        return b;
      }));
      open = true; menu.hidden = false; box.setAttribute("aria-expanded", "true");
      fitMenu(); mark();
    };
    const mark = () => {
      [...menu.children].forEach((b, i) => {
        b.classList.toggle("is-sel", i === sel);
        b.setAttribute("aria-selected", i === sel ? "true" : "false");
        if (i === sel) { box.setAttribute("aria-activedescendant", b.id); b.scrollIntoView({ block: "nearest" }); }
      });
    };
    const submit = (text) => { box.value = text; close(); slashForm.requestSubmit(); };
    const choose = (i) => {
      const it = items[i];
      if (!it) return;
      if (it.models) { box.value = "/models "; box.focus(); refresh(); return; }
      if (it.fill) { box.value = it.fill; box.focus(); box.setSelectionRange(box.value.length, box.value.length); refresh(); return; }
      submit(it.run);
    };
    const modelItems = (typed) => {
      const q = typed.toLowerCase();
      const list = (book.models || []).filter((m) => !q || (m.provider + "/" + m.model + " " + m.provider_name + " " + m.kind).toLowerCase().includes(q));
      const out = list.map((m) => ({
        label: m.provider_name + " / " + m.model,
        what: [m.kind, m.slots ? m.slots + " at a time" : "", m.facts || "", m.locked ? "locked now" : ""].filter(Boolean).join(" · "),
        run: "/model " + m.provider + "/" + m.model,
      }));
      if (!out.length) out.push({ label: "No model can run now", what: "Settings, Models is where a provider is set up", run: "/models" });
      out.push({ label: "/model auto", what: "Unlock: the usual routing decides again", run: "/model auto" });
      return out;
    };
    const refresh = () => {
      const v = box.value;
      // @name at the start delegates the message to that agent seat.
      if (v.startsWith("@") && !v.includes("\n") && !v.includes(" ")) {
        if (!book) { load(); return; }
        const q = v.slice(1).toLowerCase();
        const list = (book.agents || []).filter((a) => a.name.toLowerCase().startsWith(q));
        if (!list.length) return show([{ label: "No agent of yours matches", what: "Settings, People, Agents sets one up", fill: v }]);
        return show(list.map((a) => ({
          label: "@" + a.name,
          what: a.what + " · $" + a.task_usd + " a task, $" + a.day_usd + " a day",
          fill: "@" + a.name + " ",
        })));
      }
      if (!v.startsWith("/") || v.includes("\n")) return close();
      if (!book) { load(); return; }
      const sp = v.indexOf(" ");
      if (sp < 0) {
        const typed = v.slice(1).toLowerCase();
        const cmds = book.commands || [];
        const starts = cmds.filter((c) => c.name.slice(1).startsWith(typed));
        const holds = cmds.filter((c) => !starts.includes(c) && (c.name.slice(1).includes(typed) || c.what.toLowerCase().includes(typed)));
        return show([...starts, ...holds].map((c) => ({
          label: c.name + (c.args ? " " + c.args : ""), what: c.what,
          models: !!c.models, fill: c.fill || "", run: c.name,
        })));
      }
      const cmd = v.slice(0, sp).toLowerCase(), rest = v.slice(sp + 1);
      if (cmd === "/models" || cmd === "/model") return show(modelItems(rest.trim()));
      if (argOptions[cmd]) {
        const q = rest.trim().toLowerCase();
        return show(argOptions[cmd].filter(([a]) => a.startsWith(q)).map(([a, what]) => ({
          label: cmd + " " + a, what, run: cmd + " " + a,
        })));
      }
      close();
    };
    box.addEventListener("input", refresh);
    box.addEventListener("focus", refresh);
    box.addEventListener("blur", () => setTimeout(close, 150));
    box.addEventListener("keydown", (e) => {
      if (!open) return;
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault(); e.stopPropagation();
        sel = (sel + (e.key === "ArrowDown" ? 1 : items.length - 1)) % items.length;
        mark();
      } else if (e.key === "Enter" || e.key === "Tab") {
        e.preventDefault(); e.stopPropagation();
        choose(sel);
      } else if (e.key === "Escape") {
        e.preventDefault(); e.stopPropagation();
        close();
      }
    }, true);
  }

  // Enter sends, Shift and Enter makes a new line. On a phone Enter is a new line.
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Enter" || e.shiftKey || e.isComposing || !e.target.matches("[data-enter]") || !matchMedia("(pointer:fine)").matches) return;
    e.preventDefault();
    const b = $("button.primary", e.target.form);
    if (!b.disabled && e.target.value.trim()) e.target.form.requestSubmit(b);
  });
  if ($("[data-follow]") && location.hash === "#end") toLast();

  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") { for (const d of $$("details.pop[open],details.more[open]")) { d.open = false; $("summary", d).focus(); } return; }
    if (e.ctrlKey || e.metaKey || e.altKey || e.target.matches("input,textarea,select")) return;
    if (e.key === "/") { const s = $("[data-slash]"); if (s) { e.preventDefault(); s.focus(); } return; }
    if (e.key !== "j" && e.key !== "k") return;
    const all = $$(".ask>summary,a[data-row]").filter((x) => x.checkVisibility?.() ?? x.offsetParent);
    if (!all.length) return;
    const i = all.indexOf(document.activeElement);
    const to = all[i < 0 ? 0 : Math.max(0, Math.min(all.length - 1, i + (e.key === "j" ? 1 : -1)))];
    to.focus({ preventScroll: true }); to.scrollIntoView({ block: "nearest" });
  });
  // The person's own time zone, unless they typed one.
  for (const z of $$("input[data-zone]")) if (!z.value) z.value = Intl.DateTimeFormat().resolvedOptions().timeZone || "";
})();

// Group chat: timeline drawer on narrow screens, message <-> timeline row.
document.addEventListener("click", (e) => {
  const btn = e.target.closest("[data-tl-toggle]");
  if (btn) {
    const split = btn.closest(".swarm-split");
    const open = split.classList.toggle("tl-open");
    btn.setAttribute("aria-expanded", open);
    if (open) split.querySelector(".tl-pane")?.scrollIntoView({ block: "start" });
    return;
  }
  const msg = e.target.closest(".gc-msg[data-ev]");
  if (!msg || e.target.closest("a,button,summary")) return;
  const split = msg.closest(".swarm-split");
  split.classList.add("tl-open");
  split.querySelector("[data-tl-toggle]")?.setAttribute("aria-expanded", "true");
  for (const el of split.querySelectorAll(".is-lit")) el.classList.remove("is-lit");
  msg.classList.add("is-lit");
  const row = split.querySelector(`.ev[data-key="ev-${msg.dataset.ev}"]`);
  if (row) { row.classList.add("is-lit"); row.scrollIntoView({ block: "center", behavior: "smooth" }); }
});

// Rich previews: fill link cards inline in chat / group-chat room.
(() => {
  const esc = (s) => { const d = document.createElement("div"); d.textContent = s || ""; return d.innerHTML; };
  const img = (u) => "/preview/image?u=" + encodeURIComponent(u);
  async function fill(el) {
    try {
      const r = await fetch("/preview/link?u=" + encodeURIComponent(el.dataset.preview));
      if (!r.ok) return;
      const p = await r.json();
      if (!p.title && !p.image) return;
      el.innerHTML = `<a class="pv-card" href="${esc(p.url)}" target="_blank" rel="noreferrer noopener nofollow">` +
        (p.image ? `<img class="thumb" loading="lazy" src="${img(p.image)}" alt="" onerror="this.remove()">` : "") +
        `<span class="pv-body"><span class="pv-site">${p.favicon ? `<img loading="lazy" src="${img(p.favicon)}" alt="" onerror="this.remove()">` : ""}${esc(p.site)}</span>` +
        `<span class="pv-title">${esc(p.title || p.url)}</span>` +
        (p.desc ? `<span class="pv-desc">${esc(p.desc)}</span>` : "") + `</span></a>`;
    } catch {}
  }
  const io = "IntersectionObserver" in window ? new IntersectionObserver((es) => {
    for (const e of es) if (e.isIntersecting) { io.unobserve(e.target); fill(e.target); }
  }, { rootMargin: "200px" }) : null;
  const scan = () => document.querySelectorAll("[data-preview]:not([data-pv])").forEach((el) => {
    el.dataset.pv = "1"; io ? io.observe(el) : fill(el);
  });
  scan();
  new MutationObserver(scan).observe(document.body, { childList: true, subtree: true });
  document.addEventListener("click", (e) => {
    const b = e.target.closest(".pv-play");
    if (!b) return;
    const f = document.createElement("iframe");
    f.src = b.dataset.embed + "?autoplay=1";
    f.allow = "autoplay; encrypted-media; picture-in-picture";
    f.allowFullscreen = true;
    b.replaceWith(f);
  });
})();

// Gallery lightbox: tap a shot to expand, prev/next within its gallery.
(() => {
  const esc = (s) => { const d = document.createElement("div"); d.textContent = s || ""; return d.innerHTML; };
  let box = null, shots = [], at = 0;
  function show() {
    const s = shots[at];
    box.querySelector("img").src = s.dataset.full;
    box.querySelector(".pv-light-cap").innerHTML =
      esc(s.dataset.title) + (s.dataset.credit ? " · " + esc(s.dataset.credit) : "") +
      ` · <a href="${esc(s.dataset.source)}" target="_blank" rel="noreferrer noopener nofollow">source</a>` +
      ` · ${at + 1}/${shots.length}`;
  }
  function close() { box?.remove(); box = null; document.removeEventListener("keydown", keys); }
  function keys(e) {
    if (e.key === "Escape") close();
    if (e.key === "ArrowRight") { at = (at + 1) % shots.length; show(); }
    if (e.key === "ArrowLeft") { at = (at + shots.length - 1) % shots.length; show(); }
  }
  document.addEventListener("click", (e) => {
    const shot = e.target.closest(".pv-shot");
    if (!shot) return;
    shots = [...shot.closest(".pv-gallery").querySelectorAll(".pv-shot:not(.pv-broken)")];
    at = Math.max(0, shots.indexOf(shot));
    box = document.createElement("div");
    box.className = "pv-light";
    box.innerHTML = `<img alt=""><div class="pv-light-cap"></div>` +
      `<div class="pv-light-nav"><button type="button" data-d="-1">← PREV</button>` +
      `<button type="button" data-d="0">CLOSE</button><button type="button" data-d="1">NEXT →</button></div>`;
    box.addEventListener("click", (ev) => {
      const b = ev.target.closest("button");
      if (!b) { if (ev.target === box) close(); return; }
      const d = +b.dataset.d;
      if (!d) return close();
      at = (at + d + shots.length) % shots.length; show();
    });
    document.body.appendChild(box);
    document.addEventListener("keydown", keys);
    show();
  });
})();

// Scroll-aware composer: scrolling up to read hides the input bubble;
// reaching the bottom (or tapping the little arrow) brings it back.
(() => {
  const hold = document.querySelector(".say-hold");
  if (!hold) return;
  const arrow = document.querySelector("[data-to-bottom]");
  let lastY = scrollY, away = false;
  const bottomGap = () => document.documentElement.scrollHeight - innerHeight - scrollY;
  const show = () => { away = false; hold.classList.remove("is-away"); if (arrow) arrow.hidden = true; };
  const hide = () => {
    if (hold.contains(document.activeElement)) return; // never hide while typing
    away = true; hold.classList.add("is-away"); if (arrow) arrow.hidden = false;
  };
  addEventListener("scroll", () => {
    const y = scrollY, gap = bottomGap();
    if (gap < 160) show();
    else if (y < lastY - 6 && gap > 320) hide();
    lastY = y;
  }, { passive: true });
  arrow?.addEventListener("click", () => {
    show();
    scrollTo({ top: document.documentElement.scrollHeight, behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
  });
  hold.addEventListener("focusin", show);
})();

// Voice, with the browser's own speech: dictation into the composer
// and reading the last answer aloud. No key and nothing through this
// Zmora, but recognition is the browser vendor's service in some
// browsers (Chrome sends the audio to Google), so the buttons say
// whose it is, and stay hidden where the browser has neither.
(() => {
  const say = document.querySelector("#say");
  const dictate = document.querySelector("[data-dictate]");
  const Rec = window.SpeechRecognition || window.webkitSpeechRecognition;
  if (say && dictate && Rec) {
    dictate.hidden = false;
    let rec = null;
    const stop = () => {
      if (rec) { try { rec.stop(); } catch {} rec = null; }
      dictate.textContent = "Dictate";
      dictate.setAttribute("aria-pressed", "false");
    };
    dictate.addEventListener("click", () => {
      if (rec) return stop();
      rec = new Rec();
      rec.lang = navigator.language || "en-US";
      rec.interimResults = true;
      rec.continuous = true;
      const base = say.value ? say.value.replace(/\s*$/, " ") : "";
      let settled = "";
      rec.onresult = (e) => {
        let interim = "";
        for (let i = e.resultIndex; i < e.results.length; i++) {
          const words = e.results[i][0].transcript;
          if (e.results[i].isFinal) settled += words; else interim += words;
        }
        say.value = base + settled + interim;
        say.dispatchEvent(new Event("input", { bubbles: true }));
      };
      rec.onerror = (e) => {
        dictate.title = "Dictation stopped: " + (e.error || "not allowed here");
        stop();
      };
      rec.onend = stop;
      try {
        rec.start();
        dictate.textContent = "Listening… tap to stop";
        dictate.setAttribute("aria-pressed", "true");
      } catch { stop(); }
    });
  }

  const listen = document.querySelector("[data-listen]");
  if (listen && "speechSynthesis" in window) {
    listen.hidden = false;
    const stop = () => {
      speechSynthesis.cancel();
      listen.textContent = "Listen";
      listen.setAttribute("aria-pressed", "false");
    };
    listen.addEventListener("click", () => {
      if (speechSynthesis.speaking) return stop();
      const answers = document.querySelectorAll(".thread .its .prose");
      const last = answers[answers.length - 1];
      const text = last ? last.innerText.trim() : "";
      if (!text) { listen.title = "No answer to read yet"; return; }
      const utter = new SpeechSynthesisUtterance(text.slice(0, 8000));
      utter.lang = navigator.language || "en-US";
      utter.onend = utter.onerror = stop;
      speechSynthesis.speak(utter);
      listen.textContent = "Stop listening";
      listen.setAttribute("aria-pressed", "true");
    });
    addEventListener("pagehide", () => speechSynthesis.cancel());
  }
})();
