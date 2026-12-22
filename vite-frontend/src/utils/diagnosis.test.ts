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
  executeDiagnosisStreamFetch,
  extractDiagnosisJsonApiError,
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

test("duplicate target entries merge by validated stream index across out-of-order arrival and done cleanup", () => {
  const dup0 = makePlaceholder({
    description: "入口(Node-A)->目标(198.51.100.10:443)",
    nodeId: "1",
    nodeName: "Node-A",
    targetIp: "198.51.100.10",
    targetPort: 443,
  });
  const dup1 = makePlaceholder({
    description: "入口(Node-A)->目标(198.51.100.10:443)",
    nodeId: "1",
    nodeName: "Node-A",
    targetIp: "198.51.100.10",
    targetPort: 443,
  });

  const createEmpty = (timestamp: number): ForwardResultSample => ({
    forwardName: "Admin-Dup",
    timestamp,
    results: [],
  });

  let state = applyDiagnosisStreamStart(
    createInitialDiagnosisStreamState<ForwardResultSample>(createEmpty(100)),
    { forwardName: "Admin-Dup", total: 2, items: [dup0, dup1] },
    (_prev, payload, results, timestamp) => ({
      forwardName: pickDiagnosisLabel(payload.forwardName, "Admin-Dup"),
      timestamp,
      results,
    }),
    150,
  );

  // Second duplicate target (index = 1) completes first (out-of-order).
  state = applyDiagnosisStreamItem(
    state,
    {
      ...dup1,
      success: true,
      averageTime: 31,
      packetLoss: 0,
      message: "连接成功(第2项)",
    },
    { total: 2, completed: 1, success: 1, failed: 0 },
    createEmpty,
    200,
    1,
  );

  assert.equal(state.result?.results.length, 2);
  assert.equal(state.result?.results[0].diagnosing, true);
  assert.equal(state.result?.results[1].diagnosing, false);
  assert.equal(state.result?.results[1].success, true);
  assert.equal(state.result?.results[1].averageTime, 31);

  // First duplicate target (index = 0) completes second without overwriting index 1.
  state = applyDiagnosisStreamItem(
    state,
    {
      ...dup0,
      success: true,
      averageTime: 19,
      packetLoss: 0,
      message: "连接成功(第1项)",
    },
    { total: 2, completed: 2, success: 2, failed: 0 },
    createEmpty,
    250,
    0,
  );

  assert.equal(state.result?.results[0].diagnosing, false);
  assert.equal(state.result?.results[0].averageTime, 19);
  assert.equal(state.result?.results[1].diagnosing, false);
  assert.equal(state.result?.results[1].averageTime, 31);

  // Done event also finalizes any leftover diagnosing row if an item event was dropped.
  const partialWithPending = applyDiagnosisStreamStart(
    createInitialDiagnosisStreamState<ForwardResultSample>(createEmpty(300)),
    { forwardName: "Admin-Dup", total: 2, items: [dup0, dup1] },
    (_prev, _payload, results, timestamp) => ({
      forwardName: "Admin-Dup",
      timestamp,
      results,
    }),
    310,
  );
  const afterSingleItem = applyDiagnosisStreamItem(
    partialWithPending,
    { ...dup0, success: true, averageTime: 20, packetLoss: 0 },
    { total: 2, completed: 1, success: 1, failed: 0 },
    createEmpty,
    320,
    0,
  );
  const doneFinalized = applyDiagnosisStreamDone(
    afterSingleItem,
    { total: 2, completed: 2, success: 1, failed: 1, timedOut: true },
    330,
  );

  assert.equal(doneFinalized.result?.results[0].diagnosing, false);
  assert.equal(doneFinalized.result?.results[0].success, true);
  assert.equal(doneFinalized.result?.results[1].diagnosing, false);
  assert.equal(doneFinalized.result?.results[1].success, false);
  assert.equal(doneFinalized.result?.results[1].message, "诊断超时");
});

test("stream preflight JSON errors stop immediately with message while preserving 404 fallback", async () => {
  assert.deepEqual(
    extractDiagnosisJsonApiError({ code: -1, msg: "隧道配置不完整", ts: 1 }),
    {
      code: -1,
      message: "隧道配置不完整",
      unauthorized: false,
      passwordChangeRequired: false,
    },
  );
  assert.equal(
    extractDiagnosisJsonApiError({ type: "start", data: { total: 2 } }),
    null,
  );
  assert.equal(extractDiagnosisJsonApiError({ code: 0, msg: "ok" }), null);

  for (const preflightPayload of [
    {
      code: -1,
      msg: "隧道配置不完整",
      contentType: "application/json; charset=utf-8",
    },
    {
      code: 429,
      msg: "诊断任务过多，请等待当前诊断完成",
      contentType: "application/json",
    },
    { code: -1, msg: "隧道配置不完整", contentType: "application/x-ndjson" },
  ]) {
    let capturedError = "";
    let itemCount = 0;

    const streamRes = await executeDiagnosisStreamFetch({
      url: "/api/v1/forward/diagnose/stream",
      body: { forwardId: 7 },
      fetchFn: async () =>
        new Response(
          JSON.stringify({
            code: preflightPayload.code,
            msg: preflightPayload.msg,
            ts: 1700000000000,
          }),
          {
            status: 200,
            headers: { "Content-Type": preflightPayload.contentType },
          },
        ),
      onItem: () => {
        itemCount += 1;
      },
      onError: (msg) => {
        capturedError = msg;
      },
    });

    assert.equal(streamRes.fallback, false);
    assert.equal(streamRes.completed, false);
    assert.equal(itemCount, 0);
    assert.equal(capturedError, preflightPayload.msg);

    // Pre-first-event state records explicit error without 0/0/0 active entries.
    const initial = createInitialDiagnosisStreamState<ForwardResultSample>({
      forwardName: "Fwd-1",
      timestamp: 100,
      results: [],
    });
    const failedState = applyDiagnosisStreamInterrupted(
      initial,
      capturedError,
      false,
      200,
    );

    assert.equal(failedState.error, preflightPayload.msg);
    assert.equal(failedState.result?.results.length, 0);
    assert.equal(failedState.progress.total, 0);
  }

  // HTTP 404 still triggers compatible non-stream fallback without firing onError.
  let errorOn404 = "";
  const fallback404 = await executeDiagnosisStreamFetch({
    url: "/api/v1/tunnel/diagnose/stream",
    body: { tunnelId: 3 },
    fetchFn: async () => new Response("not found", { status: 404 }),
    onItem: () => {},
    onError: (msg) => {
      errorOn404 = msg;
    },
  });

  assert.equal(fallback404.fallback, true);
  assert.equal(fallback404.completed, false);
  assert.equal(errorOn404, "");

  // HTTP 200 JSON code=401 triggers unauthorized callback without fallback.
  let unauthorizedCalled = 0;
  const authErrRes = await executeDiagnosisStreamFetch({
    url: "/api/v1/forward/diagnose/stream",
    body: { forwardId: 9 },
    fetchFn: async () =>
      new Response(JSON.stringify({ code: 401, msg: "未登录或token已过期" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    onItem: () => {},
    onUnauthorized: () => {
      unauthorizedCalled += 1;
    },
  });

  assert.equal(authErrRes.fallback, false);
  assert.equal(unauthorizedCalled, 1);
});
