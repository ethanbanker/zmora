// Passkeys. This is the one thing here that cannot work without scripts.
"use strict";
(() => {
  const says = document.querySelector("[data-says]");
  const say = (t) => { if (says) { says.textContent = t; says.hidden = !t; } };
  const raw = (s) => Uint8Array.from(atob(s.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
  const b64 = (b) => btoa(Array.from(new Uint8Array(b), (x) => String.fromCharCode(x)).join("")).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  const ask = async (path, v = {}) => {
    const r = await fetch(path, { method: "POST", body: new URLSearchParams(v), redirect: "manual" });
    const x = await r.json().catch(() => ({ error: "The answer cannot be read. Load the page again." }));
    if (!r.ok) throw Object.assign(new Error(x.error), { ours: true });
    return x;
  };
  const why = (e, making) => {
    if (e.ours) return e.message;
    if (e.name === "InvalidStateError") return "This device has a passkey for you already. Sign in with that one.";
    if (e.name === "NotAllowedError") return making ? "No passkey was made. Try again when you are ready." : "No passkey was used. Try again, or choose another way below.";
    if (e.name === "SecurityError") return "The browser refuses passkeys at this address. Its name or its certificate is not in order.";
    if (e.name === "NotSupportedError") return "This device cannot keep a passkey. Use a phone, or a newer browser.";
    return "That did not work. Check your connection and try again.";
  };
  const enter = async () => {
    const o = await ask("/pass/ask");
    const c = await navigator.credentials.get({ publicKey: { ...o, challenge: raw(o.challenge) } });
    return ask("/pass/in", { id: b64(c.rawId), client: b64(c.response.clientDataJSON), auth: b64(c.response.authenticatorData), sig: b64(c.response.signature) });
  };
  const make = async (name) => {
    const o = await ask("/pass/new", { name });
    const c = await navigator.credentials.create({ publicKey: {
      challenge: raw(o.challenge), rp: o.rp, timeout: o.timeout, attestation: "none",
      user: { ...o.user, id: raw(o.user.id) },
      pubKeyCredParams: o.algs.map((alg) => ({ type: "public-key", alg })),
      excludeCredentials: o.not.map((id) => ({ type: "public-key", id: raw(id) })),
      authenticatorSelection: { residentKey: "required", requireResidentKey: true, userVerification: "required" },
    } });
    try { return await ask("/pass/keep", { client: b64(c.response.clientDataJSON), att: b64(c.response.attestationObject) }); }
    catch (e) {
      if (!e.ours) throw Object.assign(new Error("The connection broke off, and your passkey may be saved already. Try to sign in with it. If that does not work, start again."), { ours: true });
      // It was refused, so the device need not offer it from now on.
      await PublicKeyCredential.signalUnknownCredential?.({ rpId: o.rp.id, credentialId: b64(c.rawId) }).catch(() => {});
      throw e;
    }
  };
  // Apps such as Discord may open links in a window of their own. Passkeys do not
  // work in there and Google refuses it, so nothing is begun: the link stays whole,
  // to be opened in a real browser. An app on the home screen names itself like such
  // a window does, and passkeys do work in that.
  const ua = navigator.userAgent, away = document.querySelector("[data-away]");
  const installed = navigator.standalone === true || matchMedia("(display-mode: standalone)").matches;
  const inside = !installed && (/; wv\)/.test(ua) || (/AppleWebKit/.test(ua) && !/Safari\//.test(ua)) ||
    /\b(FBAN|FBAV|FB_IAB|Instagram|Snapchat|Line\/|MicroMessenger|TikTok|musical_ly|BytedanceWebview|LinkedInApp|Discord|Telegram)/i.test(ua));
  const kept = (v) => { try { if (v) sessionStorage.setItem("here", v); return sessionStorage.getItem("here"); } catch { return ""; } };
  let held = false;
  const hold = () => {
    const here = document.querySelector("[data-here]"), link = away.querySelector("code");
    for (const e of away.querySelectorAll("[data-browser]")) e.textContent = /Android/.test(ua) ? "Chrome" : /iPhone|iPad|iPod|Macintosh/.test(ua) ? "Safari" : "your browser";
    link.textContent = location.href;
    link.nextElementSibling?.setAttribute("aria-label", "Copy the link");
    held = here.hidden = true; away.hidden = false;
    away.querySelector("[data-anyway]").addEventListener("click", () => {
      kept("yes"); held = here.hidden = false; away.hidden = true; open();
    });
  };
  let busy = false;
  const run = async (b, making, name, to) => {
    if (busy) return;
    if (!window.PublicKeyCredential) return say("This browser has no passkeys here. It needs a current version, and an address with HTTPS.");
    busy = b.disabled = true; say("");
    try { const x = await (making ? make(name) : enter()); location.href = to || x.to; }
    catch (e) {
      if (e.ours && /show your passkey again/i.test(e.message)) location.href = "/sure?to=/me";
      else { say(why(e, making)); if (!e.ours) console.warn(e.name + ": " + e.message); }
    } finally { busy = b.disabled = false; }
  };
  for (const e of document.querySelectorAll("[data-pass]")) {
    if (e.dataset.pass === "in") e.addEventListener("click", () => run(e, false, "", e.dataset.to));
    else e.addEventListener("submit", (x) => { x.preventDefault(); run(e.querySelector("button"), true, e.elements.name.value); });
  }
  // The secret of an invite comes after the #, which browsers do not send on.
  const open = () => {
    const join = document.querySelector("[data-join]");
    if (held || !join || location.hash.length < 2) return;
    join.elements.invite.value = location.hash.slice(1);
    history.replaceState(null, "", location.pathname);
    join.requestSubmit();
  };
  if (away && kept() !== "yes" && (inside || !window.PublicKeyCredential)) hold();
  open();
  const go = document.querySelector("[data-go]");
  if (go) location.replace(go.href);
})();
