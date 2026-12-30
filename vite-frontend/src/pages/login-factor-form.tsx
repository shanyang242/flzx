import { useEffect, useRef, useState } from "react";
import toast from "react-hot-toast";

import { Button } from "@/shadcn-bridge/heroui/button";
import { Input } from "@/shadcn-bridge/heroui/input";

interface LoginFactorFormProps {
  username: string;
  loading: boolean;
  onVerify: (code: string) => void;
  onBack: () => void;
}

export function LoginFactorForm({
  username,
  loading,
  onVerify,
  onBack,
}: LoginFactorFormProps) {
  const form = useRef<HTMLFormElement>(null);
  const [recovery, setRecovery] = useState(false);
  const name = recovery ? "recovery-code" : "otp";

  useEffect(() => {
    if (loading) return;
    const input = form.current?.elements.namedItem(name);

    if (input instanceof HTMLInputElement) {
      input.focus();
      input.select();
    }
  }, [name, loading]);

  const verify = (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (loading) return;
    const data = new FormData(event.currentTarget);
    const code = String(data.get(name) ?? "").trim();

    if (!code || (!recovery && !/^[0-9]{6}$/.test(code))) {
      toast.error(recovery ? "请输入恢复码" : "请输入 6 位动态验证码");

      return;
    }
    onVerify(code);
  };

  // Handle a full pasted recovery code before the six-digit field truncates it.
  const pasteCode = (event: React.ClipboardEvent<HTMLInputElement>) => {
    const value = event.clipboardData.getData("text").replace(/\s/g, "");

    if (/^[0-9]{6}$/.test(value)) {
      event.preventDefault();
      event.currentTarget.value = value;
    } else if (/^[A-Z2-7]{6}(?:-?[A-Z2-7]{6}){3}$/i.test(value)) {
      event.preventDefault();
      const input = form.current?.elements.namedItem("recovery-code");

      if (input instanceof HTMLInputElement) input.value = value;
      setRecovery(true);
    }
  };

  return (
    <form
      ref={form}
      noValidate
      aria-label="两步验证"
      className="flex flex-col gap-4"
      id="two-factor-form"
      method="post"
      onSubmit={verify}
    >
      <input
        readOnly
        autoComplete="username"
        id="two-factor-username"
        name="username"
        type="hidden"
        value={username}
      />
      <div hidden={recovery}>
        <Input
          autoComplete="one-time-code"
          classNames={{
            inputWrapper: "bg-background h-10",
            input:
              "tabular-nums tracking-widest placeholder:tracking-normal placeholder:text-default-500",
          }}
          id="otp"
          inputMode="numeric"
          isDisabled={loading || recovery}
          label="动态验证码"
          maxLength={6}
          name="otp"
          pattern="[0-9]{6}"
          placeholder="请输入验证器中的 6 位数字"
          spellCheck={false}
          type="text"
          variant="bordered"
          onPaste={pasteCode}
        />
      </div>
      <div hidden={!recovery}>
        <Input
          autoCapitalize="none"
          autoComplete="off"
          autoCorrect="off"
          classNames={{
            inputWrapper: "bg-background h-10",
            input: "placeholder:text-default-500",
          }}
          id="recovery-code"
          isDisabled={loading || !recovery}
          label="恢复码"
          maxLength={40}
          name="recovery-code"
          placeholder="请输入未使用过的恢复码"
          spellCheck={false}
          type="text"
          variant="bordered"
        />
      </div>
      <Button
        className="mt-1 h-11 rounded-[10px] font-medium"
        color="primary"
        isLoading={loading}
        type="submit"
      >
        {loading ? "验证中..." : "验证并登录"}
      </Button>
      <div className="flex items-center justify-between gap-1">
        <Button
          className="px-2 text-default-600"
          isDisabled={loading}
          type="button"
          variant="light"
          onPress={onBack}
        >
          返回密码登录
        </Button>
        <Button
          className="px-2"
          isDisabled={loading}
          type="button"
          variant="light"
          onPress={() => {
            form.current?.reset();
            setRecovery(!recovery);
          }}
        >
          {recovery ? "使用动态验证码" : "使用恢复码"}
        </Button>
      </div>
    </form>
  );
}
