import type {
  BatchOperationResult,
  ForwardDiagnosisApiData,
  ForwardApiItem,
  NodeApiItem,
  NodeBatchDeleteResult,
  StatisticsFlowApiItem,
  TunnelBatchDeletePreviewApiData,
  TunnelBatchDeleteWithForwardsApiData,
  TunnelDeletePreviewApiData,
  TunnelDeleteWithForwardsApiData,
  TunnelDiagnosisApiData,
  TunnelApiItem,
  UserTunnelApiItem,
  UserTunnelAssignPayload,
  UserTunnelPermissionApiItem,
  UserTunnelUpdatePayload,
  NodeMutationPayload,
  TunnelMutationPayload,
  ForwardMutationPayload,
  UpdatePasswordPayload,
} from "./types";

import {
  runNodeDeletes,
  runOperations,
  runTunnelDeletes,
  runTunnelPreviews,
} from "./batches";
import Network from "./network";

export type { NodeBatchDeleteResult } from "./types";

// 登陆相关接口
export interface LoginData {
  username: string;
  password: string;
  captchaId: string;
}

export type LoginResponse =
  | import("@/utils/session").LoginSessionPayload
  | { requireTotp: true; challenge: string; expiresIn: number };
export const finishFactorLogin = (challenge: string, code: string) =>
  Network.post<LoginResponse>("/user/login/totp", { challenge, code });

export const login = (data: LoginData) =>
  Network.post<LoginResponse>("/user/login", data);

// 节点CRUD操作 - 全部使用POST请求
export const createNode = (data: NodeMutationPayload) =>
  Network.post("/node/create", data);
export const getNodeList = () => Network.post<NodeApiItem[]>("/node/list");
export interface AgentStatus {
  id: number;
  mode: "script" | "docker" | "unknown";
  supported: boolean;
  version: string;
  phase:
    | "idle"
    | "downloading"
    | "verifying"
    | "restarting"
    | "checking"
    | "succeeded"
    | "failed"
    | "rolled_back";
  jobId: string;
  targetVersion: string;
  previousVersion: string;
  message: string;
}
export interface AgentOverview {
  targetTag: string;
  targetVersion: string;
  manualCommand: string;
  reason?: string;
  nodes: AgentStatus[];
}
export const getAgentStatus = () =>
  Network.post<AgentOverview>("/node/agent-status");
export const updateAgent = (
  id: number,
  action: "upgrade" | "rollback",
  targetVersion: string,
) =>
  Network.post<AgentStatus>("/node/agent-update", {
    id,
    action,
    targetVersion,
  });
export const updateNode = (
  data: NodeMutationPayload & { expected?: NodeMutationPayload },
) => Network.post("/node/update", data);
/** Outcome of uninstalling the agent while deleting a server. */
export type NodeUninstallOutcome = "done" | "pending" | "unsupported";
export interface NodeDeleteResult {
  uninstall?: NodeUninstallOutcome;
  warnings?: string[];
}
/** `uninstall` also removes the agent and what it installed on the server. */
export const deleteNode = (id: number, uninstall = false) =>
  Network.post<NodeDeleteResult>("/node/delete", { id, uninstall });
export interface NodeInstallCommands {
  script: string;
  docker: string;
  dockerPrivileged: string;
  dockerCompose: string;
  dockerComposePrivileged: string;
}
export const getNodeInstallCommands = (id: number) =>
  Network.post<NodeInstallCommands>("/node/install", {
    id,
    mode: "all",
  });
export const updateNodeOrder = (data: {
  nodes: Array<{ id: number; inx: number }>;
}) => Network.post("/node/update-order", data);
export const dismissNodeExpiryReminder = (id: number) =>
  Network.post("/node/dismiss-expiry-reminder", { id });

// 隧道CRUD操作 - 全部使用POST请求
export const createTunnel = (data: TunnelMutationPayload) =>
  Network.post("/tunnel/create", data);
export const getTunnelList = () =>
  Network.post<TunnelApiItem[]>("/tunnel/list");
export const updateTunnel = (data: TunnelMutationPayload) =>
  Network.post("/tunnel/update", data, { timeout: 120_000 });
export const previewTunnelDelete = (id: number) =>
  Network.post<TunnelDeletePreviewApiData>("/tunnel/delete-preview", { id });
export const deleteTunnelWithForwards = (data: {
  id: number;
  previewVersion: string;
  action: "replace" | "delete_forwards" | "delete_empty";
  targetTunnelId?: number;
}) =>
  Network.post<TunnelDeleteWithForwardsApiData | BatchOperationResult>(
    "/tunnel/delete-with-forwards",
    data,
  );
export const previewBatchTunnelDelete = (ids: number[]) =>
  runTunnelPreviews(ids, (batch) =>
    Network.post<TunnelBatchDeletePreviewApiData>(
      "/tunnel/batch-delete-preview",
      {
        ids: batch,
      },
    ),
  );
export const batchDeleteTunnelsWithForwards = (data: {
  ids: number[];
  previewVersions: Record<number, string>;
  action: "replace" | "delete_forwards" | "delete_empty";
  targetTunnelId?: number;
}) =>
  runTunnelDeletes(
    data.ids,
    data.action === "replace" ? data.targetTunnelId : undefined,
    (ids) =>
      Network.post<TunnelBatchDeleteWithForwardsApiData>(
        "/tunnel/batch-delete-with-forwards",
        {
          ...data,
          ids,
          previewVersions: Object.fromEntries(
            ids.map((id) => [id, data.previewVersions[id]]),
          ),
        },
      ),
  );
export const diagnoseTunnel = (tunnelId: number) =>
  Network.post<TunnelDiagnosisApiData>(
    "/tunnel/diagnose",
    { tunnelId },
    { timeout: 120 * 1000 },
  );
export const updateTunnelOrder = (data: {
  tunnels: Array<{ id: number; inx: number }>;
}) => Network.post("/tunnel/update-order", data);

export const assignUserTunnel = (data: UserTunnelAssignPayload) =>
  Network.post<{ id: number }>("/tunnel/user/assign", data);
export const getUserTunnelList = (data: { userId: number }) =>
  Network.post<UserTunnelPermissionApiItem[]>("/tunnel/user/list", data);
export const updateUserTunnel = (data: UserTunnelUpdatePayload) =>
  Network.post<{ warnings?: string[] }>("/tunnel/user/update", data);
export const removeUserTunnel = (id: number) =>
  Network.post("/tunnel/user/remove", { id });
export const userTunnel = () =>
  Network.post<UserTunnelApiItem[]>("/tunnel/user/tunnel");

// Each user action gets its own key. A proxy replay keeps that key, even
// when an automatic port was requested and no port is present in the body.
const forwardWriteOptions = (timeout = 120_000) => ({
  timeout,
  idempotencyKey: Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) =>
    n.toString(16).padStart(2, "0"),
  ).join(""),
});

export const createForward = (data: ForwardMutationPayload) =>
  Network.post("/forward/create", data, forwardWriteOptions(300_000));
export const getForwardList = () =>
  Network.post<ForwardApiItem[]>("/forward/list");
export const updateForward = (data: ForwardMutationPayload) =>
  Network.post("/forward/update", data, forwardWriteOptions());
export const deleteForward = (id: number) =>
  Network.post("/forward/delete", { id }, forwardWriteOptions());
export const forceDeleteForward = (id: number) =>
  Network.post("/forward/force-delete", { id }, forwardWriteOptions());

// 转发服务控制操作
export const pauseForwardService = (forwardId: number) =>
  Network.post("/forward/pause", { id: forwardId }, { timeout: 120 * 1000 });
export const resumeForwardService = (forwardId: number) =>
  Network.post("/forward/resume", { id: forwardId }, { timeout: 120 * 1000 });
export const resetForwardFlow = (forwardId: number) =>
  Network.post("/forward/reset-flow", { id: forwardId });

// 转发诊断操作
export const diagnoseForward = (forwardId: number) =>
  Network.post<ForwardDiagnosisApiData>(
    "/forward/diagnose",
    { forwardId },
    { timeout: 120 * 1000 },
  );

// 转发排序操作
export const updateForwardOrder = (data: {
  move: Array<{ id: number; expectedInx: number }>;
}) => Network.post("/forward/update-order", data);

// 修改密码接口
export const updatePassword = (data: UpdatePasswordPayload) =>
  Network.post("/user/updatePassword", data);

export interface UserApiItem {
  id: number;
  user: string;
  roleId: number;
  status: number;
  expTime: number;
  flow: number;
  flowMiB: number;
  flowLimitBytes: number;
  inFlow: number;
  outFlow: number;
  flowResetTime: number;
  num: number;
  forwardCount: number;
  tunnelIds: number[];
  createdTime: number;
  overQuota: boolean;
  expired: boolean;
}

export interface UserMutationPayload {
  id?: number;
  user: string;
  pwd?: string;
  status?: number;
  expTime: number;
  flow: number;
  flowMiB: number;
  flowResetTime: number;
  num: number;
  tunnelIds?: number[];
}

export interface UserPackageApiData {
  userInfo: {
    id: number;
    name: string;
    roleId: number;
    status: number;
    expTime: number;
    flow: number;
    flowMiB: number;
    flowLimitBytes: number;
    inFlow: number;
    outFlow: number;
    flowResetTime: number;
    num: number;
    forwardCount: number;
    overQuota: boolean;
    expired: boolean;
  };
  tunnels: UserTunnelApiItem[];
  tunnelPermissions?: UserTunnelPermissionApiItem[];
  statisticsFlows?: StatisticsFlowApiItem[];
}

export const getUserList = () => Network.post<UserApiItem[]>("/user/list");
export const createUser = (data: UserMutationPayload) =>
  Network.post<{ id: number }>("/user/create", data);
export const updateUser = (data: UserMutationPayload) =>
  Network.post("/user/update", data);
export const deleteUser = (id: number) =>
  Network.post<{ warnings?: string[] } | null>("/user/delete", { id });
export const resetUserFlow = (data: { id: number; type?: number }) =>
  Network.post("/user/reset", data);
export const getUserPackage = () =>
  Network.post<UserPackageApiData>("/user/package");
export const getFlowStatistics = () =>
  Network.post<StatisticsFlowApiItem[]>("/flow/statistics");

// 网站配置相关接口
export interface TelegramDailyReport {
  enabled: boolean;
  time: string;
  timeZone: string;
  users: boolean;
  tunnels: boolean;
  forwards: boolean;
  limit: number;
}

export interface TelegramAlerts {
  nodeOffline: boolean;
  nodeRecovery: boolean;
  trafficAbnormal: boolean;
  realmFailure: boolean;
  quotaExhausted: boolean;
}

export interface TelegramForm {
  revision: number;
  enabled: boolean;
  success: boolean;
  failure: boolean;
  chatId: string;
  topicId: number;
  threshold: number;
  windowMinutes: number;
  cooldownMinutes: number;
  alerts: TelegramAlerts;
  dailyReport: TelegramDailyReport;
}
export interface TelegramStatus extends TelegramForm {
  configured: boolean;
  lastTestAt: number;
  lastTestResult: string;
}

export const getTelegram = () =>
  Network.post<TelegramStatus>("/notification/telegram/get", {});
export const saveTelegram = (
  data: TelegramForm & { token?: string; clearToken?: boolean },
) => Network.post<TelegramStatus>("/notification/telegram/save", data);
export const testTelegram = (revision: number) =>
  Network.post<TelegramStatus>("/notification/telegram/test", { revision });
export const testTelegramReport = (revision: number) =>
  Network.post<TelegramStatus>(
    "/notification/telegram/test-report",
    { revision },
    { timeout: 120_000 },
  );

export interface LoginStatsQuery {
  from?: number;
  to?: number;
  ip?: string;
  result?: string;
  page?: number;
}
export interface LoginStatsReport {
  rows: Array<{
    ip: string;
    success: number;
    failure: number;
    limited: number;
    captcha: number;
    expired: number;
    system: number;
    lastAt: number;
  }>;
  from: number;
  to: number;
  hasMore: boolean;
}
export const getLoginStats = (filter: LoginStatsQuery) =>
  Network.post<LoginStatsReport>("/login/stats", filter);

export const getConfigs = () =>
  Network.post<Record<string, string>>("/config/list");
export const getConfigByName = (name: string) =>
  Network.post<{ name: string; value: string }>("/config/get", { name });
export const getPublicConfigByName = (name: string) =>
  Network.post<{ name: string; value: string }>("/public/config/get", { name });
export const updateConfigs = (configMap: Record<string, string>) =>
  Network.post("/config/update", configMap);
export const updateConfig = (name: string, value: string) =>
  Network.post("/config/update-single", { name, value });

// 验证码相关接口
export const checkCaptcha = () => Network.post("/captcha/check");

// 批量操作接口
const postOperations = (path: string, ids: number[]) =>
  runOperations(ids, (batch) =>
    Network.post<BatchOperationResult>(path, { ids: batch }),
  );

export const batchDeleteForwards = (ids: number[]) =>
  postOperations("/forward/batch-delete", ids);
export const batchPauseForwards = (ids: number[]) =>
  postOperations("/forward/batch-pause", ids);
export const batchResumeForwards = (ids: number[]) =>
  postOperations("/forward/batch-resume", ids);
export const batchDeleteNodes = (ids: number[], uninstall = false) =>
  runNodeDeletes(ids, (batch) =>
    Network.post<NodeBatchDeleteResult>("/node/batch-delete", {
      ids: batch,
      uninstall,
    }),
  );
export const batchRedeployForwards = (ids: number[]) =>
  postOperations("/forward/batch-redeploy", ids);
export const batchRedeployTunnels = (ids: number[]) =>
  postOperations("/tunnel/batch-redeploy", ids);
export const batchChangeTunnel = (data: {
  forwardIds: number[];
  targetTunnelId: number;
}) =>
  runOperations(data.forwardIds, (forwardIds) =>
    Network.post<BatchOperationResult>("/forward/batch-change-tunnel", {
      ...data,
      forwardIds,
    }),
  );
