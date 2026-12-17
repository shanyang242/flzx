import type {
  BatchOperationResult,
  NodeBatchDeleteResult,
  TunnelBatchDeletePreviewApiData,
  TunnelDeletePreviewApiData,
  TunnelBatchDeleteWithForwardsApiData,
} from "./types";

const maxBatchIDs = 100;

interface Reply<T> {
  code: number;
  msg: string;
  data: T;
}

type SendBatch<T> = (ids: number[]) => Promise<Reply<T>>;

function count(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

const validWarnings = (value: unknown) =>
  value === undefined ||
  (Array.isArray(value) && value.every((w) => typeof w === "string"));

function validOperations(part: BatchOperationResult, batch: number[]) {
  const pending = part.pendingCount === undefined ? 0 : part.pendingCount;

  return (
    count(part.successCount) &&
    count(part.failCount) &&
    count(pending) &&
    part.successCount + part.failCount + pending === batch.length &&
    validWarnings(part.warnings) &&
    (part.failures === undefined ||
      (Array.isArray(part.failures) &&
        part.failures.length <= part.failCount &&
        part.failures.every(
          (item) =>
            item &&
            typeof item === "object" &&
            (!item.id || batch.includes(item.id)),
        )))
  );
}

export function validTunnelPreview(
  item: TunnelDeletePreviewApiData,
  id: number,
) {
  return (
    !!item &&
    item.tunnelId === id &&
    count(item.forwardCount) &&
    typeof item.tunnelName === "string" &&
    typeof item.previewVersion === "string" &&
    /^[a-f0-9]{64}$/.test(item.previewVersion) &&
    Array.isArray(item.sampleForwards) &&
    item.sampleForwards.length <= item.forwardCount
  );
}

export function validTunnelPreviews(
  part: TunnelBatchDeletePreviewApiData,
  batch: number[],
) {
  if (
    !part ||
    !Array.isArray(part.items) ||
    part.tunnelCount !== batch.length ||
    part.items.length !== batch.length ||
    !count(part.totalForwardCount)
  )
    return false;

  const remaining = new Set(batch);
  let forwards = 0;

  for (const item of part.items) {
    if (
      !item ||
      !remaining.delete(item.tunnelId) ||
      !validTunnelPreview(item, item.tunnelId)
    )
      return false;
    forwards += item.forwardCount;
  }

  return remaining.size === 0 && forwards === part.totalForwardCount;
}

// Never retry a write whose result is unknown. Keep the totals from confirmed
// replies and distinguish the in-flight batch from the IDs never submitted.
async function runBatches<T>(
  ids: number[],
  send: SendBatch<T>,
  total: T,
  validate: (part: T, batch: number[]) => boolean,
  merge: (total: T, part: T) => void,
  summary: (total: T) => string,
): Promise<Reply<T>> {
  const unique = [...new Set(ids)];

  if (!unique.length) return { code: -1, msg: "请选择操作对象", data: total };

  for (let i = 0; i < unique.length; i += maxBatchIDs) {
    const batch = unique.slice(i, i + maxBatchIDs);
    let reply: Reply<T> | undefined;

    try {
      reply = await send(batch);
    } catch {
      // The server may have applied the operation before the connection closed.
    }
    if (reply?.code !== 0 || !reply.data || !validate(reply.data, batch)) {
      const remaining = unique.length - i - batch.length;
      const msg = [
        i > 0 && summary(total),
        `本批 ${batch.length} 项结果未确认`,
        remaining > 0 && `${remaining} 项未提交`,
        reply?.code === 0 ? "返回数据不完整" : reply?.msg || "未收到有效响应",
        "请刷新核对后再操作",
      ]
        .filter(Boolean)
        .join("，");

      return { code: reply?.code || -1, msg, data: total };
    }
    merge(total, reply.data);
  }

  return { code: 0, msg: "", data: total };
}

function mergeOperations(
  total: BatchOperationResult,
  part: BatchOperationResult,
) {
  total.successCount += part.successCount;
  total.failCount += part.failCount;
  total.pendingCount = (total.pendingCount ?? 0) + (part.pendingCount ?? 0);
  (total.failures ??= []).push(...(part.failures ?? []));
  (total.warnings ??= []).push(...(part.warnings ?? []));
}

const describeOperations = (total: BatchOperationResult) =>
  `成功 ${total.successCount} 项，待同步 ${total.pendingCount ?? 0} 项，失败 ${total.failCount} 项`;

export const runOperations = (
  ids: number[],
  send: SendBatch<BatchOperationResult>,
) =>
  runBatches<BatchOperationResult>(
    ids,
    send,
    { successCount: 0, failCount: 0 },
    validOperations,
    mergeOperations,
    describeOperations,
  );

export const runNodeDeletes = (
  ids: number[],
  send: SendBatch<NodeBatchDeleteResult>,
) =>
  runBatches<NodeBatchDeleteResult>(
    ids,
    send,
    { deleted: 0, failed: 0, uninstalled: 0, pending: 0, unsupported: 0 },
    (part, batch) =>
      count(part.deleted) &&
      count(part.failed) &&
      part.deleted + part.failed === batch.length &&
      count(part.uninstalled) &&
      count(part.pending) &&
      count(part.unsupported) &&
      part.pending + part.uninstalled + part.unsupported <= part.deleted &&
      validWarnings(part.warnings),
    (total, part) => {
      total.deleted += part.deleted;
      total.failed += part.failed;
      total.uninstalled += part.uninstalled;
      total.pending += part.pending;
      total.unsupported += part.unsupported;
      (total.warnings ??= []).push(...(part.warnings ?? []));
    },
    (total) => `已删除 ${total.deleted} 个服务器，失败 ${total.failed} 个`,
  );

export const runTunnelPreviews = (
  ids: number[],
  send: SendBatch<TunnelBatchDeletePreviewApiData>,
) =>
  runBatches<TunnelBatchDeletePreviewApiData>(
    ids,
    send,
    { tunnelCount: 0, totalForwardCount: 0, items: [] },
    validTunnelPreviews,
    (total, part) => {
      total.tunnelCount += part.tunnelCount;
      total.totalForwardCount += part.totalForwardCount;
      total.items.push(...part.items);
    },
    (total) => `已预览 ${total.tunnelCount} 条隧道`,
  );

export async function runTunnelDeletes(
  ids: number[],
  targetTunnelId: number | undefined,
  send: SendBatch<TunnelBatchDeleteWithForwardsApiData>,
) {
  const total: TunnelBatchDeleteWithForwardsApiData = {
    successCount: 0,
    failCount: 0,
    deletedForwardCount: 0,
    migratedCount: 0,
    portAdjustedCount: 0,
  };

  // Check the full selection before moving any rules in the first batch.
  if (targetTunnelId !== undefined && ids.includes(targetTunnelId)) {
    return { code: -1, msg: "目标隧道不能包含在删除列表中", data: total };
  }

  return runBatches<TunnelBatchDeleteWithForwardsApiData>(
    ids,
    send,
    total,
    (part, batch) =>
      validOperations(part, batch) &&
      count(part.deletedForwardCount) &&
      count(part.migratedCount) &&
      count(part.portAdjustedCount) &&
      part.portAdjustedCount <= part.migratedCount,
    (sum, part) => {
      mergeOperations(sum, part);
      sum.deletedForwardCount += part.deletedForwardCount;
      sum.migratedCount += part.migratedCount;
      sum.portAdjustedCount += part.portAdjustedCount;
    },
    describeOperations,
  );
}
