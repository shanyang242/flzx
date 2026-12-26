import type { AgentOverview, AgentStatus, updateAgent } from "@/api";

const stableVersion = /^(?:0|[1-9]\d{0,8})(?:\.(?:0|[1-9]\d{0,8})){2}$/;

export function newerVersion(target: string, current: string) {
  if (!stableVersion.test(target) || !stableVersion.test(current)) return false;
  const parts = current.split(".").map(Number);

  for (const [i, n] of target.split(".").map(Number).entries()) {
    if (n !== parts[i]) return n > parts[i];
  }

  return false;
}

export const inProgress: Partial<Record<AgentStatus["phase"], string>> = {
  downloading: "正在下载",
  verifying: "正在校验",
  restarting: "正在重启",
  checking: "正在检查",
};

const jobTimeout = 6 * 60_000;

// A restart removes the socket's cached capability and job until the first
// report arrives. Preserve observed jobs across list/dialog handoffs.
export class AgentJobs {
  private pending = new Map<number, { agent: AgentStatus; until: number }>();

  watch(agent: AgentStatus) {
    if (!agent?.jobId || !inProgress[agent.phase]) return;
    const last = this.pending.get(agent.id);
    const until =
      last?.agent.jobId === agent.jobId ? last.until : Date.now() + jobTimeout;

    this.pending.set(agent.id, { agent, until });
  }

  observe(snapshot: AgentOverview, selected?: number[], now = Date.now()) {
    const rows = new Map(snapshot.nodes.map((n) => [n.id, n]));

    for (const [id, { agent, until }] of this.pending) {
      const current = rows.get(id);

      if (
        current?.jobId === agent.jobId &&
        ["failed", "rolled_back", "succeeded"].includes(current.phase)
      ) {
        this.pending.delete(id);
        continue;
      }
      if (now >= until) {
        this.pending.delete(id);
        if (selected?.includes(id))
          throw new Error("更新结果尚未确认，请稍后刷新核对。");
        continue;
      }
      if (!current?.jobId || !inProgress[current.phase]) {
        rows.set(id, { ...agent, phase: "restarting" });
      }
    }
    for (const row of rows.values()) this.watch(row);

    return { ...snapshot, nodes: Array.from(rows.values()) };
  }
}

/** The list shows exceptions and updates. The dialog also explains skipped rows. */
export function updateLabel(agent: AgentStatus, target: string) {
  const phase = inProgress[agent.phase];

  if (phase) return phase;
  if (agent.phase === "failed") return "更新失败";
  if (agent.phase === "rolled_back") return "已自动回退";
  if (!newerVersion(target, agent.version)) return "";

  return agent.supported && agent.mode === "script" ? "可升级" : "手动更新";
}

export function skipReason(
  agent: AgentStatus | undefined,
  online: boolean,
  target: string,
  rollback: boolean,
) {
  if (!online) return "已离线";
  if (!agent) return "状态未知";
  if (inProgress[agent.phase]) return "更新中";
  if (!rollback && target === agent.version && target) return "已是目标版本";
  if (!rollback && newerVersion(agent.version, target)) return "当前版本更高";
  if (agent.mode === "docker") return "Docker 手动更新";
  if (!agent.supported || agent.mode !== "script") return "需手动更新";
  if (rollback) {
    return newerVersion(agent.version, target) &&
      agent.previousVersion === target
      ? ""
      : "无可用备份";
  }
  if (!target) return "未固定目标版本";

  return newerVersion(target, agent.version) ? "" : "版本不支持";
}

export interface AgentStep {
  id: number;
  name: string;
  agent: AgentStatus;
}

export type AgentProgress = { label: string; done?: boolean };

interface QueueOptions {
  signal: AbortSignal;
  start: typeof updateAgent;
  read: () => Promise<AgentOverview>;
  report: (id: number, progress: AgentProgress) => void;
  pause?: () => Promise<void>;
}

/**
 * The queue lives only in the open dialog. An accepted command is not a
 * completed upgrade. Only a fresh receipt for this job can unlock the next row.
 */
export async function runAgentUpdates(
  steps: AgentStep[],
  action: "upgrade" | "rollback",
  target: string,
  {
    signal,
    start,
    read,
    report,
    pause = () => new Promise<void>((resolve) => setTimeout(resolve, 2000)),
  }: QueueOptions,
) {
  for (const { id, name, agent } of steps) {
    if (signal.aborted) return;
    report(id, { label: "正在提交" });
    const result = await start(id, action, target);

    if (signal.aborted) return;
    if (result.code !== 0) {
      throw new Error(
        result.transportError
          ? `${name} 的请求结果未知，请刷新核对`
          : result.msg || "未能提交更新",
      );
    }
    const job = result.data;

    if (
      job?.id !== id ||
      !job.jobId ||
      job.jobId === agent.jobId ||
      job.targetVersion !== target
    ) {
      throw new Error(`${name} 的任务信息不匹配，请刷新核对`);
    }
    const deadline = Date.now() + jobTimeout;

    report(id, { label: inProgress[job.phase] || "等待确认" });
    while (!signal.aborted) {
      await pause();
      if (signal.aborted) return;
      const next = await read();

      if (signal.aborted) return;
      if (Date.now() >= deadline)
        throw new Error(`${name} 的结果尚未确认，请稍后核对版本`);
      const status = next.nodes.find((row) => row.id === id);

      // A reconnect may briefly expose a previous receipt or an empty cache.
      if (!status?.jobId || status.jobId === agent.jobId) {
        report(id, { label: "等待节点回连" });
        continue;
      }
      if (status.jobId !== job.jobId) {
        throw new Error(`${name} 已有其他任务，请重新核对`);
      }
      if (status.phase === "failed" || status.phase === "rolled_back") {
        const outcome =
          status.phase === "rolled_back" ? "更新失败，已自动回退" : "更新失败";

        throw new Error(
          `${name} ${outcome}${status.message ? "。" + status.message : ""}`,
        );
      }
      if (
        status.phase === "succeeded" &&
        status.version === target &&
        status.targetVersion === target
      ) {
        report(id, {
          label: action === "rollback" ? "已回退" : "已升级",
          done: true,
        });
        break;
      }
      report(id, { label: inProgress[status.phase] || "等待版本确认" });
    }
  }
}
