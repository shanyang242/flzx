import type { ForwardMutationPayload } from "@/api/types";

import { matchesForwardSave } from "@/pages/forward/save-match";
import { getForwardList } from "@/api";
import { NETWORK_LOST } from "@/api/error-message";

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const RETRY_DELAYS_MS = [2000, 3000, 5000];

/**
 * True when the response never made it back (connection dropped during a
 * whole-process realm restart, Axios timeout, or proxy 502/504/524).
 */
export function isLostOrTimedOut(res: { code: number; msg: string }): boolean {
  if (res.code !== -1) {
    return false;
  }

  return (
    res.msg === NETWORK_LOST ||
    /timeout|502|503|504|520|522|524/i.test(res.msg || "")
  );
}

// An interrupted delete can still be applying. Never turn a lost response
// into a force-delete request or infer success from a failed list query.
export async function confirmForwardRemoval(id: number): Promise<boolean> {
  for (const wait of RETRY_DELAYS_MS) {
    await sleep(wait);
    const list = await getForwardList();

    if (
      list.code === 0 &&
      Array.isArray(list.data) &&
      !list.data.some((item) => item.id === id)
    ) {
      return true;
    }
  }

  return false;
}

// A timestamp also changes on rollback, sorting and pause. Confirm the actual
// submitted values after node synchronization has finished.
export async function forwardSavedDespiteDrop(
  res: { code: number; msg: string },
  expected: ForwardMutationPayload,
  prevMaxId: number,
  prevUpdated?: number,
): Promise<boolean> {
  if (!isLostOrTimedOut(res)) return false;

  for (const wait of RETRY_DELAYS_MS) {
    await sleep(wait);
    const list = await getForwardList();

    if (list.code !== 0) continue;
    const found = (list.data ?? []).some((item) => {
      if (expected.id === undefined) {
        if (item.id <= prevMaxId) return false;
      } else if (
        typeof item.updatedTime !== "number" ||
        item.updatedTime === prevUpdated
      ) {
        return false;
      }

      return matchesForwardSave(item, expected);
    });

    if (found) return true;
  }

  return false;
}

export const FORWARD_CREATE_DROP_NOTICE =
  "规则已创建成功（保存时连接短暂中断，可能是中转进程重启或正在通过该节点访问面板）";

export const FORWARD_UPDATE_DROP_NOTICE =
  "规则已保存（保存时连接短暂中断，可能是中转进程重启或正在通过该节点访问面板）";
