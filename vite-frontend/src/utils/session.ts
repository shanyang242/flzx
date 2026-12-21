import { purgePrivateConfigCache } from "@/config/public-cache";
import { clearPageCache } from "@/hooks/use-cached-state";

export interface LoginSessionPayload {
  userId: number;
  role_id: number;
  name: string;
  expiresAt: number;
  requirePasswordChange?: boolean;
}

export const SESSION_UPDATED_EVENT = "sessionUpdated";
let current: LoginSessionPayload | null = null;
const changes =
  typeof BroadcastChannel === "undefined" ||
  import.meta.env.VITE_DEMO === "true"
    ? null
    : new BroadcastChannel("flzx-session");

if (changes) changes.onmessage = () => window.location.reload();

export const getRoleId = () => current?.role_id ?? null;
export const getUserId = () => current?.userId ?? null;
export const getSessionName = () => current?.name ?? null;
export const getAdminFlag = () => getRoleId() === 0;
export const getRequirePasswordChange = () =>
  Boolean(current?.requirePasswordChange);
export const hasSession = () => current !== null;

export function removeLegacySession() {
  for (const key of [
    "token",
    "role_id",
    "name",
    "admin",
    "require_password_change",
  ]) {
    localStorage.removeItem(key);
    sessionStorage.removeItem(key);
  }
}
export function writeLoginSession(payload: LoginSessionPayload, notify = true) {
  if (!payload.userId || !payload.expiresAt)
    throw new Error("请升级主控后再登录");
  clearPageCache();
  purgePrivateConfigCache();
  current = payload;
  window.dispatchEvent(new Event(SESSION_UPDATED_EVENT));
  if (notify) changes?.postMessage("login");
}

export function clearSession(notify = false) {
  clearPageCache();
  purgePrivateConfigCache();
  current = null;
  window.dispatchEvent(new Event(SESSION_UPDATED_EVENT));
  if (notify) changes?.postMessage("logout");
}
