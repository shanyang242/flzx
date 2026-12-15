import type { BatchOperationFailure } from "@/api/types";

/** Shapes used by the tunnel page. */
export interface ChainTunnel {
  nodeId: number;
  strategy?: string;
  chainType?: number; // 1: 入口
  inx?: number;
}

export interface Tunnel {
  id: number;
  inx?: number;
  name: string;
  type: number; // 1: 端口转发
  inNodeId: ChainTunnel[]; // 入口节点列表
  inIp: string;
  flow: number; // 1: 单向, 2: 双向
  trafficRatio: number;
  ipPreference?: string;
  status: number;
  createdTime: string;
}

export interface Node {
  id: number;
  name: string;
  status: number; // 1: 在线, 0: 离线
  serverIp?: string;
  serverIpV4?: string;
  serverIpV6?: string;
  extraIPs?: string;
}

export interface TunnelForm {
  id?: number;
  name: string;
  type: number;
  inNodeId: ChainTunnel[];
  flow: number;
  trafficRatio: number;
  inIp: string; // 入口IP
  ipPreference: string;
  status: number;
}

export interface BatchProgressState {
  active: boolean;
  label: string;
  percent: number;
}

export interface BatchResultModalState {
  failures: BatchOperationFailure[];
  open: boolean;
  summary: string;
  title: string;
}

export type TunnelDeleteAction = "replace" | "delete_forwards";

export const EMPTY_BATCH_RESULT_MODAL_STATE: BatchResultModalState = {
  failures: [],
  open: false,
  summary: "",
  title: "",
};

export const DEFAULT_TUNNEL_DELETE_ACTION: TunnelDeleteAction = "replace";
