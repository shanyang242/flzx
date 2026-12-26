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
  const status = getConnectionStatusMeta(node.connectionStatus).text;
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
      className={`phone-card phone-card-fill group flex h-full min-w-0 cursor-pointer flex-col gap-3 rounded-xl border p-3.5 text-left shadow-panel transition-colors sm:gap-3.5 sm:p-4 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring ${
        selected
          ? "border-foreground bg-default-100"
          : "border-transparent bg-content1 hover:border-default-300"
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
              title={status}
            />
            <span
              className="truncate text-[0.9375rem] font-semibold text-foreground"
              title={node.name}
            >
              {node.name}
            </span>
            <span className="sr-only">{status}</span>
            {node.agentLabel && (
              <Chip className="shrink-0" size="sm" variant="flat">
                {node.agentLabel}
              </Chip>
            )}
          </div>
          <div
            className="flex shrink-0 items-center gap-1"
            role="presentation"
            onClick={(e) => e.stopPropagation()}
          >
            {sortable && listeners && (
              <span
                className="-m-1.5 cursor-grab touch-none p-2 text-default-400 transition-opacity hover:text-default-600 active:cursor-grabbing sm:opacity-0 sm:group-hover:opacity-100"
                title={t("拖动排序")}
                {...listeners}
              >
                <GripVertical className="h-3.5 w-3.5" />
              </span>
            )}
          </div>
        </div>
        <div className="flex items-center justify-between gap-2 text-xs text-muted-data">
          <span className="truncate font-mono" title={address}>
            {address}
            {` · ${node.version || t("未连接过")}`}
          </span>
          {!!info?.uptime && (
            <span className="shrink-0 tabular-nums" title={t("已运行")}>
              <span className="max-[360px]:sr-only">{t("已运行")} </span>
              {formatUptime(info.uptime)}
            </span>
          )}
        </div>
      </div>

      {/* Reserve the same height before the first sample. */}
      {info ? (
        <div className="grid grid-cols-3 gap-3 text-xs tabular-nums">
          {metrics.map((m) => {
            const pct =
              m.value !== undefined
                ? Math.max(0, Math.min(100, Math.round(m.value)))
                : undefined;

            return (
              <div key={m.label} className="space-y-1">
                <div className="flex h-5 items-baseline justify-between gap-1">
                  <span className="text-muted-data">{m.label}</span>
                  <span
                    className={`text-sm font-medium ${
                      pct !== undefined && pct >= 85
                        ? "text-danger-700 dark:text-danger-400"
                        : pct !== undefined && pct >= 65
                          ? "text-warning-700 dark:text-warning"
                          : "text-foreground"
                    }`}
                  >
                    {pct !== undefined ? `${pct}%` : "—"}
                  </span>
                </div>
                {pct !== undefined && (
                  <div className="h-1.5 overflow-hidden rounded-full bg-default-100 dark:bg-default-200">
                    <div
                      className={`h-full rounded-full motion-safe:transition-[width,background-color] ${barColor(pct)}`}
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                )}
              </div>
            );
          })}
        </div>
      ) : (
        <div className="flex h-7 items-center text-xs text-muted-data">
          {online ? t("等待监控数据") : t("服务器离线")}
        </div>
      )}

      <div className="mt-auto flex flex-wrap items-center justify-between gap-2 text-xs">
        <div className="flex min-h-6 flex-wrap items-center gap-1.5">
          {tunnelCount > 0 && (
            <button
              className="rounded-md bg-default-100 px-2 py-1 font-medium text-default-700 transition-colors hover:bg-default-200 hover:text-foreground"
              title={t("查看涉及此服务器的隧道")}
              type="button"
              onClick={(event) => {
                event.stopPropagation();
                actions.onOpenTunnels(node.name);
              }}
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
            <span className="text-muted-data">
              {node.expiryTime &&
              node.renewalCycle &&
              !node.expiryReminderDismissed
                ? expiryMeta.label
                : t("暂无业务")}
            </span>
          )}
        </div>
        {(up !== undefined || down !== undefined) && (
          <div
            className="ml-auto flex gap-2 whitespace-nowrap tabular-nums text-default-700"
            title={t("实时速率")}
          >
            <span>
              <span className="sr-only">{t("上行")}</span>
              <span aria-hidden="true">↑ </span>
              {up !== undefined ? formatSpeed(up) : "—"}
            </span>
            <span>
              <span className="sr-only">{t("下行")}</span>
              <span aria-hidden="true">↓ </span>
              {down !== undefined ? formatSpeed(down) : "—"}
            </span>
          </div>
        )}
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
    <div className="phone-card phone-card-fill desktop-scrollbar overflow-x-auto rounded-xl bg-content1 shadow-panel">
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
                    <button
                      aria-haspopup={selectMode ? undefined : "dialog"}
                      aria-pressed={selectMode ? selected : undefined}
                      className="table-name"
                      type="button"
                    >
                      {node.name}
                    </button>
                    {node.agentLabel && (
                      <Chip className="shrink-0" size="sm" variant="flat">
                        {node.agentLabel}
                      </Chip>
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
                  </div>
                  <div className="truncate pl-4 font-mono text-xs text-muted-data">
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
                        className="rounded bg-default-100 px-1.5 py-0.5 text-xs text-default-700 hover:bg-default-200"
                        type="button"
                        onClick={() => actions.onOpenTunnels(node.name)}
                      >
                        {t("{count} 隧道", { count: biz?.tunnels ?? 0 })}
                      </button>
                    ) : (
                      <span className="text-muted-data">—</span>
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
