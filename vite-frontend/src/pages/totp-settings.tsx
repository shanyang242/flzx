import { useEffect, useState } from "react";
import { QRCodeSVG } from "qrcode.react";
import toast from "react-hot-toast";

import Network from "@/api/network";
import { Button } from "@/shadcn-bridge/heroui/button";
import { Input } from "@/shadcn-bridge/heroui/input";
import {
  Modal,
  ModalContent,
  ModalHeader,
  ModalBody,
  ModalFooter,
} from "@/shadcn-bridge/heroui/modal";

interface Setup {
  challenge: string;
  uri: string;
  expiresIn: number;
}
type Mode = "choose" | "begin" | "disable" | "confirm" | "codes";

export default function TotpSettings({
  enabled,
  onClose,
  onChange,
}: {
  enabled: boolean;
  onClose: () => void;
  onChange: (enabled: boolean) => void;
}) {
  const [mode, setMode] = useState<Mode>(enabled ? "choose" : "begin");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [setup, setSetup] = useState<Setup | null>(null);
  const [codes, setCodes] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const [manual, setManual] = useState(false);

  useEffect(() => {
    if (!setup) return;
    const timer = window.setTimeout(() => {
      setSetup(null);
      setMode("begin");
      setCode("");
      setError("二维码已过期，请重新验证身份。");
    }, setup.expiresIn * 1000);

    return () => window.clearTimeout(timer);
  }, [setup]);
  async function close() {
    if (busy || (mode === "codes" && !saved)) return;
    if (setup) {
      setBusy(true);
      const r = await Network.post("/totp/cancel", {
        challenge: setup.challenge,
      });

      setBusy(false);
      if (r.code !== 0) {
        setError("取消未确认，请重试或等待二维码过期。");

        return;
      }
    }
    onClose();
  }
  async function submit() {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      if (mode === "confirm" && setup) {
        const r = await Network.post<{ recoveryCodes: string[] }>(
          "/totp/confirm",
          { challenge: setup.challenge, code },
        );

        if (r.code !== 0) {
          if (r.code === 410) {
            setSetup(null);
            setMode("begin");
            setCode("");
          }
          setError(r.msg);

          return;
        }
        setSetup(null);
        setCode("");
        setCodes(r.data.recoveryCodes);
        setMode("codes");
        onChange(true);

        return;
      }
      if (mode === "begin") {
        const r = await Network.post<Setup>("/totp/begin", { password, code });

        if (r.code !== 0) {
          setError(r.msg);

          return;
        }
        setPassword("");
        setCode("");
        setSetup(r.data);
        setManual(false);
        setMode("confirm");
      } else if (mode === "disable") {
        const r = await Network.post("/totp/disable", { password, code });

        if (r.code !== 0) {
          setError(r.msg);

          return;
        }
        onChange(false);
        toast.success("已关闭动态验证码");
        onClose();
      }
    } finally {
      setBusy(false);
    }
  }
  const verify = mode === "begin" || mode === "disable";
  const title =
    mode === "codes"
      ? "保存一次性恢复码"
      : mode === "disable"
        ? "关闭动态验证码"
        : mode === "confirm"
          ? "扫码并确认绑定"
          : mode === "choose"
            ? "动态验证码已启用"
            : enabled
              ? "更换验证器"
              : "启用动态验证码";

  return (
    <Modal
      isOpen
      isDismissable={!busy && mode !== "codes"}
      placement="center"
      scrollBehavior="inside"
      size="lg"
      onOpenChange={(v) => {
        if (!v) void close();
      }}
    >
      <ModalContent>
        <ModalHeader>{title}</ModalHeader>
        <ModalBody>
          {mode === "choose" && (
            <p className="text-sm text-default-500">
              登录时需输入密码和动态验证码。更换验证器前请保留旧设备，直到新设备验证通过。
            </p>
          )}
          {verify && (
            <>
              <p className="text-sm text-default-500">
                {mode === "disable"
                  ? "关闭后，原验证器和恢复码将同时失效。"
                  : "请先验证身份。只有扫码并正确输入新验证码后才会完成绑定。"}
                操作成功后，其他设备需要重新登录。
              </p>
              <Input
                autoComplete="current-password"
                label="当前密码"
                type="password"
                value={password}
                variant="bordered"
                onChange={(e) => setPassword(e.target.value)}
              />
              {enabled && (
                <Input
                  autoComplete="one-time-code"
                  label="原动态验证码或恢复码"
                  maxLength={40}
                  value={code}
                  variant="bordered"
                  onChange={(e) => setCode(e.target.value)}
                />
              )}
            </>
          )}
          {mode === "confirm" && setup && (
            <>
              <p className="text-sm text-default-500">
                用手机验证器扫描二维码，在 5 分钟内输入它显示的 6
                位数字。请勿分享二维码或设置密钥。
              </p>
              <div className="mx-auto rounded-lg bg-white p-2">
                <QRCodeSVG
                  level="M"
                  marginSize={4}
                  size={192}
                  title="验证器绑定二维码"
                  value={setup.uri}
                />
              </div>
              <button
                className="text-sm text-primary"
                type="button"
                onClick={() => setManual((v) => !v)}
              >
                {manual ? "隐藏设置密钥" : "无法扫码？手动输入设置密钥"}
              </button>
              {manual && (
                <code className="select-all break-all text-center text-sm">
                  {new URL(setup.uri).searchParams.get("secret")}
                </code>
              )}
              <Input
                autoComplete="one-time-code"
                inputMode="numeric"
                label="新验证器的 6 位动态码"
                maxLength={6}
                value={code}
                variant="bordered"
                onChange={(e) => setCode(e.target.value.replace(/\D/g, ""))}
              />
            </>
          )}
          {mode === "codes" && (
            <>
              <p className="text-sm text-default-600">
                已启用。恢复码只显示一次，每个仅可使用一次。请离线保存，换机时原恢复码已作废。
              </p>
              <div className="grid gap-2 rounded-lg bg-default-100 px-3 py-3 font-mono text-xs select-text">
                {codes.map((c) => (
                  <div key={c}>{c}</div>
                ))}
              </div>
              <label className="flex items-center gap-2 text-sm">
                <input
                  checked={saved}
                  type="checkbox"
                  onChange={(e) => setSaved(e.target.checked)}
                />
                我已安全保存恢复码
              </label>
            </>
          )}
          {error && (
            <p className="text-sm text-danger" role="alert">
              {error}
            </p>
          )}
        </ModalBody>
        <ModalFooter>
          {mode === "choose" ? (
            <>
              <Button
                color="danger"
                variant="light"
                onPress={() => setMode("disable")}
              >
                关闭验证
              </Button>
              <Button color="primary" onPress={() => setMode("begin")}>
                更换验证器
              </Button>
            </>
          ) : mode === "codes" ? (
            <Button color="primary" isDisabled={!saved} onPress={onClose}>
              完成
            </Button>
          ) : (
            <>
              <Button
                isDisabled={busy}
                variant="light"
                onPress={() => void close()}
              >
                取消
              </Button>
              <Button
                color={mode === "disable" ? "danger" : "primary"}
                isDisabled={
                  busy ||
                  (verify
                    ? !password || (enabled && !code.trim())
                    : code.length !== 6)
                }
                isLoading={busy}
                onPress={() => void submit()}
              >
                {mode === "disable"
                  ? "确认关闭"
                  : mode === "begin"
                    ? "生成二维码"
                    : "确认绑定"}
              </Button>
            </>
          )}
        </ModalFooter>
      </ModalContent>
    </Modal>
  );
}
