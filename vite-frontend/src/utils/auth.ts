import { getRoleId, hasSession } from "./session";

export const getCurrentUserRoleId = getRoleId;
export const isLoggedIn = hasSession;

export function isAdmin(): boolean {
  return getRoleId() === 0;
}

export function hasRole(targetRoleId: number): boolean {
  return getRoleId() === targetRoleId;
}

export function requireAdmin<T extends (...args: any[]) => any>(
  fn: T,
  _errorMsg: string = "权限不足，仅管理员可操作",
): T {
  return ((...args: Parameters<T>) => {
    if (!isAdmin()) {
      return false;
    }

    return fn(...args);
  }) as T;
}
