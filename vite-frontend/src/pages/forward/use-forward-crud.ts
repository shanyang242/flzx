import type { Dispatch, SetStateAction } from "react";
import type { ForwardAddressItem } from "@/pages/forward/address";
import type { ForwardDiagnosisResult } from "@/pages/forward/diagnosis";
import type { Forward, ForwardForm, Node, Tunnel } from "@/pages/forward/types";
import type { DiagnosisStreamState } from "@/utils/diagnosis";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import toast from "react-hot-toast";

import {
  createForward,
  deleteForward,
  diagnoseForward,
  forceDeleteForward,
  pauseForwardService,
  resetForwardFlow,
  resumeForwardService,
  updateForward,
} from "@/api";
import { diagnoseForwardStream } from "@/api/diagnosis-stream";
import { invalidatePageCache } from "@/hooks/use-cached-state";
import { resolveForwardAddressAction } from "@/pages/forward/address";
import { buildForwardDiagnosisFallbackResult } from "@/pages/forward/diagnosis";
import { hasForwardFlow } from "@/pages/forward/forward-views";
import { isForwardTarget } from "@/pages/forward/import-format";
import { FORWARD_ORDER_KEY } from "@/pages/forward/order";
import {
  formatPortRanges,
  portForSave,
  tunnelPortRanges,
} from "@/pages/forward/port-ranges";
import {
  confirmForwardRemoval,
  FORWARD_CREATE_DROP_NOTICE,
  FORWARD_UPDATE_DROP_NOTICE,
  forwardSavedDespiteDrop,
} from "@/pages/forward/save-recovery";
import { copyWithToast } from "@/utils/clipboard";
import {
  applyDiagnosisFallbackFailure,
  applyDiagnosisFallbackSuccess,
  applyDiagnosisStreamDone,
  applyDiagnosisStreamInterrupted,
  applyDiagnosisStreamItem,
  applyDiagnosisStreamStart,
  createInitialDiagnosisStreamState,
  pickDiagnosisLabel,
} from "@/utils/diagnosis";
import { saveOrder } from "@/utils/order-storage";

const parseNodeIPs = (node?: Node): string[] => {
  if (!node) {
    return [];
  }

  const ips: string[] = [];
  const add = (value?: string) => {
    const trimmed = (value || "").trim();

    if (trimmed) {
      ips.push(trimmed);
    }
  };

  add(node.serverIpV4);
  add(node.serverIpV6);
  add(node.serverIp);

  (node.extraIPs || "")
    .split(",")
    .map((v) => v.trim())
    .filter((v) => v)
    .forEach((v) => ips.push(v));

  return Array.from(new Set(ips));
};

const EMPTY_FORWARD_FORM: ForwardForm = {
  name: "",
  tunnelId: null,
  inPort: null,
  inIp: "",
  remoteAddr: "",
  interfaceName: "",
  strategy: "round",
  proxyProtocol: 0,
  proxyProtocolReceive: 0,
  proxyProtocolSend: 0,
};

export interface UseForwardCrudOptions {
  forwards: Forward[];
  setForwards: Dispatch<SetStateAction<Forward[]>>;
  setForwardOrder: Dispatch<SetStateAction<number[]>>;
  tunnels: Tunnel[];
  allTunnels: Tunnel[];
  nodes: Node[];
  refreshForwardList: (lod?: boolean) => Promise<void>;
  removeSelectedId: (id: number) => void;
}

/** Manages single-forward CRUD, save recovery, service toggle, reset flow, address copy, and diagnosis. */
export function useForwardCrud({
  forwards,
  setForwards,
  setForwardOrder,
  tunnels,
  allTunnels,
  nodes,
  refreshForwardList,
  removeSelectedId,
}: UseForwardCrudOptions) {
  const [modalOpen, setModalOpen] = useState(false);
  const [deleteModalOpen, setDeleteModalOpen] = useState(false);
  const [resetFlowModalOpen, setResetFlowModalOpen] = useState(false);
  const [addressModalOpen, setAddressModalOpen] = useState(false);
  const [diagnosisModalOpen, setDiagnosisModalOpen] = useState(false);
  const [isEdit, setIsEdit] = useState(false);
  const [submitLoading, setSubmitLoading] = useState(false);
  const submittingRef = useRef(false);
  const deletingRef = useRef(false);
  const [deleteLoading, setDeleteLoading] = useState(false);
  const [resetFlowLoading, setResetFlowLoading] = useState(false);
  const [diagnosisLoading, setDiagnosisLoading] = useState(false);
  const [forwardToDelete, setForwardToDelete] = useState<Forward | null>(null);
  const [forwardToResetFlow, setForwardToResetFlow] = useState<Forward | null>(
    null,
  );
  const [currentDiagnosisForward, setCurrentDiagnosisForward] =
    useState<Forward | null>(null);
  const [diagnosisState, setDiagnosisState] = useState<
    DiagnosisStreamState<ForwardDiagnosisResult>
  >(() => createInitialDiagnosisStreamState());
  const {
    result: diagnosisResult,
    progress: diagnosisProgress,
    error: diagnosisError,
  } = diagnosisState;
  const diagnosisAbortRef = useRef<AbortController | null>(null);
  const [addressModalTitle, setAddressModalTitle] = useState("");
  const [addressList, setAddressList] = useState<ForwardAddressItem[]>([]);
  const [form, setForm] = useState<ForwardForm>(EMPTY_FORWARD_FORM);
  const [inIpTouched, setInIpTouched] = useState(false);
  const [errors, setErrors] = useState<{ [key: string]: string }>({});

  const tunnelInIpOptionMap = useMemo(() => {
    const map = new Map<number, string[]>();
    const nodeMap = new Map<number, Node>(nodes.map((n) => [n.id, n]));

    for (const tunnel of allTunnels) {
      const collected: string[] = [];
      const entryNodes = tunnel.inNodeId || [];

      for (const entry of entryNodes) {
        collected.push(...parseNodeIPs(nodeMap.get(entry.nodeId)));
      }

      if (collected.length === 0) {
        (tunnel.inIp || "")
          .split(",")
          .map((v) => v.trim())
          .filter((v) => v)
          .forEach((v) => collected.push(v));
      }

      map.set(tunnel.id, Array.from(new Set(collected)));
    }

    // Normal users cannot read the admin tunnel and server lists; their
    // tunnel list carries the choices instead.
    for (const tunnel of tunnels) {
      if (!map.has(tunnel.id) && tunnel.inIps) {
        map.set(tunnel.id, Array.from(new Set(tunnel.inIps)));
      }
    }

    return map;
  }, [allTunnels, tunnels, nodes]);

  const findFormTunnel = useCallback(
    (id: number) =>
      allTunnels.find((tunnel) => tunnel.id === id) ??
      tunnels.find((tunnel) => tunnel.id === id),
    [allTunnels, tunnels],
  );

  const currentTunnelIpOptions = useMemo(() => {
    if (!form.tunnelId) {
      return [];
    }

    return tunnelInIpOptionMap.get(form.tunnelId) || [];
  }, [form.tunnelId, tunnelInIpOptionMap]);

  const isCurrentTunnelMultiEntrance = useMemo(() => {
    if (!form.tunnelId) {
      return false;
    }

    const currentTunnel = findFormTunnel(form.tunnelId);
    const entries =
      currentTunnel?.inNodeId?.length ?? currentTunnel?.inNodeNum ?? 0;

    return entries > 1;
  }, [findFormTunnel, form.tunnelId]);

  const currentTunnelPortRanges = useMemo(
    () => tunnelPortRanges(tunnels.find((item) => item.id === form.tunnelId)),
    [tunnels, form.tunnelId],
  );
  const portRangeText = formatPortRanges(currentTunnelPortRanges);

  useEffect(() => {
    return () => {
      diagnosisAbortRef.current?.abort();
      diagnosisAbortRef.current = null;
    };
  }, []);

  const validateForm = (port: number | null | undefined): boolean => {
    const newErrors: { [key: string]: string } = {};
    const trimmedName = form.name.trim();

    if (!trimmedName) {
      newErrors.name = "请输入规则名称";
    } else if (trimmedName.length > 100) {
      newErrors.name = "规则名称长度不能超过100个字符";
    } else if (/[\r\n|]/.test(trimmedName)) {
      newErrors.name = "规则名称不能包含换行符或 | 字符";
    }

    if (!form.tunnelId) {
      newErrors.tunnelId = "请选择关联隧道";
    }

    if (port !== undefined && currentTunnelPortRanges?.length === 0) {
      newErrors.inPort = portRangeText;
    } else if (port != null) {
      if (!Number.isInteger(port) || port < 1 || port > 65535) {
        newErrors.inPort = "请输入 1 到 65535 之间的整数";
      } else if (
        currentTunnelPortRanges &&
        !currentTunnelPortRanges.some(
          ({ min, max }) => port >= min && port <= max,
        )
      ) {
        newErrors.inPort = `端口 ${port} 超出允许范围 ${portRangeText}`;
      }
    }

    if (!form.remoteAddr.trim()) {
      newErrors.remoteAddr = "请输入落地地址";
    } else {
      const addresses = form.remoteAddr
        .split("\n")
        .map((addr) => addr.trim())
        .filter((addr) => addr);

      for (let i = 0; i < addresses.length; i++) {
        if (!isForwardTarget(addresses[i])) {
          newErrors.remoteAddr = `第${i + 1}行地址格式错误`;
          break;
        }
      }
    }

    setErrors(newErrors);

    return Object.keys(newErrors).length === 0;
  };

  const handleAdd = () => {
    setIsEdit(false);
    setInIpTouched(false);
    setForm(EMPTY_FORWARD_FORM);
    setErrors({});
    setModalOpen(true);
  };

  const handleEdit = (forward: Forward) => {
    setIsEdit(true);
    setInIpTouched(false);
    setForm({
      id: forward.id,
      userId: forward.userId,
      name: forward.name,
      tunnelId: forward.tunnelId,
      inPort: forward.inPort,
      inIp: forward.listenIp ?? "",
      remoteAddr: forward.remoteAddr.split(",").join("\n"),
      interfaceName: forward.interfaceName || "",
      strategy: forward.strategy === "hash" ? "hash" : "round",
      proxyProtocol: forward.proxyProtocol ?? 0,
      proxyProtocolReceive: forward.proxyProtocolReceive ?? 0,
      proxyProtocolSend:
        forward.proxyProtocolSend ?? forward.proxyProtocol ?? 0,
    });
    setErrors({});
    setModalOpen(true);
  };

  const handleDelete = (forward: Forward) => {
    setForwardToDelete(forward);
    setDeleteModalOpen(true);
  };

  const handleResetFlow = (forward: Forward) => {
    if (!hasForwardFlow(forward)) return;

    setForwardToResetFlow(forward);
    setResetFlowModalOpen(true);
  };

  const handleResetFlowModalOpenChange = (isOpen: boolean) => {
    if (resetFlowLoading) return;

    setResetFlowModalOpen(isOpen);
    if (!isOpen) {
      setForwardToResetFlow(null);
    }
  };

  const confirmResetFlow = async () => {
    if (!forwardToResetFlow) return;

    setResetFlowLoading(true);
    try {
      const res = await resetForwardFlow(forwardToResetFlow.id);

      if (res.code !== 0) {
        toast.error(res.msg || "流量清零失败");

        return;
      }

      toast.success("规则流量已清零");
      setResetFlowModalOpen(false);
      setForwardToResetFlow(null);
      await refreshForwardList(false);
    } catch {
      toast.error("流量清零失败");
    } finally {
      setResetFlowLoading(false);
    }
  };

  const confirmDelete = async () => {
    if (!forwardToDelete || deletingRef.current) return;

    const { id } = forwardToDelete;

    deletingRef.current = true;
    setDeleteLoading(true);
    try {
      const res = await deleteForward(id);
      let message = "删除成功";

      if (res.code !== 0) {
        if (
          res.transportError ||
          res.msg === "该转发正在保存，请稍后重试" ||
          res.msg === "转发不存在"
        ) {
          const removed = await confirmForwardRemoval(id);

          if (!removed) {
            toast.error("暂时无法确认删除结果，请刷新列表后再操作");

            return;
          }
          message = "已核对列表，转发已移除";
        } else {
          if (res.code === 401 || res.code === 403) {
            toast.error(res.msg || "删除失败");

            return;
          }
          const confirmed = window.confirm(
            `常规删除失败：${res.msg || "删除失败"}\n\n是否需要强制删除？\n\n⚠️ 注意：强制删除不会去验证节点端是否已经删除对应的规则服务。`,
          );

          if (!confirmed) return;
          const forceRes = await forceDeleteForward(id);

          if (forceRes.code !== 0) {
            toast.error(forceRes.msg || "强制删除失败");

            return;
          }
          message = "强制删除成功";
        }
      }
      invalidatePageCache("admin-overview");
      toast.success(message);
      setDeleteModalOpen(false);
      setForwardToDelete(null);
      setForwards((prev) => prev.filter((forward) => forward.id !== id));
      setForwardOrder((prev) => {
        const next = prev.filter((entry) => entry !== id);

        saveOrder(FORWARD_ORDER_KEY, next);

        return next;
      });
      removeSelectedId(id);
    } catch {
      toast.error("删除失败");
    } finally {
      deletingRef.current = false;
      setDeleteLoading(false);
    }
  };

  const handleTunnelChange = (tunnelId: string) => {
    const nextTunnelId = parseInt(tunnelId);
    const options = tunnelInIpOptionMap.get(nextTunnelId) || [];

    setInIpTouched(false);

    setForm((prev) => {
      const tunnelChanged = prev.tunnelId !== nextTunnelId;

      return {
        ...prev,
        tunnelId: nextTunnelId,
        inIp: tunnelChanged ? "" : options.includes(prev.inIp) ? prev.inIp : "",
      };
    });
  };

  const handleSubmit = async () => {
    if (submittingRef.current) return;
    const original = isEdit
      ? forwards.find((f) => f.id === form.id)
      : undefined;
    const inPort = portForSave(original, form);

    if (!validateForm(inPort)) return;

    submittingRef.current = true;
    setSubmitLoading(true);
    try {
      const trimmedName = form.name.trim();
      const processedRemoteAddr = form.remoteAddr
        .split("\n")
        .map((addr) => addr.trim())
        .filter((addr) => addr)
        .join(",");

      const addressCount = processedRemoteAddr.split(",").length;
      const prevMaxId = forwards.reduce((max, f) => Math.max(max, f.id), 0);
      const payload = {
        ...(isEdit ? { id: form.id } : {}),
        name: trimmedName,
        tunnelId: form.tunnelId,
        ...(inPort !== undefined ? { inPort } : {}),
        ...(isEdit
          ? inIpTouched
            ? { inIp: form.inIp }
            : {}
          : { inIp: form.inIp || undefined }),
        remoteAddr: processedRemoteAddr,
        strategy: addressCount > 1 ? form.strategy : "round",
        proxyProtocol: form.proxyProtocolSend,
        proxyProtocolReceive: form.proxyProtocolReceive,
        proxyProtocolSend: form.proxyProtocolSend,
      };

      const res = isEdit
        ? await updateForward(payload)
        : await createForward(payload);

      if (res.code === 0) {
        const warningItems = Array.isArray((res as any).data?.warnings)
          ? (res as any).data.warnings
              .map((item: unknown) =>
                typeof item === "string" ? item.trim() : "",
              )
              .filter((item: string) => item)
          : [];

        warningItems.forEach((warning: string) => {
          toast(warning, {
            icon: "⚠️",
            duration: 5000,
          });
        });
        invalidatePageCache("admin-overview");
        toast.success(isEdit ? "修改成功" : "创建成功");
        setModalOpen(false);
        await refreshForwardList(false);
      } else {
        const recovered = await forwardSavedDespiteDrop(
          res,
          payload,
          prevMaxId,
          original?.updatedTime,
        );

        if (recovered) {
          invalidatePageCache("admin-overview");
          toast.success(
            isEdit ? FORWARD_UPDATE_DROP_NOTICE : FORWARD_CREATE_DROP_NOTICE,
            { duration: 6000 },
          );
          setModalOpen(false);
          await refreshForwardList(false);
        } else {
          toast.error(res.msg || "操作失败");
        }
      }
    } catch {
      toast.error("操作失败");
    } finally {
      submittingRef.current = false;
      setSubmitLoading(false);
    }
  };

  const handleServiceToggle = async (forward: Forward) => {
    if (forward.status !== 1 && forward.status !== 0) {
      toast.error("规则状态异常，无法操作");

      return;
    }

    const targetState = !forward.serviceRunning;

    try {
      setForwards((prev) =>
        prev.map((f) =>
          f.id === forward.id ? { ...f, serviceRunning: targetState } : f,
        ),
      );

      let res: { code: number; msg: string };

      if (targetState) {
        res = await resumeForwardService(forward.id);
      } else {
        res = await pauseForwardService(forward.id);
      }

      if (res.code === 0) {
        invalidatePageCache("admin-overview");
        toast.success(targetState ? "服务已启动" : "服务已暂停");
        setForwards((prev) =>
          prev.map((f) =>
            f.id === forward.id ? { ...f, status: targetState ? 1 : 0 } : f,
          ),
        );
      } else {
        setForwards((prev) =>
          prev.map((f) =>
            f.id === forward.id ? { ...f, serviceRunning: !targetState } : f,
          ),
        );
        toast.error(res.msg || "操作失败");
      }
    } catch {
      setForwards((prev) =>
        prev.map((f) =>
          f.id === forward.id ? { ...f, serviceRunning: !targetState } : f,
        ),
      );
      toast.error("网络错误，操作失败");
    }
  };

  const handleDiagnose = async (forward: Forward) => {
    diagnosisAbortRef.current?.abort();
    const abortController = new AbortController();
    const createEmptyResult = (timestamp: number): ForwardDiagnosisResult => ({
      forwardName: forward.name,
      timestamp,
      results: [],
    });

    diagnosisAbortRef.current = abortController;

    setCurrentDiagnosisForward(forward);
    setDiagnosisModalOpen(true);
    setDiagnosisLoading(true);
    setDiagnosisState(
      createInitialDiagnosisStreamState(createEmptyResult(Date.now())),
    );

    try {
      let streamErrorMessage = "";
      const streamResult = await diagnoseForwardStream(
        forward.id,
        {
          onStart: (payload) => {
            if (abortController.signal.aborted) {
              return;
            }
            setDiagnosisState((prev) =>
              applyDiagnosisStreamStart(
                prev,
                payload,
                (_prevResult, startPayload, results, timestamp) => ({
                  forwardName: pickDiagnosisLabel(
                    startPayload.forwardName,
                    forward.name,
                  ),
                  timestamp,
                  results,
                }),
              ),
            );
          },
          onItem: ({ index, result, progress }) => {
            if (abortController.signal.aborted) {
              return;
            }
            setDiagnosisState((prev) =>
              applyDiagnosisStreamItem(
                prev,
                result,
                progress,
                createEmptyResult,
                Date.now(),
                index,
              ),
            );
          },
          onDone: (progress) => {
            if (abortController.signal.aborted) {
              return;
            }
            setDiagnosisState((prev) =>
              applyDiagnosisStreamDone(prev, progress),
            );
          },
          onError: (message) => {
            streamErrorMessage = message;
          },
        },
        abortController.signal,
      );

      if (abortController.signal.aborted) {
        return;
      }

      if (streamResult.fallback) {
        const response = await diagnoseForward(forward.id);

        if (abortController.signal.aborted) {
          return;
        }

        if (response.code === 0) {
          setDiagnosisState(
            applyDiagnosisFallbackSuccess(
              response.data as ForwardDiagnosisResult,
            ),
          );
        } else {
          toast.error(response.msg || "诊断失败");
          setDiagnosisState(
            applyDiagnosisFallbackFailure(
              buildForwardDiagnosisFallbackResult({
                forwardName: forward.name,
                remoteAddr: forward.remoteAddr,
                description: "诊断失败",
                message: response.msg || "诊断过程中发生错误",
              }),
            ),
          );
        }

        return;
      }

      if (!streamResult.completed) {
        const interruptedMessage =
          streamErrorMessage ||
          (streamResult.timedOut ? "诊断超时" : "诊断连接已中断");

        setDiagnosisState((prev) =>
          applyDiagnosisStreamInterrupted(
            prev,
            interruptedMessage,
            streamResult.timedOut,
          ),
        );
      }

      if (streamErrorMessage) {
        toast.error(streamErrorMessage);
      }
      if (streamResult.timedOut) {
        toast.error("诊断超时（单条30秒 / 整体2分钟），已返回当前结果");
      }
    } catch {
      if (abortController.signal.aborted) {
        return;
      }
      toast.error("网络错误，请重试");
      setDiagnosisState(
        applyDiagnosisFallbackFailure(
          buildForwardDiagnosisFallbackResult({
            forwardName: forward.name,
            remoteAddr: forward.remoteAddr,
            description: "网络错误",
            message: "无法连接到服务器",
          }),
        ),
      );
    } finally {
      if (diagnosisAbortRef.current === abortController) {
        diagnosisAbortRef.current = null;
        setDiagnosisLoading(false);
      }
    }
  };

  const copyToClipboard = async (text: string, label: string = "内容") => {
    await copyWithToast(text, `已复制${label}`);
  };

  const showAddressModal = (
    addressString: string,
    port: number | null,
    title: string,
  ) => {
    const action = resolveForwardAddressAction(addressString, port, title);

    if (action.type === "none") {
      return;
    }

    if (action.type === "copy") {
      void copyToClipboard(action.text, action.label);

      return;
    }

    setAddressList(action.items);
    setAddressModalTitle(action.title);
    setAddressModalOpen(true);
  };

  const copyAddress = async (addressItem: ForwardAddressItem) => {
    try {
      setAddressList((prev) =>
        prev.map((item) =>
          item.id === addressItem.id ? { ...item, copying: true } : item,
        ),
      );
      await copyToClipboard(addressItem.address, "地址");
    } catch {
      toast.error("复制失败");
    } finally {
      setAddressList((prev) =>
        prev.map((item) =>
          item.id === addressItem.id ? { ...item, copying: false } : item,
        ),
      );
    }
  };

  const copyAllAddresses = async () => {
    if (addressList.length === 0) return;
    const allAddresses = addressList.map((item) => item.address).join("\n");

    await copyToClipboard(allAddresses, "所有地址");
  };

  return {
    modalOpen,
    setModalOpen,
    deleteModalOpen,
    setDeleteModalOpen,
    resetFlowModalOpen,
    addressModalOpen,
    setAddressModalOpen,
    diagnosisModalOpen,
    setDiagnosisModalOpen,
    isEdit,
    submitLoading,
    deleteLoading,
    resetFlowLoading,
    diagnosisLoading,
    setDiagnosisLoading,
    forwardToDelete,
    forwardToResetFlow,
    currentDiagnosisForward,
    diagnosisError: diagnosisError ?? null,
    diagnosisResult,
    diagnosisProgress,
    diagnosisAbortRef,
    addressModalTitle,
    addressList,
    form,
    setForm,
    setInIpTouched,
    errors,
    currentTunnelIpOptions,
    isCurrentTunnelMultiEntrance,
    portRangeText,
    handleAdd,
    handleEdit,
    handleDelete,
    handleResetFlow,
    handleResetFlowModalOpenChange,
    confirmResetFlow,
    confirmDelete,
    handleTunnelChange,
    handleSubmit,
    handleServiceToggle,
    handleDiagnose,
    showAddressModal,
    copyToClipboard,
    copyAddress,
    copyAllAddresses,
  };
}
