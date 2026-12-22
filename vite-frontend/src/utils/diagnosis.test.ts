import type { DiagnosisEntry } from "./diagnosis.ts";

import test from "node:test";
import assert from "node:assert/strict";

import {
  applyDiagnosisFallbackFailure,
  applyDiagnosisFallbackSuccess,
  applyDiagnosisStartProgress,
  applyDiagnosisStreamDone,
  applyDiagnosisStreamInterrupted,
  applyDiagnosisStreamItem,
  applyDiagnosisStreamStart,
  createInitialDiagnosisProgress,
  createInitialDiagnosisStreamState,
  getDiagnosisQualityDisplay,
  getDiagnosisSummaryCounts,
  mergeDiagnosisResultItem,
  mergeDiagnosisStartResults,
  pickDiagnosisLabel,
  summarizeDiagnosisResultsProgress,
} from "./diagnosis.ts";

interface ForwardResultSample {
  forwardName: string;
  timestamp: number;
  results: DiagnosisEntry[];
}

interface TunnelResultSample {
  tunnelName: string;
  tunnelType: string;
  timestamp: number;
  results: DiagnosisEntry[];
}

const makePlaceholder = (
  overrides: Partial<DiagnosisEntry> = {},
): DiagnosisEntry => ({
  success: false,
  diagnosing: true,
  description: "入口节点 -> 目标",
  nodeName: "Node-A",
  nodeId: "1",
  targetIp: "203.0.113.10",
  targetPort: 443,
  message: "诊断中...",
  ...overrides,
});

test("start event initializes placeholder results, metadata, and total count", () => {
  const initialForward = createInitialDiagnosisStreamState<ForwardResultSample>(
    {
      forwardName: "本地转发名",
      timestamp: 100,
      results: [],
    },
  );
  const startItems = [
    makePlaceholder({ nodeId: "1", targetPort: 443 }),
    makePlaceholder({ nodeId: "2", nodeName: "Node-B", targetPort: 8443 }),
  ];

  const startedForward = applyDiagnosisStreamStart(
    initialForward,
    { forwardName: "服务端转发名", total: 2, items: startItems },
    (_prev, payload, results, timestamp) => ({
      forwardName: pickDiagnosisLabel(payload.forwardName, "本地转发名"),
      timestamp,
      results,
    }),
    200,
  );

  assert.equal(startedForward.result?.forwardName, "服务端转发名");
  assert.equal(startedForward.result?.timestamp, 200);
  assert.equal(startedForward.result?.results.length, 2);
  assert.notEqual(startedForward.result?.results[0], startItems[0]);
  assert.deepEqual(startedForward.progress, {
    total: 2,
    completed: 0,
    success: 0,
    failed: 0,
    timedOut: false,
  });

  // Blank names fall back cleanly and missing items preserve prior results.
  const initialTunnel = createInitialDiagnosisStreamState<TunnelResultSample>({
    tunnelName: "本地隧道",
    tunnelType: "端口转发",
    timestamp: 100,
    results: [makePlaceholder({ nodeId: "9" })],
  });

  const startedTunnel = applyDiagnosisStreamStart(
    initialTunnel,
    { tunnelName: "   ", tunnelType: "", total: "bad", items: [] },
    (_prev, payload, results, timestamp) => ({
      tunnelName: pickDiagnosisLabel(payload.tunnelName, "本地隧道"),
      tunnelType: pickDiagnosisLabel(payload.tunnelType, "端口转发"),
      timestamp,
      results,
    }),
    300,
  );

  assert.equal(startedTunnel.result?.tunnelName, "本地隧道");
  assert.equal(startedTunnel.result?.tunnelType, "端口转发");
  assert.equal(startedTunnel.result?.results.length, 1);
  assert.equal(startedTunnel.result?.results[0].nodeId, "9");
  assert.equal(startedTunnel.progress.total, 0);
});

test("start progress accepts zero and numeric values while ignoring invalid totals", () => {
  const prev = {
    ...createInitialDiagnosisProgress(),
    total: 3,
  };

  assert.equal(applyDiagnosisStartProgress(prev, 0).total, 0);
  assert.equal(applyDiagnosisStartProgress(prev, "5").total, 5);
  assert.equal(applyDiagnosisStartProgress(prev, undefined).total, 3);
  assert.equal(applyDiagnosisStartProgress(prev, null).total, 3);
  assert.equal(applyDiagnosisStartProgress(prev, "").total, 3);
  assert.equal(applyDiagnosisStartProgress(prev, -1).total, 3);
  assert.equal(applyDiagnosisStartProgress(prev, Number.NaN).total, 3);
  assert.equal(
    applyDiagnosisStartProgress(prev, Number.POSITIVE_INFINITY).total,
    3,
  );
  assert.deepEqual(mergeDiagnosisStartResults(undefined, null), []);
});

test("item arrival replaces placeholders in order, updates same item in place, and distinguishes different keys", () => {
  const placeholderA = makePlaceholder({
    nodeId: "1",
    targetIp: "203.0.113.10",
    targetPort: 443,
  });
  const placeholderB = makePlaceholder({
    nodeId: "2",
    nodeName: "Node-B",
    targetIp: "203.0.113.10",
    targetPort: 443,
  });

  let state = createInitialDiagnosisStreamState<ForwardResultSample>({
    forwardName: "Web",
    timestamp: 100,
    results: [placeholderA, placeholderB],
  });
  const createEmpty = (timestamp: number): ForwardResultSample => ({
    forwardName: "Web",
    timestamp,
    results: [],
  });

  // Second placeholder arrives first -> stays at index 1, placeholderA stays diagnosing.
  state = applyDiagnosisStreamItem(
    state,
    {
      ...placeholderB,
      diagnosing: true,
      success: true,
      averageTime: 42,
      packetLoss: 0,
      message: "ok",
    },
    { total: 2, completed: 1, success: 1, failed: 0 },
    createEmpty,
    200,
  );

  assert.equal(state.result?.results.length, 2);
  assert.equal(state.result?.results[0].diagnosing, true);
  assert.equal(state.result?.results[1].diagnosing, false);
  assert.equal(state.result?.results[1].averageTime, 42);
  assert.equal(placeholderB.diagnosing, true);

  // Same item arrives again with updated metrics -> updates in place without duplicating.
  state = applyDiagnosisStreamItem(
    state,
    {
      ...placeholderB,
      success: true,
      averageTime: 25,
      packetLoss: 0,
      message: "refreshed",
    },
    { total: 2, completed: 1, success: 1, failed: 0 },
    createEmpty,
    250,
  );

  assert.equal(state.result?.results.length, 2);
  assert.equal(state.result?.results[1].averageTime, 25);
  assert.equal(state.result?.results[1].message, "refreshed");

  // Same node & IP but different targetPort -> treated as distinct entry and appended.
  state = applyDiagnosisStreamItem(
    state,
    makePlaceholder({
      nodeId: "2",
      nodeName: "Node-B",
      targetIp: "203.0.113.10",
      targetPort: 8443,
      success: false,
      message: "connection refused",
    }),
    { total: 3, completed: 2, success: 1, failed: 1 },
    createEmpty,
    300,
  );

  assert.equal(state.result?.results.length, 3);
  assert.equal(state.result?.results[2].targetPort, 8443);
  assert.equal(state.result?.results[2].diagnosing, false);
  assert.equal(state.result?.results[2].success, false);

  // Merging into undefined result initializes base cleanly.
  const fromNull = applyDiagnosisStreamItem(
    createInitialDiagnosisStreamState<ForwardResultSample>(),
    { ...placeholderA, success: true, averageTime: 15, packetLoss: 0 },
    { total: 1, completed: 1, success: 1, failed: 0 },
    createEmpty,
    400,
  );

  assert.equal(fromNull.result?.forwardName, "Web");
  assert.equal(fromNull.result?.results.length, 1);
  assert.equal(fromNull.result?.results[0].diagnosing, false);
  assert.equal(mergeDiagnosisResultItem(undefined, placeholderA).length, 1);
});

test("done event updates final progress including timedOut flag", () => {
  const initial = createInitialDiagnosisStreamState<TunnelResultSample>({
    tunnelName: "HK-Edge",
    tunnelType: "端口转发",
    timestamp: 100,
    results: [
      {
        ...makePlaceholder(),
        diagnosing: false,
        success: true,
        averageTime: 22,
        packetLoss: 0,
      },
    ],
  });

  const doneNormal = applyDiagnosisStreamDone(initial, {
    total: 1,
    completed: 1,
    success: 1,
    failed: 0,
  });

  assert.deepEqual(doneNormal.progress, {
    total: 1,
    completed: 1,
    success: 1,
    failed: 0,
    timedOut: false,
  });

  const doneTimedOut = applyDiagnosisStreamDone(initial, {
    total: 2,
    completed: 2,
    success: 1,
    failed: 1,
    timedOut: true,
  });

  assert.equal(doneTimedOut.progress.timedOut, true);
  assert.equal(doneTimedOut.progress.failed, 1);
});

test("interrupted or timed-out stream finalizes pending placeholders while preserving finished items", () => {
  const finishedEntry: DiagnosisEntry = {
    ...makePlaceholder({ nodeId: "1" }),
    diagnosing: false,
    success: true,
    averageTime: 18,
    packetLoss: 0,
  };
  const pendingEntry = makePlaceholder({
    nodeId: "2",
    nodeName: "Node-B",
  });

  const midStream = {
    result: {
      forwardName: "Relay",
      timestamp: 100,
      results: [finishedEntry, pendingEntry],
    },
    progress: {
      total: 2,
      completed: 1,
      success: 1,
      failed: 0,
      timedOut: false,
    },
  };

  const interrupted = applyDiagnosisStreamInterrupted(
    midStream,
    "流式诊断中断",
    false,
    500,
  );

  assert.equal(interrupted.result?.timestamp, 500);
  assert.equal(interrupted.result?.results[0].success, true);
  assert.equal(interrupted.result?.results[0].diagnosing, false);
  assert.equal(interrupted.result?.results[1].diagnosing, false);
  assert.equal(interrupted.result?.results[1].success, false);
  assert.equal(interrupted.result?.results[1].message, "流式诊断中断");
  assert.deepEqual(interrupted.progress, {
    total: 2,
    completed: 2,
    success: 1,
    failed: 1,
    timedOut: false,
  });

  // Client-side timeout marks pending items failed and raises timedOut flag.
  const timedOut = applyDiagnosisStreamInterrupted(
    midStream,
    "诊断超时",
    true,
    600,
  );

  assert.equal(timedOut.result?.results[1].message, "诊断超时");
  assert.equal(timedOut.progress.timedOut, true);
  assert.equal(timedOut.progress.failed, 1);

  // If no pending placeholders remain, interruption leaves results untouched.
  const alreadyDone = applyDiagnosisStreamInterrupted(
    interrupted,
    "ignored",
    false,
    700,
  );

  assert.equal(alreadyDone, interrupted);
});

test("fallback success and failure states compute accurate progress and summary counts", () => {
  const successState = applyDiagnosisFallbackSuccess<TunnelResultSample>({
    tunnelName: "SG-1",
    tunnelType: "端口转发",
    timestamp: 100,
    results: [
      { ...makePlaceholder({ nodeId: "1" }), diagnosing: false, success: true },
      {
        ...makePlaceholder({ nodeId: "2" }),
        diagnosing: false,
        success: false,
      },
      { ...makePlaceholder({ nodeId: "3" }), diagnosing: false, success: true },
    ],
  });

  assert.deepEqual(successState.progress, {
    total: 3,
    completed: 3,
    success: 2,
    failed: 1,
    timedOut: false,
  });

  const failureState = applyDiagnosisFallbackFailure<ForwardResultSample>({
    forwardName: "Broken",
    timestamp: 200,
    results: [
      {
        success: false,
        description: "网络错误",
        nodeName: "-",
        nodeId: "-",
        targetIp: "203.0.113.10",
        message: "无法连接到服务器",
      },
    ],
  });

  assert.deepEqual(failureState.progress, {
    total: 1,
    completed: 1,
    success: 0,
    failed: 1,
    timedOut: false,
  });

  // Summary counts prefer live stream progress when available and fall back to result list otherwise.
  assert.deepEqual(
    getDiagnosisSummaryCounts(successState.result!.results, {
      total: 5,
      completed: 2,
      success: 1,
      failed: 1,
      timedOut: false,
    }),
    { total: 5, success: 1, failed: 1 },
  );
  assert.deepEqual(
    getDiagnosisSummaryCounts(
      successState.result!.results,
      createInitialDiagnosisProgress(),
    ),
    { total: 3, success: 2, failed: 1 },
  );
  assert.deepEqual(summarizeDiagnosisResultsProgress([]), {
    total: 0,
    completed: 0,
    success: 0,
    failed: 0,
    timedOut: false,
  });
});

test("quality display matches latency and packet loss thresholds", () => {
  assert.equal(getDiagnosisQualityDisplay(undefined, 0), null);
  assert.equal(getDiagnosisQualityDisplay(20, undefined), null);
  assert.deepEqual(getDiagnosisQualityDisplay(29.9, 0), {
    text: "优秀",
    color: "success",
  });
  assert.deepEqual(getDiagnosisQualityDisplay(30, 0), {
    text: "很好",
    color: "success",
  });
  assert.deepEqual(getDiagnosisQualityDisplay(80, 0.5), {
    text: "良好",
    color: "primary",
  });
  assert.deepEqual(getDiagnosisQualityDisplay(120, 1.5), {
    text: "一般",
    color: "warning",
  });
  assert.deepEqual(getDiagnosisQualityDisplay(180, 3), {
    text: "较差",
    color: "warning",
  });
  assert.deepEqual(getDiagnosisQualityDisplay(220, 0), {
    text: "很差",
    color: "danger",
  });
  assert.deepEqual(getDiagnosisQualityDisplay(20, 5), {
    text: "很差",
    color: "danger",
  });
});
