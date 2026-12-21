import type { LoginSessionPayload } from "./session";

import {
  clearSession,
  hasSession,
  removeLegacySession,
  writeLoginSession,
} from "./session";

import Network from "@/api/network";

export async function startBrowserSession() {
  removeLegacySession();
  const response = await Network.post<LoginSessionPayload>(
    "/session/current",
    {},
    { timeout: 10000 },
  );

  if (response.code === 0 && response.data?.userId)
    writeLoginSession(response.data, false);

  let lastActivity = 0;

  // Background refreshes, visibility changes and WebSocket pings never renew idle time.
  function activity(event: Event) {
    if (
      !event.isTrusted ||
      !hasSession() ||
      document.hidden ||
      Date.now() - lastActivity < 15000
    )
      return;
    lastActivity = Date.now();
    void Network.post("/session/activity");
  }
  for (const event of ["pointerdown", "keydown", "wheel", "touchstart"]) {
    window.addEventListener(event, activity, { passive: true });
  }
  async function check() {
    if (!hasSession() || document.hidden) return;
    const result = await Network.post<LoginSessionPayload>("/session/current");

    if (result.code === 401) clearSession();
  }
  window.setInterval(() => void check(), 30000);
  document.addEventListener("visibilitychange", () => void check());
}
