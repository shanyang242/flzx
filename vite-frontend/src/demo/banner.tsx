import { useState } from "react";
import { Shield, UserRound, X } from "lucide-react";

import { getDemoRole, switchDemoRole, type DemoRole } from "@/demo";
import { useI18n } from "@/i18n";

const DOCS = "https://github.com/shanyang242/flzx";
const REPO = "https://github.com/shanyang242/flzx";

/** The demo's floating note: role switch and install link. */
export function DemoBanner() {
  const [open, setOpen] = useState(true);
  const { t } = useI18n();
  const role: DemoRole = getDemoRole();

  if (!open) {
    return (
      <button
        className="absolute right-4 top-[calc(0.5rem+var(--safe-area-top))] z-40 flex items-center rounded-full bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground transition-[background-color,scale] hover:bg-primary/90 motion-safe:active:scale-95 md:fixed md:bottom-4 md:top-auto md:border md:border-primary/20"
        type="button"
        onClick={() => setOpen(true)}
      >
        <span>{t("演示站")}</span>
      </button>
    );
  }

  return (
    <div className="fixed bottom-[calc(5rem+var(--safe-area-bottom))] right-3 z-40 w-[min(21rem,calc(100vw-24px))] rounded-2xl border border-divider bg-content1/95 p-3.5 text-xs shadow-xl backdrop-blur-md lg:bottom-4">
      <div className="mb-1.5 flex items-center justify-between gap-2">
        <span className="text-sm font-semibold">{t("FLZX 在线演示")}</span>
        <div className="flex items-center gap-1">
          <button
            aria-label={t("收起")}
            className="grid size-8 place-items-center rounded-lg text-default-400 transition-colors hover:bg-default-100 hover:text-foreground active:bg-primary-50 active:text-primary"
            type="button"
            onClick={() => setOpen(false)}
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
      <p className="leading-relaxed text-default-500">
        {t("数据都是示例，可以随便点；修改不会保存，刷新后还原。")}
      </p>

      {/* Role switcher: experience both admin panel and user portal */}
      <div className="mt-2.5 grid grid-cols-2 gap-1 rounded-lg bg-default-100 p-0.5">
        <button
          className={`flex items-center justify-center gap-1.5 rounded-md py-1.5 font-medium transition-colors ${
            role === "admin"
              ? "bg-background text-foreground shadow-xs"
              : "text-default-500 hover:text-foreground"
          }`}
          type="button"
          onClick={() => role !== "admin" && switchDemoRole("admin")}
        >
          <Shield className="h-3.5 w-3.5" />
          <span>{t("管理员")}</span>
        </button>
        <button
          className={`flex items-center justify-center gap-1.5 rounded-md py-1.5 font-medium transition-colors ${
            role === "user"
              ? "bg-background text-foreground shadow-xs"
              : "text-default-500 hover:text-foreground"
          }`}
          type="button"
          onClick={() => role !== "user" && switchDemoRole("user")}
        >
          <UserRound className="h-3.5 w-3.5" />
          <span>{t("普通用户")}</span>
        </button>
      </div>

      <div className="mt-2.5 flex gap-2">
        <a
          className="flex flex-1 items-center justify-center rounded-lg bg-primary px-2.5 py-1.5 font-medium text-primary-foreground transition-opacity hover:opacity-90"
          href={DOCS}
          rel="noreferrer"
          target="_blank"
        >
          {t("安装 FLZX")}
        </a>
        <a
          className="flex items-center justify-center rounded-lg border border-divider px-3 py-1.5 font-medium text-default-600 transition-colors hover:bg-default-100 hover:text-foreground"
          href={REPO}
          rel="noreferrer"
          target="_blank"
        >
          GitHub
        </a>
      </div>
    </div>
  );
}
