import type { Dispatch, ReactNode, SetStateAction } from "react";
import type { Node, NodeForm } from "@/pages/node/types";

import { Cable, Globe, LockKeyhole } from "lucide-react";

import { Button } from "@/shadcn-bridge/heroui/button";
import { Input, Textarea } from "@/shadcn-bridge/heroui/input";
import {
  Modal,
  ModalContent,
  ModalHeader,
  ModalBody,
  ModalFooter,
} from "@/shadcn-bridge/heroui/modal";
import { Accordion, AccordionItem } from "@/shadcn-bridge/heroui/accordion";
import { Select, SelectItem } from "@/shadcn-bridge/heroui/select";
import { Switch } from "@/shadcn-bridge/heroui/switch";
import {
  cycleFrom,
  cycleParts,
  getNodeRenewalSnapshot,
} from "@/pages/node/renewal";

export interface NodeFormModalProps {
  dialogTitle: string;
  dialogVisible: boolean;
  errors: Record<string, string>;
  form: NodeForm;
  node?: Node;
  handleSubmit: () => Promise<void>;
  setDialogVisible: Dispatch<SetStateAction<boolean>>;
  setForm: Dispatch<SetStateAction<NodeForm>>;
  submitLoading: boolean;
}

const UNITS: Array<["m" | "y", string]> = [
  ["m", "月"],
  ["y", "年"],
];

const protocols = [
  ["blockHttp", "HTTP", Globe, "blockedHttp"],
  ["blockTls", "TLS", LockKeyhole, "blockedTls"],
  ["blockSocks", "SOCKS", Cable, "blockedSocks"],
] as const;

const dateValue = (ms: number) => {
  if (!(ms > 0)) return "";
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");

  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
};

/** A titled part of the form; the first has no rule above it. */
function Section({
  title,
  hint,
  children,
}: {
  title: string;
  hint?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="space-y-3 border-t border-divider pt-5 first:border-t-0 first:pt-0">
      <div className="flex items-baseline justify-between gap-3">
        <h3 className="text-sm font-semibold">{title}</h3>
        {hint && <p className="text-xs text-muted-data">{hint}</p>}
      </div>
      {children}
    </section>
  );
}

/** Create or edit a node. */
export function NodeFormModal({
  dialogTitle,
  dialogVisible,
  errors,
  form,
  node,
  handleSubmit,
  setDialogVisible,
  setForm,
  submitLoading,
}: NodeFormModalProps) {
  const set = <K extends keyof NodeForm>(key: K, value: NodeForm[K]) =>
    setForm((prev) => ({ ...prev, [key]: value }));
  const online = node?.connectionStatus === "online";
  const unsupported = node?.tcpFilter?.supported === false;
  const stats = online ? node?.tcpFilter?.stats : undefined;
  const changed = protocols.some(([key]) => form[key] !== !!node?.[key]);

  const parts = cycleParts(form.renewalCycle);
  const count = parts?.count ?? 0;
  const unit = parts?.unit ?? "y";
  const snapshot = getNodeRenewalSnapshot(form.expiryTime, form.renewalCycle);
  const setCycle = (n: number, u: "m" | "y") =>
    set("renewalCycle", n > 0 ? cycleFrom(n, u) : "");

  return (
    <Modal
      classNames={{
        base: "!w-[calc(100%-32px)] !mx-auto sm:!w-full overflow-hidden",
      }}
      isOpen={dialogVisible}
      placement="center"
      scrollBehavior="inside"
      size="4xl"
      onClose={() => setDialogVisible(false)}
    >
      <ModalContent>
        <ModalHeader>{dialogTitle}</ModalHeader>
        <ModalBody>
          <div className="space-y-5 [&_input]:placeholder:text-muted-data">
            <Section title="基本">
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <Input
                  errorMessage={errors.name}
                  isInvalid={!!errors.name}
                  label="名称"
                  placeholder="例如：香港 HKT"
                  value={form.name}
                  variant="bordered"
                  onChange={(e) => set("name", e.target.value)}
                />
                <Textarea
                  // One line like the fields beside it; grows as typed.
                  className="field-sizing-content min-h-9 resize-none"
                  description="仅管理员可见"
                  label="备注"
                  maxRows={4}
                  minRows={1}
                  placeholder="例如：搬瓦工年付，日本中转"
                  value={form.remark}
                  variant="bordered"
                  onChange={(e) => set("remark", e.target.value)}
                />
              </div>
            </Section>

            <Section title="到期与续费">
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <p className="text-sm">续费周期</p>
                  <div className="grid grid-cols-[5rem_minmax(0,1fr)] gap-2">
                    <Input
                      aria-label="续费周期数"
                      inputMode="numeric"
                      placeholder="—"
                      value={count ? String(count) : ""}
                      variant="bordered"
                      onChange={(e) => {
                        const n =
                          Number(e.target.value.replace(/[^\d]/g, "")) || 0;

                        setCycle(Math.min(n, unit === "y" ? 10 : 120), unit);
                      }}
                    />
                    <Select
                      aria-label="续费周期单位"
                      selectedKeys={[unit]}
                      variant="bordered"
                      onSelectionChange={(keys) => {
                        const u = (Array.from(keys)[0] as "m" | "y") || "y";

                        setCycle(count || 1, u);
                      }}
                    >
                      {UNITS.map(([k, label]) => (
                        <SelectItem key={k} textValue={label}>
                          {label}
                        </SelectItem>
                      ))}
                    </Select>
                  </div>
                  <p className="text-xs text-muted-data">
                    {count
                      ? "到期后按周期自动顺延"
                      : "两项都留空时，不提醒到期"}
                  </p>
                </div>
                <Input
                  description={
                    errors?.expiryTime ||
                    (snapshot.nextDueTime &&
                    snapshot.nextDueTime !== form.expiryTime
                      ? `下次续费 ${dateValue(snapshot.nextDueTime)}`
                      : snapshot.diffDays !== undefined
                        ? snapshot.diffDays > 0
                          ? `${snapshot.diffDays} 天后到期`
                          : "今天到期"
                        : undefined)
                  }
                  errorMessage={errors?.expiryTime}
                  isInvalid={!!errors?.expiryTime}
                  label="到期时间"
                  max="9999-12-31"
                  type="date"
                  value={dateValue(form.expiryTime)}
                  variant="bordered"
                  onChange={(e) => {
                    const [y, m, d] = e.target.value.split("-").map(Number);

                    set(
                      "expiryTime",
                      e.target.value ? new Date(y, m - 1, d).getTime() : 0,
                    );
                  }}
                />
              </div>
            </Section>

            <Section
              hint="至少填一个；是这台服务器自己的地址，不是面板的"
              title="地址"
            >
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <Input
                  errorMessage={errors.serverIpV4}
                  isInvalid={!!errors.serverIpV4}
                  label="IPv4"
                  placeholder="203.0.113.10"
                  value={form.serverIpV4}
                  variant="bordered"
                  onChange={(e) => set("serverIpV4", e.target.value)}
                />
                <Input
                  errorMessage={errors.serverIpV6}
                  isInvalid={!!errors.serverIpV6}
                  label="IPv6"
                  placeholder="2001:db8::10"
                  value={form.serverIpV6}
                  variant="bordered"
                  onChange={(e) => set("serverIpV6", e.target.value)}
                />
              </div>
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <Input
                  description="没有固定 IP 时填，不带协议和端口"
                  errorMessage={errors.serverHost}
                  isInvalid={!!errors.serverHost}
                  label="域名"
                  placeholder="node.example.com"
                  value={form.serverHost}
                  variant="bordered"
                  onChange={(e) => set("serverHost", e.target.value)}
                />
                <Input
                  classNames={{ input: "font-mono" }}
                  description="单个、多个或范围，逗号分隔"
                  errorMessage={errors.port}
                  isInvalid={!!errors.port}
                  label="可用端口"
                  placeholder="80,443,10000-65535"
                  value={form.port}
                  variant="bordered"
                  onChange={(e) => set("port", e.target.value)}
                />
              </div>
            </Section>

            {form.id && (
              <Section hint="适用于此服务器所有 TCP 转发" title="屏蔽协议">
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                  {protocols.map(([key, label, Icon, counter]) => {
                    const disabled = (!online || unsupported) && !form[key];

                    return (
                      <label
                        key={key}
                        className={`flex items-center justify-between gap-3 rounded-xl border px-4 py-3 transition-colors ${disabled ? "cursor-not-allowed" : "cursor-pointer"} ${form[key] ? "border-primary/40 bg-primary/5" : "border-divider bg-content1"}`}
                        htmlFor={`node-${key}`}
                      >
                        <span className="space-y-1">
                          <span className="flex items-center gap-2 text-sm font-medium">
                            <Icon
                              aria-hidden
                              className="size-4 text-muted-data"
                            />
                            {label}
                          </span>
                          <span className="block text-xs text-muted-data">
                            {form[key] ? "屏蔽" : "放行"}
                            {stats && !changed && form[key]
                              ? ` · 已拦截 ${stats[counter].toLocaleString()} 次`
                              : ""}
                          </span>
                        </span>
                        <Switch
                          aria-label={`屏蔽 ${label}`}
                          id={`node-${key}`}
                          isDisabled={disabled || submitLoading}
                          isSelected={form[key]}
                          onValueChange={(value) => set(key, value)}
                        />
                      </label>
                    );
                  })}
                </div>
                <div className="space-y-1 text-xs leading-5 text-muted-data">
                  <p>
                    {!online
                      ? "服务器离线，可全部关闭屏蔽，上线后再同步。"
                      : unsupported
                        ? "请先升级这台服务器的 Agent，再开启屏蔽。"
                        : "开启后按连接开头的特征拦截，UDP 不受影响。"}
                    {form.blockTls && " 屏蔽 TLS 也会拦截 HTTPS。"}
                  </p>
                  {protocols.some(([key]) => form[key]) && (
                    <p>
                      本机所有 TCP 转发合计默认最多同时处理 227
                      条连接，超出时会拒绝新连接。
                    </p>
                  )}
                  {changed && (
                    <p className="text-warning-700 dark:text-warning">
                      保存后会重新加载此服务器的转发，现有连接可能中断。
                    </p>
                  )}
                  {stats && !changed && (
                    <p>
                      本次启动以来的统计 · {stats.listeners} 个入口 · 当前连接{" "}
                      {stats.active} · 超限拒绝{" "}
                      {(stats.bufferLimited + stats.overLimit).toLocaleString()}{" "}
                      次
                    </p>
                  )}
                </div>
              </Section>
            )}

            <Accordion className="px-0" variant="light">
              <AccordionItem
                key="advanced"
                aria-label="高级"
                className="border-b-0 [&_[data-slot=accordion-trigger]]:no-underline [&_[data-slot=accordion-trigger]]:hover:no-underline"
                title={
                  <span className="text-sm font-semibold">
                    高级
                    <span className="ml-2 text-xs font-normal text-muted-data">
                      出口网卡、额外 IP、监听地址
                    </span>
                  </span>
                }
              >
                <div className="space-y-4 pb-2">
                  <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                    <Input
                      description="多 IP 服务器指定用哪个出去，不懂留空"
                      errorMessage={errors.interfaceName}
                      isInvalid={!!errors.interfaceName}
                      label="出口网卡名或 IP"
                      value={form.interfaceName}
                      variant="bordered"
                      onChange={(e) => set("interfaceName", e.target.value)}
                    />
                    <Input
                      description="多 IP 服务器的其他 IP，逗号分隔"
                      label="额外 IP"
                      placeholder="192.0.2.11, 192.0.2.12"
                      value={form.extraIPs}
                      variant="bordered"
                      onChange={(e) => set("extraIPs", e.target.value)}
                    />
                    <Input
                      errorMessage={errors.tcpListenAddr}
                      isInvalid={!!errors.tcpListenAddr}
                      label="TCP 监听地址"
                      value={form.tcpListenAddr}
                      variant="bordered"
                      onChange={(e) => set("tcpListenAddr", e.target.value)}
                    />
                    <Input
                      errorMessage={errors.udpListenAddr}
                      isInvalid={!!errors.udpListenAddr}
                      label="UDP 监听地址"
                      value={form.udpListenAddr}
                      variant="bordered"
                      onChange={(e) => set("udpListenAddr", e.target.value)}
                    />
                  </div>
                </div>
              </AccordionItem>
            </Accordion>
          </div>
        </ModalBody>
        <ModalFooter>
          <Button variant="light" onPress={() => setDialogVisible(false)}>
            取消
          </Button>
          <Button
            color="primary"
            isLoading={submitLoading}
            onPress={handleSubmit}
          >
            {submitLoading ? "提交中..." : form.id ? "保存" : "创建"}
          </Button>
        </ModalFooter>
      </ModalContent>
    </Modal>
  );
}
