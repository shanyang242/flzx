import type { TunnelApiItem, UserTunnelPermissionApiItem } from "@/api/types";

import { useCallback, useEffect, useRef, useState } from "react";
import toast from "react-hot-toast";
import { Plus, RotateCcw, Trash2 } from "lucide-react";

import {
  assignUserTunnel,
  createUser,
  deleteUser,
  getTunnelList,
  getUserList,
  getUserTunnelList,
  removeUserTunnel,
  resetUserFlow,
  updateUser,
  updateUserTunnel,
  type UserApiItem,
} from "@/api";
import { ActionSheet } from "@/components/action-sheet";
import { AnimatedPage } from "@/components/animated-page";
import { PageLoadingState } from "@/components/page-state";
import {
  EmptyHint,
  ListGroup,
  ListRow,
  PageHeader,
  formatDate,
  type RowStatus,
} from "@/components/page-kit";
import { TrafficLimitField } from "@/components/traffic-limit-field";
import { Button } from "@/shadcn-bridge/heroui/button";
import { Chip } from "@/shadcn-bridge/heroui/chip";
import { Input } from "@/shadcn-bridge/heroui/input";
import {
  Modal,
  ModalBody,
  ModalContent,
  ModalFooter,
  ModalHeader,
} from "@/shadcn-bridge/heroui/modal";
import { Select, SelectItem } from "@/shadcn-bridge/heroui/select";
import { Switch } from "@/shadcn-bridge/heroui/switch";
import { useI18n } from "@/i18n";
import { validateNewPassword } from "@/utils/password";
import {
  formatTraffic,
  parseTrafficInput,
  preferredTrafficUnit,
  TRAFFIC_UNIT_MIB,
  type TrafficUnit,
} from "@/utils/traffic";

interface UserFormState {
  id?: number;
  user: string;
  pwd: string;
  enabled: boolean;
  flowInput: string;
  flowUnit: TrafficUnit;
  flowResetTime: string;
  num: string;
  expDate: string;
  tunnelIds: number[];
}

type PermissionDialog = {
  user: UserApiItem;
  requestId: number;
} & (
  | { status: "loading" | "error" }
  | { status: "ready"; rows: UserTunnelPermissionApiItem[] }
);

interface UserTunnelFormState {
  id?: number;
  tunnelId: string;
  enabled: boolean;
  flowInput: string;
  flowUnit: TrafficUnit;
  flowResetTime: string;
  num: string;
  expDate: string;
}

function emptyForm(): UserFormState {
  return {
    user: "",
    pwd: "",
    enabled: true,
    flowInput: "",
    flowUnit: "GB",
    flowResetTime: "0",
    num: "0",
    expDate: "",
    tunnelIds: [],
  };
}

function emptyUserTunnelForm(): UserTunnelFormState {
  return {
    tunnelId: "",
    enabled: true,
    flowInput: "",
    flowUnit: "GB",
    flowResetTime: "0",
    num: "0",
    expDate: "",
  };
}

function msToDateInput(ms: number): string {
  if (!ms || ms <= 0) return "";
  const d = new Date(ms);
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");

  return `${y}-${m}-${day}`;
}

function dateInputToEndOfDayMs(val: string): number {
  const s = val.trim();

  if (!s) return 0;
  const parts = s.split("-").map(Number);

  if (parts.length !== 3 || parts.some((n) => !Number.isFinite(n))) return 0;
  const d = new Date(parts[0], parts[1] - 1, parts[2], 23, 59, 59, 999);

  return d.getTime();
}

function userRowStatus(u: UserApiItem): RowStatus {
  if (u.status === 0) return "off";
  if (u.expired || u.overQuota) return "bad";
  if (u.flowLimitBytes > 0 && u.inFlow + u.outFlow >= u.flowLimitBytes * 0.9) {
    return "warn";
  }

  return "ok";
}

function resolvePermissionLimitBytes(ut: UserTunnelPermissionApiItem): number {
  if (typeof ut.flowLimitBytes === "number" && ut.flowLimitBytes >= 0) {
    return ut.flowLimitBytes;
  }
  if (ut.flowMiB && ut.flowMiB > 0) {
    return ut.flowMiB * 1024 * 1024;
  }
  if (ut.flow && ut.flow > 0) {
    return ut.flow * 1024 * 1024 * 1024;
  }

  return 0;
}

export default function UserPage() {
  const { t } = useI18n();
  const [users, setUsers] = useState<UserApiItem[]>([]);
  const [tunnels, setTunnels] = useState<TunnelApiItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [sheetUser, setSheetUser] = useState<UserApiItem | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  const [form, setForm] = useState<UserFormState>(emptyForm());
  const [deleteTarget, setDeleteTarget] = useState<UserApiItem | null>(null);

  // Per-tunnel permissions modal state
  const permRequest = useRef(0);
  const [permissions, setPermissions] = useState<PermissionDialog | null>(null);
  const permUser = permissions?.user;
  const permReady = permissions?.status === "ready";
  const userTunnels = permReady ? permissions.rows : [];
  const [permFormOpen, setPermFormOpen] = useState(false);
  const [permSaving, setPermSaving] = useState(false);
  const [permForm, setPermForm] = useState<UserTunnelFormState>(
    emptyUserTunnelForm(),
  );
  const [removePermTarget, setRemovePermTarget] =
    useState<UserTunnelPermissionApiItem | null>(null);

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const [uRes, tRes] = await Promise.all([getUserList(), getTunnelList()]);

      if (uRes.code === 0 && Array.isArray(uRes.data)) {
        setUsers(uRes.data);
      }
      if (tRes.code === 0 && Array.isArray(tRes.data)) {
        setTunnels(tRes.data);
      }
    } catch {
      toast.error(t("加载用户列表失败"));
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void loadAll();

    return () => {
      permRequest.current++;
    };
  }, [loadAll]);

  const clearPermissionActions = () => {
    setPermFormOpen(false);
    setPermForm(emptyUserTunnelForm());
    setPermSaving(false);
    setRemovePermTarget(null);
  };

  const closeTunnelPermissions = () => {
    permRequest.current++;
    setPermissions(null);
    clearPermissionActions();
  };

  const loadUserTunnels = async (user: UserApiItem) => {
    const requestId = ++permRequest.current;

    clearPermissionActions();
    setPermissions({ user, requestId, status: "loading" });
    const res = await getUserTunnelList({ userId: user.id }).catch(() => null);

    if (requestId !== permRequest.current) return;
    if (
      res?.code !== 0 ||
      !Array.isArray(res.data) ||
      res.data.some((row) => row?.userId !== user.id)
    ) {
      setPermissions({ user, requestId, status: "error" });

      return;
    }
    setPermissions({ user, requestId, status: "ready", rows: res.data });
  };

  const openCreate = () => {
    setForm(emptyForm());
    setModalOpen(true);
  };

  const openEdit = (u: UserApiItem) => {
    const limitMiB = u.flowMiB > 0 ? u.flowMiB : u.flow > 0 ? u.flow * 1024 : 0;
    const unit: TrafficUnit =
      limitMiB > 0 ? preferredTrafficUnit(limitMiB) : "GB";
    const flowInput =
      limitMiB > 0 ? String(limitMiB / TRAFFIC_UNIT_MIB[unit]) : "";

    setForm({
      id: u.id,
      user: u.user,
      pwd: "",
      enabled: u.status === 1,
      flowInput,
      flowUnit: unit,
      flowResetTime: String(u.flowResetTime || 0),
      num: String(u.num || 0),
      expDate: msToDateInput(u.expTime),
      tunnelIds: u.tunnelIds ?? [],
    });
    setSheetUser(null);
    setModalOpen(true);
  };

  const toggleId = (list: number[], id: number) =>
    list.includes(id) ? list.filter((x) => x !== id) : [...list, id];

  const handleSave = async () => {
    const username = form.user.trim();

    if (!username) {
      toast.error(t("请填写用户名"));

      return;
    }
    if (Array.from(username).length > 100) {
      toast.error(t("用户名长度不能超过100位"));

      return;
    }
    if (!form.id) {
      const pwdError = validateNewPassword(form.pwd, "密码");

      if (pwdError) {
        toast.error(t(pwdError));

        return;
      }
    }
    if (form.id && form.pwd) {
      const pwdError = validateNewPassword(form.pwd, "新密码");

      if (pwdError) {
        toast.error(t(pwdError));

        return;
      }
    }
    const resetDay = Math.max(0, Math.min(28, Number(form.flowResetTime) || 0));
    const num = Math.max(0, Math.floor(Number(form.num) || 0));
    let flowMiB = 0;

    if (form.flowInput.trim() !== "") {
      const parsed = parseTrafficInput(form.flowInput, form.flowUnit);

      if (parsed === null || parsed < 0) {
        toast.error(t("流量上限格式不正确"));

        return;
      }
      flowMiB = Math.round(parsed);
    }

    const payload = {
      id: form.id,
      user: username,
      pwd: form.pwd || undefined,
      status: form.enabled ? 1 : 0,
      expTime: dateInputToEndOfDayMs(form.expDate),
      flow: Math.floor(flowMiB / 1024),
      flowMiB,
      flowResetTime: resetDay,
      num,
      tunnelIds: form.tunnelIds,
    };

    setSaving(true);
    try {
      const res = form.id
        ? await updateUser(payload)
        : await createUser(payload);

      if (res.code !== 0) {
        toast.error(res.msg || t("保存失败"));

        return;
      }
      toast.success(form.id ? t("已保存") : t("用户已创建"));
      setModalOpen(false);
      await loadAll();
    } catch {
      toast.error(t("保存失败"));
    } finally {
      setSaving(false);
    }
  };

  const handleResetFlow = async (u: UserApiItem) => {
    try {
      const res = await resetUserFlow({ id: u.id, type: 1 });

      if (res.code !== 0) {
        toast.error(res.msg || t("重置流量失败"));

        return;
      }
      toast.success(t("已重置中转流量，符合条件的转发已自动恢复"));
      setSheetUser(null);
      await loadAll();
    } catch {
      toast.error(t("重置流量失败"));
    }
  };

  const handleToggleStatus = async (u: UserApiItem) => {
    const nextStatus = u.status === 1 ? 0 : 1;

    try {
      const res = await updateUser({
        id: u.id,
        user: u.user,
        status: nextStatus,
        expTime: u.expTime,
        flow: u.flow,
        flowMiB: u.flowMiB,
        flowResetTime: u.flowResetTime,
        num: u.num,
      });

      if (res.code !== 0) {
        toast.error(res.msg || t("操作失败"));

        return;
      }
      toast.success(nextStatus === 1 ? t("已启用") : t("已停用并暂停其转发"));
      setSheetUser(null);
      await loadAll();
    } catch {
      toast.error(t("操作失败"));
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      const res = await deleteUser(deleteTarget.id);

      if (res.code !== 0) {
        toast.error(res.msg || t("删除失败"));

        return;
      }
      const warnings = res.data?.warnings;

      if (warnings?.length) {
        toast(warnings.join("\n"), { icon: "⚠️", duration: 10000 });
      } else {
        toast.success(t("用户已删除"));
      }
      setDeleteTarget(null);
      setSheetUser(null);
      await loadAll();
    } catch {
      toast.error(t("删除失败"));
    }
  };

  // Per-tunnel permission mutations
  // Closing and reopening the same user must also invalidate old callbacks.
  const isCurrentPermissionRequest = () =>
    permissions?.requestId === permRequest.current;
  const canChangePermission = (id?: number) =>
    isCurrentPermissionRequest() &&
    permReady &&
    !permSaving &&
    (id === undefined ||
      userTunnels.some((row) => row.id === id && row.userId === permUser?.id));

  const openAssignTunnelForm = () => {
    if (!canChangePermission()) return;
    setPermForm(emptyUserTunnelForm());
    setPermFormOpen(true);
  };

  const openEditTunnelForm = (ut: UserTunnelPermissionApiItem) => {
    if (!canChangePermission(ut.id)) return;
    const limitMiB =
      ut.flowMiB && ut.flowMiB > 0
        ? ut.flowMiB
        : ut.flow > 0
          ? ut.flow * 1024
          : 0;
    const unit: TrafficUnit =
      limitMiB > 0 ? preferredTrafficUnit(limitMiB) : "GB";
    const flowInput =
      limitMiB > 0 ? String(limitMiB / TRAFFIC_UNIT_MIB[unit]) : "";

    setPermForm({
      id: ut.id,
      tunnelId: String(ut.tunnelId),
      enabled: ut.status === 1,
      flowInput,
      flowUnit: unit,
      flowResetTime: String(ut.flowResetTime || 0),
      num: String(ut.num || 0),
      expDate: msToDateInput(ut.expTime),
    });
    setPermFormOpen(true);
  };

  const changePermission = async (change: {
    id?: number;
    send: () => Promise<{ code: number; msg: string; data: unknown }>;
    success: string;
    failure: string;
    refreshUsers?: boolean;
  }) => {
    if (!permUser || !canChangePermission(change.id)) return;
    setPermSaving(true);
    const res = await change.send().catch(() => null);

    // A completed write can affect the user list even after its dialog closed.
    if (res?.code === 0 && change.refreshUsers) void loadAll();
    if (!isCurrentPermissionRequest()) return;
    if (res?.code !== 0) {
      setPermSaving(false);
      toast.error(res?.msg || change.failure);

      return;
    }
    const warnings =
      res.data &&
      typeof res.data === "object" &&
      "warnings" in res.data &&
      Array.isArray(res.data.warnings)
        ? res.data.warnings
        : [];

    toast.success(
      warnings.length
        ? t("已保存，另有 {count} 条节点同步提示", { count: warnings.length })
        : change.success,
    );
    void loadUserTunnels(permUser);
  };

  const handleSaveTunnelPerm = () => {
    if (!permUser) return;
    const tunnelId = Number(permForm.tunnelId);

    if (!permForm.id && (!Number.isFinite(tunnelId) || tunnelId <= 0)) {
      toast.error(t("请选择隧道"));

      return;
    }
    const resetDay = Math.max(
      0,
      Math.min(28, Number(permForm.flowResetTime) || 0),
    );
    const num = Math.max(0, Math.floor(Number(permForm.num) || 0));
    let flowMiB = 0;

    if (permForm.flowInput.trim() !== "") {
      const parsed = parseTrafficInput(permForm.flowInput, permForm.flowUnit);

      if (parsed === null || parsed < 0) {
        toast.error(t("流量上限格式不正确"));

        return;
      }
      flowMiB = Math.round(parsed);
    }

    const fields = {
      flow: Math.floor(flowMiB / 1024),
      flowMiB,
      num,
      expTime: dateInputToEndOfDayMs(permForm.expDate),
      flowResetTime: resetDay,
      status: permForm.enabled ? 1 : 0,
    };
    const { id } = permForm;

    return changePermission({
      id,
      send: () =>
        id
          ? updateUserTunnel({ id, ...fields })
          : assignUserTunnel({ userId: permUser.id, tunnelId, ...fields }),
      success: id ? t("隧道权限已更新") : t("隧道权限已分配"),
      failure: t("保存失败"),
      refreshUsers: true,
    });
  };

  const handleResetTunnelFlow = ({ id }: UserTunnelPermissionApiItem) =>
    changePermission({
      id,
      send: () => resetUserFlow({ id, type: 2 }),
      success: t("已重置该隧道流量，符合条件的转发已自动恢复"),
      failure: t("重置流量失败"),
    });

  const handleRemoveTunnelPerm = () => {
    if (!removePermTarget) return;
    const { id } = removePermTarget;

    return changePermission({
      id,
      send: () => removeUserTunnel(id),
      success: t("已移除隧道权限并清理关联转发"),
      failure: t("移除失败"),
      refreshUsers: true,
    });
  };

  const tunnelNameById = new Map(tunnels.map((item) => [item.id, item.name]));
  const permissionTunnelName = (row: UserTunnelPermissionApiItem) =>
    row.tunnelName || tunnelNameById.get(row.tunnelId) || `#${row.tunnelId}`;
  const assignedTunnelIds = new Set(userTunnels.map((ut) => ut.tunnelId));
  const assignableTunnels = tunnels.filter(
    (tun) => !assignedTunnelIds.has(tun.id),
  );

  if (loading && users.length === 0) {
    return (
      <AnimatedPage className="px-4 py-6 lg:px-10 lg:py-8">
        <PageLoadingState message="正在加载..." />
      </AnimatedPage>
    );
  }

  return (
    <AnimatedPage className="px-4 py-6 lg:px-10 lg:py-8">
      <PageHeader
        description={t("为其他用户分配中转隧道与流量额度")}
        primary={{
          key: "create-user",
          label: t("新建用户"),
          icon: <Plus className="w-4 h-4" />,
          onPress: openCreate,
        }}
        title={t("用户")}
      />

      {users.length === 0 ? (
        <EmptyHint
          action={{
            key: "create-user",
            label: t("新建用户"),
            onPress: openCreate,
          }}
          text={t("还没有普通用户，点击右上角新建用户并分配隧道。")}
        />
      ) : (
        <ListGroup count={users.length} title={t("普通用户")}>
          {users.map((u) => {
            const used = u.inFlow + u.outFlow;
            const flowLabel =
              u.flowLimitBytes > 0
                ? `${formatTraffic(used)} / ${formatTraffic(u.flowLimitBytes)}`
                : `${formatTraffic(used)} / ${t("不限")}`;
            const ruleLabel =
              u.num > 0
                ? t("{count} / {max} 条规则", {
                    count: u.forwardCount,
                    max: u.num,
                  })
                : t("{count} 条规则", { count: u.forwardCount });
            const expLabel =
              u.expTime > 0
                ? t("到期 {date}", { date: formatDate(u.expTime) })
                : t("永不过期");

            return (
              <ListRow
                key={u.id}
                inlineFooter
                badges={
                  <div className="flex flex-wrap items-center gap-1">
                    {u.status === 0 && (
                      <Chip color="default" size="sm" variant="flat">
                        {t("已停用")}
                      </Chip>
                    )}
                    {u.expired && (
                      <Chip color="danger" size="sm" variant="flat">
                        {t("已到期")}
                      </Chip>
                    )}
                    {u.overQuota && (
                      <Chip color="warning" size="sm" variant="flat">
                        {t("中转超额")}
                      </Chip>
                    )}
                  </div>
                }
                footer={
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs tabular-nums text-muted-data @min-[50rem]:grid @min-[50rem]:grid-cols-[2fr_1.2fr_1fr_1.3fr] @min-[50rem]:text-[0.8125rem]">
                    <span>{t("中转 {flow}", { flow: flowLabel })}</span>
                    <span>{ruleLabel}</span>
                    <span>
                      {t("{count} 条隧道", { count: u.tunnelIds.length })}
                    </span>
                    <span className="@min-[50rem]:text-right">{expLabel}</span>
                  </div>
                }
                status={userRowStatus(u)}
                title={u.user}
                onPress={() => setSheetUser(u)}
              />
            );
          })}
        </ListGroup>
      )}

      <ActionSheet
        actions={
          sheetUser
            ? [
                {
                  key: "tunnels",
                  label: t("隧道权限"),
                  color: "primary",
                  onPress: () => void loadUserTunnels(sheetUser),
                },
                {
                  key: "edit",
                  label: t("编辑用户"),
                  onPress: () => openEdit(sheetUser),
                },
                {
                  key: "reset",
                  label: t("重置流量"),
                  onPress: () => {
                    void handleResetFlow(sheetUser);
                  },
                },
                {
                  key: "toggle",
                  label: sheetUser.status === 1 ? t("停用账号") : t("启用账号"),
                  color: sheetUser.status === 1 ? "warning" : "primary",
                  onPress: () => {
                    void handleToggleStatus(sheetUser);
                  },
                },
                {
                  key: "delete",
                  label: t("删除用户"),
                  color: "danger",
                  onPress: () => setDeleteTarget(sheetUser),
                },
              ]
            : []
        }
        isOpen={Boolean(sheetUser)}
        title={sheetUser?.user ?? ""}
        onClose={() => setSheetUser(null)}
      >
        {sheetUser && (
          <div className="space-y-2 text-sm text-default-600">
            <div className="flex justify-between">
              <span className="text-default-400">{t("中转用量")}</span>
              <span>
                {formatTraffic(sheetUser.inFlow + sheetUser.outFlow)} /{" "}
                {sheetUser.flowLimitBytes > 0
                  ? formatTraffic(sheetUser.flowLimitBytes)
                  : t("不限")}
              </span>
            </div>
            <div className="flex justify-between">
              <span className="text-default-400">{t("每月重置")}</span>
              <span>
                {sheetUser.flowResetTime > 0
                  ? t("每月 {day} 号", { day: sheetUser.flowResetTime })
                  : t("不重置")}
              </span>
            </div>
            <div className="flex justify-between">
              <span className="text-default-400">{t("转发规则")}</span>
              <span>
                {sheetUser.forwardCount} /{" "}
                {sheetUser.num > 0 ? sheetUser.num : t("不限")}
              </span>
            </div>
            <div className="flex justify-between">
              <span className="text-default-400">{t("中转到期")}</span>
              <span>
                {sheetUser.expTime > 0
                  ? formatDate(sheetUser.expTime)
                  : t("永不过期")}
              </span>
            </div>
            <div>
              <div className="text-default-400 mb-1">{t("授权隧道")}</div>
              {sheetUser.tunnelIds.length === 0 ? (
                <span className="text-xs text-default-400">{t("未分配")}</span>
              ) : (
                <div className="flex flex-wrap gap-1">
                  {sheetUser.tunnelIds.map((id) => (
                    <Chip key={id} size="sm" variant="flat">
                      {tunnelNameById.get(id) ?? `#${id}`}
                    </Chip>
                  ))}
                </div>
              )}
            </div>
          </div>
        )}
      </ActionSheet>

      {/* 用户创建/编辑弹窗 */}
      <Modal
        isOpen={modalOpen}
        scrollBehavior="inside"
        size="lg"
        onOpenChange={setModalOpen}
      >
        <ModalContent>
          <ModalHeader>{form.id ? t("编辑用户") : t("新建用户")}</ModalHeader>
          <ModalBody className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <Input
                isRequired
                label={t("用户名")}
                placeholder={t("输入用户名")}
                value={form.user}
                onChange={(e) => setForm({ ...form, user: e.target.value })}
              />
              <Input
                isRequired={!form.id}
                label={form.id ? t("新密码（留空不改）") : t("密码")}
                placeholder={
                  form.id
                    ? t("留空保持原密码")
                    : t("至少 6 个字符，最多 72 字节")
                }
                type="password"
                value={form.pwd}
                onChange={(e) => setForm({ ...form, pwd: e.target.value })}
              />
            </div>

            <div className="flex items-center justify-between py-1">
              <span className="text-sm font-medium">{t("启用账号")}</span>
              <Switch
                isSelected={form.enabled}
                onValueChange={(v) => setForm({ ...form, enabled: v })}
              />
            </div>

            <div className="border-t border-divider pt-3 space-y-3">
              <div className="text-xs font-medium text-default-500">
                {t("中转配额")}
              </div>
              <TrafficLimitField
                description={t("留空或 0 表示不限制中转流量")}
                label={t("中转流量上限")}
                unit={form.flowUnit}
                value={form.flowInput}
                onChange={(v, u) =>
                  setForm({ ...form, flowInput: v, flowUnit: u })
                }
              />
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                <Input
                  description={t("0 表示不重置，1–28 为每月重置日")}
                  label={t("每月重置日")}
                  max={28}
                  min={0}
                  type="number"
                  value={form.flowResetTime}
                  onChange={(e) =>
                    setForm({ ...form, flowResetTime: e.target.value })
                  }
                />
                <Input
                  description={t("0 表示不限制规则数")}
                  label={t("最大规则数")}
                  min={0}
                  type="number"
                  value={form.num}
                  onChange={(e) => setForm({ ...form, num: e.target.value })}
                />
                <Input
                  description={t("留空表示永不过期")}
                  label={t("中转到期日期")}
                  type="date"
                  value={form.expDate}
                  onChange={(e) =>
                    setForm({ ...form, expDate: e.target.value })
                  }
                />
              </div>

              <div>
                <div className="text-xs text-default-500 mb-1.5">
                  {t("授权隧道（勾选后用户可在这些隧道上创建转发）")}
                </div>
                {tunnels.length === 0 ? (
                  <div className="text-xs text-default-400">
                    {t("暂无可用隧道")}
                  </div>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {tunnels.map((item) => {
                      const selected = form.tunnelIds.includes(item.id);

                      return (
                        <button
                          key={item.id}
                          className={`px-2.5 py-1 rounded-lg text-xs border transition-colors ${
                            selected
                              ? "bg-primary/15 border-primary text-primary font-medium"
                              : "border-divider text-default-600 hover:bg-default-100"
                          }`}
                          type="button"
                          onClick={() =>
                            setForm({
                              ...form,
                              tunnelIds: toggleId(form.tunnelIds, item.id),
                            })
                          }
                        >
                          {item.name}
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
            </div>
          </ModalBody>
          <ModalFooter>
            <Button variant="flat" onPress={() => setModalOpen(false)}>
              {t("取消")}
            </Button>
            <Button
              color="primary"
              isLoading={saving}
              onPress={() => void handleSave()}
            >
              {t("保存")}
            </Button>
          </ModalFooter>
        </ModalContent>
      </Modal>

      {/* 用户隧道权限管理弹窗 */}
      <Modal
        isOpen={Boolean(permUser)}
        scrollBehavior="inside"
        size="2xl"
        onClose={closeTunnelPermissions}
      >
        <ModalContent>
          <ModalHeader className="flex items-center justify-between gap-2">
            <div>
              <div>
                {t("隧道权限管理")} · {permUser?.user}
              </div>
              <p className="text-xs font-normal text-default-400 mt-0.5">
                {t("可为每条隧道单独设置流量上限、规则数、到期时间及限速规则")}
              </p>
            </div>
            {permReady && !permFormOpen && assignableTunnels.length > 0 && (
              <Button
                color="primary"
                isDisabled={permSaving}
                size="sm"
                startContent={<Plus className="h-3.5 w-3.5" />}
                variant="flat"
                onPress={openAssignTunnelForm}
              >
                {t("分配隧道")}
              </Button>
            )}
          </ModalHeader>
          <ModalBody className="space-y-4">
            {permReady && permFormOpen && (
              <div className="rounded-xl border border-divider bg-default-50/70 p-4 space-y-3 dark:bg-default-100/20">
                <div className="flex items-center justify-between">
                  <span className="text-sm font-medium text-foreground">
                    {permForm.id ? t("编辑隧道权限") : t("分配新隧道")}
                  </span>
                  <Button
                    size="sm"
                    variant="light"
                    onPress={() => setPermFormOpen(false)}
                  >
                    {t("收起")}
                  </Button>
                </div>

                {!permForm.id && (
                  <Select
                    isRequired
                    label={t("选择隧道")}
                    placeholder={t("请选择要分配的隧道")}
                    selectedKeys={permForm.tunnelId ? [permForm.tunnelId] : []}
                    variant="bordered"
                    onSelectionChange={(keys) => {
                      const selected = Array.from(keys)[0] as string;

                      if (selected) {
                        setPermForm((prev) => ({
                          ...prev,
                          tunnelId: selected,
                        }));
                      }
                    }}
                  >
                    {assignableTunnels.map((tun) => (
                      <SelectItem key={String(tun.id)}>{tun.name}</SelectItem>
                    ))}
                  </Select>
                )}

                <TrafficLimitField
                  description={t("留空或 0 表示沿用用户总流量上限，不额外限制")}
                  label={t("隧道流量上限")}
                  unit={permForm.flowUnit}
                  value={permForm.flowInput}
                  onChange={(v, u) =>
                    setPermForm((prev) => ({
                      ...prev,
                      flowInput: v,
                      flowUnit: u,
                    }))
                  }
                />

                <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                  <Input
                    description={t("0 表示不限制")}
                    label={t("隧道最大规则数")}
                    min={0}
                    type="number"
                    value={permForm.num}
                    variant="bordered"
                    onChange={(e) =>
                      setPermForm((prev) => ({ ...prev, num: e.target.value }))
                    }
                  />
                  <Input
                    description={t("0 表示不重置，1–28")}
                    label={t("每月重置日")}
                    max={28}
                    min={0}
                    type="number"
                    value={permForm.flowResetTime}
                    variant="bordered"
                    onChange={(e) =>
                      setPermForm((prev) => ({
                        ...prev,
                        flowResetTime: e.target.value,
                      }))
                    }
                  />
                  <Input
                    description={t("留空表示永不过期")}
                    label={t("隧道到期日期")}
                    type="date"
                    value={permForm.expDate}
                    variant="bordered"
                    onChange={(e) =>
                      setPermForm((prev) => ({
                        ...prev,
                        expDate: e.target.value,
                      }))
                    }
                  />
                </div>

                <div className="flex items-center justify-between px-1 py-2">
                  <span className="text-sm font-medium">{t("启用权限")}</span>
                  <Switch
                    isSelected={permForm.enabled}
                    onValueChange={(v) =>
                      setPermForm((prev) => ({ ...prev, enabled: v }))
                    }
                  />
                </div>

                <div className="flex justify-end gap-2 pt-1">
                  <Button
                    size="sm"
                    variant="flat"
                    onPress={() => setPermFormOpen(false)}
                  >
                    {t("取消")}
                  </Button>
                  <Button
                    color="primary"
                    isLoading={permSaving}
                    size="sm"
                    onPress={() => void handleSaveTunnelPerm()}
                  >
                    {permForm.id ? t("保存修改") : t("确认分配")}
                  </Button>
                </div>
              </div>
            )}

            {permissions?.status === "loading" ? (
              <p className="py-6 text-center text-xs text-default-400">
                {t("正在加载...")}
              </p>
            ) : permissions?.status === "error" ? (
              <div className="space-y-3 py-6 text-center">
                <p className="text-sm text-danger" role="alert">
                  {t("加载隧道权限失败")}
                </p>
                <Button
                  size="sm"
                  variant="flat"
                  onPress={() => {
                    if (isCurrentPermissionRequest())
                      void loadUserTunnels(permissions.user);
                  }}
                >
                  {t("重试")}
                </Button>
              </div>
            ) : userTunnels.length === 0 ? (
              <div className="rounded-xl border border-dashed border-divider py-8 text-center text-xs text-default-400">
                {t("暂未分配任何隧道权限")}
              </div>
            ) : (
              <div className="space-y-2.5">
                {userTunnels.map((ut) => {
                  const limitBytes = resolvePermissionLimitBytes(ut);
                  const used = (ut.inFlow || 0) + (ut.outFlow || 0);
                  const limitLabel =
                    limitBytes > 0
                      ? `${formatTraffic(used)} / ${formatTraffic(limitBytes)}`
                      : `${formatTraffic(used)} / ${t("不限")}`;
                  const ruleLabel =
                    ut.num > 0
                      ? `${ut.forwardCount ?? 0} / ${ut.num}`
                      : `${ut.forwardCount ?? 0} / ${t("不限")}`;

                  return (
                    <div
                      key={ut.id}
                      className="rounded-xl border border-divider bg-content1 p-3.5 space-y-2"
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                          <span className="font-medium text-sm text-foreground truncate">
                            {permissionTunnelName(ut)}
                          </span>
                          {ut.status === 0 && (
                            <Chip color="default" size="sm" variant="flat">
                              {t("已停用")}
                            </Chip>
                          )}
                          {ut.expired && (
                            <Chip color="danger" size="sm" variant="flat">
                              {t("已到期")}
                            </Chip>
                          )}
                          {ut.overQuota && (
                            <Chip color="warning" size="sm" variant="flat">
                              {t("已超额")}
                            </Chip>
                          )}
                        </div>

                        <div className="flex items-center gap-1">
                          <Button
                            isDisabled={permSaving}
                            size="sm"
                            variant="flat"
                            onPress={() => openEditTunnelForm(ut)}
                          >
                            {t("编辑")}
                          </Button>
                          <Button
                            isIconOnly
                            aria-label={t("重置隧道流量")}
                            isDisabled={permSaving}
                            size="sm"
                            title={t("重置隧道流量")}
                            variant="flat"
                            onPress={() => void handleResetTunnelFlow(ut)}
                          >
                            <RotateCcw className="h-3.5 w-3.5" />
                          </Button>
                          <Button
                            isIconOnly
                            aria-label={t("移除权限")}
                            color="danger"
                            isDisabled={permSaving}
                            size="sm"
                            title={t("移除权限")}
                            variant="flat"
                            onPress={() => {
                              if (canChangePermission(ut.id))
                                setRemovePermTarget(ut);
                            }}
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </Button>
                        </div>
                      </div>

                      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-default-500">
                        <span>{t("流量 {flow}", { flow: limitLabel })}</span>
                        <span>{t("规则 {count}", { count: ruleLabel })}</span>
                        <span>
                          {ut.flowResetTime > 0
                            ? t("每月 {day} 日重置", { day: ut.flowResetTime })
                            : t("不自动重置")}
                        </span>
                        <span>
                          {ut.expTime > 0
                            ? t("到期 {date}", { date: formatDate(ut.expTime) })
                            : t("永不过期")}
                        </span>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </ModalBody>
          <ModalFooter>
            <Button variant="flat" onPress={closeTunnelPermissions}>
              {t("关闭")}
            </Button>
          </ModalFooter>
        </ModalContent>
      </Modal>

      {/* 移除隧道权限确认弹窗 */}
      <Modal
        isOpen={Boolean(removePermTarget)}
        size="sm"
        onOpenChange={(open) => {
          if (!open) setRemovePermTarget(null);
        }}
      >
        <ModalContent>
          <ModalHeader>{t("移除隧道权限")}</ModalHeader>
          <ModalBody>
            <p className="break-words text-sm text-default-600">
              {t("确定移除用户 ")}
              <strong>{permUser?.user}</strong>
              {t(" 对隧道 ")}
              <strong>
                {removePermTarget && permissionTunnelName(removePermTarget)}
              </strong>
              {t(" 的权限？该用户在此隧道上的转发规则会被一并删除。")}
            </p>
          </ModalBody>
          <ModalFooter>
            <Button variant="flat" onPress={() => setRemovePermTarget(null)}>
              {t("取消")}
            </Button>
            <Button
              color="danger"
              isLoading={permSaving}
              onPress={() => void handleRemoveTunnelPerm()}
            >
              {t("确认移除")}
            </Button>
          </ModalFooter>
        </ModalContent>
      </Modal>

      {/* 删除用户确认弹窗 */}
      <Modal
        isOpen={Boolean(deleteTarget)}
        size="sm"
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null);
        }}
      >
        <ModalContent>
          <ModalHeader>{t("删除用户")}</ModalHeader>
          <ModalBody>
            <p className="text-sm text-default-600">
              {t("确定删除用户 ")}
              <strong>{deleteTarget?.user}</strong>
              {t("？该用户的转发规则会被一并删除。")}
            </p>
          </ModalBody>
          <ModalFooter>
            <Button variant="flat" onPress={() => setDeleteTarget(null)}>
              {t("取消")}
            </Button>
            <Button color="danger" onPress={() => void handleDelete()}>
              {t("确认删除")}
            </Button>
          </ModalFooter>
        </ModalContent>
      </Modal>
    </AnimatedPage>
  );
}
