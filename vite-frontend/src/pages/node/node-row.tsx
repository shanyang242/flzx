import { Fragment, memo, type ReactNode } from "react";
import { GripVertical } from "lucide-react";

import { Chip } from "@/shadcn-bridge/heroui/chip";
import { ListRow } from "@/components/page-kit";
import { useI18n } from "@/i18n";
import { getConnectionStatusMeta } from "@/pages/node/display";
import { Node } from "@/pages/node/types";
import { getNodeExpiryMeta, SortableItem } from "@/pages/node/helpers";
import { NodeLiveStats } from "@/pages/node/node-live-stats";
import { formatUptime } from "@/pages/node/format";

export interface NodeRowActions {
  toggleSelect: (id: number) => void;
  setSheetNodeId: (id: number) => void;
}
interface NodeRowProps {
  node: Node;
  selected: boolean;
  selectMode: boolean;
  isDisplayFiltered: boolean;
  wide: boolean;
  actions: NodeRowActions;
}
export const NodeRow = memo(function NodeRow(props: NodeRowProps) {
  return (
    <SortableItem id={props.node.id}>
      {(listeners) => <NodeRowContent {...props} listeners={listeners} />}
    </SortableItem>
  );
});

const NodeRowContent = memo(function NodeRowContent({
  node,
  selected,
  selectMode,
  isDisplayFiltered,
  wide,
  actions,
  listeners,
}: NodeRowProps & { listeners: any }) {
  const { t } = useI18n();
  const { toggleSelect, setSheetNodeId } = actions;

  const online = node.connectionStatus === "online";
  const expiryMeta = getNodeExpiryMeta(node.expiryTime, node.renewalCycle);
  const showExpiry = Boolean(
    node.expiryTime &&
      node.expiryTime > 0 &&
      node.renewalCycle &&
      !node.expiryReminderDismissed &&
      expiryMeta.isHighlighted,
  );

  const address =
    node.serverIpV4?.trim() || node.serverIpV6?.trim() || node.serverIp.trim();
  const meta = [
    address,
    node.version || t("未连接过"),
    online && node.systemInfo
      ? `${t("已运行")} ${formatUptime(node.systemInfo.uptime)}`
      : "",
  ];

  // The machine right after the agent version, before the uptime, so a
  // narrow row truncates the uptime first.
  const host = hostSummary(node);
  const metaParts: ReactNode[] = meta.filter(Boolean);

  if (host) {
    metaParts.splice(
      Math.min(2, metaParts.length),
      0,
      <span key="host" title={host.full}>
        {host.short}
      </span>,
    );
  }

  return (
    <ListRow
      badges={
        showExpiry || Boolean(node.nftError?.trim()) || node.agentLabel ? (
          <div className="flex flex-wrap items-center gap-1">
            {node.agentLabel && (
              <Chip className="shrink-0" size="sm" variant="flat">
                {node.agentLabel}
              </Chip>
            )}
            {node.nftError?.trim() && (
              <Chip
                className="shrink-0"
                color="warning"
                size="sm"
                title={node.nftError.trim()}
                variant="flat"
              >
                {t("统计异常")}
              </Chip>
            )}
            {showExpiry && (
              <Chip
                className="shrink-0"
                color={expiryMeta.tone}
                size="sm"
                variant="flat"
              >
                {expiryMeta.label}
              </Chip>
            )}
          </div>
        ) : undefined
      }
      footer={
        !wide ? (
          <NodeLiveStats
            info={online ? (node.systemInfo ?? null) : null}
            variant="footer"
          />
        ) : undefined
      }
      meta={metaParts.map((part, i) => (
        <Fragment key={i}>
          {i > 0 && " · "}
          {part}
        </Fragment>
      ))}
      right={
        <>
          {wide && (
            <NodeLiveStats
              info={online ? (node.systemInfo ?? null) : null}
              variant="row"
            />
          )}
          {!isDisplayFiltered && (
            <span
              className="cursor-grab touch-none p-1 text-default-300 transition-opacity hover:text-default-500 active:cursor-grabbing sm:opacity-0 sm:group-hover:opacity-100"
              title="拖动排序"
              {...listeners}
            >
              <GripVertical className="h-4 w-4" />
            </span>
          )}
        </>
      }
      selectMode={selectMode}
      selected={selected}
      status={online ? "ok" : "bad"}
      statusTitle={getConnectionStatusMeta(node.connectionStatus).text}
      title={node.name}
      onPress={() => setSheetNodeId(node.id)}
      onSelect={() => toggleSelect(node.id)}
    />
  );
});

/** "Debian 12 · kvm" for the row, every fact for its tooltip. */
function hostSummary(node: Node): { short: string; full: string } | null {
  const os = node.hostOs?.trim() ?? "";
  const virt = node.hostVirtualization?.trim() ?? "";

  if (!os && !virt) return null;
  const shortOs = os
    .replace(/\s*\(.*\)\s*$/, "")
    .replace(/\s*GNU\/Linux/, "")
    .replace(/\s+LTS$/, "");
  const short = [shortOs, virt && virt !== "none" ? virt : ""]
    .filter(Boolean)
    .join(" · ");
  const full = [
    os && `系统：${os}`,
    node.hostKernel && `内核：${node.hostKernel}`,
    node.hostArch && `架构：${node.hostArch}`,
    node.hostCpuName && `CPU：${node.hostCpuName}`,
    virt && `虚拟化：${virt === "none" ? "无（物理机）" : virt}`,
  ]
    .filter(Boolean)
    .join("\n");

  return { short: short || os, full };
}
