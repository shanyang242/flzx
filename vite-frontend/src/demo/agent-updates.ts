import type { AgentStatus } from "@/api";

// Isolated demo state. No installation commands or remote operations.
const targetVersion = "1.0.6";
const agents = new Map<number, AgentStatus>();
const started = new Map<number, number>();

export function demoAgent(id: number, version: string): AgentStatus {
  const agent: AgentStatus = agents.get(id) ?? {
    id,
    mode: id === 3 ? "docker" : id === 4 ? "unknown" : "script",
    supported: id !== 3 && id !== 4,
    version: id === 6 ? targetVersion : version,
    previousVersion: "",
    jobId: "",
    phase: "idle",
    message: "",
    targetVersion: "",
  };
  const time = started.get(id);

  if (time !== undefined) {
    const elapsed = Date.now() - time;

    if (elapsed < 6000) {
      agent.phase =
        elapsed < 1500
          ? "downloading"
          : elapsed < 3000
            ? "verifying"
            : elapsed < 4500
              ? "restarting"
              : "checking";
    } else {
      started.delete(id);
      agent.previousVersion =
        agent.targetVersion === targetVersion ? agent.version : "";
      agent.version = agent.targetVersion;
      agent.phase = "succeeded";
    }
  }

  agents.set(id, agent);

  return { ...agent };
}

export function demoAgentRequest(
  rows: { id: number; version: string }[],
  request?: { id: number; action: string; targetVersion: string },
) {
  const nodes = rows.map((n) => demoAgent(n.id, n.version));

  if (!request) {
    return {
      code: 0,
      msg: "",
      data: {
        targetVersion,
        targetTag: targetVersion,
        manualCommand: "# 演示环境不会执行更新",
        nodes,
      },
    };
  }
  const agent = nodes.find((row) => row.id === request.id);
  const target =
    request.action === "rollback" ? agent?.previousVersion : targetVersion;

  if (
    !agent?.supported ||
    started.has(agent.id) ||
    !target ||
    request.targetVersion !== target ||
    target === agent.version
  ) {
    return { code: -1, msg: "请重新检查演示节点版本" };
  }
  const updated: AgentStatus = {
    ...agent,
    phase: "downloading",
    targetVersion: target,
    jobId: `demo-${Date.now()}`,
  };

  started.set(agent.id, Date.now());
  agents.set(agent.id, updated);

  return { code: 0, msg: "演示升级", data: { ...updated } };
}
