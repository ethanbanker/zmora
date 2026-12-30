// The app on a phone: what it shows without a connection, and its notices.
// It keeps the look of the pages, never what is on them.
"use strict";
const V = "@@VERSION@@", SHELL = "shell-" + V;
const KEEP = ["/offline", "/ui/ui.css?v=" + V, "/ui/ui.js?v=" + V, "/ui/theme.js?v=" + V, "/ui/next.woff2", "/ui/icon-192.png?v=" + V, "/ui/icon-512.png?v=" + V, "/ui/badge.png?v=" + V];

self.addEventListener("install", (e) => e.waitUntil(caches.open(SHELL).then((c) => c.addAll(KEEP)).then(() => self.skipWaiting())));
self.addEventListener("activate", (e) => e.waitUntil(caches.keys().then((all) => Promise.all(all.filter((k) => k !== SHELL).map((k) => caches.delete(k)))).then(() => self.clients.claim())));

self.addEventListener("fetch", (e) => {
  const u = new URL(e.request.url);
  if (e.request.method !== "GET" || u.origin !== location.origin || u.searchParams.has("look")) return;
  if (e.request.mode === "navigate") e.respondWith(fetch(e.request).catch(() => caches.match("/offline")));
  else if (u.pathname.startsWith("/ui/")) e.respondWith(caches.match(e.request).then((r) => r || fetch(e.request)));
});

// Every message must show something: a phone takes the permission away otherwise.
self.addEventListener("push", (e) => {
  let n = {};
  try { n = e.data.json().notification || {}; } catch {}
  const show = self.registration.showNotification(n.title || "Something needs you", { body: n.body || "Open the app to see it.", tag: n.tag, renotify: !!n.tag, icon: "/ui/icon-192.png?v=" + V, badge: "/ui/badge.png?v=" + V, data: { to: n.navigate || "/" } });
  const count = n.app_badge === undefined || !navigator.setAppBadge ? null : navigator.setAppBadge(Number(n.app_badge) || 0).catch(() => {});
  e.waitUntil(Promise.all([show, count]));
});

self.addEventListener("notificationclick", (e) => {
  e.notification.close();
  const to = new URL(e.notification.data?.to || "/", location.origin);
  if (to.origin !== location.origin) { to.href = location.origin + "/"; }
  e.waitUntil(self.clients.matchAll({ type: "window", includeUncontrolled: true }).then(async (all) => {
    for (const c of all) {
      try { await c.focus(); await c.navigate(to.href); return; } catch {}
    }
    return self.clients.openWindow(to.href);
  }));
});

// The browser changed this device's push address. Subscribe again with the
// same options and hand the new address in, so notices keep coming even if
// the app is not opened for a while. If handing it in fails (signed out,
// offline), ui.js hands it in on the next visit instead.
self.addEventListener("pushsubscriptionchange", (e) => {
  const old = e.oldSubscription;
  const options = old?.options || e.newSubscription?.options;
  e.waitUntil((async () => {
    const sub = e.newSubscription || (options && await self.registration.pushManager.subscribe(options).catch(() => null));
    if (!sub) return;
    await fetch("/phone/device/rotate", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({ old: old?.endpoint || "", subscription: JSON.stringify(sub) }),
    }).catch(() => {});
  })());
});
