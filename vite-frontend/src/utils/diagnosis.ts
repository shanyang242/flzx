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
  error?: string | null;
}

export type DiagnosisStartPayload = Record<string, unknown>;

export interface DiagnosisJsonApiError {
  code: number;
  message: string;
  unauthorized: boolean;
  passwordChangeRequired: boolean;
}

export interface DiagnosisStreamItemEventPayload<TItem = DiagnosisEntry> {
  index: number;
  result: TItem;
  progress: DiagnosisProgressInput;
}

export interface DiagnosisStreamFetchCallbacks<TItem = DiagnosisEntry> {
  onStart?: (payload: Record<string, unknown>) => void;
  onItem: (payload: DiagnosisStreamItemEventPayload<TItem>) => void;
  onDone?: (payload: DiagnosisProgressInput) => void;
  onError?: (message: string) => void;
}

export interface DiagnosisStreamFetchResult {
  fallback: boolean;
  completed: boolean;
  timedOut: boolean;
  receivedItems: number;
}

export interface ExecuteDiagnosisStreamFetchOptions<TItem = DiagnosisEntry>
  extends DiagnosisStreamFetchCallbacks<TItem> {
  url: string;
  body: Record<string, unknown>;
  fetchFn?: typeof fetch;
  signal?: AbortSignal;
  timeoutMs?: number;
  onUnauthorized?: () => void;
  onPasswordChangeRequired?: () => void;
}

const DEFAULT_DIAGNOSIS_STREAM_TIMEOUT_MS = 2 * 60 * 1000;
const MAX_SPARSE_DIAGNOSIS_SLOT_INDEX = 512;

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
    error: null,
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

export function isValidDiagnosisItemIndex(index: unknown): index is number {
  return typeof index === "number" && Number.isInteger(index) && index >= 0;
}

export function extractDiagnosisJsonApiError(
  payload: unknown,
  fallbackMessage = "诊断失败",
): DiagnosisJsonApiError | null {
  if (!payload || typeof payload !== "object" || Array.isArray(payload)) {
    return null;
  }

  const record = payload as Record<string, unknown>;

  if (typeof record.type === "string" && record.type.trim() !== "") {
    return null;
  }

  if (
    typeof record.code !== "number" ||
    !Number.isFinite(record.code) ||
    record.code === 0
  ) {
    return null;
  }

  const rawMessage = typeof record.msg === "string" ? record.msg.trim() : "";
  const message = rawMessage || fallbackMessage;

  return {
    code: record.code,
    message,
    unauthorized: record.code === 401,
    passwordChangeRequired:
      record.code === 403 && rawMessage === "请先修改默认用户名和密码",
  };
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

const createPendingSlotPlaceholder = (): DiagnosisEntry => ({
  success: false,
  diagnosing: true,
  description: "诊断中...",
  nodeName: "-",
  nodeId: "-",
  targetIp: "-",
  message: "诊断中...",
});

export function mergeDiagnosisResultItem(
  prevResults: readonly DiagnosisEntry[] | undefined,
  incoming: DiagnosisEntry,
  itemIndex?: number,
): DiagnosisEntry[] {
  const nextResults = prevResults ? [...prevResults] : [];
  const mergedItem: DiagnosisEntry = {
    ...incoming,
    diagnosing: false,
  };

  if (isValidDiagnosisItemIndex(itemIndex)) {
    if (itemIndex < nextResults.length) {
      nextResults[itemIndex] = mergedItem;

      return nextResults;
    }

    if (itemIndex === nextResults.length) {
      nextResults.push(mergedItem);

      return nextResults;
    }

    if (itemIndex < MAX_SPARSE_DIAGNOSIS_SLOT_INDEX) {
      while (nextResults.length < itemIndex) {
        nextResults.push(createPendingSlotPlaceholder());
      }
      nextResults[itemIndex] = mergedItem;

      return nextResults;
    }
  }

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
    error: null,
  };
}

export function applyDiagnosisStreamItem<TResult extends DiagnosisResultBase>(
  prev: DiagnosisStreamState<TResult>,
  incoming: DiagnosisEntry,
  progress: DiagnosisProgressInput,
  createEmpty: (timestamp: number) => TResult,
  now = Date.now(),
  itemIndex?: number,
): DiagnosisStreamState<TResult> {
  const base = prev.result ?? createEmpty(now);

  return {
    result: {
      ...base,
      timestamp: now,
      results: mergeDiagnosisResultItem(base.results, incoming, itemIndex),
    },
    progress: normalizeDiagnosisProgress(progress),
    error: null,
  };
}

export function applyDiagnosisStreamDone<TResult extends DiagnosisResultBase>(
  prev: DiagnosisStreamState<TResult>,
  progress: DiagnosisProgressInput,
  now = Date.now(),
): DiagnosisStreamState<TResult> {
  const normalized = normalizeDiagnosisProgress(progress);

  if (!prev.result || prev.result.results.length === 0) {
    return {
      ...prev,
      progress: normalized,
      error: null,
    };
  }

  const finalMessage = normalized.timedOut ? "诊断超时" : "诊断未返回结果";
  const { results, changed } = finalizeIncompleteDiagnosisEntries(
    prev.result.results,
    finalMessage,
  );

  if (!changed) {
    return {
      ...prev,
      progress: normalized,
      error: null,
    };
  }

  const summarized = summarizeDiagnosisResultsProgress(
    results,
    normalized.timedOut,
  );

  return {
    result: {
      ...prev.result,
      timestamp: now,
      results,
    },
    progress: {
      total: Math.max(normalized.total, summarized.total),
      completed: Math.max(normalized.completed, summarized.completed),
      success: summarized.success,
      failed: Math.max(normalized.failed, summarized.failed),
      timedOut: normalized.timedOut,
    },
    error: null,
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

  if (!prev.result || prev.result.results.length === 0) {
    const resolvedError = message.trim() || "诊断失败";

    return {
      ...prev,
      progress: { ...prev.progress, timedOut: nextTimedOut },
      error: resolvedError,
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
    error: null,
  };
}

export function applyDiagnosisFallbackSuccess<
  TResult extends DiagnosisResultBase,
>(resultData: TResult): DiagnosisStreamState<TResult> {
  return {
    result: resultData,
    progress: summarizeDiagnosisResultsProgress(resultData.results),
    error: null,
  };
}

export function applyDiagnosisFallbackFailure<
  TResult extends DiagnosisResultBase,
>(fallbackResult: TResult): DiagnosisStreamState<TResult> {
  return {
    result: fallbackResult,
    progress: createFailedDiagnosisProgress(),
    error: null,
  };
}

const normalizeStreamEventProgress = (
  payload: unknown,
  fallback: DiagnosisProgressInput,
): DiagnosisProgressInput => {
  if (!payload || typeof payload !== "object") {
    return fallback;
  }
  const candidate = payload as Record<string, unknown>;
  const total = Number(candidate.total);
  const completed = Number(candidate.completed);
  const success = Number(candidate.success);
  const failed = Number(candidate.failed);

  return {
    total: Number.isFinite(total) && total >= 0 ? total : fallback.total,
    completed:
      Number.isFinite(completed) && completed >= 0
        ? completed
        : fallback.completed,
    success:
      Number.isFinite(success) && success >= 0 ? success : fallback.success,
    failed: Number.isFinite(failed) && failed >= 0 ? failed : fallback.failed,
    timedOut:
      typeof candidate.timedOut === "boolean"
        ? candidate.timedOut
        : fallback.timedOut,
  };
};

const combineAbortSignals = (signals: AbortSignal[]): AbortSignal => {
  const controller = new AbortController();
  const onAbort = () => {
    if (!controller.signal.aborted) {
      controller.abort();
    }
  };

  signals.forEach((signal) => {
    if (signal.aborted) {
      onAbort();

      return;
    }
    signal.addEventListener("abort", onAbort, { once: true });
  });

  return controller.signal;
};

const parseStreamErrorMessage = (err: unknown, fallback: string): string => {
  if (err instanceof Error && err.message) {
    return err.message;
  }

  return fallback;
};

export async function executeDiagnosisStreamFetch<TItem = DiagnosisEntry>({
  url,
  body,
  fetchFn = fetch,
  signal,
  timeoutMs = DEFAULT_DIAGNOSIS_STREAM_TIMEOUT_MS,
  onStart,
  onItem,
  onDone,
  onError,
  onUnauthorized,
  onPasswordChangeRequired,
}: ExecuteDiagnosisStreamFetchOptions<TItem>): Promise<DiagnosisStreamFetchResult> {
  let receivedItems = 0;
  let completed = false;
  let timedOut = false;
  let jsonApiErrorHandled = false;
  let currentProgress: DiagnosisProgressInput = {
    total: 0,
    completed: 0,
    success: 0,
    failed: 0,
  };

  const timeoutController = new AbortController();
  const timeoutId = setTimeout(() => {
    timedOut = true;
    timeoutController.abort();
  }, timeoutMs);

  const mergedSignal = signal
    ? combineAbortSignals([timeoutController.signal, signal])
    : timeoutController.signal;

  const dispatchJsonApiError = (apiErr: DiagnosisJsonApiError) => {
    jsonApiErrorHandled = true;
    if (apiErr.unauthorized) {
      onUnauthorized?.();

      return;
    }
    if (apiErr.passwordChangeRequired) {
      onPasswordChangeRequired?.();

      return;
    }
    onError?.(apiErr.message);
  };

  const processLine = (line: string): boolean => {
    if (!line) {
      return true;
    }
    let parsed: Record<string, unknown>;

    try {
      const value = JSON.parse(line) as unknown;

      if (!value || typeof value !== "object" || Array.isArray(value)) {
        return true;
      }
      parsed = value as Record<string, unknown>;
    } catch {
      return true;
    }

    const apiError = extractDiagnosisJsonApiError(parsed, "诊断失败");

    if (apiError) {
      dispatchJsonApiError(apiError);

      return false;
    }

    const eventType =
      typeof parsed.type === "string" ? parsed.type.toLowerCase() : "";

    if (eventType === "start") {
      if (parsed.data && typeof parsed.data === "object") {
        const startData = parsed.data as Record<string, unknown>;
        const startTotal = Number(startData.total);

        if (Number.isFinite(startTotal) && startTotal >= 0) {
          currentProgress = { ...currentProgress, total: startTotal };
        }
        onStart?.(startData);
      }

      return true;
    }

    if (eventType === "item") {
      if (!parsed.data || typeof parsed.data !== "object") {
        return true;
      }
      const itemData = parsed.data as Record<string, unknown>;
      const index = Number(itemData.index);
      const result = itemData.result as TItem | undefined;

      if (!Number.isFinite(index) || !result || typeof result !== "object") {
        return true;
      }
      const progress = normalizeStreamEventProgress(
        itemData.progress,
        currentProgress,
      );

      currentProgress = progress;
      receivedItems += 1;
      onItem({
        index,
        result,
        progress,
      });

      return true;
    }

    if (eventType === "done") {
      completed = true;
      const donePayload =
        parsed.data && typeof parsed.data === "object"
          ? (parsed.data as Record<string, unknown>)
          : {};
      const doneProgress = normalizeStreamEventProgress(
        donePayload.progress ?? donePayload,
        currentProgress,
      );

      if (typeof donePayload.timedOut === "boolean") {
        doneProgress.timedOut = donePayload.timedOut;
        timedOut = donePayload.timedOut;
      }
      currentProgress = doneProgress;
      onDone?.(doneProgress);
    }

    return true;
  };

  try {
    const response = await fetchFn(url, {
      method: "POST",
      credentials: "include",
      headers: {
        "Content-Type": "application/json",
        Accept: "application/x-ndjson, application/json",
        "X-FLZX-Browser": "1",
      },
      body: JSON.stringify(body),
      signal: mergedSignal,
    });

    if (response.status === 401) {
      onUnauthorized?.();

      return {
        fallback: false,
        completed: false,
        timedOut: false,
        receivedItems,
      };
    }

    if (response.status === 404) {
      return {
        fallback: true,
        completed: false,
        timedOut: false,
        receivedItems,
      };
    }

    const contentType = (
      response.headers.get("content-type") || ""
    ).toLowerCase();

    if (
      !response.ok ||
      !response.body ||
      contentType.includes("application/json")
    ) {
      const fallbackMessage = !response.ok
        ? `请求失败(${response.status})`
        : "诊断失败";
      let rawText = "";

      try {
        rawText = await response.text();
      } catch {}

      const trimmedText = rawText.trim();

      if (trimmedText) {
        try {
          const parsedBody = JSON.parse(trimmedText) as unknown;
          const apiErr = extractDiagnosisJsonApiError(
            parsedBody,
            fallbackMessage,
          );

          if (apiErr) {
            dispatchJsonApiError(apiErr);

            return {
              fallback: false,
              completed: false,
              timedOut: false,
              receivedItems,
            };
          }
        } catch {}
      }

      if (!response.ok || !response.body) {
        onError?.(fallbackMessage);

        return {
          fallback: false,
          completed: false,
          timedOut: false,
          receivedItems,
        };
      }

      for (const rawLine of rawText.split("\n")) {
        if (!processLine(rawLine.trim())) {
          break;
        }
      }

      return {
        fallback: false,
        completed,
        timedOut,
        receivedItems,
      };
    }

    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";

    while (true) {
      const { value, done } = await reader.read();

      if (done) {
        break;
      }
      buffer += decoder.decode(value, { stream: true });
      const lines = buffer.split("\n");

      buffer = lines.pop() ?? "";
      for (const rawLine of lines) {
        if (!processLine(rawLine.trim())) {
          try {
            await reader.cancel();
          } catch {}
          buffer = "";
          break;
        }
      }
      if (jsonApiErrorHandled) {
        break;
      }
    }

    if (!jsonApiErrorHandled) {
      const tail = buffer.trim();

      if (tail) {
        processLine(tail);
      }
    }

    if (!jsonApiErrorHandled && !completed && timedOut) {
      const timeoutProgress = {
        ...currentProgress,
        timedOut: true,
      };

      onDone?.(timeoutProgress);
    }

    return {
      fallback: false,
      completed,
      timedOut,
      receivedItems,
    };
  } catch (error) {
    if (timedOut) {
      const timeoutProgress = {
        ...currentProgress,
        timedOut: true,
      };

      onDone?.(timeoutProgress);

      return {
        fallback: false,
        completed: false,
        timedOut: true,
        receivedItems,
      };
    }

    if (signal?.aborted) {
      return {
        fallback: false,
        completed: false,
        timedOut: false,
        receivedItems,
      };
    }

    if (receivedItems === 0) {
      return {
        fallback: true,
        completed: false,
        timedOut: false,
        receivedItems,
      };
    }

    onError?.(parseStreamErrorMessage(error, "流式诊断中断"));

    return {
      fallback: false,
      completed: false,
      timedOut: false,
      receivedItems,
    };
  } finally {
    clearTimeout(timeoutId);
  }
}
