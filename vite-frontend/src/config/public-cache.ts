export const CACHE_PREFIX = "vite_config_";

export const PUBLIC_BRAND_CONFIG_KEYS = [
  "app_name",
  "app_logo",
  "app_favicon",
  "app_bg_image",
  "app_bg_image_light",
  "app_bg_image_dark",
  "hide_footer_brand",
] as const;

const persistentKeys = new Set<string>(PUBLIC_BRAND_CONFIG_KEYS);

export function shouldPersistConfigKey(key: string): boolean {
  return persistentKeys.has(key.trim().toLowerCase());
}

export function purgePrivateConfigCache(): void {
  try {
    for (const key of Object.keys(localStorage)) {
      if (
        key.startsWith(CACHE_PREFIX) &&
        !persistentKeys.has(key.slice(CACHE_PREFIX.length))
      ) {
        localStorage.removeItem(key);
      }
    }
  } catch {
    // Storage can be disabled by the browser.
  }
}
