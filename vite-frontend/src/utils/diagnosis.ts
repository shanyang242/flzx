export interface DiagnosisEntry {
  success?: boolean;
  diagnosing?: boolean;
  description: string;
  nodeName: string;
  nodeId: string;
  targetIp: string;
  targetPort?: number;
  message?: string;
  averageTime?: number;
  packetLoss?: number;
  fromChainType?: number;
}

export interface DiagnosisProgress {
  total: number;
  completed: number;
  success: number;
  failed: number;
  timedOut: boolean;
}

export interface DiagnosisProgressInput {
  total: number;
  completed: number;
  success: number;
  failed: number;
  timedOut?: boolean;
}

export interface DiagnosisQualityDisplay {
  text: string;
  color: "success" | "primary" | "warning" | "danger";
}

export interface DiagnosisSummaryCounts {
  total: number;
  success: number;
  failed: number;
}

export interface DiagnosisResultBase {
  timestamp: number;
  results: DiagnosisEntry[];
}

export interface DiagnosisStreamState<TResult extends DiagnosisResultBase> {
  result: TResult | null;
  progress: DiagnosisProgress;
}

export type DiagnosisStartPayload = Record<string, unknown>;

export function createInitialDiagnosisProgress(): DiagnosisProgress {
  return {
    total: 0,
    completed: 0,
    success: 0,
    failed: 0,
    timedOut: false,
  };
}

export function createFailedDiagnosisProgress(): DiagnosisProgress {
  return {
    total: 1,
    completed: 1,
    success: 0,
    failed: 1,
    timedOut: false,
  };
}

export function createInitialDiagnosisStreamState<
  TResult extends DiagnosisResultBase,
>(result: TResult | null = null): DiagnosisStreamState<TResult> {
  return {
    result,
    progress: createInitialDiagnosisProgress(),
  };
}

export function normalizeDiagnosisProgress(
  progress: DiagnosisProgressInput,
): DiagnosisProgress {
  return {
    total: progress.total,
    completed: progress.completed,
    success: progress.success,
    failed: progress.failed,
    timedOut: Boolean(progress.timedOut),
  };
}

export function summarizeDiagnosisResultsProgress(
  results: readonly DiagnosisEntry[],
  timedOut = false,
): DiagnosisProgress {
  const success = results.filter((item) => item.success === true).length;

  return {
    total: results.length,
    completed: results.length,
    success,
    failed: results.length - success,
    timedOut,
  };
}

export function getDiagnosisSummaryCounts(
  results: readonly DiagnosisEntry[],
  progress: DiagnosisProgress,
): DiagnosisSummaryCounts {
  const useProgressCounts = progress.completed > 0 || progress.total > 0;

  return {
    total: progress.total > 0 ? progress.total : results.length,
    success: useProgressCounts
      ? progress.success
      : results.filter((item) => item.success === true).length,
    failed: useProgressCounts
      ? progress.failed
      : results.filter((item) => item.success !== true).length,
  };
}

export function getDiagnosisQualityDisplay(
  averageTime?: number,
  packetLoss?: number,
): DiagnosisQualityDisplay | null {
  if (averageTime === undefined || packetLoss === undefined) {
    return null;
  }

  if (averageTime < 30 && packetLoss === 0) {
    return { text: "优秀", color: "success" };
  }

  if (averageTime < 50 && packetLoss === 0) {
    return { text: "很好", color: "success" };
  }

  if (averageTime < 100 && packetLoss < 1) {
    return { text: "良好", color: "primary" };
  }

  if (averageTime < 150 && packetLoss < 2) {
    return { text: "一般", color: "warning" };
  }

  if (averageTime < 200 && packetLoss < 5) {
    return { text: "较差", color: "warning" };
  }

  return { text: "很差", color: "danger" };
}

export function pickDiagnosisLabel(value: unknown, fallback: string): string {
  return typeof value === "string" && value.trim() !== "" ? value : fallback;
}

export function isSameDiagnosisEntry(
  a: DiagnosisEntry,
  b: DiagnosisEntry,
): boolean {
  return (
    a.description === b.description &&
    a.nodeId === b.nodeId &&
    a.targetIp === b.targetIp &&
    a.targetPort === b.targetPort
  );
}

export function mergeDiagnosisStartResults(
  prevResults: readonly DiagnosisEntry[] | undefined,
  payloadItems: unknown,
): DiagnosisEntry[] {
  if (Array.isArray(payloadItems) && payloadItems.length > 0) {
    return (payloadItems as DiagnosisEntry[]).map((item) => ({ ...item }));
  }

  return prevResults ? prevResults.map((item) => ({ ...item })) : [];
}

export function applyDiagnosisStartProgress(
  prev: DiagnosisProgress,
  payloadTotal: unknown,
): DiagnosisProgress {
  if (
    payloadTotal === null ||
    payloadTotal === undefined ||
    payloadTotal === ""
  ) {
    return prev;
  }

  const startTotal = Number(payloadTotal);

  if (!Number.isFinite(startTotal) || startTotal < 0) {
    return prev;
  }

  return {
    ...prev,
    total: startTotal,
  };
}

export function mergeDiagnosisResultItem(
  prevResults: readonly DiagnosisEntry[] | undefined,
  incoming: DiagnosisEntry,
): DiagnosisEntry[] {
  const nextResults = prevResults ? [...prevResults] : [];
  const mergedItem: DiagnosisEntry = {
    ...incoming,
    diagnosing: false,
  };
  const existingIndex = nextResults.findIndex((item) =>
    isSameDiagnosisEntry(item, incoming),
  );

  if (existingIndex >= 0) {
    nextResults[existingIndex] = mergedItem;
  } else {
    nextResults.push(mergedItem);
  }

  return nextResults;
}

export function finalizeIncompleteDiagnosisEntries(
  results: readonly DiagnosisEntry[],
  message: string,
): { results: DiagnosisEntry[]; changed: boolean } {
  let changed = false;
  const nextResults = results.map((item) => {
    if (!item.diagnosing) {
      return item;
    }
    changed = true;

    return {
      ...item,
      diagnosing: false,
      success: false,
      message,
    };
  });

  return { results: nextResults, changed };
}

export function applyDiagnosisStreamStart<TResult extends DiagnosisResultBase>(
  prev: DiagnosisStreamState<TResult>,
  payload: DiagnosisStartPayload,
  buildResult: (
    prevResult: TResult | null,
    payload: DiagnosisStartPayload,
    results: DiagnosisEntry[],
    timestamp: number,
  ) => TResult,
  now = Date.now(),
): DiagnosisStreamState<TResult> {
  const results = mergeDiagnosisStartResults(
    prev.result?.results,
    payload.items,
  );

  return {
    result: buildResult(prev.result, payload, results, now),
    progress: applyDiagnosisStartProgress(prev.progress, payload.total),
  };
}

export function applyDiagnosisStreamItem<TResult extends DiagnosisResultBase>(
  prev: DiagnosisStreamState<TResult>,
  incoming: DiagnosisEntry,
  progress: DiagnosisProgressInput,
  createEmpty: (timestamp: number) => TResult,
  now = Date.now(),
): DiagnosisStreamState<TResult> {
  const base = prev.result ?? createEmpty(now);

  return {
    result: {
      ...base,
      timestamp: now,
      results: mergeDiagnosisResultItem(base.results, incoming),
    },
    progress: normalizeDiagnosisProgress(progress),
  };
}

export function applyDiagnosisStreamDone<TResult extends DiagnosisResultBase>(
  prev: DiagnosisStreamState<TResult>,
  progress: DiagnosisProgressInput,
): DiagnosisStreamState<TResult> {
  return {
    ...prev,
    progress: normalizeDiagnosisProgress(progress),
  };
}

export function applyDiagnosisStreamInterrupted<
  TResult extends DiagnosisResultBase,
>(
  prev: DiagnosisStreamState<TResult>,
  message: string,
  timedOut = false,
  now = Date.now(),
): DiagnosisStreamState<TResult> {
  const nextTimedOut = Boolean(timedOut || prev.progress.timedOut);

  if (!prev.result) {
    return nextTimedOut === prev.progress.timedOut
      ? prev
      : {
          ...prev,
          progress: { ...prev.progress, timedOut: nextTimedOut },
        };
  }

  const { results, changed } = finalizeIncompleteDiagnosisEntries(
    prev.result.results,
    message,
  );

  if (!changed) {
    return nextTimedOut === prev.progress.timedOut
      ? prev
      : {
          ...prev,
          progress: { ...prev.progress, timedOut: nextTimedOut },
        };
  }

  const summarized = summarizeDiagnosisResultsProgress(results, nextTimedOut);

  return {
    result: {
      ...prev.result,
      timestamp: now,
      results,
    },
    progress: {
      ...summarized,
      total: Math.max(prev.progress.total, summarized.total),
    },
  };
}

export function applyDiagnosisFallbackSuccess<
  TResult extends DiagnosisResultBase,
>(resultData: TResult): DiagnosisStreamState<TResult> {
  return {
    result: resultData,
    progress: summarizeDiagnosisResultsProgress(resultData.results),
  };
}

export function applyDiagnosisFallbackFailure<
  TResult extends DiagnosisResultBase,
>(fallbackResult: TResult): DiagnosisStreamState<TResult> {
  return {
    result: fallbackResult,
    progress: createFailedDiagnosisProgress(),
  };
}
