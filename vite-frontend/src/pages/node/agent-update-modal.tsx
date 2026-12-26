import type { AgentOverview, AgentStatus } from "@/api";
import type { Node } from "./types";
import type { AgentProgress, AgentStep } from "./agent-update";

import { useEffect, useRef, useState } from "react";
import {
  ArrowRight,
  ArrowUpCircle,
  CheckCircle2,
  Info,
  Loader2,
  Undo2,
} from "lucide-react";

import {
  AgentJobs,
  inProgress,
  newerVersion,
  runAgentUpdates,
  skipReason,
} from "./agent-update";

import { getAgentStatus, updateAgent } from "@/api";
import { Button } from "@/shadcn-bridge/heroui/button";
import {
  Modal,
  ModalContent,
  ModalHeader,
  ModalBody,
  ModalFooter,
} from "@/shadcn-bridge/heroui/modal";
import { copyWithToast } from "@/utils/clipboard";
import { useVisiblePolling } from "@/hooks/use-visible-polling";

async function readStatus() {
  const res = await getAgentStatus();

  if (res.code !== 0 || !Array.isArray(res.data?.nodes)) {
    throw new Error(res.msg || "无法获取 Agent 状态");
  }

  return res.data;
}

/** Keep idle lists inexpensive. Opening the dialog always reads a fresh snapshot. */
export function useAgentOverview(enabled: boolean) {
  const [overview, setOverview] = useState<AgentOverview>();
  const [jobs] = useState(() => new AgentJobs());
  const revision = useRef(0);

  const refresh = async () => {
    const id = ++revision.current;

    try {
      const next = await readStatus();

      if (id === revision.current) setOverview(jobs.observe(next));
    } catch {
      if (id === revision.current) setOverview(undefined);
    }
  };

  useEffect(() => {
    if (enabled) void refresh();

    return () => {
      revision.current++;
    };
  }, [enabled]);
  useVisiblePolling(
    refresh,
    overview?.nodes.some((n) => inProgress[n.phase]) ? 3000 : 30000,
    enabled,
  );

  return { overview, jobs };
}

function ManualUpdate({
  docker,
  overview,
}: {
  docker: boolean;
  overview: AgentOverview;
}) {
  if (docker) {
    return (
      <div className="space-y-2 text-sm leading-relaxed">
        <p>在宿主机上更新镜像，保留现有数据卷、节点密钥和网络配置。</p>
        <p>
          <strong>Docker Run</strong>　拉取目标镜像，按原启动参数重建容器。
        </p>
        <p>
          <strong>Docker Compose</strong>
          　修改镜像标签，在原目录执行以下命令。若服务名已修改，请替换末尾的服务名。
          <code className="mt-2 block select-all rounded-lg bg-default-100 px-3 py-2 font-mono text-xs leading-5">
            docker compose up -d --pull always{" "}
            <span className="whitespace-nowrap">flzx-agent</span>
          </code>
        </p>
      </div>
    );
  }

  return (
    <div className="space-y-2 text-sm leading-relaxed">
      <p>
        仅限脚本安装。请先备份节点目录，再以 root
        身份在服务器上执行保留配置升级命令。安装升级服务后，后续版本即可在线升级。
      </p>
      {overview.manualCommand ? (
        <div className="rounded-xl bg-zinc-950 p-3 text-zinc-100">
          <pre className="max-h-36 select-all overflow-y-auto whitespace-pre-wrap break-all font-mono text-xs leading-relaxed">
            {overview.manualCommand}
          </pre>
        </div>
      ) : (
        <p className="text-muted-data">暂无已校验的安装命令。</p>
      )}
    </div>
  );
}

export function AgentUpdateModal({
  ids,
  jobs,
  nodes,
  onClose,
}: {
  ids: number[];
  jobs: AgentJobs;
  nodes: Node[];
  onClose: () => void;
}) {
  const [overview, setOverview] = useState<AgentOverview>();
  const [error, setError] = useState("");
  const [rollback, setRollback] = useState(false);
  const [running, setRunning] = useState(false);
  const [progress, setProgress] = useState<Record<number, AgentProgress>>({});
  // A reboot temporarily makes a node offline. Keep the confirmed selection
  // and skip list fixed while receiving live connection events.
  const [plan, setPlan] = useState<Map<number, string>>();
  const currentTask = useRef<AbortController | null>(null);
  const request = useRef(0);
  const refresh = async () => {
    const id = ++request.current;

    try {
      const next = await readStatus();

      if (id === request.current) {
        setOverview(jobs.observe(next, ids));
        setError("");
      }
    } catch (e) {
      if (id === request.current) setError((e as Error).message);
    }
  };

  useEffect(() => {
    void refresh();

    return () => {
      request.current++;
      currentTask.current?.abort();
    };
  }, []);

  const byId = new Map(overview?.nodes.map((n) => [n.id, n]));
  const nodeMap = new Map(nodes.map((n) => [n.id, n]));
  const batch = ids.length > 1;
  const single = batch ? undefined : byId.get(ids[0]);
  const target =
    (rollback ? single?.previousVersion : overview?.targetVersion) || "";
  const steps: AgentStep[] = [];
  const rows = ids.map((id) => {
    const agent = byId.get(id);
    const node = nodeMap.get(id);
    const name = node?.name || `服务器 #${id}`;
    const reason =
      plan?.get(id) ??
      skipReason(agent, node?.connectionStatus === "online", target, rollback);

    if (!reason && agent) steps.push({ id, name, agent });

    return { id, name, agent, reason };
  });
  const active = rows.some((row) => row.agent && inProgress[row.agent.phase]);
  const started = !!plan;
  const finished = started && !running && !error;
  const count = Object.values(progress).filter((p) => p.done).length;
  const canRollback =
    single?.supported &&
    single.mode === "script" &&
    newerVersion(single.version, single.previousVersion) &&
    !active &&
    nodeMap.get(ids[0])?.connectionStatus === "online";
  const manual =
    single &&
    !active &&
    nodeMap.get(ids[0])?.connectionStatus === "online" &&
    !single.supported &&
    !!target &&
    !newerVersion(single.version, target) &&
    (single.mode !== "docker" || target !== single.version);
  const docker = single?.mode === "docker";
  const close = () => {
    currentTask.current?.abort();
    onClose();
  };

  // A task can outlive the dialog. Reopening only observes it.
  useVisiblePolling(refresh, 2000, active && !started && !error);

  const confirm = async () => {
    if (currentTask.current || !steps.length) return;
    const task = new AbortController();

    currentTask.current = task;
    request.current++;
    setPlan(new Map(rows.map(({ id, reason }) => [id, reason])));
    setRunning(true);
    setError("");
    try {
      await runAgentUpdates(steps, rollback ? "rollback" : "upgrade", target, {
        signal: task.signal,
        start: async (...args) => {
          const res = await updateAgent(...args);

          if (res.code === 0) jobs.watch(res.data);

          return res;
        },
        read: async () => {
          const snapshot = await readStatus();

          // Clear observed jobs even if the next refresh arrives after the
          // terminal receipt has gone. The queue validates the raw job IDs.
          jobs.observe(snapshot);

          return snapshot;
        },
        report: (id, value) =>
          setProgress((prev) => ({ ...prev, [id]: value })),
      });
    } catch (e) {
      if (!task.signal.aborted) setError((e as Error).message);
    } finally {
      if (!task.signal.aborted) setRunning(false);
      currentTask.current = null;
    }
  };

  const retryRead = () => {
    setError("");
    setPlan(undefined);
    setProgress({});
    setOverview(undefined);
    setRollback(false);
    void refresh();
  };

  const title = batch
    ? "批量升级 Agent"
    : rollback
      ? "回退 Agent"
      : "Agent 更新";
  const Icon = rollback ? Undo2 : ArrowUpCircle;

  return (
    <Modal
      isOpen
      classNames={{
        base: "!w-[calc(100%-32px)] !mx-auto sm:!w-full overflow-hidden",
      }}
      placement="center"
      scrollBehavior="inside"
      onClose={() => {
        if (!running || !batch) close();
      }}
    >
      <ModalContent>
        <ModalHeader className="flex items-center gap-3">
          <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-default-100">
            <Icon aria-hidden className="h-[18px] w-[18px]" />
          </span>
          <div className="min-w-0">
            <div className="text-base font-semibold">{title}</div>
            <div className="truncate text-xs font-normal text-muted-data">
              {batch ? `已选 ${ids.length} 台` : rows[0].name}
              {import.meta.env.VITE_DEMO === "true" && " · 模拟操作"}
            </div>
          </div>
        </ModalHeader>
        <ModalBody className="space-y-3 text-sm">
          {!overview && !error && <p role="status">正在获取版本和升级能力…</p>}
          {overview && (
            <>
              {batch ? (
                <>
                  <div className="flex flex-wrap justify-between gap-2">
                    <span>
                      目标版本{" "}
                      <strong className="font-mono">
                        {target || "未指定"}
                      </strong>
                    </span>
                    <span className="text-muted-data">
                      {started
                        ? `已完成 ${count}/${steps.length} 台`
                        : `可升级 ${steps.length} 台`}{" "}
                      · 跳过 {ids.length - steps.length} 台
                    </span>
                  </div>
                  <ul className="divide-y divide-divider">
                    {rows.map(({ id, name, agent, reason }) => (
                      <li
                        key={id}
                        className="flex items-center justify-between gap-3 py-2"
                      >
                        <span className="min-w-0 break-all font-medium">
                          {name}
                          <span className="ml-2 inline-block font-mono text-xs text-muted-data">
                            {progress[id]?.done
                              ? target
                              : agent?.version || "未知"}
                          </span>
                        </span>
                        <span className="shrink-0 text-xs text-muted-data">
                          {rowLabel(progress[id], reason, running, !!error)}
                        </span>
                      </li>
                    ))}
                  </ul>
                </>
              ) : (
                <>
                  <div className="flex items-center gap-3 rounded-xl bg-default-100/75 p-4">
                    <Version
                      label={started ? "操作前版本" : "当前版本"}
                      value={single?.version}
                    />
                    <ArrowRight
                      aria-hidden
                      className="h-4 w-4 shrink-0 text-muted-data"
                    />
                    <Version
                      label={rollback ? "备份版本" : "目标版本"}
                      value={active ? single?.targetVersion : target}
                    />
                  </div>
                  {!started && single && (
                    <AgentNote
                      agent={single}
                      manual={!!manual}
                      reason={rows[0].reason}
                    />
                  )}
                  {!single && (
                    <p role="alert">服务器状态不可用，请关闭后重新选择。</p>
                  )}
                  {manual && (
                    <ManualUpdate docker={docker} overview={overview} />
                  )}
                </>
              )}
              {overview.reason && !rollback && (
                <p className="break-words text-muted-data">{overview.reason}</p>
              )}
              {!error && (running || finished) && (
                <p
                  className="flex items-center gap-2 font-medium"
                  role="status"
                >
                  {finished ? (
                    <CheckCircle2 className="h-4 w-4 text-success" />
                  ) : (
                    <Loader2 className="h-4 w-4 motion-safe:animate-spin" />
                  )}
                  {finished
                    ? (rollback ? "已回退至" : "已升级至") + " " + target
                    : batch
                      ? "正在逐台升级"
                      : progress[ids[0]]?.label}
                </p>
              )}
              {!error && !finished && (steps.length > 0 || manual) && (
                <p className="flex items-start gap-2 text-[13px] leading-5 text-muted-data">
                  <Info aria-hidden className="mt-0.5 h-4 w-4 shrink-0" />
                  <span>
                    重启会断开连接。
                    {!manual &&
                      !batch &&
                      !running &&
                      "转发或计量检查失败时，将尝试恢复原版本。"}
                    {batch &&
                      "逐台升级，失败即停。离开此页后，仅已提交的任务继续执行。"}
                    {!batch &&
                      running &&
                      "关闭窗口后，已提交的任务会继续执行。"}
                  </span>
                </p>
              )}
            </>
          )}
          {error && (
            <p
              className="break-words text-danger-700 dark:text-danger-400"
              role="alert"
            >
              {error}
              {batch && started && "。后续升级已停止。"}
            </p>
          )}
        </ModalBody>
        <ModalFooter>
          {!started && !error && canRollback && (
            <Button
              className="mr-auto"
              variant="light"
              onPress={() => setRollback(!rollback)}
            >
              {rollback ? "返回" : "回退版本"}
            </Button>
          )}
          <Button variant="light" onPress={close}>
            {running && batch
              ? "停止后续升级"
              : finished
                ? "完成"
                : !started && steps.length && !error
                  ? "取消"
                  : "关闭"}
          </Button>
          {error ? (
            <Button color="primary" onPress={retryRead}>
              刷新状态
            </Button>
          ) : !started && steps.length > 0 ? (
            <Button color="primary" onPress={() => void confirm()}>
              {batch
                ? `升级 ${steps.length} 台`
                : rollback
                  ? "确认回退"
                  : "确认升级"}
            </Button>
          ) : manual && !docker && overview?.manualCommand ? (
            <Button
              color="primary"
              onPress={() => void copyWithToast(overview.manualCommand)}
            >
              复制升级命令
            </Button>
          ) : null}
        </ModalFooter>
      </ModalContent>
    </Modal>
  );
}

function Version({ label, value }: { label: string; value?: string }) {
  return (
    <div className="min-w-0 flex-1">
      <p className="text-xs text-muted-data">{label}</p>
      <p className="mt-1 break-all font-mono text-lg font-semibold">
        {value || "未知"}
      </p>
    </div>
  );
}

function AgentNote({
  agent,
  reason,
  manual,
}: {
  agent: AgentStatus;
  reason: string;
  manual: boolean;
}) {
  const label = inProgress[agent.phase];
  const failed = agent.phase === "rolled_back" || agent.phase === "failed";

  if (label)
    return <p role="status">{label}，请等待节点重新上线并完成检查。</p>;
  if (failed)
    return (
      <p role="alert">
        {agent.phase === "rolled_back" ? "上次更新已自动回退" : "上次更新失败"}
        {agent.message && "。" + agent.message}
      </p>
    );

  return !manual && reason ? <p>{reason}</p> : null;
}

function rowLabel(
  value: AgentProgress | undefined,
  reason: string,
  running: boolean,
  failed: boolean,
) {
  if (value?.done) return value.label;
  if (failed && value) return "未确认成功";
  if (value) return value.label;
  if (reason) return `跳过 · ${reason}`;
  if (failed) return "未执行";

  return running ? "排队中" : "待升级";
}
