import { useState, useEffect, useMemo, useCallback, useRef } from "react";
import toast from "react-hot-toast";
import { useLocation, useNavigate } from "react-router-dom";
import { LayoutGrid, List, Table2 } from "lucide-react";
import {
  DndContext,
  KeyboardSensor,
  MouseSensor,
  TouchSensor,
  type DragEndEvent,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import {
  SortableContext,
  arrayMove,
  rectSortingStrategy,
  sortableKeyboardCoordinates,
} from "@dnd-kit/sortable";

import { Alert } from "@/shadcn-bridge/heroui/alert";
import {
  createNode,
  getNodeList,
  getTunnelList,
  updateNode,
  deleteNode,
  getNodeInstallCommands,
  updateNodeOrder,
  batchDeleteNodes,
  dismissNodeExpiryReminder,
} from "@/api";
import { PageLoadingState } from "@/components/page-state";
import { ActionSheet } from "@/components/action-sheet";
import { useI18n } from "@/i18n";
import {
  EmptyHint,
  FilterPills,
  PageHeader,
  PageShell,
  PageToolbar,
  ToolbarButton,
  ToolbarSelect,
  SelectionBar,
  ViewModeSwitch,
} from "@/components/page-kit";
import { copyWithToast } from "@/utils/clipboard";
import {
  mergeNodeEdit,
  nodeEditPayload,
  nodeFields,
  type NodeEditSnapshot,
} from "@/utils/node-update";
import {
  formatNodeRenewalTime,
  getNodeRenewalCycleLabel,
} from "@/pages/node/renewal";
import { useNodeOfflineTimers } from "@/pages/node/use-node-offline-timers";
import { applyNodeRealtimeBatch } from "@/pages/node/realtime-state";
import {
  useNodeRealtime,
  type NodeRealtimeMessage,
} from "@/pages/node/use-node-realtime";
import {
  invalidatePageCache,
  markPageCached,
  pageCached,
  useCachedState,
} from "@/hooks/use-cached-state";
import { useVisiblePolling } from "@/hooks/use-visible-polling";
import { useLocalStorageState } from "@/hooks/use-local-storage-state";
import { loadStoredOrder, saveOrder } from "@/utils/order-storage";
import { Node, NodeForm, NodeFilterMode } from "@/pages/node/types";
import {
  getNodeReminderEnabled,
  getNodeExpiryMeta,
  mergeNodeRealtimeState,
} from "@/pages/node/helpers";
import { NodeFormModal } from "@/pages/node/node-form-modal";
import {
  BatchDeleteNodesModal,
  DeleteNodeModal,
} from "@/pages/node/confirm-modals";
import {
  InstallCommandModal,
  type InstallCommands,
} from "@/pages/node/agent-modals";
import { NodeFilterModal } from "@/pages/node/filter-modal";
import {
  AgentUpdateModal,
  useAgentOverview,
} from "@/pages/node/agent-update-modal";
import { inProgress, updateLabel } from "@/pages/node/agent-update";
import { NodeRow } from "@/pages/node/node-row";
import {
  NodeCard,
  NodeTable,
  nodeNeedsAttention,
  type NodeBizCount,
  type NodeSortMode,
  type NodeStatusFilter,
  type NodeViewCallbacks,
  type NodeViewMode,
} from "@/pages/node/node-views";
import { formatSpeed, formatUptime } from "@/pages/node/format";
import { useWideNodeLayout } from "@/pages/node/use-wide-node-layout";

// IPv4/IPv6 格式验证（仅用于判定地址族）
const ipv4Regex =
  /^(25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\.(25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\.(25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\.(25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)$/;
const ipv6Regex =
  /^(([0-9a-fA-F]{1,4}:){7,7}[0-9a-fA-F]{1,4}|([0-9a-fA-F]{1,4}:){1,7}:|([0-9a-fA-F]{1,4}:){1,6}:[0-9a-fA-F]{1,4}|([0-9a-fA-F]{1,4}:){1,5}(:[0-9a-fA-F]{1,4}){1,2}|([0-9a-fA-F]{1,4}:){1,4}(:[0-9a-fA-F]{1,4}){1,3}|([0-9a-fA-F]{1,4}:){1,3}(:[0-9a-fA-F]{1,4}){1,4}|([0-9a-fA-F]{1,4}:){1,2}(:[0-9a-fA-F]{1,4}){1,5}|[0-9a-fA-F]{1,4}:((:[0-9a-fA-F]{1,4}){1,6})|:((:[0-9a-fA-F]{1,4}){1,7}|:)|fe80:(:[0-9a-fA-F]{0,4}){0,4}%[0-9a-zA-Z]{1,}|::(ffff(:0{1,4}){0,1}:){0,1}((25[0-5]|(2[0-4]|1{0,1}[0-9]){0,1}[0-9])\.){3,3}(25[0-5]|(2[0-4]|1{0,1}[0-9]){0,1}[0-9])|([0-9a-fA-F]{1,4}:){1,4}:((25[0-5]|(2[0-4]|1{0,1}[0-9]){0,1}[0-9])\.){3,3}(25[0-5]|(2[0-4]|1{0,1}[0-9]){0,1}[0-9]))$/;

const validateIpv4Literal = (ip: string): boolean => ipv4Regex.test(ip.trim());
const validateIpv6Literal = (ip: string): boolean => ipv6Regex.test(ip.trim());

// Hostname/domain validation (no scheme/port)
const hostnameRegex =
  /^(?=.{1,253}$)(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)(?:\.(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?))*$/;

type LoadNodesOptions = { silent?: boolean; afterEdit?: boolean };

const PAGE = "node";
const MOUSE_SENSOR_OPTIONS = { activationConstraint: { distance: 8 } };
const TOUCH_SENSOR_OPTIONS = {
  activationConstraint: { delay: 250, tolerance: 8 },
};
const KEYBOARD_SENSOR_OPTIONS = {
  coordinateGetter: sortableKeyboardCoordinates,
};

export default function NodePage({
  onEditorChange,
}: {
  onEditorChange?: (open: boolean) => void;
}) {
  const { t: tr } = useI18n();
  // A revisit shows the last data at once and reloads in the background;
  // live metrics then arrive over the WebSocket as usual.
  const [nodeList, setNodeList] = useCachedState<Node[]>(PAGE, "nodes", []);
  const [nodeOrder, setNodeOrder] = useCachedState<number[]>(PAGE, "order", []);
  const [loading, setLoading] = useState(() => !pageCached(PAGE));
  const [localSearchKeyword, setLocalSearchKeyword] = useLocalStorageState(
    "node-search-keyword-local",
    "",
  );
  const [nodeFilterMode, setNodeFilterMode, resetNodeFilterMode] =
    useLocalStorageState<NodeFilterMode>("node-expiry-filter-mode", "all");
  const [isFilterModalOpen, setIsFilterModalOpen] = useState(false);
  const [dialogVisible, setDialogVisible] = useState(false);
  const [dialogTitle, setDialogTitle] = useState("");
  const [editSnapshot, setEditSnapshot] = useState<NodeEditSnapshot | null>(
    null,
  );
  const isEdit = editSnapshot !== null;
  const [submitLoading, setSubmitLoading] = useState(false);
  const [deleteModalOpen, setDeleteModalOpen] = useState(false);
  const [deleteLoading, setDeleteLoading] = useState(false);
  const [nodeToDelete, setNodeToDelete] = useState<Node | null>(null);
  const [form, setForm] = useState<NodeForm>({
    id: null,
    name: "",
    remark: "",
    expiryTime: 0,
    renewalCycle: "",
    serverHost: "",
    serverIpV4: "",
    serverIpV6: "",
    port: "10000-65535",
    tcpListenAddr: "[::]",
    udpListenAddr: "[::]",
    blockHttp: false,
    blockTls: false,
    blockSocks: false,
    interfaceName: "",
    extraIPs: "",
  });
  const [errors, setErrors] = useState<Record<string, string>>({});

  const [selectMode, setSelectMode] = useState(false);
  const [sheetNodeId, setSheetNodeId] = useState<number | null>(null);
  const [selectedIds, setSelectedIds] = useState<Set<number>>(new Set());
  const [batchDeleteModalOpen, setBatchDeleteModalOpen] = useState(false);
  const [batchLoading, setBatchLoading] = useState(false);
  const [updateIds, setUpdateIds] = useState<number[] | null>(null);
  const { overview: agentOverview, jobs: agentJobs } =
    useAgentOverview(!updateIds);

  // 安装命令相关状态
  const [installCommandModal, setInstallCommandModal] = useState(false);
  const [installCommands, setInstallCommands] = useState<InstallCommands>({
    script: "",
    docker: "",
    dockerPrivileged: "",
    dockerCompose: "",
    dockerComposePrivileged: "",
  });
  const [currentNodeName, setCurrentNodeName] = useState("");

  const navigate = useNavigate();
  const location = useLocation();
  const editNodeId = (location.state as { editNodeId?: number } | null)
    ?.editNodeId;
  const [viewMode, setViewMode] = useLocalStorageState<NodeViewMode>(
    "node-view-mode",
    "cards",
  );
  const [statusFilter, setStatusFilter] = useState<NodeStatusFilter>("all");
  const [rawSortMode, setSortMode] = useLocalStorageState<NodeSortMode>(
    "node-sort-mode",
    "manual",
  );
  const sortMode: NodeSortMode = (
    ["manual", "cpu_desc", "mem_desc", "expiry_asc", "name_asc"] as const
  ).includes(rawSortMode)
    ? rawSortMode
    : "manual";
  const [bizCounts, setBizCounts] = useState<Map<number, NodeBizCount>>(
    () => new Map(),
  );
  const bizLoading = useRef(false);
  const loadBizCounts = useCallback(async () => {
    if (bizLoading.current) return;
    bizLoading.current = true;
    try {
      const tunRes = await getTunnelList().catch(() => null);
      const next = new Map<number, NodeBizCount>();
      const bump = (id: number) => {
        if (!id) return;
        const cur = next.get(id) ?? { tunnels: 0 };

        cur.tunnels += 1;
        next.set(id, cur);
      };

      if (tunRes?.code === 0 && Array.isArray(tunRes.data)) {
        for (const tun of tunRes.data) {
          const seen = new Set<number>();

          if (tun.entryNodeId) seen.add(tun.entryNodeId);
          for (const n of tun.inNodeId ?? []) {
            if (n.nodeId) seen.add(n.nodeId);
          }
          for (const id of seen) bump(id);
        }
      }
      setBizCounts(next);
    } finally {
      bizLoading.current = false;
    }
  }, []);

  useEffect(() => {
    void loadBizCounts();
  }, [loadBizCounts]);
  useVisiblePolling(loadBizCounts, 60_000);

  const handleNodeOffline = useCallback((nodeId: number) => {
    setNodeList((prev) =>
      prev.map((node) => {
        if (node.id !== nodeId) return node;
        if (node.connectionStatus === "offline" && node.systemInfo === null) {
          return node;
        }

        return { ...node, connectionStatus: "offline", systemInfo: null };
      }),
    );
  }, []);

  const { clearOfflineTimer, scheduleNodeOffline } = useNodeOfflineTimers({
    delayMs: 3000,
    onNodeOffline: handleNodeOffline,
  });

  // 加载节点列表
  const nodesLoadingRef = useRef(false);
  // A reload asked for during a silent poll (after an edit) runs after it.
  const nodesReloadRef = useRef(false);
  const loadNodes = useCallback(async (options?: LoadNodesOptions) => {
    const silent = options?.silent ?? false;

    if (nodesLoadingRef.current) {
      if (!silent || options?.afterEdit) nodesReloadRef.current = true;

      return;
    }
    nodesLoadingRef.current = true;

    if (!silent) {
      setLoading(true);
    }

    try {
      const res = await getNodeList();

      // A response started before the edit would briefly restore stale data.
      if (nodesReloadRef.current) return;
      if (res.code === 0) {
        const nodesData: Node[] = (res.data || []).map((node: any) => ({
          ...node,
          inx: node.inx ?? 0,
          connectionStatus: node.status === 1 ? "online" : "offline",
          systemInfo: null,
          copyLoading: false,
        }));

        markPageCached(PAGE);
        setNodeList((prev) => {
          const previousById = new Map(prev.map((node) => [node.id, node]));

          return nodesData.map((node) =>
            mergeNodeRealtimeState(node, previousById.get(node.id)),
          );
        });

        // 优先使用数据库中的 inx 字段进行排序，否则回退到本地排序
        const hasDbOrdering = nodesData.some(
          (n) => n.inx !== undefined && n.inx !== 0,
        );

        if (hasDbOrdering) {
          const dbOrder = [...nodesData]
            .sort((a, b) => (a.inx ?? 0) - (b.inx ?? 0))
            .map((n) => n.id);

          setNodeOrder(dbOrder);
        } else {
          setNodeOrder(
            loadStoredOrder(
              "node-order",
              nodesData.map((n) => n.id),
            ),
          );
        }
      } else {
        if (!silent) {
          toast.error(res.msg || "加载服务器列表失败");
        }
      }
    } catch {
      if (!silent) {
        toast.error("网络错误，请重试");
      }
    } finally {
      nodesLoadingRef.current = false;
      if (!silent) {
        setLoading(false);
      }
      if (nodesReloadRef.current) {
        nodesReloadRef.current = false;
        void loadNodes({ silent: true });
      }
    }
  }, []);

  const handleWebSocketMessages = useCallback(
    (messages: NodeRealtimeMessage[]) => {
      for (const { id, type, data } of messages) {
        const nodeId = Number(id);

        if (!Number.isFinite(nodeId)) continue;
        if (type === "status" && data !== 1) {
          scheduleNodeOffline(nodeId);
        } else if (type === "status" || type === "info" || type === "metric") {
          clearOfflineTimer(nodeId);
        }
      }
      setNodeList((prev) => applyNodeRealtimeBatch(prev, messages));
    },
    [clearOfflineTimer, scheduleNodeOffline],
  );

  const { wsConnected, wsConnecting, wsStarting, usingPollingFallback } =
    useNodeRealtime({ onMessages: handleWebSocketMessages });

  useEffect(() => {
    // With cached data on screen, reload without the loading state.
    void loadNodes({ silent: pageCached(PAGE) });
  }, [loadNodes]);

  // Periodic silent refresh keeps non-WebSocket node fields up to date.
  useVisiblePolling(
    useCallback(() => loadNodes({ silent: true }), [loadNodes]),
    15_000,
  );

  const validateHostname = (host: string): boolean => {
    const v = host.trim();

    if (!v) return false;
    if (v === "localhost") return true;

    return hostnameRegex.test(v);
  };

  // 验证端口格式：支持 80,443,100-600
  const validatePort = (
    portStr: string,
  ): { valid: boolean; error?: string } => {
    if (!portStr || !portStr.trim()) {
      return { valid: false, error: "请输入端口" };
    }

    const trimmed = portStr.trim();
    const parts = trimmed
      .split(",")
      .map((p) => p.trim())
      .filter((p) => p);

    if (parts.length === 0) {
      return { valid: false, error: "请输入有效的端口" };
    }

    for (const part of parts) {
      // 检查是否是端口范围 (如 100-600)
      if (part.includes("-")) {
        const range = part.split("-").map((p) => p.trim());

        if (range.length !== 2) {
          return { valid: false, error: `端口范围格式错误: ${part}` };
        }

        const start = parseInt(range[0]);
        const end = parseInt(range[1]);

        if (isNaN(start) || isNaN(end)) {
          return { valid: false, error: `端口必须是数字: ${part}` };
        }

        if (start < 1 || start > 65535 || end < 1 || end > 65535) {
          return {
            valid: false,
            error: `端口范围必须在 1-65535 之间: ${part}`,
          };
        }

        if (start >= end) {
          return { valid: false, error: `起始端口必须小于结束端口: ${part}` };
        }
      } else {
        // 单个端口
        const port = parseInt(part);

        if (isNaN(port)) {
          return { valid: false, error: `端口必须是数字: ${part}` };
        }

        if (port < 1 || port > 65535) {
          return { valid: false, error: `端口必须在 1-65535 之间: ${part}` };
        }
      }
    }

    return { valid: true };
  };

  // 表单验证
  const validateForm = (): boolean => {
    const newErrors: Record<string, string> = {};

    if (!form.name.trim()) {
      newErrors.name = "请输入服务器名称";
    } else if (form.name.trim().length < 2) {
      newErrors.name = "服务器名称长度至少2位";
    } else if (form.name.trim().length > 50) {
      newErrors.name = "服务器名称长度不能超过50位";
    }

    if (
      (form.renewalCycle && !form.expiryTime) ||
      (!form.renewalCycle && form.expiryTime)
    ) {
      newErrors.expiryTime = "续费周期和到期时间要一起填";
    }

    const v4 = form.serverIpV4.trim();
    const v6 = form.serverIpV6.trim();
    const host = form.serverHost.trim();

    if (!v4 && !v6 && !host) {
      const msg = "请至少填写一个 IPv4/IPv6 地址或域名";

      newErrors.serverIpV4 = msg;
      newErrors.serverIpV6 = msg;
      newErrors.serverHost = msg;
    } else {
      if (v4 && !validateIpv4Literal(v4)) {
        newErrors.serverIpV4 = "请输入有效的IPv4地址";
      }
      if (v6 && !validateIpv6Literal(v6)) {
        newErrors.serverIpV6 = "请输入有效的IPv6地址";
      }
      if (host && !validateHostname(host)) {
        newErrors.serverHost = "请输入有效的域名/主机名";
      }
    }

    const portValidation = validatePort(form.port);

    if (!portValidation.valid) {
      newErrors.port = portValidation.error || "端口格式错误";
    }

    setErrors(newErrors);

    return Object.keys(newErrors).length === 0;
  };

  // 新增节点
  const handleAdd = () => {
    setDialogTitle("新增服务器");
    setEditSnapshot(null);
    setDialogVisible(true);
    resetForm();
  };

  // 编辑节点
  const handleEdit = useCallback((node: Node) => {
    setDialogTitle("编辑服务器");

    const legacy = (node.serverIp || "").trim();
    const normalizedV4 =
      node.serverIpV4?.trim() || (validateIpv4Literal(legacy) ? legacy : "");
    const normalizedV6 =
      node.serverIpV6?.trim() || (validateIpv6Literal(legacy) ? legacy : "");
    const normalizedHost =
      !normalizedV4 && !normalizedV6 && legacy ? legacy : "";

    const initial: NodeForm = {
      id: node.id,
      name: node.name,
      remark: node.remark || "",
      expiryTime: node.expiryTime || 0,
      renewalCycle: node.renewalCycle || "",
      serverHost: normalizedHost,
      serverIpV4: normalizedV4,
      serverIpV6: normalizedV6,
      port: node.port || "10000-65535",
      tcpListenAddr: node.tcpListenAddr || "[::]",
      udpListenAddr: node.udpListenAddr || "[::]",
      interfaceName: node.interfaceName || "",
      blockHttp: !!node.blockHttp,
      blockTls: !!node.blockTls,
      blockSocks: !!node.blockSocks,
      extraIPs: node.extraIPs || "",
    };

    setEditSnapshot({ node, form: initial });
    setForm(initial);
    setDialogVisible(true);
  }, []);

  useEffect(() => {
    onEditorChange?.(dialogVisible);
  }, [dialogVisible, onEditorChange]);

  useEffect(() => {
    if (
      !dialogVisible ||
      !form.id ||
      import.meta.env.VITE_DEMO === "true" ||
      document.visibilityState === "hidden" ||
      navigator.onLine === false
    )
      return;
    // Refresh once on entry. The page poll also runs while editing.
    void loadNodes({ silent: true });
  }, [dialogVisible, form.id, loadNodes]);

  useEffect(() => {
    if (!editNodeId || loading) return;
    const node = nodeList.find((item) => item.id === editNodeId);

    navigate(location.pathname, { replace: true });
    if (node) handleEdit(node);
    else toast.error("未找到对应服务器，请刷新列表");
  }, [editNodeId, handleEdit, loading, location.pathname, navigate, nodeList]);

  const showDeleteWarnings = (warnings?: string[]) => {
    if (warnings?.length) {
      toast(warnings.join("\n"), { icon: "⚠️", duration: 10000 });
    }
  };

  // 删除节点
  const handleDelete = useCallback((node: Node) => {
    setNodeToDelete(node);
    setDeleteModalOpen(true);
  }, []);

  const confirmDelete = async (uninstall: boolean) => {
    if (!nodeToDelete) return;

    setDeleteLoading(true);
    try {
      const res = await deleteNode(nodeToDelete.id, uninstall);

      if (res.code === 0) {
        if (res.data?.uninstall === "done") {
          toast.success("已删除并请求停用，隔离版节点请在宿主机完成卸载");
        } else if (res.data?.uninstall === "pending") {
          toast.success("已删除。离线节点会在下次连接时处理停用请求", {
            duration: 6000,
          });
        } else {
          toast.success("删除成功");
        }
        showDeleteWarnings(res.data?.warnings);
        setNodeList((prev) => prev.filter((n) => n.id !== nodeToDelete.id));
        setDeleteModalOpen(false);
        setNodeToDelete(null);
      } else {
        toast.error(res.msg || "删除失败");
      }
    } catch {
      toast.error("网络错误，请重试");
    } finally {
      setDeleteLoading(false);
    }
  };

  const handleDismissExpiryReminder = useCallback(async (nodeId: number) => {
    try {
      const res = await dismissNodeExpiryReminder(nodeId);

      if (res.code === 0) {
        invalidatePageCache("admin-overview");
        setNodeList((prev) =>
          prev.map((n) =>
            n.id === nodeId ? { ...n, expiryReminderDismissed: 1 } : n,
          ),
        );
      } else {
        toast.error(res.msg || "操作失败");
      }
    } catch {
      toast.error("网络错误，请重试");
    }
  }, []);

  // 复制安装命令
  const handleCopyInstallCommand = useCallback(async (node: Node) => {
    setNodeList((prev) =>
      prev.map((n) => (n.id === node.id ? { ...n, copyLoading: true } : n)),
    );

    try {
      const res = await getNodeInstallCommands(node.id);

      if (res.code === 0 && res.data) {
        setInstallCommands(res.data);
        setCurrentNodeName(node.name);
        setInstallCommandModal(true);
      } else {
        toast.error(res.msg || "获取安装命令失败");
      }
    } catch {
      toast.error("获取安装命令失败");
    } finally {
      setNodeList((prev) =>
        prev.map((n) => (n.id === node.id ? { ...n, copyLoading: false } : n)),
      );
    }
  }, []);

  const handleCopyCommand = async (command: string) =>
    copyWithToast(command, "安装命令已复制到剪贴板");

  // 提交表单
  const handleSubmit = async () => {
    if (!validateForm()) return;

    setSubmitLoading(true);

    try {
      const edit = editSnapshot ? nodeEditPayload(form, editSnapshot) : null;
      const res = edit
        ? await updateNode(edit)
        : await createNode({ id: form.id, ...nodeFields(form) });

      if (res.code === 0) {
        invalidatePageCache("admin-overview");
        const rawWarnings = (res.data as { warnings?: unknown } | undefined)
          ?.warnings;
        const warnings: string[] = Array.isArray(rawWarnings)
          ? rawWarnings.filter(
              (item: unknown): item is string =>
                typeof item === "string" && item.trim().length > 0,
            )
          : [];

        if (warnings.length > 0) {
          toast.success(isEdit ? "配置已保存（待节点上线后同步）" : "创建成功");
          toast(warnings.join("；"), { icon: "⚠️", duration: 6000 });
        } else {
          toast.success(isEdit ? "更新成功" : "创建成功");
        }
        setDialogVisible(false);

        if (edit) {
          setNodeList((prev) => prev.map((n) => mergeNodeEdit(n, edit)));
          if (import.meta.env.VITE_DEMO !== "true") {
            void loadNodes({ silent: true, afterEdit: true });
          }
        } else {
          void loadNodes();
        }
      } else {
        toast.error(res.msg || (isEdit ? "更新失败" : "创建失败"));
      }
    } catch {
      toast.error("网络错误，请重试");
    } finally {
      setSubmitLoading(false);
    }
  };

  // 重置表单
  const resetForm = () => {
    setForm({
      id: null,
      name: "",
      remark: "",
      expiryTime: 0,
      renewalCycle: "",
      serverHost: "",
      serverIpV4: "",
      serverIpV6: "",
      port: "10000-65535",
      tcpListenAddr: "[::]",
      udpListenAddr: "[::]",
      blockHttp: false,
      blockTls: false,
      blockSocks: false,
      interfaceName: "",
      extraIPs: "",
    });
    setErrors({});
  };

  // 处理拖拽结束
  const handleDragEnd = async (event: DragEndEvent) => {
    const { active, over } = event;

    if (!active || !over || active.id === over.id) return;
    if (!nodeOrder || nodeOrder.length === 0) return;

    const activeId = Number(active.id);
    const overId = Number(over.id);

    if (isNaN(activeId) || isNaN(overId)) return;

    const displayNodeIds = displayNodes.map((node) => node.id);
    const oldIndex = displayNodeIds.indexOf(activeId);
    const newIndex = displayNodeIds.indexOf(overId);

    if (oldIndex === -1 || newIndex === -1 || oldIndex === newIndex) return;

    const reorderedDisplayIds = arrayMove(displayNodeIds, oldIndex, newIndex);
    const displayIdSet = new Set(displayNodeIds);
    let reorderedDisplayIndex = 0;

    const newOrder = nodeOrder.map((id) => {
      if (!displayIdSet.has(id)) {
        return id;
      }

      const nextId = reorderedDisplayIds[reorderedDisplayIndex];

      reorderedDisplayIndex += 1;

      return nextId;
    });

    setNodeOrder(newOrder);

    saveOrder("node-order", newOrder);

    // 持久化到数据库
    try {
      const nodesToUpdate = newOrder.map((id, index) => ({ id, inx: index }));
      const response = await updateNodeOrder({ nodes: nodesToUpdate });

      if (response.code === 0) {
        setNodeList((prev) =>
          prev.map((node) => {
            const updated = nodesToUpdate.find((n) => n.id === node.id);

            return updated ? { ...node, inx: updated.inx } : node;
          }),
        );
      } else {
        toast.error("保存排序失败：" + (response.msg || "未知错误"));
      }
    } catch {
      toast.error("保存排序失败，请重试");
    }
  };

  // 批量操作处理函数
  const toggleSelectMode = () => {
    setSelectMode((prev) => {
      if (prev) {
        setSelectedIds(new Set());
      }

      return !prev;
    });
  };

  const toggleSelect = useCallback((id: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);

      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }

      return next;
    });
  }, []);

  const selectAll = () => {
    setSelectedIds(new Set(displayNodes.map((n) => n.id)));
  };

  const deselectAll = () => {
    setSelectedIds(new Set());
  };

  const handleBatchDelete = async (uninstall: boolean) => {
    if (selectedIds.size === 0) return;
    setBatchLoading(true);
    try {
      const res = await batchDeleteNodes(Array.from(selectedIds), uninstall);

      const r = res.data;

      if (res.code === 0) {
        const parts = [`已删除 ${r.deleted} 个服务器`];

        if (r.failed) parts.push(`${r.failed} 个删除失败`);
        if (r.uninstalled) parts.push(`${r.uninstalled} 个已请求停用`);
        if (r.pending)
          parts.push(`${r.pending} 个离线，将在下次连接面板时停用`);
        const notify = r.failed ? toast.error : toast.success;

        notify(parts.join("，"), { duration: 6000 });
      } else {
        toast.error(res.msg, { duration: 8000 });
      }
      showDeleteWarnings(r.warnings);
    } catch {
      toast.error("删除结果未确认，请刷新核对后再操作");
    } finally {
      setSelectedIds(new Set());
      setBatchDeleteModalOpen(false);
      setSelectMode(false);
      await loadNodes();
      setBatchLoading(false);
    }
  };

  const sensors = useSensors(
    useSensor(MouseSensor, MOUSE_SENSOR_OPTIONS),
    useSensor(TouchSensor, TOUCH_SENSOR_OPTIONS),
    useSensor(KeyboardSensor, KEYBOARD_SENSOR_OPTIONS),
  );

  const nodeExpiryStats = useMemo(() => {
    return nodeList.reduce(
      (acc, node) => {
        const meta = getNodeExpiryMeta(node.expiryTime, node.renewalCycle);

        if (meta.state === "expired") acc.expired += 1;
        if (meta.state === "expiringSoon") acc.expiringSoon += 1;
        if (getNodeReminderEnabled(node)) {
          acc.withExpiry += 1;
        }

        return acc;
      },
      { expired: 0, expiringSoon: 0, withExpiry: 0 },
    );
  }, [nodeList]);

  // 根据排序顺序获取节点列表
  const sortedNodes = useMemo((): Node[] => {
    if (!nodeList || nodeList.length === 0) return [];

    const sortedByDb = [...nodeList].sort((a, b) => {
      const aInx = a.inx ?? 0;
      const bInx = b.inx ?? 0;

      return aInx - bInx;
    });

    // 如果数据库中没有排序信息，则使用本地存储的顺序
    if (
      nodeOrder &&
      nodeOrder.length > 0 &&
      sortedByDb.every((n) => n.inx === undefined || n.inx === 0)
    ) {
      const nodeMap = new Map(nodeList.map((n) => [n.id, n] as const));
      const localSorted: Node[] = [];

      nodeOrder.forEach((id) => {
        const node = nodeMap.get(id);

        if (node) localSorted.push(node);
      });

      nodeList.forEach((node) => {
        if (!nodeOrder.includes(node.id)) {
          localSorted.push(node);
        }
      });

      return localSorted;
    }

    return sortedByDb;
  }, [nodeList, nodeOrder]);

  const filterNodesByKeyword = useCallback((nodes: Node[], keyword: string) => {
    const normalizedKeyword = keyword.trim().toLowerCase();

    if (!normalizedKeyword) {
      return nodes;
    }

    return nodes.filter(
      (node) =>
        (node.name && node.name.toLowerCase().includes(normalizedKeyword)) ||
        (node.remark &&
          node.remark.toLowerCase().includes(normalizedKeyword)) ||
        (node.serverIp &&
          node.serverIp.toLowerCase().includes(normalizedKeyword)) ||
        (node.serverIpV4 &&
          node.serverIpV4.toLowerCase().includes(normalizedKeyword)) ||
        (node.serverIpV6 &&
          node.serverIpV6.toLowerCase().includes(normalizedKeyword)),
    );
  }, []);

  const agentById = useMemo(
    () => new Map(agentOverview?.nodes.map((agent) => [agent.id, agent])),
    [agentOverview],
  );
  const localNodes = useMemo(
    () =>
      sortedNodes.map((node) => {
        const agent = agentById.get(node.id);

        if (
          !agent ||
          (node.connectionStatus !== "online" && !inProgress[agent.phase])
        )
          return node;
        const agentLabel = updateLabel(
          agent,
          agentOverview?.targetVersion || "",
        );

        return agentLabel ? { ...node, agentLabel } : node;
      }),
    [sortedNodes, agentById, agentOverview],
  );

  const filteredLocalNodes = useMemo(() => {
    const keywordFiltered = filterNodesByKeyword(
      localNodes,
      localSearchKeyword,
    ).filter((n) => {
      if (statusFilter === "online" && n.connectionStatus !== "online") {
        return false;
      }
      if (statusFilter === "offline" && n.connectionStatus === "online") {
        return false;
      }
      if (statusFilter === "attention" && !nodeNeedsAttention(n)) {
        return false;
      }

      return true;
    });

    if (nodeFilterMode === "all") {
      return keywordFiltered;
    }

    return keywordFiltered.filter((node) => {
      const expiryMeta = getNodeExpiryMeta(node.expiryTime, node.renewalCycle);

      switch (nodeFilterMode) {
        case "expiringSoon":
          return expiryMeta.state === "expiringSoon";
        case "expired":
          return expiryMeta.state === "expired";
        case "withExpiry":
          return getNodeReminderEnabled(node);
        default:
          return true;
      }
    });
  }, [
    filterNodesByKeyword,
    localNodes,
    localSearchKeyword,
    nodeFilterMode,
    statusFilter,
  ]);

  const currentSearchKeyword = localSearchKeyword;
  const setCurrentSearchKeyword = setLocalSearchKeyword;

  const displayNodes = useMemo(() => {
    const base = filteredLocalNodes;

    if (sortMode === "manual") return base;
    const copy = [...base];

    copy.sort((a, b) => {
      switch (sortMode) {
        case "cpu_desc":
          return (
            (b.connectionStatus === "online"
              ? (b.systemInfo?.cpuUsage ?? -1)
              : -2) -
            (a.connectionStatus === "online"
              ? (a.systemInfo?.cpuUsage ?? -1)
              : -2)
          );
        case "mem_desc":
          return (
            (b.connectionStatus === "online"
              ? (b.systemInfo?.memoryUsage ?? -1)
              : -2) -
            (a.connectionStatus === "online"
              ? (a.systemInfo?.memoryUsage ?? -1)
              : -2)
          );
        case "expiry_asc": {
          const ea =
            a.expiryTime && a.expiryTime > 0
              ? (getNodeExpiryMeta(a.expiryTime, a.renewalCycle).nextDueTime ??
                Number.POSITIVE_INFINITY)
              : Number.POSITIVE_INFINITY;
          const eb =
            b.expiryTime && b.expiryTime > 0
              ? (getNodeExpiryMeta(b.expiryTime, b.renewalCycle).nextDueTime ??
                Number.POSITIVE_INFINITY)
              : Number.POSITIVE_INFINITY;

          return ea - eb;
        }
        case "name_asc":
          return a.name.localeCompare(b.name, "zh-CN");
        default:
          return 0;
      }
    });

    return copy;
  }, [filteredLocalNodes, sortMode]);

  const localSummary = useMemo(() => {
    let online = 0;
    let offline = 0;
    let attention = 0;
    let totalUp = 0;
    let totalDown = 0;
    let totalTunnels = 0;

    for (const n of localNodes) {
      if (n.connectionStatus === "online") {
        online++;
        const info = n.systemInfo;

        if (info) {
          totalUp += info.netOutSpeed ?? info.uploadSpeed ?? 0;
          totalDown += info.netInSpeed ?? info.downloadSpeed ?? 0;
        }
      } else {
        offline++;
      }
      if (nodeNeedsAttention(n)) attention++;
      const biz = bizCounts.get(n.id);

      if (biz) {
        totalTunnels += biz.tunnels;
      }
    }

    return {
      total: localNodes.length,
      online,
      offline,
      attention,
      totalUp,
      totalDown,
      totalTunnels,
    };
  }, [localNodes, bizCounts]);

  const hasKeywordSearch = currentSearchKeyword.trim().length > 0;
  const hasActiveFilters = nodeFilterMode !== "all" || statusFilter !== "all";
  const isDisplayFiltered =
    hasKeywordSearch || hasActiveFilters || sortMode !== "manual";

  const sortableNodeIds = useMemo(
    () => displayNodes.map((n) => n.id),
    [displayNodes],
  );

  const wide = useWideNodeLayout();
  const handleOpenTunnels = useCallback(
    (nodeName: string) => {
      navigate("/tunnel", { state: { query: nodeName } });
    },
    [navigate],
  );
  const rowActions = useMemo<NodeViewCallbacks>(
    () => ({
      toggleSelect,
      setSheetNodeId,
      onOpenTunnels: handleOpenTunnels,
    }),
    [toggleSelect, setSheetNodeId, handleOpenTunnels],
  );

  const renderNodeCardItem = (node: Node, sortable: boolean) => (
    <NodeCard
      key={node.id}
      actions={rowActions}
      biz={bizCounts.get(node.id)}
      node={node}
      selectMode={selectMode}
      selected={selectedIds.has(node.id)}
      sortable={sortable}
    />
  );

  const renderNodeRowItem = (node: Node) => (
    <NodeRow
      key={node.id}
      actions={rowActions}
      isDisplayFiltered={isDisplayFiltered}
      node={node}
      selectMode={selectMode}
      selected={selectedIds.has(node.id)}
      wide={wide}
    />
  );

  return (
    <PageShell>
      <PageHeader
        description={tr("查看节点负载、网络速率和到期时间")}
        primary={{
          key: "add",
          label: tr("新建服务器"),
          onPress: handleAdd,
        }}
        title={tr("服务器")}
      />

      {selectMode ? (
        <SelectionBar
          actions={[
            {
              key: "upgrade",
              label: tr("升级"),
              onPress: () => setUpdateIds(Array.from(selectedIds)),
            },
            {
              key: "delete",
              label: tr("删除"),
              danger: true,
              onPress: () => setBatchDeleteModalOpen(true),
            },
          ]}
          allSelected={
            displayNodes.length > 0 &&
            displayNodes.every((n) => selectedIds.has(n.id))
          }
          count={selectedIds.size}
          onExit={toggleSelectMode}
          onToggleAll={() =>
            displayNodes.every((n) => selectedIds.has(n.id))
              ? deselectAll()
              : selectAll()
          }
        />
      ) : (
        <PageToolbar
          more={[
            {
              key: "batch",
              label: tr("批量操作"),
              disabled: displayNodes.length === 0,
              onPress: toggleSelectMode,
            },
          ]}
          placeholder={tr("搜索名称或 IP")}
          search={currentSearchKeyword}
          onSearch={setCurrentSearchKeyword}
        >
          <ToolbarSelect
            ariaLabel={tr("排序方式")}
            className="max-w-[8rem]"
            options={[
              { value: "manual", label: tr("手动排序") },
              { value: "cpu_desc", label: tr("CPU 最高") },
              { value: "mem_desc", label: tr("内存最高") },
              { value: "expiry_asc", label: tr("最快到期") },
              { value: "name_asc", label: tr("按名称") },
            ]}
            value={sortMode}
            onChange={(v) => setSortMode(v as NodeSortMode)}
          />
          <ToolbarButton
            active={nodeFilterMode !== "all"}
            onPress={() => setIsFilterModalOpen(true)}
          >
            {nodeFilterMode !== "all" ? tr("到期已筛") : tr("到期")}
          </ToolbarButton>
          <ViewModeSwitch
            ariaLabel={tr("视图模式")}
            options={[
              {
                key: "cards",
                label: tr("卡片"),
                icon: <LayoutGrid className="h-3.5 w-3.5" />,
              },
              {
                key: "table",
                label: tr("表格"),
                icon: <Table2 className="h-3.5 w-3.5" />,
              },
              {
                key: "list",
                label: tr("列表"),
                icon: <List className="h-3.5 w-3.5" />,
              },
            ]}
            value={viewMode}
            onChange={setViewMode}
          />
        </PageToolbar>
      )}

      {localNodes.length > 0 && (
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1.5">
            <FilterPills
              ariaLabel={tr("按状态筛选")}
              className="mb-0"
              items={[
                { key: "all", label: tr("全部"), count: localSummary.total },
                {
                  key: "online",
                  label: tr("在线"),
                  count: localSummary.online,
                  tone: "success",
                },
                ...(localSummary.offline > 0
                  ? [
                      {
                        key: "offline" as const,
                        label: tr("离线"),
                        count: localSummary.offline,
                        tone: "danger" as const,
                      },
                    ]
                  : []),
                ...(localSummary.attention > 0
                  ? [
                      {
                        key: "attention" as const,
                        label: tr("需关注"),
                        count: localSummary.attention,
                        tone: "warning" as const,
                      },
                    ]
                  : []),
              ]}
              value={statusFilter}
              onChange={setStatusFilter}
            />
          </div>
          <div className="flex items-center gap-2.5">
            {!loading && (
              <span className="hidden items-center gap-3 text-[0.8125rem] tabular-nums text-muted-data md:inline-flex">
                <span>↑ {formatSpeed(localSummary.totalUp)}</span>
                <span>↓ {formatSpeed(localSummary.totalDown)}</span>
              </span>
            )}
          </div>
        </div>
      )}

      {/* A connection that comes up within a moment needs no notice. */}
      {!wsConnected && !wsStarting && (
        <Alert
          className="mb-3"
          color="warning"
          description={
            wsConnecting
              ? tr("监控连接中...")
              : usingPollingFallback
                ? tr("监控连接已断开，已切换为列表自动刷新兜底模式。")
                : tr("监控连接已断开，正在重连...")
          }
          variant="flat"
        />
      )}

      {loading ? (
        <PageLoadingState message="正在加载..." />
      ) : nodeList.length === 0 ? (
        <EmptyHint
          action={{ key: "add", label: tr("新建服务器"), onPress: handleAdd }}
          text={tr(
            "还没有服务器。新建后在服务器上运行安装命令，服务器就会连上面板",
          )}
        />
      ) : displayNodes.length === 0 ? (
        <EmptyHint
          text={isDisplayFiltered ? tr("没有匹配的服务器") : tr("暂无服务器")}
        />
      ) : viewMode === "table" ? (
        <NodeTable
          actions={rowActions}
          bizCounts={bizCounts}
          nodes={displayNodes}
          selectMode={selectMode}
          selectedIds={selectedIds}
        />
      ) : viewMode === "cards" ? (
        <DndContext sensors={sensors} onDragEnd={handleDragEnd}>
          <SortableContext
            items={sortableNodeIds}
            strategy={rectSortingStrategy}
          >
            <div className="resource-grid">
              {displayNodes.map((node) =>
                renderNodeCardItem(node, !isDisplayFiltered),
              )}
            </div>
          </SortableContext>
        </DndContext>
      ) : (
        <DndContext sensors={sensors} onDragEnd={handleDragEnd}>
          <SortableContext
            items={sortableNodeIds}
            strategy={rectSortingStrategy}
          >
            <div className="rows-panel flex flex-col">
              {displayNodes.map(renderNodeRowItem)}
            </div>
          </SortableContext>
        </DndContext>
      )}

      {(() => {
        const node = nodeList.find((n) => n.id === sheetNodeId) ?? null;
        const online = node?.connectionStatus === "online";
        const agent = node ? agentById.get(node.id) : undefined;
        const active = agent && inProgress[agent.phase];
        const available =
          agent && updateLabel(agent, agentOverview?.targetVersion || "");
        const expiryMeta = node
          ? getNodeExpiryMeta(node.expiryTime, node.renewalCycle)
          : null;
        const close = () => setSheetNodeId(null);
        const rows: Array<[string, React.ReactNode]> = node
          ? [
              [
                "IP",
                [node.serverIpV4?.trim(), node.serverIpV6?.trim()]
                  .filter(Boolean)
                  .join(" / ") || node.serverIp.trim(),
              ],
              ["版本", node.version || "未知"],
              ...(online && node.systemInfo
                ? ([["已运行", formatUptime(node.systemInfo.uptime)]] as Array<
                    [string, React.ReactNode]
                  >)
                : []),
              ...(node.expiryTime && node.renewalCycle && expiryMeta
                ? ([
                    [
                      "续费",
                      `${expiryMeta.label} · ${formatNodeRenewalTime(
                        expiryMeta.nextDueTime,
                      )}（${getNodeRenewalCycleLabel(node.renewalCycle)}）`,
                    ],
                  ] as Array<[string, React.ReactNode]>)
                : []),
            ]
          : [];

        return (
          <ActionSheet
            actions={
              !node
                ? []
                : [
                    {
                      key: "install",
                      label: "安装命令",
                      color: available ? undefined : ("primary" as const),
                      onPress: () => handleCopyInstallCommand(node),
                    },
                    {
                      key: "agent",
                      label: active
                        ? "升级进度"
                        : agent && !agent.supported
                          ? "更新说明"
                          : "升级 Agent",
                      color: available ? ("primary" as const) : undefined,
                      disabled: !online && !active,
                      onPress: () => setUpdateIds([node.id]),
                    },
                    {
                      key: "edit",
                      label: "编辑",
                      onPress: () => handleEdit(node),
                    },
                    ...(node.expiryTime &&
                    node.renewalCycle &&
                    !node.expiryReminderDismissed &&
                    expiryMeta?.isHighlighted
                      ? [
                          {
                            key: "dismiss",
                            label: "关闭到期提醒",
                            onPress: () => handleDismissExpiryReminder(node.id),
                          },
                        ]
                      : []),
                    {
                      key: "delete",
                      label: "删除",
                      color: "danger" as const,
                      onPress: () => handleDelete(node),
                    },
                  ]
            }
            isOpen={Boolean(node)}
            subtitle={node && (online ? "在线" : "离线 · agent 没有连上面板")}
            title={node?.name ?? ""}
            onClose={close}
          >
            {node && (
              <div className="space-y-2 text-sm">
                {rows.map(([k, v]) => (
                  <div key={k} className="flex justify-between gap-3">
                    <span className="shrink-0 text-default-500">{k}</span>
                    <span className="min-w-0 break-all text-right tabular-nums text-xs leading-5">
                      {v}
                    </span>
                  </div>
                ))}
                {node.nftError?.trim() && (
                  <Alert
                    color="warning"
                    description={node.nftError.trim()}
                    title="nftables 流量统计异常"
                    variant="flat"
                  />
                )}
                {node.remark?.trim() && (
                  <p className="whitespace-pre-wrap break-all text-xs text-default-500">
                    {node.remark.trim()}
                  </p>
                )}
              </div>
            )}
          </ActionSheet>
        );
      })()}
      {/* 新增/编辑节点对话框 */}
      <NodeFormModal
        dialogTitle={dialogTitle}
        dialogVisible={dialogVisible}
        errors={errors}
        form={form}
        handleSubmit={handleSubmit}
        node={nodeList.find((node) => node.id === form.id)}
        setDialogVisible={setDialogVisible}
        setForm={setForm}
        submitLoading={submitLoading}
      />

      {/* 删除确认模态框 */}
      <DeleteNodeModal
        confirmDelete={confirmDelete}
        deleteLoading={deleteLoading}
        deleteModalOpen={deleteModalOpen}
        nodeToDelete={nodeToDelete}
        setDeleteModalOpen={setDeleteModalOpen}
      />

      {/* 安装命令模态框 */}
      <InstallCommandModal
        currentNodeName={currentNodeName}
        handleCopyCommand={handleCopyCommand}
        installCommandModal={installCommandModal}
        installCommands={installCommands}
        setInstallCommandModal={setInstallCommandModal}
      />
      {updateIds && updateIds.length > 0 && (
        <AgentUpdateModal
          ids={updateIds}
          jobs={agentJobs}
          nodes={nodeList}
          onClose={() => {
            setUpdateIds(null);
            void loadNodes({ silent: true });
          }}
        />
      )}

      {/* 批量删除确认模态框 */}
      <BatchDeleteNodesModal
        batchDeleteModalOpen={batchDeleteModalOpen}
        batchLoading={batchLoading}
        handleBatchDelete={handleBatchDelete}
        selectedIds={selectedIds}
        setBatchDeleteModalOpen={setBatchDeleteModalOpen}
      />

      <NodeFilterModal
        isFilterModalOpen={isFilterModalOpen}
        nodeExpiryStats={nodeExpiryStats}
        nodeFilterMode={nodeFilterMode}
        resetNodeFilterMode={resetNodeFilterMode}
        setIsFilterModalOpen={setIsFilterModalOpen}
        setNodeFilterMode={setNodeFilterMode}
      />
    </PageShell>
  );
}
