(() => {
  // Runs in a world of its own: a page can neither see nor change what is here.
  const cut = (s, n) => { s = String(s ?? "").replace(/[\u200b-\u200f\u202a-\u202e\u2060-\u2069\ufeff\u00ad]/g, "").replace(/\s+/g, " ").trim(); return s.length > n ? s.slice(0, n - 1).trimEnd() + "…" : s; };
  let things = [];
  const role = (e) => {
    const t = e.localName, r = (e.getAttribute("role") || "").toLowerCase();
    if (t === "input") {
      const k = e.type;
      if (k === "hidden") return "";
      if (["submit", "button", "image", "reset"].includes(k)) return "button";
      if (k === "checkbox" || k === "radio" || k === "file") return k;
      return "field";
    }
    if (t === "textarea" || e.isContentEditable && !e.parentElement?.isContentEditable) return "field";
    if (t === "select") return "list";
    if (t === "button" || t === "summary") return "button";
    if (t === "a" && e.href) return "link";
    if (["button", "link", "checkbox", "radio", "tab", "menuitem", "option", "switch", "combobox", "textbox"].includes(r)) return r === "textbox" ? "field" : r;
    return "";
  };
  const secret = (e) => {
    if (e.localName !== "input" && e.localName !== "textarea") return false;
    const names = [e.name, e.id, e.getAttribute("aria-label"), e.placeholder, e.labels?.[0]?.innerText].join(" ");
    return e.type === "password" || /password|one-time-code|^cc-|\bcc-/.test(e.autocomplete || "") ||
      /passw|passcode|\bpin\b|\botp\b|one.?time|2fa|\bcvc|\bcvv|security.?code|card.?(number|no)\b|\biban\b|secret|recovery.?(code|key)|api.?key|kennwort|passwort/i.test(names);
  };
  // The words of a label, without what a list or a field inside it holds.
  const words = (l, e) => {
    if (!l.contains(e)) return l.innerText;
    let s = "";
    const w = document.createTreeWalker(l, NodeFilter.SHOW_TEXT);
    while (w.nextNode()) if (!e.contains(w.currentNode) && w.currentNode.parentElement.checkVisibility()) s += w.currentNode.data + " ";
    return s;
  };
  const label = (e) => {
    const by = (e.getAttribute("aria-labelledby") || "").split(/\s+/).map((i) => i && e.getRootNode().getElementById?.(i)?.innerText).filter(Boolean).join(" ");
    const input = e.localName === "input" || e.localName === "textarea" || e.localName === "select";
    const own = input ? (role(e) === "button" ? e.value || e.alt : [...(e.labels || [])].map((l) => words(l, e)).join(" ")) : e.innerText;
    return cut(by || e.getAttribute("aria-label") || own || e.placeholder || e.title || e.querySelector?.("img[alt]")?.alt || e.querySelector?.("svg title")?.textContent || e.name || "no words", 80);
  };
  const seen = (e) => {
    if (!e.checkVisibility({ opacityProperty: true, visibilityProperty: true })) return false;
    const r = e.getBoundingClientRect();
    if (r.right + scrollX < 0 || r.bottom + scrollY < 0) return false; // pushed off the page
    const s = getComputedStyle(e);
    if (parseFloat(s.fontSize) < 4) return false;
    return !(s.overflow !== "visible" && (r.width < 2 || r.height < 2));
  };
  const skip = new Set(["script", "style", "noscript", "template", "svg", "head", "object", "canvas", "video", "audio"]);
  const describe = (e, n, links) => {
    const k = role(e), l = label(e);
    let more = "";
    if (k === "field") more = secret(e) ? (e.value ? ", filled, for your person only" : ", empty, for your person only") : (e.value ?? e.innerText) ? `, holds "${cut(e.value ?? e.innerText, 120)}"` : ", empty";
    if (k === "list") more = `, "${cut(e.selectedOptions[0]?.text, 60)}" of: ${cut([...e.options].slice(0, 40).map((o) => o.text.trim()).join(" | "), 600)}`;
    if (k === "checkbox" || k === "radio" || k === "switch") more = (e.checked ?? e.getAttribute("aria-checked") === "true") ? ", on" : ", off";
    if (k === "link") { try { const u = new URL(e.href); if (links) more = " " + u.href.slice(0, 500); else if (u.host !== location.host) more = " to " + (u.host || u.protocol); } catch {} }
    if (e.disabled || e.getAttribute("aria-disabled") === "true") more += ", cannot be pressed";
    return `[${n} ${k} "${l}"${more}]`;
  };
  const deepHit = (x, y) => { let h = document.elementFromPoint(x, y); while (h?.shadowRoot) { const i = h.shadowRoot.elementFromPoint(x, y); if (!i || i === h) break; h = i; } return h; };
  const up = (e) => e.assignedSlot || e.parentNode || e.host;
  return {
    read(links) {
      things = [];
      let out = "", left = 400000;
      const say = (s) => { if (left > 0) { out += s; left -= s.length; } };
      const line = () => { if (out && !out.endsWith("\n")) say("\n"); };
      const walk = (n) => {
        if (left <= 0) return;
        if (n.nodeType === 3) { const s = n.data.replace(/[\u200b-\u200f\u202a-\u202e\u2060-\u2069\ufeff\u00ad]/g, "").replace(/\s+/g, " "); if (s.trim() || out && !/\s$/.test(out)) say(/\s$/.test(out) || !out ? s.trimStart() : s); return; }
        if (n.nodeType !== 1 && n.nodeType !== 11) return;
        const kids = () => { for (const c of n.localName === "slot" && n.assignedNodes().length ? n.assignedNodes() : (n.shadowRoot || n).childNodes) walk(c); };
        if (n.nodeType === 11) return kids();
        if (skip.has(n.localName)) return;
        const d = getComputedStyle(n).display;
        if (d === "none") return;
        if (d === "contents") return kids();
        const k = role(n);
        // A box or a list behind a drawn one is often see-through; what is pressed is its label.
        const drawn = (k === "checkbox" || k === "radio" || k === "file") && [...(n.labels || [])].some(seen);
        if (!seen(n) && !drawn) { if (getComputedStyle(n).visibility !== "hidden" || !n.children.length) return; return kids(); }
        const block = !/^inline|^table-cell|^ruby/.test(d);
        if (block) line();
        if (/^h[1-6]$/.test(n.localName)) say("# ");
        if (n.localName === "li") say("- ");
        if (n.localName === "iframe") { let h = ""; try { h = new URL(n.src).host; } catch {} if (h && h !== location.host) say(`(a part from ${h}, not read)`); }
        else if (n.localName === "img") { if (n.alt) say(`(picture: ${cut(n.alt, 120)})`); }
        else if (k) { things.push(n); say((/\S$/.test(out) ? " " : "") + describe(n, things.length, links) + " "); }
        else kids();
        if (block || n.localName === "br") line(); else if (d === "table-cell") say(" | ");
      };
      const top = document.body || document.documentElement;
      if (top) walk(top);
      const f = this.focus();
      return { title: cut(document.title, 200), url: location.href, text: out.replace(/[ \t]+\n/g, "\n").replace(/\n{3,}/g, "\n\n").trim(), cut: left <= 0, focus: f };
    },
    calm() { return { state: location.href === "about:blank" ? "blank" : document.readyState, size: (document.body?.innerText || "").length + document.querySelectorAll("*").length, url: location.href }; },
    link(n) { const e = things[n - 1]; return e && e.isConnected && role(e) === "link" ? (e.href || "") : ""; },
    // is says whether step s can be done: what stands there, and what kind of thing it is.
    is(s) {
      const e = things[s.at - 1];
      if (!e || !e.isConnected) return "is not on the page any more";
      const l = label(e), k = role(e);
      if (l.toLowerCase() !== cut(s.says, 80).toLowerCase()) return `now says "${l}"`;
      if (secret(e) && s.do !== "press") return "is for a password, a code or a card. Only your person types there: use blocked and ask them to take over the browser";
      if (s.do === "type" && k !== "field" && k !== "combobox") return `is a ${k}, so nothing can be typed there`;
      if (s.do === "choose" && k !== "list") return `is a ${k}, not a list to choose from; press it instead`;
      if (s.do === "choose" && ![...e.options].some((o) => cut(o.text, 200).toLowerCase() === cut(s.text, 200).toLowerCase())) return `has no option "${cut(s.text, 80)}"`;
      if (k === "file") return "wants a file, which cannot be given here";
      if (e.disabled || e.getAttribute("aria-disabled") === "true") return "cannot be pressed now";
      return "";
    },
    // place brings a thing into view and says where to press, if nothing lies over it.
    place(n) {
      let e = things[n - 1];
      if (e.getBoundingClientRect().width < 2 || !seen(e)) e = [...(e.labels || [])].find(seen) || e;
      e.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
      const r = [...e.getClientRects()].find((r) => r.width > 1 && r.height > 1) || e.getBoundingClientRect(), x = r.left + r.width / 2, y = r.top + r.height / 2;
      let h = deepHit(x, y);
      const over = h && h.localName;
      for (; h; h = up(h)) if (h === e || h.localName === "label" && h.control === things[n - 1]) return { x, y };
      return { over: over || "nothing" };
    },
    clear(n) { const e = things[n - 1]; e.focus(); if (e.select) e.select(); else getSelection().selectAllChildren(e); return (document.activeElement === e || e.getRootNode().activeElement === e) && !secret(e); },
    enter(n) { const e = things[n - 1]; e.focus(); return document.activeElement === e || e.getRootNode().activeElement === e; },
    choose(n, text) {
      const e = things[n - 1], o = [...e.options].find((o) => cut(o.text, 200).toLowerCase() === cut(text, 200).toLowerCase());
      e.value = o.value; o.selected = true;
      for (const t of ["input", "change"]) e.dispatchEvent(new Event(t, { bubbles: true, composed: true }));
    },
    end() { scrollTo({ top: document.documentElement.scrollHeight, behavior: "instant" }); },
    // focus is what a person would type into now: "" for nothing.
    focus() { let e = document.activeElement; while (e?.shadowRoot?.activeElement) e = e.shadowRoot.activeElement; const k = e && role(e); return k === "field" ? (secret(e) ? "secret" : "field") : ""; },
  };
})()
