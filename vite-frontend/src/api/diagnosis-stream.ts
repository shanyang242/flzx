import type { TunnelDiagnosisApiItem } from "@/api/types";
import type {
  DiagnosisProgressInput,
  DiagnosisStreamFetchResult,
  DiagnosisStreamItemEventPayload,
} from "@/utils/diagnosis";

import axios from "axios";

import { IS_DEMO } from "@/demo";
import { executeDiagnosisStreamFetch } from "@/utils/diagnosis";
import { clearSession } from "@/utils/session";

const DIAGNOSIS_STREAM_TIMEOUT_MS = 2 * 60 * 1000;

type RawObject = Record<string, unknown>;

export type DiagnosisStreamProgress = DiagnosisProgressInput;
export type DiagnosisStreamItemPayload =
  DiagnosisStreamItemEventPayload<TunnelDiagnosisApiItem>;
export type DiagnosisStreamRunResult = DiagnosisStreamFetchResult;

interface DiagnosisStreamCallbacks {
  onStart?: (payload: RawObject) => void;
  onItem: (payload: DiagnosisStreamItemPayload) => void;
  onDone?: (payload: DiagnosisStreamProgress) => void;
  onError?: (message: string) => void;
}

interface RunDiagnosisStreamOptions extends DiagnosisStreamCallbacks {
  path: string;
  body: RawObject;
  signal?: AbortSignal;
}

const resolveApiPath = (path: string): string => {
  const normalizedPath = path.replace(/^\//, "");
  const baseURL = axios.defaults.baseURL || "/api/v1/";
  const normalizedBase = baseURL.endsWith("/") ? baseURL : `${baseURL}/`;

  return `${normalizedBase}${normalizedPath}`;
};

const isStreamSupported = (): boolean => {
  // The online demo answers through axios only (no streaming).
  return (
    !IS_DEMO &&
    typeof window !== "undefined" &&
    typeof fetch === "function" &&
    typeof TextDecoder !== "undefined"
  );
};

const handleTokenExpired = () => {
  clearSession();
  if (window.location.pathname !== "/") {
    window.location.href = "/";
  }
};

const handlePasswordChangeRequired = () => {
  if (window.location.pathname !== "/change-password") {
    window.location.href = "/change-password";
  }
};

const runDiagnosisStream = async ({
  path,
  body,
  signal,
  onStart,
  onItem,
  onDone,
  onError,
}: RunDiagnosisStreamOptions): Promise<DiagnosisStreamRunResult> => {
  if (!isStreamSupported()) {
    return {
      fallback: true,
      completed: false,
      timedOut: false,
      receivedItems: 0,
    };
  }

  return executeDiagnosisStreamFetch<TunnelDiagnosisApiItem>({
    url: resolveApiPath(path),
    body,
    signal,
    timeoutMs: DIAGNOSIS_STREAM_TIMEOUT_MS,
    onStart,
    onItem,
    onDone,
    onError,
    onUnauthorized: handleTokenExpired,
    onPasswordChangeRequired: handlePasswordChangeRequired,
  });
};

export const diagnoseTunnelStream = (
  tunnelId: number,
  callbacks: DiagnosisStreamCallbacks,
  signal?: AbortSignal,
) => {
  return runDiagnosisStream({
    path: "/tunnel/diagnose/stream",
    body: { tunnelId },
    signal,
    ...callbacks,
  });
};

export const diagnoseForwardStream = (
  forwardId: number,
  callbacks: DiagnosisStreamCallbacks,
  signal?: AbortSignal,
) => {
  return runDiagnosisStream({
    path: "/forward/diagnose/stream",
    body: { forwardId },
    signal,
    ...callbacks,
  });
};
