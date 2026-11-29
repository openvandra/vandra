// The page's notices where a browser shows them only from a service worker,
// as Chrome on Android does. A notice clicked opens its route: in a window
// of the app if one is open, else in a new one.
self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const target = event.notification.data?.target ?? "";
  event.waitUntil(
    self.clients.matchAll({ type: "window", includeUncontrolled: true }).then((windows) => {
      const open = windows[0];
      if (!open) return self.clients.openWindow(new URL(target, self.registration.scope).href);
      open.postMessage({ kind: "open", target });
      return open.focus();
    }),
  );
});
