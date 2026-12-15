import { GripVertical } from "lucide-react";
import { memo } from "react";

import { useI18n } from "@/i18n";
import { getConnectionStatusMeta } from "@/pages/node/display";
import { formatSpeed, formatUptime } from "@/pages/node/format";
import { getNodeExpiryMeta, SortableItem } from "@/pages/node/helpers";
import { type NodeRowActions } from "@/pages/node/node-row";
import { type Node } from "@/pages/node/types";
import { Checkbox } from "@/shadcn-bridge/heroui/checkbox";
import { Chip } from "@/shadcn-bridge/heroui/chip";

export type NodeViewMode = "cards" | "table" | "list";
export type NodeStatusFilter = "all" | "online" | "offline" | "attention";
export type NodeSortMode =
  | "manual"
  | "cpu_desc"
  | "mem_desc"
  | "expiry_asc"
  | "name_asc";

export interface NodeBizCount {
  tunnels: number;
}

export interface NodeViewCallbacks extends NodeRowActions {
  onOpenTunnels: (nodeName: string) => void;
}

function bytesShort(v: number): string {
  const units = ["B", "K", "M", "G", "T", "P"];
  let i = 0;

  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }

  return `${v >= 100 || i === 0 ? Math.round(v) : v.toFixed(1)}${units[i]}`;
}

export function nodeNeedsAttention(node: Node): boolean {
  if (node.connectionStatus !== "online") return true;
  if (node.nftError?.trim()) return true;
  const expiry = getNodeExpiryMeta(node.expiryTime, node.renewalCycle);

  if (
    node.expiryTime &&
    node.expiryTime > 0 &&
    node.renewalCycle &&
    !node.expiryReminderDismissed &&
    expiry.isHighlighted
  ) {
    return true;
  }

  return false;
}

function barColor(pct: number): string {
  if (pct >= 85) return "bg-danger";
  if (pct >= 65) return "bg-warning";

  return "bg-foreground/75";
}

interface NodeCardProps {
  node: Node;
  biz?: NodeBizCount;
  selected: boolean;
  selectMode: boolean;
  sortable: boolean;
  actions: NodeViewCallbacks;
}

const NodeCardBody = memo(function NodeCardBody({
  node,
  biz,
  selected,
  selectMode,
  sortable,
  actions,
  listeners,
}: NodeCardProps & { listeners?: any }) {
  const { t } = useI18n();
  const online = node.connectionStatus === "online";
  const expiryMeta = getNodeExpiryMeta(node.expiryTime, node.renewalCycle);
  const showExpiry = Boolean(
    node.expiryTime &&
      node.expiryTime > 0 &&
      node.renewalCycle &&
      !node.expiryReminderDismissed &&
      expiryMeta.isHighlighted,
  );
  const info = online ? (node.systemInfo ?? null) : null;
  const up = info ? (info.netOutSpeed ?? info.uploadSpeed) : undefined;
  const down = info ? (info.netInSpeed ?? info.downloadSpeed) : undefined;
  const address =
    node.serverIpV4?.trim() || node.serverIpV6?.trim() || node.serverIp.trim();
  const dotCls = online
    ? "bg-success ring-[3px] ring-success/20"
    : "bg-danger ring-[3px] ring-danger/20";

  const activate = () =>
    selectMode
      ? actions.toggleSelect(node.id)
      : actions.setSheetNodeId(node.id);

  const metrics: Array<{ label: string; value?: number }> = [
    { label: "CPU", value: info?.cpuUsage },
    { label: t("内存"), value: info?.memoryUsage },
    { label: t("磁盘"), value: info?.diskUsage },
  ];

  const tunnelCount = biz?.tunnels ?? 0;

  return (
    <div
      aria-pressed={selectMode ? selected : undefined}
      className={`phone-card phone-card-fill group flex h-full cursor-pointer flex-col justify-between gap-3 rounded-xl border p-3.5 text-left transition-colors ${
        selected
          ? "border-foreground bg-default-100"
          : "border-divider bg-content1 hover:border-default-400"
      }`}
      role="button"
      tabIndex={0}
      onClick={activate}
      onKeyDown={(e) => {
        if (e.target !== e.currentTarget) return;
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          activate();
        }
      }}
    >
      {/* Header */}
      <div className="space-y-1">
        <div className="flex items-start justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            {selectMode && (
              <div
                className="flex shrink-0"
                role="presentation"
                onClick={(e) => e.stopPropagation()}
              >
                <Checkbox
                  isSelected={selected}
                  onValueChange={() => actions.toggleSelect(node.id)}
                />
              </div>
            )}
            <span
              className={`h-2 w-2 shrink-0 rounded-full ${dotCls}`}
              title={getConnectionStatusMeta(node.connectionStatus).text}
            />
            <span className="truncate text-sm font-medium text-foreground">
              {node.name}
            </span>
          </div>
          <div
            className="flex shrink-0 items-center gap-1"
            role="presentation"
            onClick={(e) => e.stopPropagation()}
          >
            {sortable && listeners && (
              <span
                className="cursor-grab touch-none p-0.5 text-default-300 transition-opacity hover:text-default-500 active:cursor-grabbing sm:opacity-0 sm:group-hover:opacity-100"
                title={t("拖动排序")}
                {...listeners}
              >
                <GripVertical className="h-3.5 w-3.5" />
              </span>
            )}
          </div>
        </div>
        <div className="truncate font-mono text-xs text-default-400">
          {address}
          {` · ${node.version || t("未连接过")}`}
          {online && info?.uptime ? ` · ${formatUptime(info.uptime)}` : ""}
        </div>
      </div>

      {/* Resource bars */}
      <div className="space-y-2.5">
        <div className="grid grid-cols-3 gap-2 text-xs tabular-nums">
          {metrics.map((m) => {
            const pct =
              m.value !== undefined
                ? Math.max(0, Math.min(100, Math.round(m.value)))
                : undefined;

            return (
              <div key={m.label} className="space-y-1">
                <div className="flex items-center justify-between text-[11px]">
                  <span className="text-default-400">{m.label}</span>
                  <span
                    className={`font-medium ${
                      pct !== undefined && pct >= 85
                        ? "text-danger"
                        : pct !== undefined && pct >= 65
                          ? "text-warning-600 dark:text-warning"
                          : "text-foreground"
                    }`}
                  >
                    {pct !== undefined ? `${pct}%` : "—"}
                  </span>
                </div>
                <div className="h-1.5 overflow-hidden rounded-full bg-default-100">
                  <div
                    className={`h-full rounded-full transition-all ${
                      pct !== undefined ? barColor(pct) : "bg-transparent"
                    }`}
                    style={{ width: `${pct ?? 0}%` }}
                  />
                </div>
              </div>
            );
          })}
        </div>

        <div className="flex items-center justify-between gap-2 text-[11px] tabular-nums">
          <span className="truncate text-default-400">
            {online ? t("实时速率") : t("离线")}
          </span>
          <span className="shrink-0 text-default-500">
            {info && (up !== undefined || down !== undefined)
              ? `↑ ${up !== undefined ? `${bytesShort(up)}/s` : "—"} ↓ ${down !== undefined ? `${bytesShort(down)}/s` : "—"}`
              : "—"}
          </span>
        </div>
      </div>

      {/* Footer: cross-entity counts + expiry */}
      <div
        className="flex flex-wrap items-center justify-between gap-2 border-t border-divider/70 pt-2 text-xs"
        role="presentation"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex flex-wrap items-center gap-1.5">
          {tunnelCount > 0 && (
            <button
              className="rounded-md bg-default-100 px-1.5 py-0.5 text-[11px] font-medium text-default-700 transition-colors hover:bg-default-200 hover:text-foreground"
              title={t("查看涉及此服务器的隧道")}
              type="button"
              onClick={() => actions.onOpenTunnels(node.name)}
            >
              {t("{count} 隧道", { count: tunnelCount })}
            </button>
          )}
          {node.nftError?.trim() && (
            <Chip
              color="warning"
              size="sm"
              title={node.nftError.trim()}
              variant="flat"
            >
              {t("统计异常")}
            </Chip>
          )}
          {showExpiry && (
            <Chip color={expiryMeta.tone} size="sm" variant="flat">
              {expiryMeta.label}
            </Chip>
          )}
          {tunnelCount === 0 && !showExpiry && !node.nftError?.trim() && (
            <span className="text-[11px] text-default-400">
              {node.expiryTime && node.renewalCycle
                ? expiryMeta.label
                : t("暂无业务")}
            </span>
          )}
        </div>
      </div>
    </div>
  );
});

export const NodeCard = memo(function NodeCard(props: NodeCardProps) {
  if (!props.sortable) {
    return <NodeCardBody {...props} />;
  }

  return (
    <SortableItem id={props.node.id}>
      {(listeners) => <NodeCardBody {...props} listeners={listeners} />}
    </SortableItem>
  );
});

export function NodeTable({
  nodes,
  bizCounts,
  selectMode,
  selectedIds,
  actions,
}: {
  nodes: Node[];
  bizCounts: Map<number, NodeBizCount>;
  selectMode: boolean;
  selectedIds: Set<number>;
  actions: NodeViewCallbacks;
}) {
  const { t } = useI18n();

  return (
    <div className="phone-card phone-card-fill desktop-scrollbar overflow-x-auto rounded-xl border border-divider bg-content1">
      <table className="w-full min-w-[600px] text-left text-xs">
        <thead className="border-b border-divider bg-default-50/70 text-default-500">
          <tr>
            {selectMode && <th className="w-9 px-3 py-2.5" />}
            <th className="px-3 py-2.5 font-medium">{t("服务器")}</th>
            <th className="px-3 py-2.5 font-medium">
              {t("CPU / 内存 / 磁盘")}
            </th>
            <th className="px-3 py-2.5 font-medium">{t("实时速率")}</th>
            <th className="px-3 py-2.5 font-medium">{t("业务")}</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-divider tabular-nums">
          {nodes.map((node) => {
            const online = node.connectionStatus === "online";
            const info = online ? (node.systemInfo ?? null) : null;
            const biz = bizCounts.get(node.id);
            const selected = selectMode && selectedIds.has(node.id);
            const address =
              node.serverIpV4?.trim() ||
              node.serverIpV6?.trim() ||
              node.serverIp.trim();
            const up = info
              ? (info.netOutSpeed ?? info.uploadSpeed)
              : undefined;
            const down = info
              ? (info.netInSpeed ?? info.downloadSpeed)
              : undefined;
            const dotCls = online ? "bg-success" : "bg-danger";
            const expiryMeta = getNodeExpiryMeta(
              node.expiryTime,
              node.renewalCycle,
            );
            const showExpiry = Boolean(
              node.expiryTime &&
                node.expiryTime > 0 &&
                node.renewalCycle &&
                !node.expiryReminderDismissed &&
                expiryMeta.isHighlighted,
            );

            return (
              <tr
                key={node.id}
                className={`cursor-pointer transition-colors ${
                  selected ? "bg-default-100" : "hover:bg-default-50"
                }`}
                onClick={() =>
                  selectMode
                    ? actions.toggleSelect(node.id)
                    : actions.setSheetNodeId(node.id)
                }
              >
                {selectMode && (
                  <td
                    className="px-3 py-2.5"
                    onClick={(e) => e.stopPropagation()}
                  >
                    <Checkbox
                      isSelected={selected}
                      onValueChange={() => actions.toggleSelect(node.id)}
                    />
                  </td>
                )}
                <td className="max-w-[15rem] px-3 py-2.5">
                  <div className="flex items-center gap-2">
                    <span
                      className={`h-2 w-2 shrink-0 rounded-full ${dotCls}`}
                    />
                    <span className="truncate font-medium text-foreground">
                      {node.name}
                    </span>
                    {node.nftError?.trim() && (
                      <Chip
                        color="warning"
                        size="sm"
                        title={node.nftError.trim()}
                        variant="flat"
                      >
                        {t("统计异常")}
                      </Chip>
                    )}
                    {showExpiry && (
                      <Chip color={expiryMeta.tone} size="sm" variant="flat">
                        {expiryMeta.label}
                      </Chip>
                    )}
                  </div>
                  <div className="truncate pl-4 font-mono text-[11px] text-default-400">
                    {address}
                    {` · ${node.version || t("未连接过")}`}
                  </div>
                </td>
                <td className="whitespace-nowrap px-3 py-2.5 text-default-600">
                  {info
                    ? `${info.cpuUsage !== undefined ? `${Math.round(info.cpuUsage)}%` : "—"} · ${info.memoryUsage !== undefined ? `${Math.round(info.memoryUsage)}%` : "—"} · ${info.diskUsage !== undefined ? `${Math.round(info.diskUsage)}%` : "—"}`
                    : "—"}
                </td>
                <td className="whitespace-nowrap px-3 py-2.5 text-default-500">
                  {info && (up !== undefined || down !== undefined)
                    ? `↑${up !== undefined ? formatSpeed(up) : "—"} ↓${down !== undefined ? formatSpeed(down) : "—"}`
                    : "—"}
                </td>
                <td
                  className="whitespace-nowrap px-3 py-2.5"
                  onClick={(e) => e.stopPropagation()}
                >
                  <div className="inline-flex items-center gap-1.5">
                    {(biz?.tunnels ?? 0) > 0 ? (
                      <button
                        className="rounded bg-default-100 px-1.5 py-0.5 text-[11px] text-default-700 hover:bg-default-200"
                        type="button"
                        onClick={() => actions.onOpenTunnels(node.name)}
                      >
                        {t("{count} 隧道", { count: biz?.tunnels ?? 0 })}
                      </button>
                    ) : (
                      <span className="text-default-400">—</span>
                    )}
                  </div>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
