import type { StatisticsFlowApiItem } from "@/api/types";

import { useMemo, useState } from "react";
import { ArrowDown } from "lucide-react";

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

function useHourlyFlow(flows: StatisticsFlowApiItem[]) {
  return useMemo(() => {
    const buckets = normalizeHourlyBuckets(flows);
    let sum = 0;
    let best: HourlyBucket | null = null;

    for (const b of buckets) {
      sum += b.flow;
      if (!best || b.flow > best.flow) {
        best = b;
      }
    }

    return {
      buckets,
      total: sum,
      peak: best && best.flow > 0 ? best : null,
      maxFlow: best ? best.flow : 0,
    };
  }, [flows]);
}

/** A compact shortcut to the detailed chart below the lists on phones. */
export function HourlyFlowPreview({
  flows,
  onPress,
}: {
  flows: StatisticsFlowApiItem[];
  onPress: () => void;
}) {
  const { t } = useI18n();
  const { buckets, total, maxFlow, peak } = useHourlyFlow(flows);

  return (
    <button
      className="col-span-full flex min-h-12 items-center gap-2 border-t border-divider px-3.5 text-left text-xs text-muted-data transition-colors focus-visible:-outline-offset-2 active:bg-default-100 md:hidden"
      type="button"
      onClick={onPress}
    >
      <span>{t("近 24 小时流量")}</span>
      <span className="whitespace-nowrap text-sm font-semibold tabular-nums text-foreground">
        {formatTraffic(total)}
      </span>
      <span
        aria-hidden
        className="ml-auto flex h-6 min-w-12 max-w-28 flex-1 items-end gap-px"
      >
        {buckets.map((bucket) => (
          <span
            key={bucket.key}
            className={`min-h-px flex-1 rounded-t-sm ${bucket === peak ? "bg-primary" : "bg-foreground/60"}`}
            style={{
              height: maxFlow ? `${(bucket.flow / maxFlow) * 100}%` : 0,
            }}
          />
        ))}
      </span>
      <ArrowDown aria-hidden className="size-3.5 shrink-0 text-foreground" />
    </button>
  );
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
  const [focusIndex, setFocusIndex] = useState<number | null>(null);
  const { buckets, total, peak, maxFlow } = useHourlyFlow(flows);

  const selectedIndex = activeIndex ?? focusIndex;
  const active = selectedIndex === null ? null : buckets[selectedIndex];
  const entryIndex = focusIndex ?? (peak ? buckets.indexOf(peak) : 0);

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
        <div className="grid min-h-4 tabular-nums">
          <span
            className={`col-start-1 row-start-1 ${active ? "invisible" : ""}`}
          >
            {peak ? (
              <>
                <span className="font-medium text-foreground">{t("峰值")}</span>{" "}
                {formatTraffic(peak.flow)} ({peak.label})
              </>
            ) : (
              t("近 24 小时暂无流量记录")
            )}
          </span>
          {active && (
            <span className="col-start-1 row-start-1 font-medium text-foreground">
              {active.label} · {formatTraffic(active.flow)}
            </span>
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
            aria-label={t("近 24 小时流量")}
            className="relative grid grid-cols-24 items-end border-b border-divider"
            role="group"
            style={{ height }}
            onPointerLeave={() => setActiveIndex(null)}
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
              const isSelected = selectedIndex === idx;
              const highlighted = active ? isSelected : bucket === peak;

              return (
                <button
                  key={bucket.key}
                  aria-label={`${bucket.label}: ${formatTraffic(bucket.flow)}`}
                  className="relative flex h-full min-w-0 items-end rounded-t px-px focus-visible:z-10 focus-visible:outline-2 focus-visible:outline-ring @min-[18rem]:px-[1.5px]"
                  tabIndex={idx === entryIndex ? 0 : -1}
                  type="button"
                  onBlur={() => setFocusIndex(null)}
                  onClick={(event) =>
                    event.currentTarget.focus({ preventScroll: true })
                  }
                  onFocus={() => setFocusIndex(idx)}
                  onKeyDown={(event) => {
                    const target = {
                      ArrowLeft: Math.max(0, idx - 1),
                      ArrowRight: Math.min(buckets.length - 1, idx + 1),
                      Home: 0,
                      End: buckets.length - 1,
                    }[event.key];

                    if (target === undefined) return;
                    event.preventDefault();
                    setActiveIndex(null);
                    event.currentTarget.parentElement
                      ?.querySelectorAll("button")
                      [target]?.focus();
                  }}
                  onPointerEnter={(event) => {
                    if (event.pointerType === "mouse") setActiveIndex(idx);
                  }}
                >
                  <span
                    className={`flow-bar w-full rounded-t-[3px] transition-[background-color,opacity] duration-150 ${
                      pct === 0
                        ? isSelected
                          ? "h-0.5 bg-primary"
                          : "h-0.5 bg-default-200/70 dark:bg-default-100/60"
                        : highlighted
                          ? "bg-primary"
                          : active
                            ? "bg-foreground/35"
                            : "bg-foreground/75"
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
