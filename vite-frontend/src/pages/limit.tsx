import type { SpeedLimitApiItem } from "@/api/types";

import { useCallback, useEffect, useState } from "react";
import toast from "react-hot-toast";
import { Plus } from "lucide-react";

import {
  createSpeedLimit,
  deleteSpeedLimit,
  getSpeedLimitList,
  updateSpeedLimit,
} from "@/api";
import { ActionSheet } from "@/components/action-sheet";
import { AnimatedPage } from "@/components/animated-page";
import { PageLoadingState } from "@/components/page-state";
import {
  EmptyHint,
  ListGroup,
  ListRow,
  PageHeader,
  type RowStatus,
} from "@/components/page-kit";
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
import { Switch } from "@/shadcn-bridge/heroui/switch";
import { useI18n } from "@/i18n";

interface SpeedLimitFormState {
  id?: number;
  name: string;
  speed: string;
  enabled: boolean;
}

function emptyForm(): SpeedLimitFormState {
  return {
    name: "",
    speed: "100",
    enabled: true,
  };
}

function formatMBps(speedMbps: number): string {
  const mbs = speedMbps / 8;

  if (!Number.isFinite(mbs) || mbs <= 0) return "0 MB/s";

  return `${Number(mbs.toFixed(2))} MB/s`;
}

function ruleStatus(rule: SpeedLimitApiItem): RowStatus {
  return rule.status === 1 ? "ok" : "off";
}

export default function LimitPage() {
  const { t } = useI18n();
  const [rules, setRules] = useState<SpeedLimitApiItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [sheetRule, setSheetRule] = useState<SpeedLimitApiItem | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  const [form, setForm] = useState<SpeedLimitFormState>(emptyForm());
  const [deleteTarget, setDeleteTarget] = useState<SpeedLimitApiItem | null>(
    null,
  );

  const loadRules = useCallback(async () => {
    setLoading(true);
    try {
      const res = await getSpeedLimitList();

      if (res.code === 0 && Array.isArray(res.data)) {
        setRules(res.data);
      } else if (res.msg) {
        toast.error(res.msg);
      }
    } catch {
      toast.error(t("加载限速规则失败"));
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void loadRules();
  }, [loadRules]);

  const openCreate = () => {
    setForm(emptyForm());
    setModalOpen(true);
  };

  const openEdit = (rule: SpeedLimitApiItem) => {
    setForm({
      id: rule.id,
      name: rule.name,
      speed: String(rule.speed),
      enabled: rule.status === 1,
    });
    setSheetRule(null);
    setModalOpen(true);
  };

  const handleSave = async () => {
    const name = form.name.trim();

    if (!name) {
      toast.error(t("请填写限速规则名称"));

      return;
    }
    const speed = Math.floor(Number(form.speed));

    if (!Number.isFinite(speed) || speed < 1 || speed > 1_000_000) {
      toast.error(t("限速值必须在 1–1000000 Mbps 之间"));

      return;
    }

    setSaving(true);
    try {
      const payload = {
        id: form.id,
        name,
        speed,
        status: form.enabled ? 1 : 0,
      };
      const res = form.id
        ? await updateSpeedLimit(payload)
        : await createSpeedLimit(payload);

      if (res.code !== 0) {
        toast.error(res.msg || t("保存失败"));

        return;
      }
      const warnings =
        res.data &&
        typeof res.data === "object" &&
        "warnings" in res.data &&
        Array.isArray(res.data.warnings)
          ? res.data.warnings
          : [];

      if (warnings.length > 0) {
        toast.success(
          t("已保存，另有 {count} 条节点同步提示", { count: warnings.length }),
        );
      } else {
        toast.success(form.id ? t("限速规则已更新") : t("限速规则已创建"));
      }
      setModalOpen(false);
      await loadRules();
    } catch {
      toast.error(t("保存失败"));
    } finally {
      setSaving(false);
    }
  };

  const handleToggleStatus = async (rule: SpeedLimitApiItem) => {
    const nextStatus = rule.status === 1 ? 0 : 1;

    try {
      const res = await updateSpeedLimit({
        id: rule.id,
        name: rule.name,
        speed: rule.speed,
        status: nextStatus,
      });

      if (res.code !== 0) {
        toast.error(res.msg || t("操作失败"));

        return;
      }
      toast.success(
        nextStatus === 1 ? t("已启用限速规则") : t("已停用限速规则"),
      );
      setSheetRule(null);
      await loadRules();
    } catch {
      toast.error(t("操作失败"));
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      const res = await deleteSpeedLimit(deleteTarget.id);

      if (res.code !== 0) {
        toast.error(res.msg || t("删除失败"));

        return;
      }
      toast.success(t("限速规则已删除"));
      setDeleteTarget(null);
      setSheetRule(null);
      await loadRules();
    } catch {
      toast.error(t("删除失败"));
    }
  };

  const previewSpeed = Math.floor(Number(form.speed));

  if (loading && rules.length === 0) {
    return (
      <AnimatedPage className="px-4 py-6 lg:px-10 lg:py-8">
        <PageLoadingState message="正在加载..." />
      </AnimatedPage>
    );
  }

  return (
    <AnimatedPage className="px-4 py-6 lg:px-10 lg:py-8">
      <PageHeader
        description={t("创建可复用的限速规则，并在用户隧道权限中绑定生效")}
        primary={{
          key: "create-limit",
          label: t("新建限速"),
          icon: <Plus className="h-4 w-4" />,
          onPress: openCreate,
        }}
        title={t("限速")}
      />

      {rules.length === 0 ? (
        <EmptyHint
          action={{
            key: "create-limit",
            label: t("新建限速"),
            onPress: openCreate,
          }}
          text={t("还没有限速规则，点击右上角创建后即可分配给用户隧道。")}
        />
      ) : (
        <ListGroup count={rules.length} title={t("限速规则")}>
          {rules.map((rule) => {
            const usageCount = rule.usageCount ?? 0;

            return (
              <ListRow
                key={rule.id}
                badges={
                  <div className="flex flex-wrap items-center gap-1">
                    <Chip color="primary" size="sm" variant="flat">
                      {rule.speed} Mbps
                    </Chip>
                    {rule.status === 0 && (
                      <Chip color="default" size="sm" variant="flat">
                        {t("已停用")}
                      </Chip>
                    )}
                    {usageCount > 0 && (
                      <Chip color="secondary" size="sm" variant="flat">
                        {t("{count} 处使用", { count: usageCount })}
                      </Chip>
                    )}
                  </div>
                }
                meta={
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs text-default-500">
                    <span>
                      {t("约 {rate}", { rate: formatMBps(rule.speed) })}
                    </span>
                    <span>{rule.status === 1 ? t("已启用") : t("已停用")}</span>
                  </div>
                }
                status={ruleStatus(rule)}
                title={rule.name}
                onPress={() => setSheetRule(rule)}
              />
            );
          })}
        </ListGroup>
      )}

      <ActionSheet
        actions={
          sheetRule
            ? [
                {
                  key: "edit",
                  label: t("编辑限速"),
                  onPress: () => openEdit(sheetRule),
                },
                {
                  key: "toggle",
                  label: sheetRule.status === 1 ? t("停用规则") : t("启用规则"),
                  color: sheetRule.status === 1 ? "warning" : "primary",
                  onPress: () => {
                    void handleToggleStatus(sheetRule);
                  },
                },
                {
                  key: "delete",
                  label: t("删除限速"),
                  color: "danger",
                  onPress: () => setDeleteTarget(sheetRule),
                },
              ]
            : []
        }
        isOpen={Boolean(sheetRule)}
        title={sheetRule?.name ?? ""}
        onClose={() => setSheetRule(null)}
      >
        {sheetRule && (
          <div className="space-y-2 text-sm text-default-600">
            <div className="flex justify-between">
              <span className="text-default-400">{t("限速值")}</span>
              <span className="font-mono">
                {sheetRule.speed} Mbps ({formatMBps(sheetRule.speed)})
              </span>
            </div>
            <div className="flex justify-between">
              <span className="text-default-400">{t("状态")}</span>
              <span>{sheetRule.status === 1 ? t("已启用") : t("已停用")}</span>
            </div>
            <div className="flex justify-between">
              <span className="text-default-400">{t("关联使用")}</span>
              <span>
                {t("{count} 处使用", { count: sheetRule.usageCount ?? 0 })}
              </span>
            </div>
          </div>
        )}
      </ActionSheet>

      <Modal
        isOpen={modalOpen}
        scrollBehavior="inside"
        size="md"
        onOpenChange={setModalOpen}
      >
        <ModalContent>
          <ModalHeader>
            {form.id ? t("编辑限速规则") : t("新建限速规则")}
          </ModalHeader>
          <ModalBody className="space-y-4">
            <Input
              isRequired
              label={t("规则名称")}
              placeholder={t("例如：100M 标准限速")}
              value={form.name}
              variant="bordered"
              onChange={(e) => setForm({ ...form, name: e.target.value })}
            />
            <Input
              isRequired
              description={
                Number.isFinite(previewSpeed) && previewSpeed > 0
                  ? t("折合约 {rate}，保存后自动同步至关联的在线入口节点", {
                      rate: formatMBps(previewSpeed),
                    })
                  : t("请输入大于 0 的整数 Mbps 值")
              }
              endContent={
                <span className="pointer-events-none text-xs text-default-400">
                  Mbps
                </span>
              }
              label={t("限速值")}
              max={1000000}
              min={1}
              placeholder="100"
              type="number"
              value={form.speed}
              variant="bordered"
              onChange={(e) => setForm({ ...form, speed: e.target.value })}
            />
            <div className="flex items-center justify-between py-1">
              <span className="text-sm font-medium">{t("启用规则")}</span>
              <Switch
                isSelected={form.enabled}
                onValueChange={(v) => setForm({ ...form, enabled: v })}
              />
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

      <Modal
        isOpen={Boolean(deleteTarget)}
        size="sm"
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null);
        }}
      >
        <ModalContent>
          <ModalHeader>{t("删除限速规则")}</ModalHeader>
          <ModalBody>
            <p className="text-sm text-default-600">
              {t("确定删除限速规则 ")}
              <strong>{deleteTarget?.name}</strong>
              {t("？")}
            </p>
            {(deleteTarget?.usageCount ?? 0) > 0 && (
              <p className="text-xs text-warning-600">
                {t(
                  "当前仍有 {count} 处正在使用该规则，请先取消绑定后再删除。",
                  {
                    count: deleteTarget?.usageCount ?? 0,
                  },
                )}
              </p>
            )}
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
