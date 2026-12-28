// The browser of a task: watch it, take it over, give it back. What a person types here goes
// to that page only.
"use strict";
(() => {
  const root = document.querySelector("[data-browser]"), closed = document.querySelector("[data-closed]");
  if (!root) return;
  const base = root.dataset.browser, $ = (s) => root.querySelector(s);
  const stage = $("[data-stage]"), shot = $("[data-shot]"), at = $("[data-at]"), text = $("[data-text]");
  const small = matchMedia("(max-width:760px)");
  let st = {}, held = false, picture = "", waiting = false, soon = 0, box = {};
  const wrong = (t) => { const e = $("[data-wrong]"); e.textContent = t || ""; e.hidden = !t; };
  const put = (e, t) => { if (e.textContent !== t) e.textContent = t; };

  const draw = () => {
    root.hidden = !st.open; closed.hidden = !!st.open;
    if (!st.open) { picture = ""; return; }
    held = !!st.held;
    root.classList.toggle("is-held", held);
    put($("[data-who]"), held ? "You have it. The agent waits until you give it back." : "The agent has it. You are watching.");
    put($("[data-note]"), held ? "What you do here is not written down, and the agent cannot read what you type into a password field. After you give it back, it sees the page as you left it, and what you are signed in to." : "You see what the agent sees. Take over to sign in or to do a step yourself.");
    for (const [k, on] of [["take", !held], ["give", held], ["done", held && !!st.question], ["back", held], ["reload", held]]) $(`[data-do=${k}]`).hidden = !on;
    $("[data-do=give]").classList.toggle("primary", !st.question);
    $("[data-ask]").hidden = !st.question; put($("[data-question]"), st.question || "");
    $("[data-go]").hidden = !held; at.readOnly = !held;
    if (document.activeElement !== at) at.value = st.url === "about:blank" ? "" : st.url || "";
    stage.tabIndex = held ? 0 : -1;
    $("[data-type]").hidden = !held;
    const secret = st.focus === "secret";
    if (held && text.type !== (secret ? "password" : "text")) { text.type = secret ? "password" : "text"; }
    put($("[data-type-label]"), secret ? "Type the password. The agent does not see it" : st.focus ? "Type into the field you pressed" : "Press a field on the page, then type here");
    const d = st.dialog; $("[data-dialog]").hidden = !d;
    if (d) { put($("[data-dialog-text]"), d.text || ""); $("[data-dialog-in]").hidden = d.kind !== "prompt"; for (const k of ["yes", "no"]) $(`[data-do=${k}]`).disabled = !held; }
    if (st.width) { stage.style.aspectRatio = st.width + " / " + st.height; stage.classList.toggle("is-tall", st.height > st.width); box = { w: st.width, h: st.height }; }
    if (st.picture && st.picture !== picture) {
      const want = picture = st.picture, img = new Image();
      img.onload = () => { if (want !== picture) return; shot.src = img.src; shot.alt = "Picture of " + (st.title || st.url || "the page"); $("[data-none]").hidden = true; };
      img.src = base + "/picture?p=" + want;
    }
  };
  const look = async () => {
    if (waiting || document.hidden) return;
    waiting = true;
    try {
      const r = await fetch(base + "/state"), a = await r.json();
      if (r.ok) { st = a; draw(); if (root.dataset.lost) { delete root.dataset.lost; wrong(); } } else { root.hidden = false; root.dataset.lost = "1"; wrong(a.error); }
    } catch { root.dataset.lost = "1"; wrong("No answer. It goes on by itself when the connection is back."); }
    waiting = false;
  };
  const loop = async () => { await look(); soon = setTimeout(loop, !st.open ? 3000 : held ? 400 : 1000); };
  loop();
  document.addEventListener("visibilitychange", () => { clearTimeout(soon); loop(); });

  // One after the other, in the order they were made. Letters typed meanwhile go together.
  let queue = [], going = false;
  const send = (v) => {
    const last = queue.at(-1);
    if (v.do === "type" && last?.do === "type") last.text += v.text;
    else if (v.do === "scroll" && last?.do === "scroll") last.by += v.by;
    else queue.push(v);
    if (!going) run();
  };
  const run = async () => {
    going = true;
    while (queue.length) {
      const v = queue.shift();
      try {
        const r = await fetch(base, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(v) });
        const a = await r.json();
        if (!r.ok) { queue = []; wrong(a.error); } else { wrong(); if (v.do === "take" && small.matches) $("[data-bar]").scrollIntoView(); if (v.do === "done") { location.href = document.querySelector(".crumbs a").href; return; } }
      } catch { queue = []; wrong("That did not arrive. Try it again."); }
    }
    going = false; root.classList.remove("busy");
    look();
  };

  root.addEventListener("click", (e) => {
    const b = e.target.closest("[data-do],[data-key],[data-scroll]");
    if (!b) return;
    if (b.dataset.key) { flush(); send({ do: "key", text: b.dataset.key }); return text.focus(); }
    if (b.dataset.scroll) return send({ do: "scroll", x: .5, y: .5, by: b.dataset.scroll * box.h * .7 });
    const v = { do: b.dataset.do };
    if (v.do === "take") v.tall = small.matches;
    if (v.do === "yes") v.text = $("[data-dialog-in]").value;
    if (["take", "give", "done", "close"].includes(v.do)) root.classList.add("busy");
    flush(); send(v);
  });
  $("[data-bar]").addEventListener("submit", (e) => { e.preventDefault(); if (held && at.value.trim()) { send({ do: "go", text: at.value }); at.blur(); } });

  // Where on the page a person pressed, from 0 to 1.
  const spot = (e) => { const r = shot.getBoundingClientRect(); return { x: (e.clientX - r.left) / r.width, y: (e.clientY - r.top) / r.height }; };
  let from = null;
  stage.addEventListener("pointerdown", (e) => { if (held && !e.target.closest("[data-dialog]")) from = { id: e.pointerId, y: e.clientY, x: e.clientX, last: e.clientY, moved: false }; });
  stage.addEventListener("pointermove", (e) => {
    if (!from || e.pointerId !== from.id || e.pointerType !== "touch") return;
    if (Math.abs(e.clientY - from.y) > 8) from.moved = true;
    if (from.moved && Math.abs(e.clientY - from.last) > 12) { send({ do: "scroll", ...spot(e), by: (from.last - e.clientY) * box.h / shot.getBoundingClientRect().height }); from.last = e.clientY; }
  });
  stage.addEventListener("pointerup", (e) => {
    if (!from || e.pointerId !== from.id) return;
    const f = from; from = null;
    if (f.moved || Math.hypot(e.clientX - f.x, e.clientY - f.y) > 8) return;
    flush(); send({ do: "press", ...spot(e) });
    if (e.pointerType === "touch") text.focus({ preventScroll: true }); else stage.focus({ preventScroll: true });
  });
  stage.addEventListener("pointercancel", () => { from = null; });
  stage.addEventListener("wheel", (e) => { if (!held) return; e.preventDefault(); send({ do: "scroll", ...spot(e), by: e.deltaMode === 1 ? e.deltaY * 30 : e.deltaY }); }, { passive: false });

  // With a keyboard, typing goes straight to the page. Escape first, then Tab, leaves it.
  const keys = ["Enter", "Tab", "Backspace", "Delete", "Escape", "ArrowLeft", "ArrowUp", "ArrowRight", "ArrowDown", "PageUp", "PageDown", "Home", "End"];
  let out = false;
  stage.addEventListener("keydown", (e) => {
    if (!held || e.target !== stage || e.isComposing) return;
    if (e.key === "Tab" && out) { out = false; return; }
    out = e.key === "Escape";
    if (keys.includes(e.key) && !e.ctrlKey && !e.metaKey && !e.altKey) { e.preventDefault(); send({ do: "key", text: e.key }); }
    else if ([...e.key].length === 1 && !e.metaKey && (!e.ctrlKey || e.altKey)) { e.preventDefault(); send({ do: "type", text: e.key }); }
  });
  stage.addEventListener("paste", (e) => { const t = e.clipboardData?.getData("text/plain"); if (held && t) { e.preventDefault(); send({ do: "type", text: t }); } });

  // The field below is for a phone's keyboard. Its text goes over as a whole.
  const flush = () => { if (text.value) { send({ do: "type", text: text.value }); text.value = ""; } };
  $("[data-type]").addEventListener("submit", (e) => { e.preventDefault(); flush(); send({ do: "key", text: "Enter" }); });
})();
