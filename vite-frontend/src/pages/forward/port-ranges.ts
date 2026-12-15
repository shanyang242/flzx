import type { PortRange, UserTunnelApiItem } from "@/api/types";

type PortSummary = Pick<
  UserTunnelApiItem,
  | "portRanges"
  | "portRangeMin"
  | "portRangeMax"
  | "inNodePortSta"
  | "inNodePortEnd"
>;

export function tunnelPortRanges(tunnel?: PortSummary): PortRange[] | null {
  if (Array.isArray(tunnel?.portRanges)) return tunnel.portRanges;

  const min = Number(tunnel?.portRangeMin ?? tunnel?.inNodePortSta);
  const max = Number(tunnel?.portRangeMax ?? tunnel?.inNodePortEnd);

  return min > 0 && max >= min ? [{ min, max }] : null;
}

export function formatPortRanges(ranges: PortRange[] | null): string {
  if (!ranges) return "";
  if (!ranges.length) return "入口服务器没有共同端口";

  return ranges
    .map(({ min, max }) => (min === max ? String(min) : `${min}-${max}`))
    .join("、");
}

export function portForSave(
  original: { tunnelId: number; inPort: number } | undefined,
  form: { tunnelId: number | null; inPort: number | null },
) {
  // The list shows only the first port. Omitting it preserves every entry.
  if (
    original &&
    original.tunnelId === form.tunnelId &&
    (form.inPort === original.inPort || form.inPort === null)
  )
    return undefined;

  return form.inPort;
}
