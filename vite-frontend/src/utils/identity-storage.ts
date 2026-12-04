// FLZX writes its own keys; read old preferences once when upgrading in place.
// Callers retain their existing storage error handling.
const legacyKeys = (key: string): string[] =>
  /^flzx[:_]/.test(key)
    ? [key.replace(/^flzx/, "flyx"), key.replace(/^flzx/, "flvx")]
    : [];

export function getStoredValue(storage: Storage, key: string): string | null {
  const value = storage.getItem(key);

  if (value !== null) return value;

  for (const oldKey of legacyKeys(key)) {
    const legacy = storage.getItem(oldKey);

    if (legacy !== null) {
      try {
        storage.setItem(key, legacy);
      } catch {
        // Reading a saved preference must work even when storage is full.
      }

      return legacy;
    }
  }

  return null;
}

export function setStoredValue(storage: Storage, key: string, value: string) {
  storage.setItem(key, value);
}

export function removeStoredValue(storage: Storage, key: string) {
  storage.removeItem(key);
  for (const oldKey of legacyKeys(key)) storage.removeItem(oldKey);
}
