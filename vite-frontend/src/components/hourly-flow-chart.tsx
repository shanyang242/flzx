import type { StatisticsFlowApiItem } from "@/api/types";

import { useMemo, useState } from "react";

import { useI18n } from "@/i18n";
import { formatTraffic, formatTrafficAxis } from "@/utils/traffic";

interface HourlyBucket {
  key: string;
  label: string;
  flow: number;
}

function formatHourLabel(date: Date): string {
  return `${String(date.getHours()).padStart(2, "0")}:00`;
}

function normalizeHourlyBuckets(
  flows: StatisticsFlowApiItem[],
): HourlyBucket[] {
  if (flows.length === 24) {
    return flows.map((item, idx) => {
      const label =
        typeof item.timestamp === "number" && item.timestamp > 0
          ? formatHourLabel(new Date(item.timestamp))
          : item.time || "00:00";

      return {
        key: `${idx}-${label}`,
        label,
        flow: Math.max(0, Number(item.flow) || 0),
      };
    });
  }

  const now = new Date();
  const currentHour = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate(),
    now.getHours(),
    0,
    0,
    0,
  );
  const byTime = new Map<string, number>();

  for (const item of flows) {
    const label =
      typeof item.timestamp === "number" && item.timestamp > 0
        ? formatHourLabel(new Date(item.timestamp))
        : item.time;

    if (!label) continue;
    byTime.set(label, (byTime.get(label) ?? 0) + Math.max(0, item.flow || 0));
  }

  const out: HourlyBucket[] = [];

  for (let i = 23; i >= 0; i--) {
    const slot = new Date(currentHour.getTime() - i * 3600_000);
    const label = formatHourLabel(slot);

    out.push({
      key: `${23 - i}-${label}`,
      label,
      flow: byTime.get(label) ?? 0,
    });
  }

  return out;
}

export function HourlyFlowChart({
  flows,
  height = 128,
}: {
  flows: StatisticsFlowApiItem[];
  height?: number;
}) {
  const { t } = useI18n();
  const [activeIndex, setActiveIndex] = useState<number | null>(null);

  const buckets = useMemo(() => normalizeHourlyBuckets(flows), [flows]);

  const { total, peak, maxFlow } = useMemo(() => {
    let sum = 0;
    let best: HourlyBucket | null = null;

    for (const b of buckets) {
      sum += b.flow;
      if (!best || b.flow > best.flow) {
        best = b;
      }
    }

    return {
      total: sum,
      peak: best && best.flow > 0 ? best : null,
      maxFlow: best ? best.flow : 0,
    };
  }, [buckets]);

  const active =
    activeIndex !== null && activeIndex >= 0 && activeIndex < buckets.length
      ? buckets[activeIndex]
      : null;

  const axisTop = maxFlow > 0 ? formatTrafficAxis(maxFlow) : "0";
  const axisMid = maxFlow > 0 ? formatTrafficAxis(maxFlow / 2) : "";

  return (
    <div className="@container">
      <div className="mb-3 flex flex-col flex-wrap items-baseline justify-between gap-x-2 gap-y-1 text-xs text-muted-data @min-[22rem]:flex-row">
        <div className="flex items-baseline gap-2">
          <span>{t("近 24 小时流量")}</span>
          <span className="text-[13px] font-medium tabular-nums text-foreground">
            {formatTraffic(total)}
          </span>
        </div>
        <div className="min-h-4 tabular-nums">
          {active ? (
            <span className="font-medium text-foreground">
              {active.label} · {formatTraffic(active.flow)}
            </span>
          ) : peak ? (
            <span>
              {t("峰值")} {formatTraffic(peak.flow)} ({peak.label})
            </span>
          ) : (
            <span>{t("近 24 小时暂无流量记录")}</span>
          )}
        </div>
      </div>

      <div className="flex items-stretch gap-2">
        <div
          aria-hidden
          className="flex w-9 shrink-0 flex-col justify-between text-right font-mono text-xs leading-none tabular-nums text-muted-data"
          style={{ height }}
        >
          <span>{axisTop}</span>
          <span>{axisMid}</span>
          <span>0</span>
        </div>

        <div className="@container min-w-0 flex-1">
          <div
            className="relative grid grid-cols-24 items-end border-b border-divider/80"
            style={{ height }}
            onMouseLeave={() => setActiveIndex(null)}
          >
            <div
              aria-hidden
              className="pointer-events-none absolute inset-x-0 top-0 border-t border-dashed border-divider/60"
            />
            <div
              aria-hidden
              className="pointer-events-none absolute inset-x-0 top-1/2 border-t border-dashed border-divider/60"
            />

            {buckets.map((bucket, idx) => {
              const pct =
                maxFlow > 0 && bucket.flow > 0
                  ? Math.max(6, Math.round((bucket.flow / maxFlow) * 100))
                  : 0;
              const isSelected = activeIndex === idx;

              return (
                <button
                  key={bucket.key}
                  aria-label={`${bucket.label}: ${formatTraffic(bucket.flow)}`}
                  className="group relative flex h-full min-w-0 items-end px-px focus-visible:z-10 focus-visible:outline-2 focus-visible:outline-ring @min-[18rem]:px-[1.5px]"
                  title={`${bucket.label} · ${formatTraffic(bucket.flow)}`}
                  type="button"
                  onBlur={() => setActiveIndex(null)}
                  onClick={() => setActiveIndex(idx)}
                  onFocus={() => setActiveIndex(idx)}
                  onMouseEnter={() => setActiveIndex(idx)}
                >
                  <span
                    className={`w-full rounded-t-[2px] motion-safe:transition-colors ${
                      pct === 0
                        ? "h-[2px] bg-default-200/70 dark:bg-default-100/60"
                        : isSelected
                          ? "bg-primary"
                          : "bg-foreground/75 group-hover:bg-primary"
                    }`}
                    style={pct > 0 ? { height: `${pct}%` } : undefined}
                  />
                </button>
              );
            })}
          </div>

          <div
            aria-hidden
            className="mt-1.5 grid grid-cols-24 font-mono text-xs tabular-nums text-muted-data"
          >
            <span className="col-start-1 justify-self-start">
              {buckets[0]?.label}
            </span>
            <span className="col-start-7 hidden justify-self-center @min-[16rem]:block">
              {buckets[6]?.label}
            </span>
            <span className="col-start-13 justify-self-center">
              {buckets[12]?.label}
            </span>
            <span className="col-start-19 hidden justify-self-center @min-[16rem]:block">
              {buckets[18]?.label}
            </span>
            <span className="col-start-24 justify-self-end">
              {buckets[23]?.label}
            </span>
          </div>
        </div>
      </div>
    </div>
  );
}
