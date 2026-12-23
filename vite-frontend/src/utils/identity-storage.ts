// Callers retain their existing storage error handling.
export function getStoredValue(storage: Storage, key: string): string | null {
  return storage.getItem(key);
}

export function setStoredValue(storage: Storage, key: string, value: string) {
  storage.setItem(key, value);
}
