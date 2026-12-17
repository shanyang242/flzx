import test from "node:test";
import assert from "node:assert/strict";

import {
  runNodeDeletes,
  runOperations,
  runTunnelDeletes,
  runTunnelPreviews,
} from "../../api/batches.ts";

const ids = (count: number) => Array.from({ length: count }, (_, i) => i + 1);
const ok = <T>(data: T) => ({ code: 0, msg: "", data });

test("inconsistent results stop before another write", async () => {
  for (const data of [
    {},
    { successCount: -1, failCount: 101 },
    { successCount: 99, failCount: 0 },
    { successCount: 99, failCount: 1, pendingCount: null },
  ]) {
    let sent = 0;
    const reply = await runOperations(ids(201), async (batch) => {
      sent++;
      if (sent === 1) return ok({ successCount: batch.length, failCount: 0 });
      return ok(data as { successCount: number; failCount: number });
    });
    assert.equal(sent, 2);
    assert.notEqual(reply.code, 0);
    assert.equal(reply.data.successCount, 100);
    assert.match(reply.msg, /1 项未提交/);
  }
  const nodes = await runNodeDeletes([1], async () =>
    ok({ deleted: 1, failed: 0, pending: 1, uninstalled: 1, unsupported: 0 }),
  );
  assert.notEqual(nodes.code, 0);
});

test("preview requires each selected tunnel once, counts and version", async () => {
  for (const list of [[1], [1, 1], [1, 3], [1, 2, 3], [1, 2]]) {
    const reply = await runTunnelPreviews([1, 2], async () =>
      ok({
        tunnelCount: list.length,
        totalForwardCount: 0,
        items: list.map((tunnelId) => ({
          tunnelId,
          tunnelName: "t",
          forwardCount: 0,
          sampleForwards: [],
          previewVersion: list[1] === 2 ? "" : "a".repeat(64),
        })),
      }),
    );
    assert.notEqual(reply.code, 0);
    assert.equal(reply.data.items.length, 0);
  }
});

test("100 IDs stay together, 101 split sequentially after global deduplication", async () => {
  const batches: number[][] = [];
  let inFlight = 0;
  const send = async (batch: number[]) => {
    assert.equal(inFlight++, 0);
    await Promise.resolve();
    batches.push(batch);
    inFlight--;

    return ok({ successCount: batch.length, failCount: 0 });
  };

  assert.equal((await runOperations(ids(100), send)).data.successCount, 100);
  assert.deepEqual(batches, [ids(100)]);
  batches.length = 0;
  const reply = await runOperations([...ids(101), 1, 101], send);

  assert.equal(reply.code, 0);
  assert.equal(reply.data.successCount, 101);
  assert.deepEqual(batches, [ids(100), [101]]);
});

test("partial item results keep failures and offline warnings across batches", async () => {
  const reply = await runOperations(ids(102), async ([id]) =>
    ok({
      successCount: id === 1 ? 98 : 0,
      pendingCount: 1,
      failCount: 1,
      failures: [{ id, reason: "失败" }],
      warnings: [String(id + 1)],
    }),
  );

  assert.equal(reply.code, 0);
  assert.deepEqual(reply.data, {
    successCount: 98,
    failCount: 2,
    pendingCount: 2,
    failures: [
      { id: 1, reason: "失败" },
      { id: 101, reason: "失败" },
    ],
    warnings: ["2", "102"],
  });
});

test("an interrupted batch stops further writes and keeps confirmed results", async () => {
  for (const networkError of [true, false]) {
    const submitted: number[] = [];
    const reply = await runOperations(ids(203), async ([id]) => {
      submitted.push(id);
      if (id === 1) {
        return ok({ successCount: 99, failCount: 1, failures: [{ id }] });
      }
      if (networkError) throw new Error("timeout");

      return {
        code: 403,
        msg: "权限不足",
        data: { successCount: 0, failCount: 0 },
      };
    });

    assert.deepEqual(submitted, [1, 101]);
    assert.equal(reply.code, networkError ? -1 : 403);
    assert.match(
      reply.msg,
      /成功 99 项.*失败 1 项.*100 项结果未确认.*3 项未提交/,
    );
    assert.deepEqual(reply.data.failures, [{ id: 1 }]);
  }
});

test("node deletion and uninstall totals cover each unique node once", async () => {
  const reply = await runNodeDeletes([...ids(101), 1], async (batch) =>
    ok({
      deleted: batch.length - 1,
      failed: 1,
      pending: batch.length - 1,
      uninstalled: 0,
      unsupported: 0,
      warnings: [`blocked ${batch[0]}`],
    }),
  );

  assert.deepEqual(reply.data, {
    deleted: 99,
    failed: 2,
    pending: 99,
    uninstalled: 0,
    unsupported: 0,
    warnings: ["blocked 1", "blocked 101"],
  });
});

test("tunnel preview, target checks and migration totals use the whole selection", async () => {
  const selected = ids(101);
  const preview = await runTunnelPreviews(selected, async (batch) =>
    ok({
      tunnelCount: batch.length,
      totalForwardCount: batch.length * 2,
      items: batch.map((tunnelId) => ({
        tunnelId,
        tunnelName: String(tunnelId),
        previewVersion: "a".repeat(64),
        forwardCount: 2,
        sampleForwards: [],
      })),
    }),
  );

  assert.equal(preview.data.totalForwardCount, 202);
  assert.deepEqual(
    preview.data.items.map((item) => item.tunnelId),
    selected,
  );
  let calls = 0;
  const send = async (batch: number[]) => {
    calls++;

    return ok({
      successCount: batch.length,
      failCount: 0,
      migratedCount: batch.length * 2,
      portAdjustedCount: 1,
      deletedForwardCount: 0,
    });
  };

  const invalid = await runTunnelDeletes(selected, 101, send);

  assert.notEqual(invalid.code, 0);
  assert.equal(calls, 0);
  const valid = await runTunnelDeletes(selected, 102, send);

  assert.equal(calls, 2);
  assert.equal(valid.data.successCount, 101);
  assert.equal(valid.data.migratedCount, 202);
  assert.equal(valid.data.portAdjustedCount, 2);
});
