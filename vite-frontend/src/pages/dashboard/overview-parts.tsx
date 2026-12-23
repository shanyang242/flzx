import type { ForwardApiItem } from "@/api/types";

import { ArrowRight, ChevronRight, RefreshCw } from "lucide-react";
import { useNavigate } from "react-router-dom";

import { useI18n } from "@/i18n";
import { Button } from "@/shadcn-bridge/heroui/button";
import { formatTraffic } from "@/utils/traffic";

export function OverviewHeader({
  username,
  refreshing,
  onRefresh,
  beforeRefresh,
  action,
}: {
  username?: string;
  refreshing: boolean;
  onRefresh: () => void;
  beforeRefresh?: React.ReactNode;
  action: React.ReactNode;
}) {
  const { t, locale } = useI18n();

  return (
    <div className="flex items-center justify-between gap-2">
      <div className="min-w-0">
        <div className="flex items-center gap-2">
          <h1 className="page-title shrink-0 text-xl font-semibold tracking-tight">
            {t("概览")}
          </h1>
          {username && (
            <span
              className="max-w-40 truncate text-sm text-muted-data"
              title={username}
            >
              {username}
            </span>
          )}
        </div>
        <p className="mt-1 text-xs text-muted-data">
          <span className="max-[372px]:sr-only">
            {new Date().toLocaleDateString(locale, {
              month: "long",
              day: "numeric",
              weekday: "long",
            })}
            {" · "}
          </span>
          <span className="whitespace-nowrap">{t("每 30 秒自动刷新")}</span>
        </p>
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        {beforeRefresh}
        <Button
          aria-label={t("刷新")}
          className="h-10 gap-1.5 rounded-lg text-[0.8125rem] max-sm:w-10 max-sm:p-0 sm:h-9"
          isLoading={refreshing}
          size="sm"
          variant="bordered"
          onPress={onRefresh}
        >
          {!refreshing && <RefreshCw className="h-4 w-4" />}
          <span className="hidden sm:inline">{t("刷新")}</span>
        </Button>
        {action}
      </div>
    </div>
  );
}

export function OverviewCard({
  title,
  badge,
  action,
  children,
}: {
  title: string;
  badge?: React.ReactNode;
  action?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <section className="phone-card phone-card-fill overflow-hidden rounded-xl bg-content1 shadow-panel">
      <div className="flex min-h-12 items-center gap-2 px-4 pt-1 sm:min-h-[3.375rem] sm:px-5">
        <h2 className="text-[15px] font-semibold text-foreground">{title}</h2>
        {badge}
        {action && <div className="ml-auto">{action}</div>}
      </div>
      <div className="px-4 pb-3 sm:px-5 sm:pb-4">{children}</div>
    </section>
  );
}

export function MoreLink({ onPress }: { onPress: () => void }) {
  const { t } = useI18n();

  return (
    <button
      className="-mr-2 flex min-h-11 items-center gap-0.5 rounded-md px-2 text-xs font-medium text-muted-data transition-colors hover:text-foreground hover:underline"
      type="button"
      onClick={onPress}
    >
      {t("全部")}
      <ChevronRight className="h-3.5 w-3.5" />
    </button>
  );
}

export function ForwardSummary({
  title,
  forwards,
  activeCount,
}: {
  title: string;
  forwards: ForwardApiItem[];
  activeCount: number;
}) {
  const navigate = useNavigate();
  const { t } = useI18n();
  const shownForwards = [...forwards]
    .sort((a, b) => a.status - b.status)
    .slice(0, 6);

  return (
    <OverviewCard
      action={<MoreLink onPress={() => navigate("/forward")} />}
      badge={
        forwards.length > 0 && (
          <span className="text-xs tabular-nums text-muted-data">
            {activeCount}/{forwards.length}
          </span>
        )
      }
      title={title}
    >
      {shownForwards.length === 0 ? (
        <p className="py-4 text-center text-sm text-muted-data">
          {t("还没有转发规则")}
        </p>
      ) : (
        <div className="@container">
          {shownForwards.map((f) => {
            const ok = f.status === 1;
            const total = (f.inFlow ?? 0) + (f.outFlow ?? 0);

            return (
              <button
                key={f.id}
                className="flex w-full items-center gap-2 border-t border-divider/80 py-2.5 text-left text-sm transition-colors hover:bg-default-50"
                title={`${f.name} → ${f.remoteAddr || f.tunnelName || "-"}`}
                type="button"
                onClick={() => navigate("/forward")}
              >
                <span
                  className={`h-2 w-2 shrink-0 rounded-full ${
                    ok ? "bg-success" : "bg-warning"
                  }`}
                />
                <span className="grid min-w-0 flex-1 items-center gap-x-2 gap-y-0.5 @md:grid-cols-[2fr_auto_3fr]">
                  <span className="truncate font-medium">{f.name}</span>
                  <ArrowRight className="hidden h-3 w-3 text-muted-data @md:block" />
                  <span className="truncate font-mono text-xs text-muted-data">
                    {f.remoteAddr || f.tunnelName || "-"}
                  </span>
                </span>
                <span className="shrink-0 text-right tabular-nums text-default-700 @md:w-20">
                  {!ok ? t("已暂停") : total > 0 ? formatTraffic(total) : "—"}
                </span>
              </button>
            );
          })}
        </div>
      )}
    </OverviewCard>
  );
}
