import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import toast from "react-hot-toast";
import { Eye, EyeOff } from "lucide-react";

import { LoginCaptcha, type LoginVerification } from "./login-captcha";
import { LoginFactorForm } from "./login-factor-form";

import { Card, CardBody, CardHeader } from "@/shadcn-bridge/heroui/card";
import { Input } from "@/shadcn-bridge/heroui/input";
import { Button } from "@/shadcn-bridge/heroui/button";
import { siteConfig } from "@/config/site";
import { VersionFooter } from "@/components/version-footer";
import { BrandLogo } from "@/components/brand-logo";
import { useI18n } from "@/i18n";
import { finishFactorLogin, login } from "@/api";
import { PANEL_ADDRESS_CHANGED } from "@/api/network";
import { cn } from "@/lib/utils";
import { writeLoginSession } from "@/utils/session";
import { useWebViewMode } from "@/hooks/useWebViewMode";

interface LoginForm {
  username: string;
  password: string;
}

export default function IndexPage() {
  const { t } = useI18n();
  const [username, setUsername] = useState("");
  const [challenge, setChallenge] = useState("");
  const [loading, setLoading] = useState(false);
  const [showPassword, setShowPassword] = useState(false);
  const [errors, setErrors] = useState<Partial<LoginForm>>({});
  const [captcha, setCaptcha] = useState<LoginVerification>({
    status: "checking",
  });
  const [captchaAttempt, setCaptchaAttempt] = useState(0);
  const withCaptcha =
    !challenge &&
    (captcha.status === "pending" || captcha.status === "verified");
  const navigate = useNavigate();
  const isWebView = useWebViewMode();

  // 验证表单
  const validateForm = (form: LoginForm): boolean => {
    const newErrors: Partial<LoginForm> = {};

    if (!form.username.trim()) {
      newErrors.username = t("请输入用户名");
    }

    if (!form.password.trim()) {
      newErrors.password = t("请输入密码");
    }

    setErrors(newErrors);

    return Object.keys(newErrors).length === 0;
  };

  const clearError = (field: keyof LoginForm) => {
    if (errors[field]) {
      setErrors((prev) => ({ ...prev, [field]: undefined }));
    }
  };

  const retryCaptcha = useCallback(() => {
    setCaptcha(({ status }) => ({
      status: status === "disabled" ? "checking" : "pending",
    }));
    setCaptchaAttempt((attempt) => attempt + 1);
  }, []);

  // The WebView can supply its selected panel after the login page mounts.
  useEffect(() => {
    window.addEventListener(PANEL_ADDRESS_CHANGED, retryCaptcha);

    return () =>
      window.removeEventListener(PANEL_ADDRESS_CHANGED, retryCaptcha);
  }, [retryCaptcha]);

  const runLogin = async (submit: () => ReturnType<typeof login>) => {
    if (loading) return;
    setLoading(true);
    try {
      const response = await submit();

      if (response.code === 410) {
        setChallenge("");
      }

      if (response.code !== 0) {
        toast.error(response.msg || t("登录失败"));
        if (!challenge) retryCaptcha();

        return;
      }

      if ("requireTotp" in response.data) {
        setChallenge(response.data.challenge);
        setShowPassword(false);
        setCaptcha({ status: "checking" });

        return;
      }
      // 检查是否需要强制修改密码
      if (response.data.requirePasswordChange) {
        writeLoginSession(response.data);
        toast.success(t("检测到默认密码，即将跳转到修改密码页面"));
        navigate("/change-password");

        return;
      }

      // 保存登录信息
      writeLoginSession(response.data);

      // 登录成功
      toast.success(t("登录成功"));
      navigate("/dashboard");
    } catch {
      if (!challenge) retryCaptcha();
      toast.error(t("网络错误，请稍后重试"));
    } finally {
      setLoading(false);
    }
  };

  const handleLogin = (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (loading || !("token" in captcha)) return;

    // Read the actual fields, including values filled without a React change event.
    const fields = new FormData(event.currentTarget);
    const credentials = {
      username: String(fields.get("username") ?? "").trim(),
      password: String(fields.get("password") ?? ""),
    };

    if (!validateForm(credentials)) return;
    setUsername(credentials.username);
    void runLogin(() => login({ ...credentials, captchaId: captcha.token }));
  };

  return (
    <div className="relative flex flex-col min-h-screen bg-mesh-gradient overflow-hidden">
      <div
        aria-hidden
        className="pointer-events-none absolute inset-0 bg-[radial-gradient(ellipse_at_top,rgba(120,120,120,0.08),transparent_60%)] dark:bg-[radial-gradient(ellipse_at_top,rgba(255,255,255,0.05),transparent_55%)]"
      />
      <section
        className={cn(
          "flex flex-col items-center justify-center flex-1 w-full p-4 relative z-10",
          withCaptcha && "max-[376px]:px-2",
        )}
      >
        <div
          className={cn(
            "ui-fade-in w-full max-w-[392px]",
            !withCaptcha && "px-2 sm:px-0",
          )}
        >
          <Card className="w-full rounded-2xl border border-divider bg-content1/90 p-1 shadow-[0_12px_40px_-12px_rgba(0,0,0,0.1)] backdrop-blur-md dark:bg-default-50/90 dark:shadow-[0_12px_40px_-12px_rgba(0,0,0,0.45)]">
            <CardHeader
              className={cn(
                "pb-1 pt-7 px-6 flex-col items-center",
                withCaptcha && "max-[360px]:pt-4",
              )}
            >
              <BrandLogo className="w-10 h-10 mb-3.5" size={40} />
              <h1 className="text-2xl font-bold tracking-tight text-foreground">
                {siteConfig.name}
              </h1>
              <p className="text-sm text-default-500 mt-1.5 text-center">
                {challenge
                  ? "请在 3 分钟内完成两步验证"
                  : t("登录以管理你的流量转发面板")}
              </p>
            </CardHeader>
            <CardBody
              className={cn(
                "px-6 py-6",
                withCaptcha && "max-[390px]:px-4 max-[360px]:pt-3",
              )}
            >
              {challenge ? (
                <LoginFactorForm
                  loading={loading}
                  username={username}
                  onBack={() => setChallenge("")}
                  onVerify={(code) =>
                    void runLogin(() => finishFactorLogin(challenge, code))
                  }
                />
              ) : (
                <form
                  noValidate
                  aria-label="账号密码登录"
                  className="flex flex-col gap-4"
                  id="login-form"
                  method="post"
                  onSubmit={handleLogin}
                >
                  <Input
                    autoComplete="username"
                    classNames={{
                      inputWrapper:
                        "bg-background border border-input h-10 rounded-lg",
                      input: "text-sm font-medium placeholder:text-default-500",
                    }}
                    defaultValue={username}
                    errorMessage={errors.username}
                    id="username"
                    isDisabled={loading}
                    isInvalid={!!errors.username}
                    label={t("用户名")}
                    name="username"
                    placeholder={t("请输入用户名")}
                    type="text"
                    variant="bordered"
                    onChange={() => clearError("username")}
                  />

                  <Input
                    autoComplete="current-password"
                    classNames={{
                      inputWrapper:
                        "bg-background border border-input h-10 rounded-lg",
                      input: "text-sm font-medium placeholder:text-default-500",
                    }}
                    endContent={
                      <button
                        aria-label={
                          showPassword ? t("隐藏密码") : t("显示密码")
                        }
                        className="grid size-9 place-items-center rounded-lg text-default-400 transition-colors hover:bg-default-100 hover:text-foreground"
                        type="button"
                        onClick={() => setShowPassword((v) => !v)}
                      >
                        {showPassword ? (
                          <EyeOff className="h-4 w-4" />
                        ) : (
                          <Eye className="h-4 w-4" />
                        )}
                      </button>
                    }
                    errorMessage={errors.password}
                    id="current-password"
                    isDisabled={loading}
                    isInvalid={!!errors.password}
                    label={t("密码")}
                    name="password"
                    placeholder={t("请输入密码")}
                    type={showPassword ? "text" : "password"}
                    variant="bordered"
                    onChange={() => clearError("password")}
                  />
                  <LoginCaptcha
                    key={captchaAttempt}
                    reserveSpace={withCaptcha}
                    onChange={setCaptcha}
                    onRetry={retryCaptcha}
                  />
                  <Button
                    className="mt-1 h-11 rounded-[10px] font-medium"
                    color="primary"
                    disabled={loading || !("token" in captcha)}
                    isLoading={loading}
                    type="submit"
                  >
                    {loading ? t("登录中...") : t("登录")}
                  </Button>
                </form>
              )}
            </CardBody>
          </Card>
        </div>

        {/* 版权信息 - 文档流底部，避免矮屏遮挡登录卡片 */}
        <VersionFooter
          containerClassName="relative z-10 w-full text-center py-4 safe-bottom"
          poweredClassName="text-xs text-default-500"
          updateBadgeClassName="ml-1.5 text-foreground"
          version={isWebView ? siteConfig.app_version : siteConfig.version}
          versionClassName="text-xs text-default-500 mt-1"
        />
      </section>
    </div>
  );
}
