export type Locale = "zh-CN";

if (typeof document !== "undefined") {
  document.documentElement.lang = "zh-CN";
}

export function getLocale(): Locale {
  return "zh-CN";
}

function interpolate(
  template: string,
  vars?: Record<string, string | number>,
): string {
  if (!vars) return template;

  return template.replace(/\{(\w+)\}/g, (_, k: string) =>
    k in vars ? String(vars[k]) : `{${k}}`,
  );
}

/**
 * Format a Simplified Chinese UI string with optional `{var}` placeholders.
 */
export function t(zh: string, vars?: Record<string, string | number>): string {
  return interpolate(zh, vars);
}

const I18N_ZH = {
  locale: "zh-CN" as const,
  t,
};

export function useI18n() {
  return I18N_ZH;
}
