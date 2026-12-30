import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { DEFAULT_SCRIPT_ID, Turnstile } from "@marsidev/react-turnstile";

import { checkCaptcha, getPublicConfigByName } from "@/api";
import { useMobileBreakpoint } from "@/hooks/useMobileBreakpoint";
import { cn } from "@/lib/utils";
import { Button } from "@/shadcn-bridge/heroui/button";
import { Spinner } from "@/shadcn-bridge/heroui/spinner";
import { useThemeContext } from "@/themes/context";

export type LoginVerification =
  | { status: "checking" | "pending" }
  | { status: "disabled"; token: "" }
  | { status: "verified"; token: string };

interface LoginCaptchaProps {
  reserveSpace: boolean;
  onChange: (verification: LoginVerification) => void;
  onRetry: () => void;
}

export function LoginCaptcha({
  reserveSpace,
  onChange,
  onRetry,
}: LoginCaptchaProps) {
  const { effectiveMode } = useThemeContext();
  const compact = useMobileBreakpoint(360);
  const [siteKey, setSiteKey] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    let active = true;
    // Avoid flashing a placeholder when the panel has verification disabled.
    const pending = window.setTimeout(
      () => onChange({ status: "pending" }),
      400,
    );

    async function load() {
      const check = await checkCaptcha();

      if (!active) return;
      window.clearTimeout(pending);
      if (check.code !== 0 || (check.data !== 0 && check.data !== 1)) {
        setError(
          check.msg === "请先设置面板地址" ? check.msg : "无法获取验证设置",
        );

        return;
      }
      if (check.data === 0) {
        onChange({ status: "disabled", token: "" });

        return;
      }
      onChange({ status: "pending" });
      const config = await getPublicConfigByName("cloudflare_site_key");

      if (!active) return;
      const key = config.data?.value?.trim();

      if (config.code !== 0 || !key) setError("无法加载验证组件");
      else setSiteKey(key);
    }
    void load().catch(() => {
      window.clearTimeout(pending);
      if (active) setError("无法获取验证设置");
    });

    return () => {
      active = false;
      window.clearTimeout(pending);
    };
  }, [onChange]);

  const retry = () => {
    // The SDK loader skips an existing script tag, even after a network error.
    if (!window.turnstile) document.getElementById(DEFAULT_SCRIPT_ID)?.remove();
    onRetry();
  };

  if (error) {
    return (
      <div className="flex min-h-[65px] items-center justify-between gap-2 rounded-lg bg-default-50 px-3">
        <span
          className="text-sm text-danger-700 dark:text-danger-400"
          role="alert"
        >
          {error}
        </span>
        <Button
          className="h-10 shrink-0 text-sm"
          size="sm"
          variant="bordered"
          onPress={retry}
        >
          重试
        </Button>
      </div>
    );
  }
  if (!reserveSpace) return null;

  return (
    <div
      className={cn(
        "relative flex items-center justify-center",
        compact ? "min-h-[140px]" : "min-h-[65px]",
      )}
    >
      {siteKey ? (
        <LoginWidget
          key={`${effectiveMode}-${compact}`}
          compact={compact}
          siteKey={siteKey}
          theme={effectiveMode}
          onChange={onChange}
          onError={setError}
        />
      ) : (
        <Spinner label="正在加载安全验证" role="status" size="sm" />
      )}
    </div>
  );
}

interface LoginWidgetProps {
  compact: boolean;
  siteKey: string;
  theme: "dark" | "light";
  onChange: LoginCaptchaProps["onChange"];
  onError: (message: string) => void;
}

function LoginWidget({
  compact,
  siteKey,
  theme,
  onChange,
  onError,
}: LoginWidgetProps) {
  const active = useRef(false);
  const [waiting, setWaiting] = useState(true);

  // Ignore late SDK callbacks from a previous attempt, size or theme.
  useLayoutEffect(() => {
    active.current = true;

    return () => {
      active.current = false;
      onChange({ status: "pending" });
    };
  }, [onChange]);

  const fail = (message: string) => {
    if (active.current) onError(message);
  };

  useEffect(() => {
    if (!waiting) return;
    const script = document.getElementById(DEFAULT_SCRIPT_ID);
    const failed = () => onError("安全验证加载失败");
    const timer = window.setTimeout(() => onError("安全验证加载超时"), 20000);

    script?.addEventListener("error", failed);

    return () => {
      script?.removeEventListener("error", failed);
      window.clearTimeout(timer);
    };
  }, [waiting, onError]);

  return (
    <>
      {waiting && (
        <Spinner
          className="pointer-events-none absolute"
          label="正在加载安全验证"
          role="status"
          size="sm"
        />
      )}
      <Turnstile
        className="relative"
        options={{
          theme,
          size: compact ? "compact" : "flexible",
          retry: "never",
          refreshExpired: "auto",
          refreshTimeout: "manual",
        }}
        siteKey={siteKey}
        onBeforeInteractive={() => setWaiting(false)}
        onError={() => fail("安全验证失败")}
        onExpire={() => {
          if (!active.current) return;
          onChange({ status: "pending" });
          setWaiting(true);
        }}
        onSuccess={(token) => {
          if (!active.current) return;
          if (!token.trim()) return fail("安全验证失败");
          setWaiting(false);
          onChange({ status: "verified", token: token.trim() });
        }}
        onTimeout={() => fail("安全验证超时")}
        onUnsupported={() => fail("当前浏览器不支持安全验证")}
      />
    </>
  );
}
