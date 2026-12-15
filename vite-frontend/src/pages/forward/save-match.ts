import type { ForwardApiItem, ForwardMutationPayload } from "@/api/types";

export function matchesForwardSave(
  item: ForwardApiItem,
  expected: ForwardMutationPayload,
): boolean {
  if (item.savePending) return false;
  if (expected.id !== undefined && item.id !== expected.id) return false;
  if (expected.inPort && item.inPort !== expected.inPort) return false;
  if (expected.inIp !== undefined && item.listenIp !== expected.inIp)
    return false;

  return (
    item.tunnelId === expected.tunnelId &&
    item.name === expected.name &&
    item.remoteAddr === expected.remoteAddr &&
    item.strategy === expected.strategy &&
    item.proxyProtocolReceive === expected.proxyProtocolReceive &&
    item.proxyProtocolSend === expected.proxyProtocolSend
  );
}
