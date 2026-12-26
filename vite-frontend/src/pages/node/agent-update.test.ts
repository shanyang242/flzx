import type { AgentStatus } from "@/api";

import test from "node:test";
import assert from "node:assert/strict";

import {
  AgentJobs,
  newerVersion,
  runAgentUpdates,
  skipReason,
} from "./agent-update.ts";

const target = "1.10.0";
const node = (id: number): AgentStatus => ({
  id,
  phase: "idle",
  mode: "script",
  supported: true,
  version: "1.9.0",
  previousVersion: "",
  jobId: "old",
  targetVersion: "",
  message: "",
});

test("only online, supported script nodes with an older stable version qualify", () => {
  const agent = node(1);

  assert.equal(skipReason(agent, true, target, false), "");
  assert.ok(skipReason({ ...agent, mode: "docker" }, true, target, false));
  assert.ok(skipReason({ ...agent, supported: false }, true, target, false));
  assert.ok(skipReason({ ...agent, phase: "checking" }, true, target, false));
  assert.ok(skipReason(agent, false, target, false));
  assert.ok(skipReason(agent, true, target, true));
  assert.equal(
    skipReason({ ...agent, previousVersion: "1.8.0" }, true, "1.8.0", true),
    "",
  );
  for (const version of [
    "",
    "1.9.0",
    "1.8.1",
    "1.010.0",
    "1.10.0-beta",
    "2.0.0000000001",
  ]) {
    assert.equal(newerVersion(version, agent.version), false);
  }
});

function queue(emissions: Array<Partial<AgentStatus>>) {
  const controller = new AbortController();
  const calls: number[] = [];
  const finished: number[] = [];
  const steps = [1, 2].map((id) => ({
    id,
    name: "demo" + id,
    agent: node(id),
  }));

  const run = () =>
    runAgentUpdates(steps, "upgrade", target, {
      signal: controller.signal,
      start: async (id) => {
        calls.push(id);

        return {
          code: 0,
          msg: "",
          data: {
            ...node(id),
            phase: "downloading",
            jobId: "job" + id,
            targetVersion: target,
          },
        };
      },
      pause: async () => {},
      read: async () => {
        const value = emissions.shift();

        assert.ok(value, "unexpected read");

        return {
          targetTag: target,
          targetVersion: target,
          manualCommand: "",
          nodes: [
            {
              ...node(1),
              phase: "succeeded",
              version: target,
              targetVersion: target,
              jobId: "job1",
              ...value,
            },
          ],
        };
      },
      report: (id, state) => {
        if (state.done) finished.push(id);
      },
    });

  return { calls, finished, run, controller };
}

test("a stale or unconfirmed receipt cannot release the next node", async () => {
  const task = queue([
    { jobId: "old" },
    { jobId: "" },
    { phase: "checking" },
    { version: "1.9.0" },
    {},
    { id: 2, jobId: "job2" },
  ]);

  await task.run();
  assert.deepEqual(task.calls, [1, 2]);
  assert.deepEqual(task.finished, [1, 2]);
});

test("automatic rollback, failure or a conflicting receipt stops the queue", async () => {
  for (const receipt of [
    { phase: "rolled_back" },
    { phase: "failed" },
    { jobId: "other" },
  ] as const) {
    const task = queue([receipt]);

    await assert.rejects(task.run());
    assert.deepEqual(task.calls, [1]);
    assert.deepEqual(task.finished, []);
  }
});

test("leaving the dialog stops pending submissions", async () => {
  const task = queue([{}, { id: 2, jobId: "job2" }]);
  const pending = task.run();

  task.controller.abort();
  await pending;
  assert.deepEqual(task.calls, [1]);
});

test("an observed restart survives the offline and legacy states until the job completes", () => {
  const jobs = new AgentJobs();
  const report = (rows: AgentStatus[]) => ({
    targetTag: target,
    targetVersion: target,
    manualCommand: "",
    nodes: rows,
  });
  const active: AgentStatus = {
    ...node(1),
    jobId: "pending",
    phase: "downloading",
    targetVersion: target,
  };

  jobs.observe(report([active]));
  assert.equal(jobs.observe(report([]), [1]).nodes[0].phase, "restarting");
  const stale = jobs.observe(
    report([{ ...node(1), jobId: "", supported: false }]),
    [1],
  ).nodes[0];

  assert.equal(stale.jobId, active.jobId);
  assert.equal(skipReason(stale, true, target, false), "更新中");
  const done: AgentStatus = { ...active, phase: "succeeded", version: target };

  assert.deepEqual(jobs.observe(report([done]), [1]).nodes, [done]);
  assert.deepEqual(jobs.observe(report([])).nodes, []);
  jobs.watch(active);
  assert.throws(
    () => jobs.observe(report([]), [1], Date.now() + 7 * 60_000),
    /尚未确认/,
  );
});
