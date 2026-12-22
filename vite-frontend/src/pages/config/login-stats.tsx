import { useEffect, useState } from "react";

import {
  getLoginStats,
  type LoginStatsQuery,
  type LoginStatsReport,
} from "@/api";
import { Button } from "@/shadcn-bridge/heroui/button";
import { ConfigCard } from "@/pages/config/section";

const outcomes = [
  ["", "全部结果"],
  ["success", "成功"],
  ["failure", "失败"],
  ["limited", "限流"],
  ["captcha", "人机验证"],
  ["expired", "挑战失效"],
  ["system", "系统异常"],
] as const;
const field =
  "min-w-0 w-full rounded-lg border border-divider bg-content1 px-2 py-2 text-sm text-foreground";
const format = (at: number) =>
  new Date(at).toLocaleString("zh-CN", { hour12: false });

export function LoginStatsCard() {
  const [query, setQuery] = useState<LoginStatsQuery>({});
  const [report, setReport] = useState<LoginStatsReport>();
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  const [period, setPeriod] = useState("24");

  useEffect(() => {
    let current = true;

    setPending(true);
    setError("");
    setReport(undefined);
    void getLoginStats(query).then(({ code, msg, data }) => {
      if (!current) return;
      if (code === 0 && data) setReport(data);
      else setError(msg || "查询失败");
      setPending(false);
    });

    return () => {
      current = false;
    };
  }, [query]);

  function changePage(page: number) {
    if (report) setQuery({ ...query, from: report.from, to: report.to, page });
  }

  return (
    <ConfigCard fullWidth title="登录 IP 统计">
      <form
        className="flex flex-wrap items-end gap-3"
        onSubmit={(event) => {
          event.preventDefault();
          const form = new FormData(event.currentTarget);
          const custom = period === "custom";
          const to = custom ? Date.parse(String(form.get("to"))) : Date.now();
          const from = custom
            ? Date.parse(String(form.get("from")))
            : to - Number(period) * 3600000;

          setQuery({
            ip: String(form.get("ip")).trim(),
            result: String(form.get("result")),
            from,
            to,
          });
        }}
      >
        <label className="min-w-0 flex-[2_1_11rem] space-y-1 text-xs">
          来源 IP
          <input
            className={field}
            name="ip"
            placeholder="全部 IPv4 / IPv6"
            type="text"
          />
        </label>
        <label className="min-w-0 flex-[1_1_8rem] space-y-1 text-xs">
          时间范围
          <select
            className={field}
            value={period}
            onChange={(e) => setPeriod(e.target.value)}
          >
            <option value="24">最近 24 小时</option>
            <option value="168">最近 7 天</option>
            <option value="720">最近 30 天</option>
            <option value="custom">自定义时间</option>
          </select>
        </label>
        {period === "custom" && (
          <>
            <label className="min-w-0 flex-[1_1_12rem] space-y-1 text-xs">
              开始时间
              <input
                required
                className={field}
                name="from"
                type="datetime-local"
              />
            </label>
            <label className="min-w-0 flex-[1_1_12rem] space-y-1 text-xs">
              结束时间
              <input
                required
                className={field}
                name="to"
                type="datetime-local"
              />
            </label>
          </>
        )}
        <label className="min-w-0 flex-[1_1_8rem] space-y-1 text-xs">
          登录结果
          <select className={field} name="result">
            {outcomes.map(([value, label]) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </select>
        </label>
        <Button color="primary" isLoading={pending} size="sm" type="submit">
          查询
        </Button>
      </form>
      <p className="text-xs leading-5 text-default-500">
        记录保留 30 天。建立会话才计为成功，密码和二次验证错误各计一次失败。
        {report && (
          <>
            {" "}
            当前统计 {format(report.from)} 至 {format(report.to)}。
          </>
        )}
      </p>
      {error && (
        <p className="text-sm text-danger" role="alert">
          {error}
        </p>
      )}
      {report?.rows.length === 0 && (
        <p className="py-4 text-center text-sm text-default-500">
          所选范围内没有登录记录
        </p>
      )}
      {!!report?.rows.length && (
        <div className="divide-y divide-divider rounded-xl border border-divider px-3">
          {report.rows.map((row) => (
            <div
              key={row.ip}
              className="flex flex-wrap items-center justify-between gap-3 py-3 tabular-nums"
            >
              <div className="min-w-0">
                <p className="break-all font-mono text-sm font-medium">
                  {row.ip}
                </p>
                <span className="text-xs text-default-500">
                  最近 {format(row.lastAt)}
                </span>
              </div>
              <dl className="grid w-full grid-cols-3 gap-3 text-center sm:w-auto sm:grid-cols-6">
                {outcomes.map(
                  ([id, label]) =>
                    id && (
                      <div key={id}>
                        <dt className="text-xs text-default-500">{label}</dt>
                        <dd
                          className={
                            id === "failure" && row.failure
                              ? "font-semibold text-danger"
                              : "font-medium"
                          }
                        >
                          {row[id]}
                        </dd>
                      </div>
                    ),
                )}
              </dl>
            </div>
          ))}
        </div>
      )}
      {report && ((query.page ?? 1) > 1 || report.hasMore) && (
        <div className="flex justify-end gap-2">
          <Button
            isDisabled={(query.page ?? 1) <= 1}
            size="sm"
            onPress={() => changePage((query.page ?? 1) - 1)}
          >
            上一页
          </Button>
          <Button
            isDisabled={!report.hasMore}
            size="sm"
            onPress={() => changePage((query.page ?? 1) + 1)}
          >
            下一页
          </Button>
        </div>
      )}
    </ConfigCard>
  );
}
