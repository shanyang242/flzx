import type { NodeSystemInfo } from "@/pages/node/system-info";

import { useI18n } from "@/i18n";
import { formatSpeed } from "@/pages/node/format";
import { formatTrafficShort } from "@/utils/traffic";

const capacity = (used?: number, total?: number) =>
  total
    ? `${formatTrafficShort(used ?? 0)} / ${formatTrafficShort(total)}`
    : "";

/**
 * A node's live resources on its list row: CPU, memory, disk and speed.
 * "row" sits at the end of a wide row, "footer" under the name on narrow screens.
 */
export function NodeLiveStats({
  info,
  variant,
}: {
  info: NodeSystemInfo | null;
  variant: "row" | "footer";
}) {
  const { t } = useI18n();
  const up = info ? (info.netOutSpeed ?? info.uploadSpeed) : undefined;
  const down = info ? (info.netInSpeed ?? info.downloadSpeed) : undefined;
  const rate = (v?: number) => (v === undefined ? "—" : formatSpeed(v));

  // List rows: one quiet line, and nothing for data the node has not sent.
  const usage = info
    ? (
        [
          [
            "CPU",
            info.cpuUsage,
            info.cpuCores ? t("{n} 核", { n: info.cpuCores }) : "",
          ],
          [t("内存"), info.memoryUsage, capacity(info.memUsed, info.memTotal)],
          [t("磁盘"), info.diskUsage, capacity(info.diskUsed, info.diskTotal)],
        ] as const
      ).filter(([, v]) => v !== undefined)
    : [];
  const usageLine = usage.length > 0 && (
    <span className="whitespace-nowrap">
      {usage.map(([label, v, hint], i) => (
        <span key={label} title={hint || undefined}>
          {i > 0 && " · "}
          {label}{" "}
          <span
            className={
              v! >= 85
                ? "text-danger-700 dark:text-danger-400"
                : v! >= 60
                  ? "text-warning-700 dark:text-warning"
                  : "text-default-700"
            }
          >
            {Math.round(v!)}%
          </span>
        </span>
      ))}
    </span>
  );
  const speedLine = info && (up !== undefined || down !== undefined) && (
    <span className="flex flex-wrap gap-x-2">
      <span className="whitespace-nowrap">↑ {rate(up)}</span>
      <span className="whitespace-nowrap">↓ {rate(down)}</span>
    </span>
  );

  if (variant === "footer") {
    if (!usageLine && !speedLine) return null;

    return (
      <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-xs tabular-nums text-muted-data lg:hidden">
        {usageLine}
        {speedLine}
      </div>
    );
  }

  return (
    <div className="hidden items-center gap-6 text-xs tabular-nums text-muted-data lg:flex">
      {usageLine}
      {speedLine}
    </div>
  );
}
