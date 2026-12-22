import { Monitor, Moon, Sun } from "lucide-react";

import { SegmentIndicator } from "@/components/segment-indicator";
import { useI18n } from "@/i18n";
import { useThemeContext } from "@/themes/context";

const modes = [
  { value: "light", label: "浅色", icon: Sun },
  { value: "dark", label: "深色", icon: Moon },
  { value: "system", label: "跟随系统", icon: Monitor },
] as const;

export function ThemeSettings() {
  const { mode, setMode } = useThemeContext();
  const { t } = useI18n();

  return (
    <fieldset className="min-w-0">
      <legend className="text-[13px] font-medium sm:text-sm">
        {t("外观模式")}
      </legend>
      <div className="relative isolate mt-2 grid grid-cols-3 rounded-xl bg-default-100 p-1">
        <SegmentIndicator
          className="rounded-lg bg-content1 shadow-sm"
          count={modes.length}
          index={modes.findIndex((item) => item.value === mode)}
          inset="inset-1"
        />
        {modes.map(({ value, label, icon: Icon }) => (
          <label key={value} className="min-w-0 cursor-pointer">
            <input
              checked={mode === value}
              className="peer sr-only"
              name="appearance-mode"
              type="radio"
              value={value}
              onChange={() => setMode(value)}
            />
            <span className="flex min-h-10 items-center justify-center gap-1 rounded-lg text-[13px] text-default-600 transition-colors hover:text-foreground peer-checked:font-medium peer-checked:text-foreground peer-focus-visible:outline-2 peer-focus-visible:outline-foreground max-[359px]:flex-col max-[359px]:py-2 sm:gap-2 sm:text-sm">
              <Icon aria-hidden className="size-4 shrink-0" />
              {t(label)}
            </span>
          </label>
        ))}
      </div>
      <p className="mt-2 text-xs text-muted-data">
        {t("切换后立即生效，仅保存在当前浏览器。")}
      </p>
    </fieldset>
  );
}
