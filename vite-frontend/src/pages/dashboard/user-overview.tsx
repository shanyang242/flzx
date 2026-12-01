import type { ForwardApiItem } from "@/api/types";
import type { UserPackageApiData } from "@/api";

import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import toast from "react-hot-toast";
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  CalendarClock,
  ChevronRight,
  Gauge,
  GitBranch,
  Link2,
  RefreshCw,
} from "lucide-react";

import { getForwardList, getUserPackage } from "@/api";
import { AnimatedPage } from "@/components/animated-page";
import { HourlyFlowChart } from "@/components/hourly-flow-chart";
import { PageLoadingState } from "@/components/page-state";
import {
  markPageCached,
  pageCached,
  useCachedState,
} from "@/hooks/use-cached-state";
import { useVisiblePolling } from "@/hooks/use-visible-polling";
import { t as translateStatic, useI18n } from "@/i18n";
import { Button } from "@/shadcn-bridge/heroui/button";
import { formatTraffic, formatTrafficCompact } from "@/utils/traffic";

const DAY = 86_400_000;
const PAGE = "user-overview";

function formatExpirySummary(
  expTime: number,
  locale: string,
): {
  value: string;
  foot: string;
  tone: "success" | "warning" | "danger";
} {
  if (!expTime || expTime <= 0) {
    return {
      value: translateStatic("永久"),
      foot: translateStatic("永不过期"),
      tone: "success",
    };
  }

  const now = Date.now();
  const dateText = new Date(expTime).toLocaleDateString(locale);

  if (expTime <= now) {
    return {
      value: translateStatic("已到期"),
      foot: dateText,
      tone: "danger",
    };
  }

  const days = Math.ceil((expTime - now) / DAY);

  return {
    value: translateStatic("剩 {days} 天", { days }),
    foot: dateText,
    tone: days <= 7 ? "warning" : "success",
  };
}

function formatResetDay(day: number): string {
  if (!day || day <= 0) return translateStatic("不自动重置");

  return translateStatic("每月 {day} 日重置", { day });
}

function BentoCard({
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
    <section className="phone-card phone-card-fill overflow-hidden rounded-xl border border-divider/80 bg-content1 shadow-[0_1px_2px_rgba(15,23,42,0.03)]">
      <div className="flex items-center gap-2 border-b border-divider/70 px-4 py-3">
        <h2 className="text-sm font-semibold text-foreground">{title}</h2>
        {badge}
        {action && <div className="ml-auto">{action}</div>}
      </div>
      <div className="p-4">{children}</div>
    </section>
  );
}

/** Normal user overview: package quota, 24h traffic chart, tunnels, and forwards. */
export function UserOverview() {
  const navigate = useNavigate();
  const { locale, t } = useI18n();
  const [loading, setLoading] = useState(() => !pageCached(PAGE));
  const [refreshing, setRefreshing] = useState(false);
  const [pkg, setPkg] = useCachedState<UserPackageApiData | null>(
    PAGE,
    "pkg",
    null,
  );
  const [forwards, setForwards] = useCachedState<ForwardApiItem[]>(
    PAGE,
    "forwards",
    [],
  );

  const loadPending = useRef(0);

  const load = useCallback(
    async (options?: { silent?: boolean }) => {
      const silent = options?.silent ?? false;

      if (silent && loadPending.current > 0) return;
      loadPending.current += 1;
      if (!silent) setRefreshing(true);
      try {
        const [pkgRes, fwdRes] = await Promise.all([
          getUserPackage().catch(() => null),
          getForwardList().catch(() => null),
        ]);

        if (pkgRes?.code === 0 && pkgRes.data) {
          setPkg(pkgRes.data);
        } else if (!silent && pkgRes?.msg) {
          toast.error(pkgRes.msg);
        }

        if (fwdRes?.code === 0) {
          setForwards(fwdRes.data ?? []);
        }
        markPageCached(PAGE);
      } finally {
        loadPending.current -= 1;
        setLoading(false);
        if (!silent) setRefreshing(false);
      }
    },
    [setForwards, setPkg],
  );

  useEffect(() => {
    void load({ silent: pageCached(PAGE) });
  }, [load]);

  useVisiblePolling(
    useCallback(() => load({ silent: true }), [load]),
    30_000,
  );

  if (loading) return <PageLoadingState message="正在加载..." />;

  const userInfo = pkg?.userInfo;
  const tunnels = pkg?.tunnels ?? [];
  const tunnelPermissions = pkg?.tunnelPermissions ?? [];
  const statisticsFlows = pkg?.statisticsFlows ?? [];

  const inFlow = userInfo?.inFlow ?? 0;
  const outFlow = userInfo?.outFlow ?? 0;
  const usedFlow = inFlow + outFlow;
  const limitBytes = userInfo?.flowLimitBytes ?? 0;
  const unlimitedFlow = limitBytes <= 0;
  const flowPct = unlimitedFlow
    ? 0
    : Math.min(100, Math.round((usedFlow / limitBytes) * 100));

  const forwardQuota = userInfo?.num ?? 0;
  const unlimitedForwards = forwardQuota <= 0 || forwardQuota === 99999;
  const forwardCount = forwards.length || userInfo?.forwardCount || 0;
  const activeForwards = forwards.filter((f) => f.status === 1);
  const pausedForwards = forwards.length - activeForwards.length;
  const forwardPct = unlimitedForwards
    ? 0
    : Math.min(100, Math.round((forwardCount / forwardQuota) * 100));

  const total24h = statisticsFlows.reduce(
    (acc, item) => acc + Math.max(0, item.flow || 0),
    0,
  );
  let peak24hFlow = 0;
  let peak24hLabel = "";

  for (const item of statisticsFlows) {
    const flow = Math.max(0, item.flow || 0);

    if (flow > peak24hFlow) {
      peak24hFlow = flow;
      peak24hLabel =
        typeof item.timestamp === "number" && item.timestamp > 0
          ? `${String(new Date(item.timestamp).getHours()).padStart(2, "0")}:00`
          : item.time || "";
    }
  }

  const expiry = formatExpirySummary(userInfo?.expTime ?? 0, locale);

  const alerts: string[] = [];

  if (userInfo?.status === 0) {
    alerts.push(t("账号当前已停用，请联系管理员"));
  }
  if (userInfo?.expired) {
    alerts.push(t("账号套餐已到期，转发规则将暂停运行"));
  } else if (
    userInfo?.expTime &&
    userInfo.expTime > Date.now() &&
    userInfo.expTime - Date.now() <= 7 * DAY
  ) {
    alerts.push(
      t("账号套餐将于 {days} 天后到期，请及时续费", {
        days: Math.ceil((userInfo.expTime - Date.now()) / DAY),
      }),
    );
  }
  if (userInfo?.overQuota) {
    alerts.push(t("本月转发流量已用尽，转发规则将暂停运行"));
  }
  for (const perm of tunnelPermissions) {
    if (perm.expired) {
      alerts.push(
        t("隧道「{name}」权限已到期，该隧道转发已暂停", {
          name: perm.tunnelName,
        }),
      );
    } else if (perm.overQuota) {
      alerts.push(
        t("隧道「{name}」流量已用尽，该隧道转发已暂停", {
          name: perm.tunnelName,
        }),
      );
    }
  }

  const tunnelSummaryById = new Map(
    tunnels.map((item) => [item.tunnelId ?? item.id, item] as const),
  );
  const forwardCountByTunnel = new Map<number, number>();

  for (const f of forwards) {
    if (f.tunnelId) {
      forwardCountByTunnel.set(
        f.tunnelId,
        (forwardCountByTunnel.get(f.tunnelId) ?? 0) + 1,
      );
    }
  }

  const shownForwards = [...forwards]
    .sort((a, b) => a.status - b.status)
    .slice(0, 6);

  return (
    <AnimatedPage className="space-y-5 px-4 py-6 lg:px-10 lg:py-8">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="page-title text-xl font-semibold tracking-tight">
              {t("概览")}
            </h1>
            {userInfo?.name && (
              <span className="rounded-md bg-default-100 px-2 py-0.5 text-xs font-medium text-default-600">
                {userInfo.name}
              </span>
            )}
          </div>
          <p className="mt-0.5 text-xs text-default-400">
            {new Date().toLocaleDateString(locale, {
              month: "long",
              day: "numeric",
              weekday: "long",
            })}
            {` · ${t("每 30 秒自动刷新")}`}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <Button
            className="h-8 gap-1.5 text-xs"
            isLoading={refreshing}
            size="sm"
            variant="flat"
            onPress={() => void load()}
          >
            {!refreshing && <RefreshCw className="h-3.5 w-3.5" />}
            {t("刷新")}
          </Button>
          <Button
            className="h-8 gap-1.5 text-xs"
            size="sm"
            variant="bordered"
            onPress={() => navigate("/forward")}
          >
            <Link2 className="h-3.5 w-3.5" />
            {t("管理转发")}
          </Button>
        </div>
      </div>

      {/* Account Alert Banner */}
      {alerts.length > 0 && (
        <section className="phone-card phone-card-fill overflow-hidden rounded-xl border border-warning-200 bg-warning-50/70 px-4 py-3 dark:border-warning-900/50 dark:bg-warning-950/25">
          <div className="flex items-start gap-2.5">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-warning-600 dark:text-warning" />
            <div className="space-y-1 text-xs text-foreground">
              {alerts.map((msg) => (
                <p key={msg} className="font-medium">
                  {msg}
                </p>
              ))}
            </div>
          </div>
        </section>
      )}

      {/* Package KPI Bar */}
      <div className="phone-card phone-card-fill grid grid-cols-1 gap-px overflow-hidden rounded-xl border border-divider/80 bg-divider/70 shadow-[0_1px_2px_rgba(15,23,42,0.03)] sm:grid-cols-2 lg:grid-cols-4">
        {/* Traffic Quota */}
        <div className="flex flex-col justify-between bg-content1 px-4 py-3.5">
          <div className="flex items-center justify-between gap-2 text-xs font-medium text-default-500">
            <span className="flex items-center gap-1.5">
              <Gauge className="h-3.5 w-3.5 text-default-400" />
              {t("套餐流量")}
            </span>
            {!unlimitedFlow && (
              <span className="tabular-nums text-default-400">{flowPct}%</span>
            )}
          </div>
          <div className="mt-2 flex items-baseline gap-1.5">
            <span className="text-xl font-semibold tabular-nums tracking-tight text-foreground">
              {formatTrafficCompact(usedFlow)}
            </span>
            <span className="text-xs tabular-nums text-default-400">
              / {unlimitedFlow ? t("无限制") : formatTrafficCompact(limitBytes)}
            </span>
          </div>
          <div className="mt-2 space-y-1.5">
            {!unlimitedFlow && (
              <div className="h-1.5 overflow-hidden rounded-full bg-default-100">
                <div
                  className={`h-full rounded-full transition-all duration-300 ${
                    flowPct >= 90
                      ? "bg-danger"
                      : flowPct >= 70
                        ? "bg-warning"
                        : "bg-primary"
                  }`}
                  style={{
                    width: `${Math.max(flowPct > 0 ? 3 : 0, flowPct)}%`,
                  }}
                />
              </div>
            )}
            <div className="text-xs text-default-400">
              {formatResetDay(userInfo?.flowResetTime ?? 0)}
            </div>
          </div>
        </div>

        {/* Forward Quota */}
        <button
          className="group flex flex-col justify-between bg-content1 px-4 py-3.5 text-left transition-colors hover:bg-default-50/80"
          type="button"
          onClick={() => navigate("/forward")}
        >
          <div className="flex items-center justify-between gap-2 text-xs font-medium text-default-500">
            <span className="flex items-center gap-1.5">
              <Link2 className="h-3.5 w-3.5 text-default-400 group-hover:text-foreground" />
              {t("转发规则")}
            </span>
            <ChevronRight className="h-3.5 w-3.5 text-default-300 transition-transform group-hover:translate-x-0.5 group-hover:text-foreground" />
          </div>
          <div className="mt-2 flex items-baseline gap-1.5">
            <span className="text-xl font-semibold tabular-nums tracking-tight text-foreground">
              {forwardCount}
            </span>
            <span className="text-xs tabular-nums text-default-400">
              / {unlimitedForwards ? t("无限制") : forwardQuota}
            </span>
          </div>
          <div className="mt-2 space-y-1.5">
            {!unlimitedForwards && (
              <div className="h-1.5 overflow-hidden rounded-full bg-default-100">
                <div
                  className={`h-full rounded-full transition-all duration-300 ${
                    forwardPct >= 90 ? "bg-warning" : "bg-foreground/75"
                  }`}
                  style={{
                    width: `${Math.max(forwardPct > 0 ? 4 : 0, forwardPct)}%`,
                  }}
                />
              </div>
            )}
            <div className="text-xs text-default-400">
              {forwards.length === 0
                ? t("还没有转发规则")
                : pausedForwards > 0
                  ? t("{count} 条已暂停", { count: pausedForwards })
                  : t("全部正常")}
            </div>
          </div>
        </button>

        {/* 24h Traffic */}
        <div className="flex flex-col justify-between bg-content1 px-4 py-3.5">
          <div className="flex items-center gap-1.5 text-xs font-medium text-default-500">
            <Activity className="h-3.5 w-3.5 text-default-400" />
            {t("近 24 小时")}
          </div>
          <div className="mt-2 text-xl font-semibold tabular-nums tracking-tight text-foreground">
            {formatTrafficCompact(total24h)}
          </div>
          <div className="mt-2 truncate text-xs tabular-nums text-default-400">
            {peak24hFlow > 0
              ? `${t("峰值")} ${formatTrafficCompact(peak24hFlow)}${peak24hLabel ? ` (${peak24hLabel})` : ""}`
              : t("近 24 小时暂无流量记录")}
          </div>
        </div>

        {/* Expiry */}
        <div className="flex flex-col justify-between bg-content1 px-4 py-3.5">
          <div className="flex items-center gap-1.5 text-xs font-medium text-default-500">
            <CalendarClock className="h-3.5 w-3.5 text-default-400" />
            {t("套餐有效期")}
          </div>
          <div className="mt-2 text-xl font-semibold tabular-nums tracking-tight text-foreground">
            {expiry.value}
          </div>
          <div className="mt-2 flex items-center gap-1.5 text-xs">
            <span
              className={`h-1.5 w-1.5 shrink-0 rounded-full ${
                expiry.tone === "danger"
                  ? "bg-danger"
                  : expiry.tone === "warning"
                    ? "bg-warning"
                    : "bg-success"
              }`}
            />
            <span className="truncate text-default-400">{expiry.foot}</span>
          </div>
        </div>
      </div>

      {/* Main 2-Column Bento */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-12 lg:items-start">
        <div className="space-y-4 lg:col-span-7">
          <BentoCard title={t("24 小时流量统计")}>
            <HourlyFlowChart flows={statisticsFlows} height={144} />
          </BentoCard>

          <BentoCard
            action={
              <button
                className="flex items-center gap-0.5 text-xs text-default-500 transition-colors hover:text-foreground"
                type="button"
                onClick={() => navigate("/forward")}
              >
                {t("全部")}
                <ChevronRight className="h-3.5 w-3.5" />
              </button>
            }
            badge={
              forwards.length > 0 && (
                <span className="text-xs tabular-nums text-default-400">
                  {activeForwards.length}/{forwards.length}
                </span>
              )
            }
            title={t("我的转发")}
          >
            {shownForwards.length === 0 ? (
              <p className="py-4 text-center text-xs text-default-400">
                {t("还没有转发规则")}
              </p>
            ) : (
              <div className="divide-y divide-divider/80">
                {shownForwards.map((f) => {
                  const ok = f.status === 1;
                  const total = (f.inFlow ?? 0) + (f.outFlow ?? 0);

                  return (
                    <button
                      key={f.id}
                      className="flex w-full items-center gap-2.5 py-2.5 text-left text-xs transition-colors first:pt-0 last:pb-0 hover:text-foreground"
                      type="button"
                      onClick={() => navigate("/forward")}
                    >
                      <span
                        className={`h-1.5 w-1.5 shrink-0 rounded-full ${
                          ok ? "bg-success" : "bg-warning"
                        }`}
                      />
                      <span className="min-w-0 max-w-[35%] truncate font-medium text-foreground">
                        {f.name}
                      </span>
                      <ArrowRight className="h-3 w-3 shrink-0 text-default-400" />
                      <span className="min-w-0 flex-1 truncate font-mono text-default-500">
                        {f.remoteAddr || f.tunnelName || "-"}
                      </span>
                      <span className="shrink-0 font-mono tabular-nums text-default-400">
                        {!ok
                          ? t("已暂停")
                          : total > 0
                            ? formatTraffic(total)
                            : "—"}
                      </span>
                    </button>
                  );
                })}
              </div>
            )}
          </BentoCard>
        </div>

        <div className="space-y-4 lg:col-span-5">
          <BentoCard
            badge={
              <span className="text-xs tabular-nums text-default-400">
                {tunnelPermissions.length > 0
                  ? tunnelPermissions.length
                  : tunnels.length}
              </span>
            }
            title={t("可用隧道")}
          >
            {tunnelPermissions.length > 0 ? (
              <div className="space-y-2.5">
                {tunnelPermissions.map((perm) => {
                  const summary = tunnelSummaryById.get(perm.tunnelId);
                  const portMin = Number(
                    summary?.portRangeMin ?? summary?.inNodePortSta ?? 0,
                  );
                  const portMax = Number(
                    summary?.portRangeMax ?? summary?.inNodePortEnd ?? 0,
                  );
                  const permUsed = (perm.inFlow ?? 0) + (perm.outFlow ?? 0);
                  const permLimitBytes =
                    typeof perm.flowLimitBytes === "number"
                      ? perm.flowLimitBytes
                      : perm.flowMiB && perm.flowMiB > 0
                        ? perm.flowMiB * 1024 * 1024
                        : perm.flow > 0
                          ? perm.flow * 1024 * 1024 * 1024
                          : 0;
                  const permPct =
                    permLimitBytes > 0
                      ? Math.min(
                          100,
                          Math.round((permUsed / permLimitBytes) * 100),
                        )
                      : 0;
                  const usedCount =
                    perm.forwardCount ??
                    forwardCountByTunnel.get(perm.tunnelId) ??
                    0;
                  const permExpiry = formatExpirySummary(perm.expTime, locale);

                  return (
                    <button
                      key={perm.id}
                      className="w-full rounded-lg border border-divider/80 bg-default-50/50 px-3 py-2.5 text-left transition-colors hover:border-default-400 hover:bg-default-50 dark:bg-default-100/20 space-y-2"
                      type="button"
                      onClick={() => navigate("/forward")}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-1.5 text-xs font-medium text-foreground">
                          <GitBranch className="h-3.5 w-3.5 shrink-0 text-default-400" />
                          <span className="truncate">{perm.tunnelName}</span>
                        </div>
                        <div className="flex shrink-0 items-center gap-1">
                          {perm.speedLimitName && (
                            <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[10px] font-medium text-primary">
                              {perm.speed
                                ? `${perm.speed} Mbps`
                                : perm.speedLimitName}
                            </span>
                          )}
                          <span className="rounded bg-content1 px-1.5 py-0.5 text-[10px] text-default-500">
                            {perm.tunnelFlow === 2 ? t("双向") : t("单向")}
                          </span>
                          {(perm.status === 0 ||
                            perm.expired ||
                            perm.overQuota) && (
                            <span className="rounded bg-danger/10 px-1.5 py-0.5 text-[10px] font-medium text-danger">
                              {perm.status === 0
                                ? t("已停用")
                                : perm.expired
                                  ? t("已到期")
                                  : t("流量已用尽")}
                            </span>
                          )}
                        </div>
                      </div>

                      <div className="space-y-1">
                        <div className="flex items-center justify-between text-[11px] tabular-nums text-default-500">
                          <span>
                            {formatTrafficCompact(permUsed)} /{" "}
                            {permLimitBytes > 0
                              ? formatTrafficCompact(permLimitBytes)
                              : t("不限")}
                          </span>
                          <span>
                            {perm.num > 0
                              ? `${usedCount}/${perm.num}`
                              : t("{count} 条转发", { count: usedCount })}
                          </span>
                        </div>
                        {permLimitBytes > 0 && (
                          <div className="h-1 overflow-hidden rounded-full bg-default-200/70">
                            <div
                              className={`h-full rounded-full ${
                                permPct >= 90
                                  ? "bg-danger"
                                  : permPct >= 70
                                    ? "bg-warning"
                                    : "bg-primary"
                              }`}
                              style={{
                                width: `${Math.max(permPct > 0 ? 3 : 0, permPct)}%`,
                              }}
                            />
                          </div>
                        )}
                      </div>

                      <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-default-400">
                        <span>
                          {portMin > 0 && portMax > 0
                            ? `${t("端口")} ${portMin}-${portMax}`
                            : formatResetDay(perm.flowResetTime)}
                        </span>
                        <span className="tabular-nums">{permExpiry.value}</span>
                      </div>
                    </button>
                  );
                })}
              </div>
            ) : tunnels.length === 0 ? (
              <p className="py-4 text-center text-xs text-default-400">
                {t("暂未分配可用隧道")}
              </p>
            ) : (
              <div className="space-y-2">
                {tunnels.map((tun) => {
                  const tunnelId = tun.tunnelId ?? tun.id;
                  const label = tun.tunnelName || tun.name;
                  const portMin = Number(
                    tun.portRangeMin ?? tun.inNodePortSta ?? 0,
                  );
                  const portMax = Number(
                    tun.portRangeMax ?? tun.inNodePortEnd ?? 0,
                  );
                  const usedCount = forwardCountByTunnel.get(tunnelId) ?? 0;

                  return (
                    <button
                      key={`${tunnelId}-${label}`}
                      className="flex w-full items-center justify-between gap-2 rounded-lg border border-divider/80 bg-default-50/50 px-3 py-2.5 text-left transition-colors hover:border-default-400 hover:bg-default-50 dark:bg-default-100/20"
                      type="button"
                      onClick={() => navigate("/forward")}
                    >
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
                          <GitBranch className="h-3.5 w-3.5 shrink-0 text-default-400" />
                          <span className="truncate">{label}</span>
                        </div>
                        {portMin > 0 && portMax > 0 && (
                          <div className="mt-0.5 font-mono text-[11px] tabular-nums text-default-400">
                            {t("端口")} {portMin}-{portMax}
                          </div>
                        )}
                      </div>
                      <span className="shrink-0 rounded bg-content1 px-1.5 py-0.5 text-[11px] tabular-nums text-default-500">
                        {t("{count} 条转发", { count: usedCount })}
                      </span>
                    </button>
                  );
                })}
              </div>
            )}
          </BentoCard>

          <BentoCard title={t("套餐详情")}>
            <dl className="divide-y divide-divider/70 text-xs">
              <div className="flex items-center justify-between gap-3 py-2 first:pt-0">
                <dt className="text-default-400">{t("账号状态")}</dt>
                <dd className="font-medium text-foreground">
                  {userInfo?.status === 0
                    ? t("已停用")
                    : userInfo?.expired
                      ? t("已到期")
                      : userInfo?.overQuota
                        ? t("流量已用尽")
                        : t("正常")}
                </dd>
              </div>
              <div className="flex items-center justify-between gap-3 py-2">
                <dt className="text-default-400">{t("入站 / 出站")}</dt>
                <dd className="font-mono tabular-nums text-foreground">
                  {formatTraffic(inFlow)} / {formatTraffic(outFlow)}
                </dd>
              </div>
              <div className="flex items-center justify-between gap-3 py-2">
                <dt className="text-default-400">{t("流量重置周期")}</dt>
                <dd className="text-foreground">
                  {formatResetDay(userInfo?.flowResetTime ?? 0)}
                </dd>
              </div>
              <div className="flex items-center justify-between gap-3 py-2 last:pb-0">
                <dt className="text-default-400">{t("到期时间")}</dt>
                <dd className="tabular-nums text-foreground">{expiry.foot}</dd>
              </div>
            </dl>
          </BentoCard>
        </div>
      </div>
    </AnimatedPage>
  );
}
