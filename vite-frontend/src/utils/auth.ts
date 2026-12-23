import { getRoleId, hasSession } from "./session";

export const isLoggedIn = hasSession;

export function isAdmin(): boolean {
  return getRoleId() === 0;
}
