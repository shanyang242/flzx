import { useEffect, useState } from "react";
import { Send } from "lucide-react";
import toast from "react-hot-toast";

import {
  getTelegram,
  saveTelegram,
  testTelegram,
  testTelegramReport,
  type TelegramForm,
  type TelegramStatus,
} from "@/api";
import { Button } from "@/shadcn-bridge/heroui/button";
import { Input } from "@/shadcn-bridge/heroui/input";
import { Switch } from "@/shadcn-bridge/heroui/switch";
import { ConfigCard, ConfigCardGrid, Field } from "@/pages/config/section";
import {
  browserZone,
  DailyReportCard,
  reportValidation,
} from "@/pages/config/daily-report";

const hints = [
  ["windowMinutes", "窗口（分钟）", 60],
  ["threshold", "失败次数", 30],
  ["cooldownMinutes", "冷却（分钟）", 1440],
] as const;

const alertOptions = [
  ["nodeOffline", "服务器离线", "连续离线 2 分钟后通知。"],
  ["nodeRecovery", "服务器恢复", "离线满 2 分钟后重新上线时通知。"],
  ["trafficAbnormal", "流量统计异常", "统计异常持续 5 分钟后通知。"],
  ["realmFailure", "Realm 运行异常", "Realm 自动恢复失败时通知。"],
  ["quotaExhausted", "用户流量耗尽", "流量用尽并触发转发暂停时通知。"],
] as const;

function editable(data: TelegramStatus): TelegramForm {
  const {
    revision,
    enabled,
    chatId,
    topicId,
    success,
    failure,
    threshold,
    windowMinutes,
    cooldownMinutes,
    alerts,
    dailyReport,
  } = data;

  return {
    revision,
    enabled,
    chatId,
    topicId,
    success,
    failure,
    threshold,
    windowMinutes,
    cooldownMinutes,
    alerts,
    dailyReport: {
      ...dailyReport,
      timeZone: dailyReport.timeZone || browserZone,
    },
  };
}

export function NotificationSettings({ panelName }: { panelName: string }) {
  const [saved, setSaved] = useState<TelegramStatus>();
  const [form, setForm] = useState<TelegramForm>();
  const [token, setToken] = useState("");
  const [clearToken, setClearToken] = useState(false);
  const [replace, setReplace] = useState(false);
  const [busy, setBusy] = useState<"save" | "test" | "report" | null>(null);
  const [error, setError] = useState("");
  const [reportError, setReportError] = useState("");
  const [reload, setReload] = useState(0);
  const [preview, setPreview] = useState<"success" | "failure">("success");
  const demo = import.meta.env.VITE_DEMO === "true";

  function reset(data: TelegramStatus) {
    setSaved(data);
    setForm(editable(data));
    setToken("");
    setClearToken(false);
    setReplace(false);
    setError("");
    setReportError("");
  }
  useEffect(() => {
    let live = true;

    void getTelegram().then((res) => {
      if (!live) return;
      if (res.code === 0 && res.data) reset(res.data);
      else setError(res.msg || "无法获取通知设置");
    });

    return () => {
      live = false;
    };
  }, [reload]);

  if (!form || !saved)
    return (
      <div className="flex items-center gap-3 text-sm" role="status">
        {error || "正在加载通知设置…"}
        {error && (
          <Button
            size="sm"
            onPress={() => {
              setError("");
              setReload((n) => n + 1);
            }}
          >
            重试
          </Button>
        )}
      </div>
    );

  const savedForm = editable(saved);
  const dirty =
    !!token || clearToken || JSON.stringify(form) !== JSON.stringify(savedForm);
  const needsToken =
    (!saved.configured || clearToken || replace) && !token.trim();
  const missing = [
    needsToken ? "Bot Token" : "",
    !form.chatId.trim() ? "Chat ID" : "",
  ].filter(Boolean);
  const invalid = hints.some(
    ([key, , max]) =>
      !Number.isInteger(form[key]) || form[key] < 1 || form[key] > max,
  );
  const canTest = !dirty && saved.configured && !!saved.chatId && !replace;
  const needsZone =
    !saved.dailyReport.timeZone && saved.configured && !!saved.chatId;
  const canTestReport = canTest && !needsZone;
  let reportHint = "测试会发送真实用量和所选排行，不影响定时推送。";

  if (demo) reportHint = "演示环境不会发送日报。";
  else if (!saved.configured || !saved.chatId)
    reportHint = "请先保存 Bot Token 和 Chat ID，再测试日报。";
  else if (dirty || needsZone)
    reportHint = "保存后可向指定会话发送真实流量日报。";

  const locked = !!busy || demo;
  const change = (patch: Partial<TelegramForm>) => {
    setError("");
    setReportError("");
    setForm({ ...form, ...patch });
  };

  async function save() {
    if (!form || busy) return;
    setBusy("save");
    setError("");
    const res = await saveTelegram({
      ...form,
      chatId: form.chatId.trim(),
      token: token.trim() || undefined,
      clearToken,
    });

    setBusy(null);
    if (res.code === 0 && res.data) {
      reset(res.data);
      toast.success("通知设置已保存");
    } else setError(res.msg || "保存失败");
  }
  async function test(kind: "test" | "report") {
    const report = kind === "report";

    if (!saved || !(report ? canTestReport : canTest) || busy) return;
    setBusy(kind);
    setError("");
    setReportError("");
    const send = report ? testTelegramReport : testTelegram;
    const res = await send(saved.revision);

    if (res.code === 0 && res.data) {
      reset(res.data);
      toast.success(report ? "测试日报已发送" : "测试消息已发送");
    } else {
      const latest = await getTelegram();

      if (latest.code === 0 && latest.data) reset(latest.data);
      const showError = report ? setReportError : setError;

      showError(res.msg || "发送失败");
    }
    setBusy(null);
  }
  function toggle(
    key: "enabled" | "success" | "failure",
    label: string,
    help: string,
  ) {
    return (
      <Field inline help={help} label={label}>
        <Switch
          aria-label={label}
          isDisabled={locked}
          isSelected={form?.[key] ?? false}
          size="sm"
          onValueChange={(v) => change({ [key]: v })}
        />
      </Field>
    );
  }
  const blocked =
    locked ||
    (!dirty && !needsZone) ||
    invalid ||
    !!reportValidation(form.dailyReport) ||
    (form.enabled && missing.length > 0) ||
    (replace && !token.trim());
  const alertsDirty = alertOptions.some(
    ([key]) => form.alerts?.[key] !== saved.alerts?.[key],
  );
  const showReportActions =
    !alertsDirty ||
    JSON.stringify(form.dailyReport) !== JSON.stringify(savedForm.dailyReport);
  const saveChanges = (dirty || needsZone) && (
    <Button
      color="primary"
      isDisabled={blocked}
      isLoading={busy === "save"}
      size="sm"
      onPress={save}
    >
      保存全部修改
    </Button>
  );
  const discardChanges = dirty && (
    <Button
      isDisabled={locked}
      size="sm"
      variant="light"
      onPress={() => reset(saved)}
    >
      放弃修改
    </Button>
  );

  return (
    <>
      {demo && (
        <p className="text-sm text-default-500">
          演示环境仅供预览，请勿输入真实密钥。
        </p>
      )}
      <ConfigCardGrid>
        <ConfigCard title="Telegram 渠道">
          {toggle(
            "enabled",
            "启用渠道",
            "按下方设置发送登录通知、运维通知和流量日报。",
          )}
          <Field help="密钥由主控加密保存，保存后无法查看。" label="Bot Token">
            {saved.configured && !replace ? (
              <div className="flex flex-wrap items-center gap-2">
                <span
                  className={
                    clearToken ? "text-sm text-warning" : "text-sm text-success"
                  }
                >
                  {clearToken ? "保存后清除" : "已配置"}
                </span>
                <Button
                  isDisabled={locked || clearToken}
                  size="sm"
                  variant="flat"
                  onPress={() => setReplace(true)}
                >
                  替换
                </Button>
                <Button
                  color="danger"
                  isDisabled={locked}
                  size="sm"
                  variant="light"
                  onPress={() => {
                    setClearToken(!clearToken);
                    if (!clearToken) change({ enabled: false });
                  }}
                >
                  {clearToken ? "撤销清除" : "清除"}
                </Button>
              </div>
            ) : (
              <div className="flex items-center gap-2">
                <Input
                  aria-label="Bot Token"
                  autoComplete="new-password"
                  isDisabled={locked}
                  maxLength={150}
                  placeholder={replace ? "输入新 Bot Token" : "输入机器人密钥"}
                  size="sm"
                  type="password"
                  value={token}
                  variant="bordered"
                  onChange={(e) => setToken(e.target.value)}
                />
                {replace && (
                  <Button
                    isDisabled={locked}
                    size="sm"
                    variant="light"
                    onPress={() => {
                      setReplace(false);
                      setToken("");
                    }}
                  >
                    取消
                  </Button>
                )}
              </div>
            )}
          </Field>
          <Field
            help="填会话数字 ID，也可使用公开频道的 @名称。"
            label="Chat ID"
          >
            <Input
              aria-label="Chat ID"
              autoComplete="off"
              isDisabled={locked}
              maxLength={35}
              placeholder="目标会话或频道"
              size="sm"
              value={form.chatId}
              variant="bordered"
              onChange={(e) => change({ chatId: e.target.value })}
            />
          </Field>
          <Field label="话题 ID（可选）">
            <Input
              aria-label="话题 ID"
              inputMode="numeric"
              isDisabled={locked}
              maxLength={10}
              placeholder="发送到指定话题时填写"
              size="sm"
              value={String(form.topicId || "")}
              variant="bordered"
              onChange={(e) => {
                const v = e.target.value;

                if (/^\d*$/.test(v)) change({ topicId: Number(v) });
              }}
            />
          </Field>
          <div className="rounded-xl bg-default-100 p-3 text-xs leading-5 text-default-600">
            登录通知含管理员账号、来源
            IP、验证方式和设备摘要。运维通知和日报可能包含服务器名、用户名、隧道名、规则名和用量。请确认会话成员有权查看这些信息。
          </div>
          <div className="space-y-2">
            {missing.length > 0 && (
              <p className="text-xs text-default-500">
                启用前请填写 {missing.join(" 和 ")}。
              </p>
            )}
            <div className="flex flex-wrap items-center gap-2">
              <Button
                color="primary"
                isDisabled={blocked}
                isLoading={busy === "save"}
                size="sm"
                onPress={save}
              >
                保存通知设置
              </Button>
              <Button
                isDisabled={locked || !canTest}
                isLoading={busy === "test"}
                size="sm"
                startContent={<Send size={14} />}
                variant="flat"
                onPress={() => test("test")}
              >
                发送测试消息
              </Button>
              {discardChanges}
            </div>
            <p className="text-xs leading-5 text-default-500">
              “发送测试消息”只发模拟内容，渠道关闭时也可测试。
            </p>
            <p className="text-xs text-default-500" role="status">
              {saved.lastTestAt
                ? `最近测试 ${new Date(saved.lastTestAt).toLocaleString()} · ${saved.lastTestResult}`
                : "尚未测试此渠道"}
            </p>
            {error && (
              <p className="text-sm text-danger" role="alert">
                {error}
              </p>
            )}
          </div>
        </ConfigCard>
        <ConfigCard title="登录通知">
          {toggle(
            "success",
            "登录成功提醒",
            "仅限管理员账号，完成所有验证并建立会话后发送一次。",
          )}
          {toggle(
            "failure",
            "登录失败告警",
            "同一管理员账号和来源 IP 的验证失败达到阈值时发送。",
          )}
          <div className="grid grid-cols-3 gap-2">
            {hints.map(([key, label, max]) => (
              <Field key={key} label={label}>
                <Input
                  aria-label={label}
                  isDisabled={locked}
                  isInvalid={form[key] < 1 || form[key] > max}
                  max={max}
                  min={1}
                  size="sm"
                  type="number"
                  value={String(form[key] || "")}
                  variant="bordered"
                  onChange={(e) => change({ [key]: Number(e.target.value) })}
                />
              </Field>
            ))}
          </div>
          <p
            className={
              invalid
                ? "text-xs text-danger"
                : "text-xs leading-5 text-default-500"
            }
          >
            {invalid
              ? "窗口 1–60 分钟，次数 1–30，冷却 1–1440 分钟。"
              : `${form.windowMinutes} 分钟内失败 ${form.threshold} 次后告警，冷却 ${form.cooldownMinutes} 分钟。限流、人机验证和挑战失效单独统计。`}
          </p>
          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-divider pt-4">
            <span className="text-sm font-medium">登录通知预览</span>
            <div className="flex gap-1">
              {(["success", "failure"] as const).map((key) => (
                <Button
                  key={key}
                  aria-pressed={preview === key}
                  color={preview === key ? "primary" : "default"}
                  size="sm"
                  variant={preview === key ? "flat" : "light"}
                  onPress={() => setPreview(key)}
                >
                  {key === "success" ? "成功" : "失败"}
                </Button>
              ))}
            </div>
          </div>
          <div className="space-y-1 break-words rounded-xl bg-default-100 p-3 text-xs leading-5 text-default-600">
            <p className="font-semibold text-foreground">
              {panelName} · 管理员登录
              {preview === "success"
                ? "成功"
                : `失败 · ${form.windowMinutes} 分钟内 ${form.threshold} 次`}
            </p>
            <p>时间 2026-12-22 09:41:00 CST +08:00</p>
            <p>账号 admin</p>
            <p>来源 192.0.2.8</p>
            <p>验证 {preview === "success" ? "密码 + 动态验证码" : "密码"}</p>
            <p>设备 Chrome / Windows</p>
          </div>
          {!form.enabled && (
            <p className="text-xs text-default-500">
              渠道已关闭，当前不会自动发送。
            </p>
          )}
        </ConfigCard>
        {form.alerts && (
          <ConfigCard fullWidth title="运维通知">
            <div className="grid grid-cols-1 gap-y-4 lg:grid-cols-2 lg:gap-x-14">
              {alertOptions.map(([key, label, help]) => (
                <Field key={key} inline help={help} label={label}>
                  <Switch
                    aria-label={label}
                    isDisabled={locked}
                    isSelected={form.alerts[key]}
                    size="sm"
                    onValueChange={(v) =>
                      change({ alerts: { ...form.alerts, [key]: v } })
                    }
                  />
                </Field>
              ))}
              <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="text-xs leading-5 text-muted-data">
                  同一异常持续期间只通知一次。
                  {!form.enabled && "当前渠道已关闭。"}
                </p>
                {alertsDirty && (
                  <div className="flex flex-wrap items-center gap-2">
                    {saveChanges}
                    {discardChanges}
                  </div>
                )}
                {alertsDirty && error && (
                  <p className="text-sm text-danger" role="alert">
                    {error}
                  </p>
                )}
              </div>
            </div>
          </ConfigCard>
        )}
        <DailyReportCard
          channelEnabled={form.enabled}
          disabled={locked}
          value={form.dailyReport}
          onChange={(dailyReport) => change({ dailyReport })}
        >
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="min-w-0 flex-1 basis-56 text-xs leading-5 text-muted-data">
              {reportHint}
            </p>
            <div className="flex flex-wrap items-center gap-2">
              {showReportActions && saveChanges}
              <Button
                isDisabled={locked || !canTestReport}
                isLoading={busy === "report"}
                size="sm"
                startContent={<Send size={14} />}
                variant="flat"
                onPress={() => test("report")}
              >
                发送测试日报
              </Button>
              {showReportActions && discardChanges}
            </div>
          </div>
          {(reportError || (showReportActions && dirty && error)) && (
            <p className="text-sm text-danger" role="alert">
              {reportError || error}
            </p>
          )}
        </DailyReportCard>
      </ConfigCardGrid>
    </>
  );
}
