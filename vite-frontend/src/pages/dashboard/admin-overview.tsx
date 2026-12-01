import type {
  ForwardApiItem,
  NodeApiItem,
  StatisticsFlowApiItem,
  TunnelApiItem,
} from "@/api/types";

import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import {
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  ChevronRight,
  Clock,
  GitBranch,
  Link2,
  RefreshCw,
  Server,
  Settings,
} from "lucide-react";

import { useVisiblePolling } from "@/hooks/use-visible-polling";
import {
  getFlowStatistics,
  getForwardList,
  getNodeList,
  getTunnelList,
} from "@/api";
import { AnimatedPage } from "@/components/animated-page";
import { HourlyFlowChart } from "@/components/hourly-flow-chart";
import { PageLoadingState } from "@/components/page-state";
import {
  markPageCached,
  pageCached,
  useCachedState,
} from "@/hooks/use-cached-state";
import { t as translateStatic, useI18n } from "@/i18n";
import { Button } from "@/shadcn-bridge/heroui/button";
import { formatTraffic } from "@/utils/traffic";

const DAY = 86400000;
const SOON = 3 * DAY;

function daysLeft(ms: number): string {
  const d = Math.ceil((ms - Date.now()) / DAY);

  return d <= 0
    ? translateStatic("已到期")
    : translateStatic("剩 {days} 天", { days: d });
}

/** One problem; problems of the same kind are shown as one group. */
interface Issue {
  kind: IssueKind;
  level: "danger" | "warning";
  name: string;
  detail: string;
}

type IssueKind = "offline" | "expired" | "expiring";

const KINDS: Record<
  IssueKind,
  { labelKey: string; hint: string; path: string }
> = {
  offline: {
    labelKey: "{count} 个服务器离线",
    hint: "agent 没有连接面板，检查服务器上的 agent 是否在运行",
    path: "/node",
  },
  expired: {
    labelKey: "{count} 个服务器已到期",
    hint: "续费后在服务器里更新到期时间",
    path: "/node",
  },
  expiring: {
    labelKey: "{count} 个服务器即将到期",
    hint: "3 天内到期",
    path: "/node",
  },
};

function MetricCell({
  icon,
  label,
  value,
  total,
  foot,
  footTone,
  footRight,
  onPress,
}: {
  icon: React.ReactNode;
  label: string;
  value: number;
  total?: number;
  foot: string;
  footTone?: "danger" | "warning" | "success";
  footRight?: string;
  onPress: () => void;
}) {
  const dotTone =
    footTone === "danger"
      ? "bg-danger"
      : footTone === "warning"
        ? "bg-warning"
        : footTone === "success"
          ? "bg-success"
          : "bg-default-300";

  return (
    <button
      className="group flex flex-col justify-between bg-content1 px-4 py-3.5 text-left transition-colors duration-150 hover:bg-default-50/80 active:bg-default-100/60"
      type="button"
      onClick={onPress}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="flex min-w-0 items-center gap-1.5 text-xs font-medium text-default-500">
          <span className="text-default-400 transition-colors group-hover:text-foreground">
            {icon}
          </span>
          <span className="truncate">{label}</span>
        </span>
        <ChevronRight className="h-3.5 w-3.5 shrink-0 text-default-300 transition-transform duration-150 group-hover:translate-x-0.5 group-hover:text-foreground" />
      </div>

      <div className="mt-2 flex items-baseline gap-1">
        <span className="text-2xl font-semibold tabular-nums tracking-tight text-foreground">
          {value}
        </span>
        {total !== undefined && (
          <span className="text-sm font-normal tabular-nums text-default-400">
            / {total}
          </span>
        )}
      </div>

      <div className="mt-2 flex items-center justify-between gap-2 text-xs">
        <span
          className={`flex min-w-0 items-center gap-1.5 truncate ${
            footTone === "danger"
              ? "text-danger"
              : footTone === "warning"
                ? "text-warning-600 dark:text-warning"
                : "text-default-400"
          }`}
        >
          <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${dotTone}`} />
          <span className="truncate">{foot}</span>
        </span>
        {footRight && (
          <span className="shrink-0 tabular-nums text-default-400">
            {footRight}
          </span>
        )}
      </div>
    </button>
  );
}

function BentoCard({
  title,
  badge,
  action,
  children,
  className = "",
}: {
  title: string;
  badge?: React.ReactNode;
  action?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <section
      className={`phone-card phone-card-fill overflow-hidden rounded-xl border border-divider/80 bg-content1 shadow-[0_1px_2px_rgba(15,23,42,0.03)] ${className}`}
    >
      <div className="flex items-center gap-2 border-b border-divider/70 px-4 py-3">
        <h2 className="text-sm font-semibold text-foreground">{title}</h2>
        {badge}
        {action && <div className="ml-auto">{action}</div>}
      </div>
      <div className="p-4">{children}</div>
    </section>
  );
}

function MoreLink({ onPress }: { onPress: () => void }) {
  const { t } = useI18n();

  return (
    <button
      className="flex items-center gap-0.5 text-xs text-default-500 transition-colors hover:text-foreground"
      type="button"
      onClick={onPress}
    >
      {t("全部")}
      <ChevronRight className="h-3.5 w-3.5" />
    </button>
  );
}

const PAGE = "admin-overview";

/** The admin's overview: health of servers → tunnels → forwards. */
export function AdminOverview() {
  const navigate = useNavigate();
  const { locale, t } = useI18n();
  const [loading, setLoading] = useState(() => !pageCached(PAGE));
  const [refreshing, setRefreshing] = useState(false);
  const [nodes, setNodes] = useCachedState<NodeApiItem[]>(PAGE, "nodes", []);
  const [tunnels, setTunnels] = useCachedState<TunnelApiItem[]>(
    PAGE,
    "tunnels",
    [],
  );
  const [forwards, setForwards] = useCachedState<ForwardApiItem[]>(
    PAGE,
    "forwards",
    [],
  );
  const [statisticsFlows, setStatisticsFlows] = useCachedState<
    StatisticsFlowApiItem[]
  >(PAGE, "statisticsFlows", []);

  const loadPending = useRef(0);

  const load = useCallback(async (options?: { silent?: boolean }) => {
    const silent = options?.silent ?? false;

    if (silent && loadPending.current > 0) return;
    loadPending.current += 1;
    if (!silent) setRefreshing(true);
    try {
      const [n, tun, fwd, stats] = await Promise.all([
        getNodeList().catch(() => null),
        getTunnelList().catch(() => null),
        getForwardList().catch(() => null),
        getFlowStatistics().catch(() => null),
      ]);

      if (n?.code === 0) setNodes(n.data ?? []);
      if (tun?.code === 0) setTunnels(tun.data ?? []);
      if (fwd?.code === 0) setForwards(fwd.data ?? []);
      if (stats?.code === 0) setStatisticsFlows(stats.data ?? []);
      markPageCached(PAGE);
    } finally {
      loadPending.current -= 1;
      setLoading(false);
      if (!silent) setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void load({ silent: pageCached(PAGE) });
  }, [load]);
  useVisiblePolling(
    useCallback(() => load({ silent: true }), [load]),
    30_000,
  );

  if (loading) return <PageLoadingState message="正在加载..." />;

  const now = Date.now();
  const online = nodes.filter((n) => n.status === 1).length;
  const activeForwards = forwards.filter((f) => f.status === 1);
  const pausedForwards = forwards.length - activeForwards.length;
  const realmTunnelCount = tunnels.filter(
    (tun) => tun.engine === "realm",
  ).length;
  const tunnelCountByNode = new Map<number, number>();

  for (const tun of tunnels) {
    const seen = new Set<number>();

    if (tun.entryNodeId) seen.add(tun.entryNodeId);
    if (tun.exitNodeId) seen.add(tun.exitNodeId);
    for (const item of tun.inNodeId ?? []) {
      if (item.nodeId) seen.add(item.nodeId);
    }
    for (const item of tun.outNodeId ?? []) {
      if (item.nodeId) seen.add(item.nodeId);
    }
    for (const hop of tun.chainNodes ?? []) {
      for (const item of hop) {
        if (item.nodeId) seen.add(item.nodeId);
      }
    }
    for (const nodeId of seen) {
      tunnelCountByNode.set(nodeId, (tunnelCountByNode.get(nodeId) ?? 0) + 1);
    }
  }

  const issues: Issue[] = [];

  for (const n of nodes) {
    if (n.status !== 1) {
      issues.push({
        kind: "offline",
        level: "danger",
        name: n.name,
        detail: t("agent 没有连接面板"),
      });
    }
    if (
      n.expiryTime &&
      n.expiryTime - now <= SOON &&
      !n.expiryReminderDismissed
    ) {
      const expired = n.expiryTime <= now;

      issues.push({
        kind: expired ? "expired" : "expiring",
        level: expired ? "danger" : "warning",
        name: n.name,
        detail: daysLeft(n.expiryTime),
      });
    }
  }

  const groups = (Object.keys(KINDS) as IssueKind[])
    .map((kind) => {
      const items = issues.filter((i) => i.kind === kind);

      return {
        kind,
        items,
        level: items.some((i) => i.level === "danger") ? "danger" : "warning",
      };
    })
    .filter((g) => g.items.length > 0)
    .sort((a, b) => (a.level === b.level ? 0 : a.level === "danger" ? -1 : 1));

  const forwardIn = forwards.reduce((acc, f) => acc + (f.inFlow ?? 0), 0);
  const forwardOut = forwards.reduce((acc, f) => acc + (f.outFlow ?? 0), 0);
  const topForwards = [...forwards]
    .filter((f) => (f.inFlow ?? 0) + (f.outFlow ?? 0) > 0)
    .sort(
      (a, b) =>
        (b.inFlow ?? 0) +
        (b.outFlow ?? 0) -
        ((a.inFlow ?? 0) + (a.outFlow ?? 0)),
    )
    .slice(0, 6);
  const topMax = topForwards[0]
    ? (topForwards[0].inFlow ?? 0) + (topForwards[0].outFlow ?? 0)
    : 1;

  const expiring = nodes
    .filter(
      (n) =>
        n.expiryTime &&
        n.expiryTime - now <= 30 * DAY &&
        !n.expiryReminderDismissed,
    )
    .map((n) => ({
      key: `n${n.id}`,
      kind: t("服务器"),
      name: n.name,
      at: n.expiryTime ?? 0,
      path: "/node",
    }))
    .sort((a, b) => a.at - b.at)
    .slice(0, 6);

  const shownNodes = [...nodes].sort((a, b) => a.status - b.status).slice(0, 8);
  const shownForwards = [...forwards]
    .sort((a, b) => a.status - b.status)
    .slice(0, 6);

  return (
    <AnimatedPage className="space-y-5 px-4 py-6 lg:px-10 lg:py-8">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="page-title text-xl font-semibold tracking-tight">
            {t("概览")}
          </h1>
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
            onPress={() => navigate("/config")}
          >
            <Settings className="h-3.5 w-3.5" />
            {t("设置")}
          </Button>
        </div>
      </div>

      {/* Health Status Banner */}
      {groups.length === 0 ? (
        <div className="phone-card phone-card-fill flex flex-wrap items-center justify-between gap-3 rounded-xl border border-divider/80 bg-content1 px-4 py-2.5 shadow-[0_1px_2px_rgba(15,23,42,0.03)]">
          <div className="flex min-w-0 items-center gap-2.5">
            <CheckCircle2 className="h-4 w-4 shrink-0 text-success" />
            <span className="text-sm font-medium text-foreground">
              {t("一切正常")}
            </span>
            <span className="hidden text-xs text-default-400 sm:inline">
              {t("所有服务器、隧道和转发规则状态均健康")}
            </span>
          </div>
          <div className="flex flex-wrap items-center gap-1 text-xs">
            <button
              className="rounded-md px-2.5 py-1 text-default-600 transition-colors hover:bg-default-100 hover:text-foreground"
              type="button"
              onClick={() => navigate("/node")}
            >
              {t("服务器")}
            </button>
            <button
              className="rounded-md px-2.5 py-1 text-default-600 transition-colors hover:bg-default-100 hover:text-foreground"
              type="button"
              onClick={() => navigate("/tunnel")}
            >
              {t("隧道")}
            </button>
            <button
              className="rounded-md px-2.5 py-1 text-default-600 transition-colors hover:bg-default-100 hover:text-foreground"
              type="button"
              onClick={() => navigate("/forward")}
            >
              {t("转发")}
            </button>
          </div>
        </div>
      ) : (
        <section className="phone-card phone-card-fill overflow-hidden rounded-xl border border-warning-200 bg-content1 shadow-[0_1px_2px_rgba(15,23,42,0.03)] dark:border-warning-900/50">
          <div className="flex items-center gap-2 border-b border-divider/80 bg-warning-50/70 px-4 py-2.5 dark:bg-warning-950/25">
            <AlertTriangle className="h-4 w-4 shrink-0 text-warning-600 dark:text-warning" />
            <h2 className="text-sm font-semibold text-foreground">
              {t("需要处理")}
            </h2>
            <span className="rounded-full bg-warning/15 px-2 py-0.5 text-xs font-medium tabular-nums text-warning-700 dark:text-warning">
              {issues.length}
            </span>
          </div>
          <div className="divide-y divide-divider">
            {groups.map((g) => {
              const danger = g.level === "danger";
              const meta = KINDS[g.kind];
              const names = g.items.slice(0, 4).map((it) => it.name);

              return (
                <button
                  key={g.kind}
                  className="group flex w-full items-center gap-3 px-4 py-3 text-left transition-colors hover:bg-default-50"
                  title={t(meta.hint)}
                  type="button"
                  onClick={() => navigate(meta.path)}
                >
                  <span
                    className={`h-2 w-2 shrink-0 rounded-full ${danger ? "bg-danger ring-[3px] ring-danger/20" : "bg-warning ring-[3px] ring-warning/20"}`}
                  />
                  <span className="min-w-0 flex-1">
                    <span className="block text-sm font-medium text-foreground">
                      {t(meta.labelKey, { count: g.items.length })}
                    </span>
                    <span className="block truncate text-xs text-default-400">
                      {names.join("、")}
                      {g.items.length > names.length &&
                        ` ${t("等 {count} 个", { count: g.items.length })}`}
                    </span>
                  </span>
                  <ChevronRight className="h-4 w-4 shrink-0 text-default-300 transition-transform duration-150 group-hover:translate-x-0.5 group-hover:text-foreground" />
                </button>
              );
            })}
          </div>
        </section>
      )}

      {/* Unified Horizontal Metric Bar */}
      <div className="phone-card phone-card-fill grid grid-cols-1 gap-px overflow-hidden rounded-xl border border-divider/80 bg-divider/70 shadow-[0_1px_2px_rgba(15,23,42,0.03)] sm:grid-cols-3">
        <MetricCell
          foot={
            nodes.length === 0
              ? t("还没有服务器")
              : online === nodes.length
                ? t("全部在线")
                : t("{count} 个离线", { count: nodes.length - online })
          }
          footRight={
            nodes.length
              ? `${Math.round((online / nodes.length) * 100)}%`
              : undefined
          }
          footTone={
            nodes.length > online
              ? "danger"
              : nodes.length
                ? "success"
                : undefined
          }
          icon={<Server className="h-3.5 w-3.5" />}
          label={t("服务器在线")}
          total={nodes.length}
          value={online}
          onPress={() => navigate("/node")}
        />
        <MetricCell
          foot={
            tunnels.length === 0
              ? t("还没有隧道")
              : realmTunnelCount > 0
                ? `gost ${tunnels.length - realmTunnelCount} · realm ${realmTunnelCount}`
                : t("全部运行中")
          }
          footTone={tunnels.length > 0 ? "success" : undefined}
          icon={<GitBranch className="h-3.5 w-3.5" />}
          label={t("隧道")}
          value={tunnels.length}
          onPress={() => navigate("/tunnel")}
        />
        <MetricCell
          foot={
            forwards.length === 0
              ? t("还没有转发规则")
              : pausedForwards === 0
                ? t("全部正常")
                : t("{count} 条已暂停", { count: pausedForwards })
          }
          footTone={
            pausedForwards > 0
              ? "warning"
              : forwards.length > 0
                ? "success"
                : undefined
          }
          icon={<Link2 className="h-3.5 w-3.5" />}
          label={t("转发规则")}
          total={forwards.length || undefined}
          value={activeForwards.length}
          onPress={() => navigate("/forward")}
        />
      </div>

      {/* Main 2-Column Bento Workspace */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-12 lg:items-start">
        {/* Left Main Column */}
        <div className="space-y-4 lg:col-span-7">
          {/* Servers Mini Grid */}
          <BentoCard
            action={<MoreLink onPress={() => navigate("/node")} />}
            badge={
              <span className="text-xs tabular-nums text-default-400">
                {online}/{nodes.length}
              </span>
            }
            title={t("服务器")}
          >
            {nodes.length === 0 ? (
              <p className="py-4 text-center text-xs text-default-400">
                {t("还没有服务器")}
              </p>
            ) : (
              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                {shownNodes.map((n) => {
                  const upStatus = n.status === 1;
                  const ip = String(n.serverIpV4 || n.serverIp || "");
                  const tunCount = tunnelCountByNode.get(n.id) ?? 0;

                  return (
                    <div
                      key={n.id}
                      className="group flex cursor-pointer flex-col justify-between gap-2 rounded-lg border border-divider/80 bg-default-50/50 p-3 text-left transition-colors hover:border-default-400 hover:bg-default-50 dark:bg-default-100/20"
                      role="button"
                      tabIndex={0}
                      onClick={() => navigate("/node")}
                      onKeyDown={(e) => {
                        if (e.target !== e.currentTarget) return;
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          navigate("/node");
                        }
                      }}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-2">
                          <span
                            className={`h-2 w-2 shrink-0 rounded-full ${
                              upStatus
                                ? "bg-success ring-[3px] ring-success/20"
                                : "bg-danger ring-[3px] ring-danger/20"
                            }`}
                          />
                          <span className="truncate text-sm font-medium text-foreground">
                            {n.name}
                          </span>
                        </div>
                        <span
                          className={`shrink-0 font-mono text-xs tabular-nums ${
                            upStatus ? "text-success" : "text-danger"
                          }`}
                        >
                          {upStatus ? t("在线") : t("离线")}
                        </span>
                      </div>

                      <div className="flex items-center justify-between gap-2 text-xs text-default-400">
                        <span className="truncate font-mono">{ip || "-"}</span>
                        <div className="flex shrink-0 items-center gap-1.5 tabular-nums">
                          {tunCount > 0 && (
                            <button
                              className="rounded bg-content1 px-1.5 py-0.5 text-[11px] text-default-600 transition-colors hover:bg-default-200 hover:text-foreground"
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                navigate("/tunnel", {
                                  state: { query: n.name },
                                });
                              }}
                            >
                              {t("{count} 隧道", { count: tunCount })}
                            </button>
                          )}
                        </div>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </BentoCard>

          {/* Forwards Snapshot */}
          <BentoCard
            action={<MoreLink onPress={() => navigate("/forward")} />}
            badge={
              forwards.length > 0 && (
                <span className="text-xs tabular-nums text-default-400">
                  {activeForwards.length}/{forwards.length}
                </span>
              )
            }
            title={t("转发规则")}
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

        {/* Right Side Column */}
        <div className="space-y-4 lg:col-span-5">
          {/* Traffic Summary + 24h Chart + Top Forwards */}
          <BentoCard
            action={<MoreLink onPress={() => navigate("/forward")} />}
            title={t("流量统计")}
          >
            <div className="mb-3.5 rounded-lg bg-default-50 px-3 py-2.5 dark:bg-default-100/30">
              <div className="text-[11px] text-default-400">
                {t("转发累计流量")}
              </div>
              <div className="mt-0.5 flex items-baseline justify-between gap-2">
                <div className="text-base font-semibold tabular-nums text-foreground">
                  {formatTraffic(forwardIn + forwardOut)}
                </div>
                <div className="truncate text-[11px] tabular-nums text-default-400">
                  ↑ {formatTraffic(forwardIn)} · ↓ {formatTraffic(forwardOut)}
                </div>
              </div>
            </div>

            <div className="mb-4 border-b border-divider/70 pb-3.5">
              <HourlyFlowChart flows={statisticsFlows} height={116} />
            </div>

            {topForwards.length === 0 ? (
              <p className="py-3 text-center text-xs text-default-400">
                {t("还没有转发流量数据")}
              </p>
            ) : (
              <div className="space-y-3">
                {topForwards.map((f) => {
                  const total = (f.inFlow ?? 0) + (f.outFlow ?? 0);

                  return (
                    <button
                      key={f.id}
                      className="block w-full text-left transition-opacity hover:opacity-80"
                      type="button"
                      onClick={() => navigate("/forward")}
                    >
                      <div className="flex items-center justify-between gap-2 text-xs">
                        <span className="min-w-0 truncate font-medium text-foreground">
                          {f.name}
                          {f.tunnelName && (
                            <span className="ml-1.5 font-normal text-default-400">
                              {f.tunnelName}
                            </span>
                          )}
                        </span>
                        <span className="shrink-0 tabular-nums text-default-500">
                          {formatTraffic(total)}
                        </span>
                      </div>
                      <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-default-100">
                        <div
                          className="h-full rounded-full bg-foreground/80"
                          style={{
                            width: `${Math.max(4, (total / topMax) * 100)}%`,
                          }}
                        />
                      </div>
                    </button>
                  );
                })}
              </div>
            )}
          </BentoCard>

          {/* Expiring Soon */}
          {expiring.length > 0 && (
            <BentoCard
              badge={
                <span className="inline-flex items-center gap-1 text-xs tabular-nums text-default-400">
                  <Clock className="h-3 w-3" />
                  {expiring.length}
                </span>
              }
              title={t("即将到期")}
            >
              <div className="divide-y divide-divider/80">
                {expiring.map((e) => {
                  const days = Math.ceil((e.at - now) / DAY);

                  return (
                    <button
                      key={e.key}
                      className="flex w-full items-center gap-2.5 py-2.5 text-left text-xs transition-colors first:pt-0 last:pb-0 hover:text-foreground"
                      type="button"
                      onClick={() => navigate(e.path)}
                    >
                      <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                        {e.name}
                      </span>
                      <span className="shrink-0 rounded bg-default-100 px-1.5 py-0.5 text-[11px] text-default-500">
                        {e.kind}
                      </span>
                      <span
                        className={`w-16 shrink-0 text-right tabular-nums ${
                          days <= 0
                            ? "font-medium text-danger"
                            : days <= 3
                              ? "font-medium text-warning-600 dark:text-warning"
                              : "text-default-500"
                        }`}
                      >
                        {daysLeft(e.at)}
                      </span>
                    </button>
                  );
                })}
              </div>
            </BentoCard>
          )}
        </div>
      </div>
    </AnimatedPage>
  );
}
