import type {
  BatchOperationResult,
  ForwardDiagnosisApiData,
  ForwardApiItem,
  NodeApiItem,
  SpeedLimitApiItem,
  SpeedLimitMutationPayload,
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

import Network from "./network";

// 登陆相关接口
export interface LoginData {
  username: string;
  password: string;
  captchaId: string;
}

export interface LoginResponse {
  token: string;
  role_id: number;
  name: string;
  requirePasswordChange?: boolean;
}

export const login = (data: LoginData) =>
  Network.post<LoginResponse>("/user/login", data);

// 节点CRUD操作 - 全部使用POST请求
export const createNode = (data: NodeMutationPayload) =>
  Network.post("/node/create", data);
export const getNodeList = () => Network.post<NodeApiItem[]>("/node/list");
export const getDashboardNodeExpiryList = () =>
  Network.post<NodeApiItem[]>("/node/list", {});
export const updateNode = (data: NodeMutationPayload) =>
  Network.post("/node/update", data);
/** Outcome of uninstalling the agent while deleting a server. */
export type NodeUninstallOutcome = "done" | "pending" | "unsupported";
export interface NodeDeleteResult {
  uninstall?: NodeUninstallOutcome;
  warnings?: string[];
}
export interface NodeBatchDeleteResult {
  deleted: number;
  failed: number;
  uninstalled: number;
  pending: number;
  unsupported: number;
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
export const checkNodeStatus = (nodeId?: number) => {
  const params = nodeId ? { nodeId } : {};

  return Network.post("/node/check-status", params);
};

// 隧道CRUD操作 - 全部使用POST请求
export const createTunnel = (data: TunnelMutationPayload) =>
  Network.post("/tunnel/create", data);
export const getTunnelList = () =>
  Network.post<TunnelApiItem[]>("/tunnel/list");
export const getTunnelById = (id: number) =>
  Network.post<TunnelApiItem>("/tunnel/get", { id });
export const updateTunnel = (data: TunnelMutationPayload) =>
  Network.post("/tunnel/update", data, { timeout: 120_000 });
export const deleteTunnel = (id: number) =>
  Network.post("/tunnel/delete", { id });
export const previewTunnelDelete = (id: number) =>
  Network.post<TunnelDeletePreviewApiData>("/tunnel/delete-preview", { id });
export const deleteTunnelWithForwards = (data: {
  id: number;
  action: "replace" | "delete_forwards";
  targetTunnelId?: number;
}) =>
  Network.post<TunnelDeleteWithForwardsApiData | BatchOperationResult>(
    "/tunnel/delete-with-forwards",
    data,
  );
export const previewBatchTunnelDelete = (ids: number[]) =>
  Network.post<TunnelBatchDeletePreviewApiData>(
    "/tunnel/batch-delete-preview",
    {
      ids,
    },
  );
export const batchDeleteTunnelsWithForwards = (data: {
  ids: number[];
  action: "replace" | "delete_forwards";
  targetTunnelId?: number;
}) =>
  Network.post<TunnelBatchDeleteWithForwardsApiData>(
    "/tunnel/batch-delete-with-forwards",
    data,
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

// 限速规则CRUD操作
export const getSpeedLimitList = () =>
  Network.post<SpeedLimitApiItem[]>("/speed-limit/list");
export const createSpeedLimit = (data: SpeedLimitMutationPayload) =>
  Network.post<{ id: number }>("/speed-limit/create", data);
export const updateSpeedLimit = (data: SpeedLimitMutationPayload) =>
  Network.post<{ warnings?: string[] }>("/speed-limit/update", data);
export const deleteSpeedLimit = (id: number) =>
  Network.post("/speed-limit/delete", { id });

// 转发CRUD操作 - 全部使用POST请求
export const createForward = (data: ForwardMutationPayload) =>
  Network.post("/forward/create", data, { timeout: 300 * 1000 });
export const getForwardList = () =>
  Network.post<ForwardApiItem[]>("/forward/list");
export const updateForward = (data: ForwardMutationPayload) =>
  Network.post("/forward/update", data, { timeout: 120 * 1000 });
export const deleteForward = (id: number) =>
  Network.post("/forward/delete", { id }, { timeout: 120 * 1000 });
export const forceDeleteForward = (id: number) =>
  Network.post("/forward/force-delete", { id }, { timeout: 120 * 1000 });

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
  forwards: Array<{ id: number; inx: number }>;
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
export const deleteUser = (id: number) => Network.post("/user/delete", { id });
export const resetUserFlow = (data: { id: number; type?: number }) =>
  Network.post("/user/reset", data);
export const getUserPackage = () =>
  Network.post<UserPackageApiData>("/user/package");
export const getFlowStatistics = () =>
  Network.post<StatisticsFlowApiItem[]>("/flow/statistics");

// 网站配置相关接口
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
export const generateCaptcha = () => Network.post(`/captcha/generate`);
export const verifyCaptcha = (data: { captchaId: string; trackData: string }) =>
  Network.post("/captcha/verify", data);

// 批量操作接口
export const batchDeleteForwards = (ids: number[]) =>
  Network.post<BatchOperationResult>("/forward/batch-delete", { ids });
export const batchPauseForwards = (ids: number[]) =>
  Network.post<BatchOperationResult>("/forward/batch-pause", { ids });
export const batchResumeForwards = (ids: number[]) =>
  Network.post<BatchOperationResult>("/forward/batch-resume", { ids });
export const batchDeleteTunnels = (ids: number[]) =>
  Network.post<BatchOperationResult>("/tunnel/batch-delete", { ids });
export const batchDeleteNodes = (ids: number[], uninstall = false) =>
  Network.post<NodeBatchDeleteResult>("/node/batch-delete", { ids, uninstall });
export const batchRedeployForwards = (ids: number[]) =>
  Network.post<BatchOperationResult>("/forward/batch-redeploy", { ids });
export const batchRedeployTunnels = (ids: number[]) =>
  Network.post<BatchOperationResult>("/tunnel/batch-redeploy", { ids });
export const batchChangeTunnel = (data: {
  forwardIds: number[];
  targetTunnelId: number;
}) => Network.post<BatchOperationResult>("/forward/batch-change-tunnel", data);
