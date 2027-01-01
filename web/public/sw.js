// Hytte Service Worker — handles push notifications.

self.addEventListener("install", (event) => {
  // Activate immediately without waiting for existing clients to close.
  event.waitUntil(self.skipWaiting());
});

self.addEventListener("activate", (event) => {
  // Claim all clients so the SW is active right away.
  event.waitUntil(self.clients.claim());
});

self.addEventListener("push", (event) => {
  if (!event.data) {
    return;
  }

  let data;
  try {
    data = event.data.json();
  } catch {
    data = { title: "Hytte", body: event.data.text() };
  }

  event.waitUntil(show(data));
});

// The family chat lives under this path, also when installed as its own app.
const CHAT_PATH = "/family-chat";

const pathOf = (url) => new URL(url, self.location.origin).pathname;
const isChat = (url) => pathOf(url) === CHAT_PATH || pathOf(url).startsWith(CHAT_PATH + "/");

async function show(data) {
  const url = safeUrl(data.url);
  const chat = isChat(url);

  if (chat) {
    const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
    // Open chat pages refresh their conversation list.
    for (const w of windows) w.postMessage({ type: "chat-activity" });
    // Looking at this very conversation: the page shows it already.
    if (pathOf(url) !== CHAT_PATH && windows.some((w) => w.visibilityState === "visible" && pathOf(w.url) === pathOf(url))) {
      return;
    }
  }

  const call = data.type === "call";
  await self.registration.showNotification(data.title || "Hytte", {
    body: data.body || "",
    icon: data.icon || (chat ? "/chat-icon-192.png" : "/icon-192.png"),
    badge: chat ? "/chat-badge.png" : undefined,
    tag: data.tag || undefined,
    // A second message replaces the first one but must still make a sound.
    renotify: chat && !!data.tag,
    requireInteraction: call,
    vibrate: call ? [500, 250, 500, 250, 500, 250, 500] : undefined,
    actions: Array.isArray(data.actions) ? data.actions : undefined,
    data: { url },
  });
}

// Validate that a URL is same-origin (or a relative path). Returns "/" on failure.
function safeUrl(raw) {
  if (!raw) return "/";
  try {
    const parsed = new URL(raw, self.location.origin);
    if (parsed.origin !== self.location.origin) return "/";
    return parsed.href;
  } catch {
    return "/";
  }
}

self.addEventListener("notificationclick", (event) => {
  event.notification.close();

  const url = safeUrl(event.notification.data?.url);

  event.waitUntil(open(url));
});

async function open(url) {
  const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
  if (isChat(url)) {
    // The chat page decides how to get there: it may be in the middle of a
    // call, which loading another page would cut off.
    const chat = windows.find((w) => isChat(w.url));
    if (chat) {
      chat.postMessage({ type: "chat-open", url });
      return chat.focus();
    }
    return self.clients.openWindow(url);
  }
  const page = windows.find((w) => !isChat(w.url));
  if (page) {
    const shown = await page.navigate(url).catch(() => null);
    if (shown) return shown.focus();
  }
  return self.clients.openWindow(url);
}
