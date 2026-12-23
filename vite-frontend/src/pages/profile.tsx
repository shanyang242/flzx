import React, { useState, useEffect } from "react";
import { toast } from "react-hot-toast";
import { useNavigate } from "react-router-dom";
import {
  ChevronRight,
  KeyRound,
  MonitorSmartphone,
  ShieldCheck,
  LogOut,
  Settings,
  Users,
  type LucideIcon,
} from "lucide-react";

import LoginDevices from "./login-devices";
import TotpSettings from "./totp-settings";

import Network from "@/api/network";
import { Button } from "@/shadcn-bridge/heroui/button";
import {
  Modal,
  ModalContent,
  ModalHeader,
  ModalBody,
  ModalFooter,
  useDisclosure,
} from "@/shadcn-bridge/heroui/modal";
import { Input } from "@/shadcn-bridge/heroui/input";
import { useI18n } from "@/i18n";
import { isAdmin } from "@/utils/auth";
import { isWebViewFunc } from "@/utils/panel";
import { siteConfig } from "@/config/site";
import { VersionFooter } from "@/components/version-footer";
import { updatePassword } from "@/api";
import { safeLogout } from "@/utils/logout";
import { validateNewPassword } from "@/utils/password";
import { getSessionName } from "@/utils/session";
import { PageHeader } from "@/components/page-kit";
import { useH5Mode } from "@/hooks/useH5Mode";

interface PasswordForm {
  newUsername: string;
  currentPassword: string;
  newPassword: string;
  confirmPassword: string;
}

interface SecurityItem {
  key: string;
  label: string;
  description: string;
  status: string;
  active?: boolean;
  icon: LucideIcon;
  onPress: () => void;
}

interface RowItem {
  key: string;
  label: string;
  description?: string;
  status?: string;
  active?: boolean;
  icon: LucideIcon;
  onPress: () => void;
}

/**
 * A titled group of rows split by hairlines, as on the other pages; on a
 * phone a white rounded group with an icon tile per row (iOS settings).
 */
function RowGroup({
  title,
  items,
  tiles,
}: {
  title?: string;
  items: RowItem[];
  tiles?: boolean;
}) {
  return (
    <section>
      {title && (
        <h2 className="list-group-title border-b border-divider px-1 pb-1.5 text-xs font-medium text-muted-data">
          {title}
        </h2>
      )}
      <div className="phone-card divide-y divide-divider md:rounded-xl md:bg-content1 md:px-4 md:shadow-panel @min-[74rem]:grid @min-[74rem]:grid-cols-3 @min-[74rem]:divide-x @min-[74rem]:divide-y-0 @min-[74rem]:px-0">
        {items.map((item) => (
          <button
            key={item.key}
            className={`list-row flex w-full min-w-0 items-center gap-3 px-1 text-left transition-colors hover:bg-default-50 @min-[74rem]:px-4 ${tiles ? "py-2.5" : "py-3"}`}
            type="button"
            onClick={item.onPress}
          >
            {tiles ? (
              <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-[10px] bg-default-100 dark:bg-default-200">
                <item.icon className="h-[18px] w-[18px]" strokeWidth={1.75} />
              </span>
            ) : (
              <item.icon
                className="h-4 w-4 shrink-0 text-default-500"
                strokeWidth={1.75}
              />
            )}
            <span className="min-w-0 flex-1">
              <span
                className={`block truncate ${tiles ? "text-[15px]" : "text-sm"}`}
              >
                {item.label}
              </span>
              {item.description && (
                <span
                  className={`truncate text-muted-data ${tiles ? "block text-[13px]" : "hidden text-xs sm:block"}`}
                >
                  {item.description}
                </span>
              )}
            </span>
            {item.status && (
              <span
                className={`max-w-[45%] truncate text-xs ${item.active ? "text-default-600" : "text-muted-data"}`}
              >
                {item.status}
              </span>
            )}
            <ChevronRight className="h-4 w-4 shrink-0 text-default-300" />
          </button>
        ))}
      </div>
    </section>
  );
}

export default function ProfilePage() {
  const navigate = useNavigate();
  const isH5 = useH5Mode();
  const { t } = useI18n();
  const { isOpen, onOpen, onOpenChange } = useDisclosure();
  const [username, setUsername] = useState("");
  const [showTotp, setShowTotp] = useState(false);
  const [totp, setTotp] = useState<boolean | null>(null);

  async function refreshFactor() {
    const result = await Network.post<{ enabled: boolean }>("/totp/status");

    if (result.code === 0) setTotp(result.data.enabled);
    else toast.error(result.msg);
  }
  useEffect(() => {
    void refreshFactor();
  }, []);
  const [showDevices, setShowDevices] = useState(false);
  const [passwordLoading, setPasswordLoading] = useState(false);
  const [passwordForm, setPasswordForm] = useState<PasswordForm>({
    newUsername: "",
    currentPassword: "",
    newPassword: "",
    confirmPassword: "",
  });

  const admin = isAdmin();

  useEffect(() => {
    // 获取用户信息
    setUsername(getSessionName() || (admin ? "Admin" : "User"));
  }, [admin]);

  const go = (path: string) => () => navigate(path);

  // On phones the sidebar is gone; these are its admin pages.
  const shortcuts: RowItem[] = [
    {
      key: "/user",
      label: t("用户管理"),
      description: t("分配中转隧道"),
      icon: Users,
      onPress: go("/user"),
    },
    {
      key: "/config",
      label: t("网站配置"),
      description: t("站点、外观与安全"),
      icon: Settings,
      onPress: go("/config"),
    },
  ];

  // 退出登录
  const handleLogout = () => {
    safeLogout();
  };

  // 密码表单验证
  const validatePasswordForm = (): boolean => {
    if (!passwordForm.newUsername.trim()) {
      toast.error(t("请输入新用户名"));

      return false;
    }
    if (passwordForm.newUsername.length < 3) {
      toast.error(t("用户名长度至少3位"));

      return false;
    }
    if (Array.from(passwordForm.newUsername.trim()).length > 100) {
      toast.error(t("用户名长度不能超过100位"));

      return false;
    }
    if (!passwordForm.currentPassword) {
      toast.error(t("请输入当前密码"));

      return false;
    }
    if (!passwordForm.newPassword.trim()) {
      toast.error(t("请输入新密码"));

      return false;
    }
    const pwdError = validateNewPassword(passwordForm.newPassword, "新密码");

    if (pwdError) {
      toast.error(t(pwdError));

      return false;
    }
    if (passwordForm.newPassword !== passwordForm.confirmPassword) {
      toast.error(t("两次输入密码不一致"));

      return false;
    }

    return true;
  };

  // 提交密码修改
  const handlePasswordSubmit = async () => {
    if (!validatePasswordForm()) return;

    setPasswordLoading(true);
    try {
      const response = await updatePassword(passwordForm);

      if (response.code === 0) {
        toast.success(t("密码修改成功，请重新登录"));
        onOpenChange();
        handleLogout();
      } else {
        toast.error(response.msg || t("密码修改失败"));
      }
    } catch {
      toast.error(t("修改密码时发生错误"));
    } finally {
      setPasswordLoading(false);
    }
  };

  // 重置密码表单
  const resetPasswordForm = () => {
    setPasswordForm({
      newUsername: "",
      currentPassword: "",
      newPassword: "",
      confirmPassword: "",
    });
  };

  const securityItems: SecurityItem[] = [
    {
      key: "totp",
      label: t("动态验证码 (TOTP)"),
      description: t("使用手机验证器保护登录"),
      status: totp === null ? "刷新" : totp ? "已启用" : "未启用",
      active: !!totp,
      icon: ShieldCheck,
      onPress: () => (totp === null ? void refreshFactor() : setShowTotp(true)),
    },
    {
      key: "devices",
      label: t("登录设备"),
      description: t("查看最近活动，退出其他设备"),
      status: "",
      icon: MonitorSmartphone,
      onPress: () => setShowDevices(true),
    },
    {
      key: "password",
      label: t("用户名与密码"),
      description: t("修改后需要重新登录"),
      status: username,
      icon: KeyRound,
      onPress: onOpen,
    },
  ];

  const account = isH5 ? (
    // The phone: the account as a card with an initial, as in iOS settings.
    <div className="list-row flex items-center gap-3 py-3.5">
      <span className="flex h-12 w-12 shrink-0 items-center justify-center rounded-full bg-foreground text-lg font-semibold text-background">
        {(username || "?").slice(0, 1).toUpperCase()}
      </span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-[17px] font-semibold">
          {username}
        </span>
        <span className="block text-[13px] text-default-500">
          {admin ? t("管理员") : t("普通用户")}
        </span>
      </span>
    </div>
  ) : (
    <div className="flex items-baseline justify-between gap-3 border-b border-divider px-1 pb-3">
      <span className="truncate text-sm">{username}</span>
      <span className="shrink-0 text-xs text-muted-data">
        {admin ? t("管理员") : t("普通用户")}
      </span>
    </div>
  );
  const logoutRow = (
    <button
      className={`list-row flex w-full items-center gap-3 border-b border-divider px-1 py-3 text-left text-sm text-danger transition-colors hover:bg-default-50 ${isH5 ? "justify-center text-[15px]" : ""}`}
      type="button"
      onClick={handleLogout}
    >
      {!isH5 && <LogOut className="h-4 w-4 shrink-0" strokeWidth={1.75} />}
      {t("退出登录")}
    </button>
  );

  return (
    <div className="flex min-h-full flex-col px-4 py-6 lg:px-10 lg:py-8">
      <div className="@container w-full flex-1">
        <PageHeader
          description={isH5 ? undefined : t("你的账户和登录方式")}
          title={isH5 ? (admin ? t("更多") : t("我的")) : t("账户与登录")}
        />
        <div className={isH5 ? "space-y-6" : "space-y-8"}>
          {account}
          {isH5 && admin && (
            <RowGroup tiles items={shortcuts} title={t("管理")} />
          )}
          <RowGroup
            items={securityItems}
            tiles={isH5}
            title={t("登录与安全")}
          />
          {logoutRow}
        </div>
      </div>

      {/* The desktop sidebar already shows the version. */}
      {isH5 && (
        <VersionFooter
          containerClassName="mt-8 text-center"
          poweredClassName="text-xs text-muted-data"
          updateBadgeClassName="ml-1.5 text-foreground"
          version={
            isWebViewFunc() ? siteConfig.app_version : siteConfig.version
          }
          versionClassName="mt-1 text-xs text-muted-data"
        />
      )}

      {showTotp && (
        <TotpSettings
          enabled={!!totp}
          onChange={setTotp}
          onClose={() => setShowTotp(false)}
        />
      )}
      {showDevices && <LoginDevices onClose={() => setShowDevices(false)} />}

      {/* 修改密码弹窗 */}
      <Modal
        classNames={{
          base: "!w-[calc(100%-32px)] !mx-auto sm:!w-full overflow-hidden",
        }}
        isOpen={isOpen}
        placement="center"
        scrollBehavior="inside"
        size="2xl"
        onOpenChange={() => {
          onOpenChange();
          resetPasswordForm();
        }}
      >
        <ModalContent>
          {(onClose: () => void) => (
            <>
              <ModalHeader className="flex flex-col gap-1">
                {t("修改密码")}
              </ModalHeader>
              <ModalBody>
                <div className="space-y-4">
                  <Input
                    label={t("新用户名")}
                    placeholder={t("请输入新用户名（至少3位）")}
                    value={passwordForm.newUsername}
                    variant="bordered"
                    onChange={(e: React.ChangeEvent<HTMLInputElement>) =>
                      setPasswordForm((prev) => ({
                        ...prev,
                        newUsername: e.target.value,
                      }))
                    }
                  />
                  <Input
                    label={t("当前密码")}
                    placeholder={t("请输入当前密码")}
                    type="password"
                    value={passwordForm.currentPassword}
                    variant="bordered"
                    onChange={(e: React.ChangeEvent<HTMLInputElement>) =>
                      setPasswordForm((prev) => ({
                        ...prev,
                        currentPassword: e.target.value,
                      }))
                    }
                  />
                  <Input
                    label={t("新密码")}
                    placeholder={t(
                      "请输入新密码（至少 6 个字符，最多 72 字节）",
                    )}
                    type="password"
                    value={passwordForm.newPassword}
                    variant="bordered"
                    onChange={(e: React.ChangeEvent<HTMLInputElement>) =>
                      setPasswordForm((prev) => ({
                        ...prev,
                        newPassword: e.target.value,
                      }))
                    }
                  />
                  <Input
                    label={t("确认密码")}
                    placeholder={t("请再次输入新密码")}
                    type="password"
                    value={passwordForm.confirmPassword}
                    variant="bordered"
                    onChange={(e: React.ChangeEvent<HTMLInputElement>) =>
                      setPasswordForm((prev) => ({
                        ...prev,
                        confirmPassword: e.target.value,
                      }))
                    }
                  />
                </div>
              </ModalBody>
              <ModalFooter>
                <Button color="default" variant="light" onPress={onClose}>
                  {t("取消")}
                </Button>
                <Button
                  color="primary"
                  isLoading={passwordLoading}
                  onPress={handlePasswordSubmit}
                >
                  {t("修改密码")}
                </Button>
              </ModalFooter>
            </>
          )}
        </ModalContent>
      </Modal>
    </div>
  );
}
