import type { ReactNode } from "react";
import type { TelegramDailyReport } from "@/api";

import { Button } from "@/shadcn-bridge/heroui/button";
import { Input } from "@/shadcn-bridge/heroui/input";
import { Switch } from "@/shadcn-bridge/heroui/switch";
import { ConfigCard, Field } from "@/pages/config/section";

export const browserZone =
  Intl.DateTimeFormat().resolvedOptions().timeZone || "Asia/Shanghai";

const { supportedValuesOf } = Intl as typeof Intl & {
  supportedValuesOf?: (key: "timeZone") => string[];
};
const zones = Array.from(
  new Set<string>([
    browserZone,
    "Asia/Shanghai",
    "UTC",
    ...(supportedValuesOf?.("timeZone") ?? []),
  ]),
);

export function reportValidation(report: TelegramDailyReport) {
  if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(report.time))
    return "请选择每日推送时间。";
  try {
    Intl.DateTimeFormat("zh-CN", { timeZone: report.timeZone });
  } catch {
    return "请选择有效时区，如 Asia/Shanghai。";
  }

  return "";
}

const rankings = [
  ["users", "昨日用户用量排行", "仅有管理员时隐藏排行和规则后的用户名。"],
  ["tunnels", "隧道累计用量", "按当前隧道汇总转发规则的原始流量。"],
  ["forwards", "转发规则累计用量", "与转发列表一致，包含已暂停的规则。"],
] as const;

export function DailyReportCard({
  value,
  channelEnabled,
  disabled,
  onChange,
  children,
}: {
  value: TelegramDailyReport;
  channelEnabled: boolean;
  disabled: boolean;
  onChange: (value: TelegramDailyReport) => void;
  children: ReactNode;
}) {
  const invalid = reportValidation(value);
  const update = (patch: Partial<TelegramDailyReport>) =>
    onChange({ ...value, ...patch });
  const hasRankings = rankings.some(([key]) => value[key]);

  return (
    <ConfigCard fullWidth title="每日流量报告">
      <div className="grid grid-cols-1 gap-5 lg:grid-cols-2 lg:gap-14">
        <div className="min-w-0 space-y-4">
          <Field
            inline
            help="全站昨日与今日计费流量、昨日高峰时段。"
            label="启用每日推送"
          >
            <Switch
              aria-label="启用每日推送"
              isDisabled={disabled}
              isSelected={value.enabled}
              size="sm"
              onValueChange={(enabled) => update({ enabled })}
            />
          </Field>
          <div className="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-3 max-[370px]:grid-cols-1">
            <Field label="推送时间">
              <Input
                aria-label="推送时间"
                className="min-w-0 tabular-nums dark:[color-scheme:dark]"
                isDisabled={disabled}
                isInvalid={!value.time}
                size="sm"
                type="time"
                value={value.time}
                variant="bordered"
                onChange={(e) => update({ time: e.target.value })}
              />
            </Field>
            <Field label="时区">
              <Input
                aria-label="日报时区"
                autoComplete="off"
                isDisabled={disabled}
                isInvalid={!!value.time && !!invalid}
                list="telegram-report-zones"
                maxLength={100}
                placeholder="Asia/Shanghai"
                size="sm"
                value={value.timeZone}
                variant="bordered"
                onChange={(e) => update({ timeZone: e.target.value.trim() })}
              />
              <datalist id="telegram-report-zones">
                {zones.map((zone) => (
                  <option key={zone} value={zone} />
                ))}
              </datalist>
            </Field>
          </div>
          <div className="space-y-1 text-xs leading-5 text-muted-data">
            {invalid && (
              <p className="text-danger" role="alert">
                {invalid}
              </p>
            )}
            {value.timeZone === browserZone ? (
              <p>采用浏览器时区。保存后按此时区统计和推送。</p>
            ) : (
              <button
                className="break-all text-foreground underline underline-offset-4 disabled:opacity-50"
                disabled={disabled}
                type="button"
                onClick={() => update({ timeZone: browserZone })}
              >
                使用浏览器时区（{browserZone}）
              </button>
            )}
            {value.enabled && !channelEnabled && (
              <p className="text-warning-700 dark:text-warning-300">
                还需启用 Telegram 渠道并保存，日报才会自动发送。
              </p>
            )}
          </div>
        </div>
        <div className="min-w-0 space-y-4">
          {rankings.map(([key, label, help]) => (
            <Field key={key} inline help={help} label={label}>
              <Switch
                aria-label={label}
                isDisabled={disabled}
                isSelected={value[key]}
                size="sm"
                onValueChange={(v) => update({ [key]: v })}
              />
            </Field>
          ))}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[13px] font-medium sm:text-sm">
              每项排行显示
            </span>
            <div aria-label="排行展示数量" className="flex gap-1" role="group">
              {[5, 10, 20, 0].map((n) => (
                <Button
                  key={n}
                  aria-pressed={value.limit === n}
                  color={value.limit === n ? "primary" : "default"}
                  isDisabled={disabled || !hasRankings}
                  size="sm"
                  variant={value.limit === n ? "flat" : "light"}
                  onPress={() => update({ limit: n })}
                >
                  {n ? `前 ${n}` : "全部"}
                </Button>
              ))}
            </div>
          </div>
        </div>
      </div>
      <div className="space-y-2 border-t border-divider pt-4">{children}</div>
    </ConfigCard>
  );
}
