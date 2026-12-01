import { AnimatedPage } from "@/components/animated-page";
import { createTunnelFormDefaults } from "@/pages/tunnel/form";
import { Tunnel, TunnelForm } from "@/pages/tunnel/types";

/** Defaults and API mapping helpers for the tunnel page (no React state). */
export const DEFAULT_PROBE_TARGET_HOST = "www.bing.com";
export const DEFAULT_PROBE_TARGET_PORT = 443;

export const getTunnelDiagnosisTarget = () => ({
  targetIp: DEFAULT_PROBE_TARGET_HOST,
  targetPort: DEFAULT_PROBE_TARGET_PORT,
});

export const createTypedTunnelFormDefaults = (): TunnelForm =>
  createTunnelFormDefaults() as TunnelForm;

export const TUNNEL_ORDER_KEY = "tunnel-order";

export const mapTunnelApiItems = (items: any[]): Tunnel[] => {
  return (items || []).map((tunnel) => ({
    ...tunnel,
    inx: tunnel.inx ?? 0,
    inNodeId: Array.isArray(tunnel.inNodeId) ? tunnel.inNodeId : [],
    outNodeId: Array.isArray(tunnel.outNodeId) ? tunnel.outNodeId : [],
    chainNodes: Array.isArray(tunnel.chainNodes) ? tunnel.chainNodes : [],
    inIp: tunnel.inIp || "",
    flow: tunnel.flow ?? 1,
    trafficRatio: tunnel.trafficRatio ?? 1,
    status: typeof tunnel.status === "number" ? tunnel.status : 0,
    createdTime: tunnel.createdTime || "",
  }));
};

export const PageShell = ({
  embedded,
  children,
}: {
  embedded: boolean;
  children: React.ReactNode;
}) =>
  embedded ? (
    <div>{children}</div>
  ) : (
    <AnimatedPage className="px-4 py-6 lg:px-10 lg:py-8">
      {children}
    </AnimatedPage>
  );
