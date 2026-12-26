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
  interfaceName?: string;
  blockHttp?: boolean;
  blockTls?: boolean;
  blockSocks?: boolean;
  tcpFilter?: {
    supported: boolean;
    stats?: {
      listeners: number;
      active: number;
      blockedHttp: number;
      blockedTls: number;
      blockedSocks: number;
      bufferLimited: number;
      overLimit: number;
    };
  };
  extraIPs?: string;
  version?: string;
  agentLabel?: string;
  /** What the agent reports about the machine (agents 3.9.0 on). */
  hostOs?: string;
  hostKernel?: string;
  hostArch?: string;
  hostCpuName?: string;
  hostVirtualization?: string;
  nftError?: string;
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
  blockHttp: boolean;
  blockTls: boolean;
  blockSocks: boolean;
  interfaceName: string;
  extraIPs: string;
}

export type NodeExpiryState =
  | "permanent"
  | "healthy"
  | "expiringSoon"
  | "expired";

export type NodeFilterMode = "all" | "expiringSoon" | "expired" | "withExpiry";
