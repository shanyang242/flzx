import { type NodeRenewalCycle } from "@/pages/node/renewal";
import { type NodeSystemInfo } from "@/pages/node/system-info";

/** Shapes used by the node page. */
export interface Node {
  id: number;
  inx?: number;
  name: string;
  remark?: string;
  expiryTime?: number;
  renewalCycle?: NodeRenewalCycle;
  expiryReminderDismissed?: number;
  ip: string;
  serverIp: string;
  serverIpV4?: string;
  serverIpV6?: string;
  port: string;
  tcpListenAddr?: string;
  udpListenAddr?: string;
  extraIPs?: string;
  version?: string;
  /** What the agent reports about the machine (agents 3.9.0 on). */
  hostOs?: string;
  hostKernel?: string;
  hostArch?: string;
  hostCpuName?: string;
  hostVirtualization?: string;
  http?: number; // 0 关 1 开
  tls?: number; // 0 关 1 开
  socks?: number; // 0 关 1 开
  status: number;
  connectionStatus: "online" | "offline";
  systemInfo?: NodeSystemInfo | null;
  copyLoading?: boolean;
}

export interface NodeForm {
  id: number | null;
  name: string;
  remark: string;
  expiryTime: number;
  renewalCycle: NodeRenewalCycle;
  serverHost: string;
  serverIpV4: string;
  serverIpV6: string;
  port: string;
  tcpListenAddr: string;
  udpListenAddr: string;
  interfaceName: string;
  extraIPs: string;
  http: number; // 0 关 1 开
  tls: number; // 0 关 1 开
  socks: number; // 0 关 1 开
}

export type NodeExpiryState =
  | "permanent"
  | "healthy"
  | "expiringSoon"
  | "expired";

export type NodeFilterMode = "all" | "expiringSoon" | "expired" | "withExpiry";
