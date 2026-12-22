import type { ReactNode } from "react";
import type { Forward } from "@/pages/forward/types";

import { ActionSheet } from "@/components/action-sheet";
import { formatDate } from "@/components/page-kit";
import { formatInAddress, hasMultipleAddresses } from "@/pages/forward/address";
import {
  getForwardFlowText,
  getStatusDisplay,
  getStrategyDisplay,
  hasForwardFlow,
} from "@/pages/forward/forward-views";
import { UNCATEGORIZED_FORWARD_TUNNEL_NAME } from "@/pages/forward/grouping";

export interface ForwardActionSheetProps {
  forward: Forward | null;
  onClose: () => void;
  onEdit: (forward: Forward) => void;
  onToggleService: (forward: Forward) => Promise<void>;
  onDiagnose: (forward: Forward) => Promise<void>;
  onShowAddressModal: (
    addressString: string,
    port: number | null,
    title: string,
  ) => void;
  onCopyToClipboard: (text: string, label?: string) => Promise<void>;
  onResetFlow: (forward: Forward) => void;
  onDelete: (forward: Forward) => void;
}

/** Detail drawer and per-rule action sheet for a single forward rule. */
export function ForwardActionSheet({
  forward,
  onClose,
  onEdit,
  onToggleService,
  onDiagnose,
  onShowAddressModal,
  onCopyToClipboard,
  onResetFlow,
  onDelete,
}: ForwardActionSheetProps) {
  const rows: Array<[string, ReactNode]> = forward
    ? ([
        [
          "入口",
          forward.inIp
            .split(",")
            .map((ip) => ip.trim())
            .filter(Boolean)
            .map((ip) => formatInAddress(ip, forward.inPort))
            .join("\n") || "-",
        ],
        [
          "目标",
          forward.remoteAddr
            .split(",")
            .map((addr) => addr.trim())
            .filter(Boolean)
            .join("\n") || "-",
        ],
        ["隧道", forward.tunnelName || UNCATEGORIZED_FORWARD_TUNNEL_NAME],
        hasMultipleAddresses(forward.remoteAddr)
          ? ["策略", getStrategyDisplay(forward.strategy).text]
          : null,
        forward.rawInFlow != null
          ? [
              "原始流量",
              getForwardFlowText(forward.rawInFlow, forward.rawOutFlow),
            ]
          : null,
        ["计费流量", getForwardFlowText(forward.inFlow, forward.outFlow)],
        formatDate(forward.createdTime, true)
          ? ["创建时间", formatDate(forward.createdTime, true)]
          : null,
      ].filter(Boolean) as Array<[string, ReactNode]>)
    : [];

  return (
    <ActionSheet
      actions={
        !forward
          ? []
          : [
              {
                key: "edit",
                label: "编辑",
                color: "primary" as const,
                onPress: () => onEdit(forward),
              },
              {
                key: "toggle",
                label: forward.serviceRunning ? "暂停" : "启用",
                disabled: forward.status !== 1 && forward.status !== 0,
                onPress: () => onToggleService(forward),
              },
              {
                key: "diagnose",
                label: "诊断",
                onPress: () => onDiagnose(forward),
              },
              {
                key: "copy-in",
                label: "复制入口",
                disabled: !formatInAddress(forward.inIp, forward.inPort),
                onPress: () =>
                  onShowAddressModal(forward.inIp, forward.inPort, "入口端口"),
              },
              {
                key: "copy-target",
                label: "复制目标",
                disabled: !forward.remoteAddr,
                onPress: () =>
                  onShowAddressModal(forward.remoteAddr, null, "目标地址"),
              },
              {
                key: "copy-name",
                label: "复制名称",
                onPress: () => onCopyToClipboard(forward.name, "规则名"),
              },
              {
                key: "reset-flow",
                label: "流量清零",
                disabled: !hasForwardFlow(forward),
                onPress: () => onResetFlow(forward),
              },
              {
                key: "delete",
                label: "删除",
                color: "danger" as const,
                onPress: () => onDelete(forward),
              },
            ]
      }
      isOpen={Boolean(forward)}
      subtitle={forward && getStatusDisplay(forward.status).text}
      title={forward?.name ?? ""}
      onClose={onClose}
    >
      {forward && (
        <div className="space-y-2 text-sm">
          {rows.map(([k, v]) => (
            <div key={k} className="flex justify-between gap-3">
              <span className="shrink-0 text-muted-data">{k}</span>
              <span className="min-w-0 whitespace-pre-line text-right text-[0.8125rem] leading-5 tabular-nums [overflow-wrap:anywhere]">
                {v}
              </span>
            </div>
          ))}
        </div>
      )}
    </ActionSheet>
  );
}
