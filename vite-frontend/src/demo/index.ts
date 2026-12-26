import type {
  AxiosAdapter,
  AxiosResponse,
  InternalAxiosRequestConfig,
} from "axios";

import axios from "axios";
import toast from "react-hot-toast";

import { demoAgent, demoAgentRequest } from "./agent-updates";

import { t } from "@/i18n";
import { writeLoginSession } from "@/utils/session";

/**
 * The online demo (VITE_DEMO=true builds, published with the docs): the
 * panel runs without a backend. Every API call is answered in the browser
 * from responses recorded on a panel seeded with sample data
 * (fixtures.json); changes report success but are not kept.
 */
export const IS_DEMO = import.meta.env.VITE_DEMO === "true";

export type DemoRole = "admin" | "user";

type Entry = {
  key: string;
  res: { code: number; msg: string; data?: unknown };
};
type Fixtures = {
  recordedAt: number;
  admin: Record<string, Entry[]>;
};

export function getDemoRole(): DemoRole {
  return localStorage.getItem("flzx-demo-role") === "user" ? "user" : "admin";
}
export function switchDemoRole(role: DemoRole) {
  localStorage.setItem("flzx-demo-role", role);
  // Demo uses HashRouter: move to the role's home route and reload to reset caches.
  window.location.hash = "#/dashboard";
  window.location.reload();
}

function buildDemoStatisticsFlows(role: DemoRole) {
  const now = new Date();
  const currentHour = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate(),
    now.getHours(),
    0,
    0,
    0,
  );
  const scale = role === "admin" ? 1 : 0.25;
  const userId = role === "admin" ? 0 : 2;
  let running = role === "admin" ? 210 * 1024 ** 3 : 48 * 1024 ** 3;

  return Array.from({ length: 24 }, (_, idx) => {
    const slot = new Date(currentHour.getTime() - (23 - idx) * 3600_000);
    const wave = 0.35 + 0.65 * Math.sin(((idx + 4) / 24) * Math.PI * 2) ** 2;
    const flow = Math.round(
      (280 + 960 * wave + ((idx * 137) % 190)) * 1024 * 1024 * scale,
    );

    running += flow;

    return {
      id: idx + 1,
      userId,
      flow,
      totalFlow: running,
      time: `${String(slot.getHours()).padStart(2, "0")}:00`,
      timestamp: slot.getTime(),
    };
  });
}

/**
 * Writes report success without a stored result; the first word of the
 * last path segment tells them apart ("latest-results" is a read).
 */
const WRITE_WORDS = new Set(
  "create save update delete remove assign reset toggle import install control regenerate pause resume redeploy batch force run refresh split rollback test dismiss restore export reconcile clear login register finish begin verify".split(
    " ",
  ),
);
const isWrite = (segment: string) => WRITE_WORDS.has(segment.split("-")[0]);

const canon = (body: unknown) => {
  if (body === undefined || body === null || body === "") return "";
  try {
    const value = typeof body === "string" ? JSON.parse(body) : body;

    return JSON.stringify(sortKeys(value));
  } catch {
    return String(body);
  }
};

function sortKeys(v: unknown): unknown {
  if (Array.isArray(v)) return v.map(sortKeys);
  if (v && typeof v === "object") {
    return Object.fromEntries(
      Object.keys(v as object)
        .sort()
        .map((k) => [k, sortKeys((v as Record<string, unknown>)[k])]),
    );
  }

  return v;
}

/**
 * Moves recorded times (last seen, expiry, chart windows) forward by the
 * time since the recording, so the demo always looks current.
 */
function shiftTimes(v: unknown, recordedAt: number, delta: number): unknown {
  if (typeof v === "number") {
    return v > 1.6e12 && Math.abs(v - recordedAt) < 400 * 86400000
      ? v + delta
      : v;
  }
  if (Array.isArray(v)) return v.map((x) => shiftTimes(x, recordedAt, delta));
  if (v && typeof v === "object") {
    return Object.fromEntries(
      Object.entries(v as object).map(([k, x]) => [
        k,
        shiftTimes(x, recordedAt, delta),
      ]),
    );
  }

  return v;
}

let fixtures: Fixtures | null = null;

// The check is inline so other builds drop the recording entirely.
const loadFixtures = async (): Promise<Fixtures> =>
  import.meta.env.VITE_DEMO === "true"
    ? ((await import("./fixtures.json")).default as Fixtures)
    : { recordedAt: 0, admin: {} };

let lastNotice = 0;

async function answer(config: InternalAxiosRequestConfig) {
  fixtures ??= await loadFixtures();
  const raw = (config.url ?? "").replace(/^https?:\/\/[^/]+/, "");
  const path = raw.replace(/^\/?(api\/v1\/)?/, "");
  const bare = path.split("?")[0];
  const key = canon(config.data);
  const book = fixtures.admin;
  const entries =
    book[path] ??
    book[bare] ??
    Object.entries(book).find(([p]) => p.split("?")[0] === bare)?.[1];
  const last = bare.split("/").pop() ?? "";
  const write = isWrite(last);
  const delta = Math.max(0, Date.now() - fixtures.recordedAt);
  const role = getDemoRole();

  if (bare.startsWith("notification/telegram/")) {
    if (role !== "admin")
      return { code: 403, msg: "仅限管理员", ts: Date.now() };
    if (bare !== "notification/telegram/get")
      return { code: -1, msg: "演示环境不保存渠道或发送消息", ts: Date.now() };

    return {
      code: 0,
      msg: "操作成功",
      data: {
        revision: 0,
        enabled: false,
        configured: false,
        chatId: "",
        topicId: 0,
        success: false,
        failure: false,
        threshold: 5,
        windowMinutes: 5,
        cooldownMinutes: 15,
        alerts: {
          nodeOffline: false,
          nodeRecovery: false,
          trafficAbnormal: false,
          realmFailure: false,
          quotaExhausted: false,
        },
        dailyReport: {
          enabled: false,
          time: "08:00",
          timeZone: "",
          users: true,
          tunnels: true,
          forwards: true,
          limit: 5,
        },
        lastTestAt: 0,
        lastTestResult: "",
      },
      ts: Date.now(),
    };
  }
  if (bare === "login/stats") {
    if (role !== "admin")
      return { code: 403, msg: "仅限管理员", ts: Date.now() };
    const q = JSON.parse(key || "{}");
    const now = Date.now();
    const sample = {
      ip: "192.0.2.8",
      success: 3,
      failure: 1,
      limited: 0,
      captcha: 0,
      expired: 0,
      system: 0,
      lastAt: now - 120000,
    };
    const rows =
      (!q.ip || q.ip === sample.ip) &&
      (!q.result || ["success", "failure"].includes(q.result)) &&
      (!q.from || q.from <= sample.lastAt) &&
      (!q.to || q.to >= sample.lastAt)
        ? [
            {
              ...sample,
              success: q.result === "failure" ? 0 : 3,
              failure: q.result === "success" ? 0 : 1,
            },
          ]
        : [];

    return {
      code: 0,
      msg: "操作成功",
      data: {
        from: q.from || now - 86400000,
        to: q.to || now,
        hasMore: false,
        rows,
      },
      ts: now,
    };
  }
  if (bare === "totp/status")
    return {
      code: 0,
      msg: "操作成功",
      data: { enabled: false },
      ts: Date.now(),
    };
  if (bare.startsWith("totp/"))
    return { code: -1, msg: "演示环境不绑定验证器", ts: Date.now() };
  if (bare === "session/list")
    return {
      code: 0,
      msg: "操作成功",
      data: [
        {
          deviceId: "demo",
          current: true,
          agent: "Chrome Windows",
          createdAt: Date.now(),
          lastActive: Date.now(),
          expiresAt: Date.now() + 86400000,
        },
      ],
      ts: Date.now(),
    };
  if (bare.startsWith("session/"))
    return { code: -1, msg: "演示环境不修改登录设备", ts: Date.now() };
  if (bare === "flow/statistics") {
    return {
      code: 0,
      msg: "操作成功",
      data: buildDemoStatisticsFlows("admin"),
      ts: Date.now(),
    };
  }

  if (bare === "node/agent-status" || bare === "node/agent-update") {
    if (role !== "admin")
      return { code: 403, msg: "仅限管理员", ts: Date.now() };
    const rows = (book["node/list"]?.[0]?.res.data ?? []) as {
      id: number;
      version: string;
    }[];

    return {
      ...demoAgentRequest(
        rows,
        bare === "node/agent-update" ? JSON.parse(key) : undefined,
      ),
      ts: Date.now(),
    };
  }

  if (bare === "node/install") {
    const addr = "https://panel.demo.flzx.dev";
    const secret = "demo8f2c4a9e1b7d3f6a0c5e2b8d4f1a";
    const makeDocker = (priv: boolean) =>
      `sh -c 'set -eu\nname=flzx-agent\ndata=/etc/flzx-agent\nimage=ghcr.io/shanyang242/flzx-agent:latest\ndocker pull "$image"\ndocker rm -f "$name" 2>/dev/null || true\ndocker run --rm -v "$data:/etc/flzx-agent" --entrypoint /bin/sh "$image" -c "rm -f /etc/flzx-agent/.uninstalled"\ndocker run -d --name "$name" --restart unless-stopped \\\n  --network host --cap-add NET_ADMIN${priv ? " --privileged" : ""} \\\n  -v "$data:/etc/flzx-agent" \\\n  -e FLZX_AGENT_ADDR="${addr}" \\\n  -e FLZX_AGENT_SECRET="${secret}" "$image"'`;
    const makeCompose = (priv: boolean) =>
      `(set -eu\numask 077\nmkdir -p /opt/docker/flzx-agent\ncat <<'EOF' > /opt/docker/flzx-agent/docker-compose.yaml.new\nservices:\n  flzx-agent:\n    image: ghcr.io/shanyang242/flzx-agent:latest\n    container_name: flzx-agent\n    restart: unless-stopped\n    network_mode: host\n    cap_add:\n      - NET_ADMIN\n${priv ? "    privileged: true\n" : ""}    volumes:\n      - /etc/flzx-agent:/etc/flzx-agent\n    environment:\n      FLZX_AGENT_ADDR: "${addr}"\n      FLZX_AGENT_SECRET: "${secret}"\nEOF\ncd /opt/docker/flzx-agent\ndocker compose -f docker-compose.yaml.new pull\nmv docker-compose.yaml.new docker-compose.yaml\ndocker compose run --rm --no-deps --entrypoint /bin/sh flzx-agent -c "rm -f /etc/flzx-agent/.uninstalled"\ndocker compose up -d\n)`;

    return {
      code: 0,
      msg: "操作成功",
      data: {
        script: `curl -fsSL --proto '=https' --proto-redir '=https' https://github.com/shanyang242/flzx/releases/latest/download/install.sh -o ./install.sh && curl -fsSL --proto '=https' --proto-redir '=https' https://github.com/shanyang242/flzx/releases/latest/download/install.sh.sha256 -o ./install.sh.sha256 && sha256sum -c ./install.sh.sha256 && chmod +x ./install.sh && ./install.sh -a '${addr}' -s '${secret}'`,
        docker: makeDocker(false),
        dockerPrivileged: makeDocker(true),
        dockerCompose: makeCompose(false),
        dockerComposePrivileged: makeCompose(true),
      },
      ts: Date.now(),
    };
  }

  if (entries?.length && !write) {
    const hit = entries.find((e) => e.key === key) ?? entries[0];
    const cloned = structuredClone(hit.res);

    if (bare === "node/list" && Array.isArray(cloned.data)) {
      for (const n of cloned.data)
        n.version = demoAgent(n.id, n.version).version;
    }

    // This demo uses unscaled traffic examples for both counters.
    if (bare === "forward/list" && Array.isArray(cloned.data)) {
      for (const row of cloned.data) {
        row.rawInFlow ??= row.inFlow;
        row.rawOutFlow ??= row.outFlow;
      }
    }

    // Scope forwards & authorized tunnels when browsing as the demo user (xiaoming, id=2).
    if (role === "user" && Array.isArray(cloned.data)) {
      if (bare === "forward/list") {
        cloned.data = (cloned.data as Array<{ userId?: number }>).filter(
          (item) => item.userId === 2,
        );
      } else if (bare === "tunnel/user/tunnel") {
        cloned.data = (cloned.data as Array<{ id?: number }>).filter(
          (item) => item.id === 1 || item.id === 2,
        );
      }
    }

    if (
      bare === "user/package" &&
      cloned.data &&
      typeof cloned.data === "object" &&
      !Array.isArray(cloned.data)
    ) {
      const pkg = cloned.data as Record<string, unknown>;

      if (!Array.isArray(pkg.statisticsFlows)) {
        pkg.statisticsFlows = buildDemoStatisticsFlows("user");
      }
      if (!Array.isArray(pkg.tunnelPermissions)) {
        const pkgTunnels = Array.isArray(pkg.tunnels)
          ? (pkg.tunnels as Array<{
              id?: number;
              tunnelId?: number;
              tunnelName?: string;
              name?: string;
            }>)
          : [];
        const userInfo = (pkg.userInfo ?? {}) as {
          id?: number;
          expTime?: number;
          flowResetTime?: number;
        };

        pkg.tunnelPermissions = pkgTunnels.map((tun, idx) => ({
          id: idx + 1,
          userId: userInfo.id ?? 2,
          tunnelId: tun.tunnelId ?? tun.id ?? idx + 1,
          tunnelName: tun.tunnelName ?? tun.name ?? `Tunnel ${idx + 1}`,
          status: 1,
          tunnelFlow: idx === 0 ? 1 : 2,
          flow: 100,
          flowMiB: 102400,
          flowLimitBytes: 100 * 1024 ** 3,
          inFlow: idx === 0 ? 12_884_901_888 : 4_294_967_296,
          outFlow: idx === 0 ? 19_327_352_832 : 6_442_450_944,
          num: 5,
          forwardCount: idx === 0 ? 1 : 0,
          flowResetTime: userInfo.flowResetTime ?? 1,
          expTime: userInfo.expTime ?? 0,
          overQuota: false,
          expired: false,
        }));
      }
    }

    return shiftTimes(cloned, fixtures.recordedAt, delta);
  }
  if (write) {
    if (Date.now() - lastNotice > 4000) {
      lastNotice = Date.now();
      toast(t("演示站不会保存修改，刷新后还原"), {
        icon: "ℹ️",
        id: "demo-write",
      });
    }
    let echo: unknown = null;

    if (/^(save|create|update)$/.test(last)) {
      try {
        const body =
          typeof config.data === "string"
            ? JSON.parse(config.data)
            : config.data;

        echo = { id: Date.now() % 100000, ...body };
      } catch {
        echo = null;
      }
    }

    return { code: 0, msg: "操作成功", data: echo, ts: Date.now() };
  }

  // Not recorded: an empty answer most pages render as "nothing yet". The
  // CI check (scripts/demo/check.mjs) fails on this warning, so new pages
  // get recorded (scripts/demo/README.md).
  // eslint-disable-next-line no-console
  console.warn(`[demo] not recorded: ${bare}`);

  return { code: 0, msg: "操作成功", data: [], ts: Date.now() };
}

const demoAdapter: AxiosAdapter = async (config) => {
  const data = await answer(config);

  return {
    data,
    status: 200,
    statusText: "OK",
    headers: {},
    config,
    request: {},
  } as AxiosResponse;
};

/** Answers the API in the browser and signs in as the demo admin. */
export function installDemo() {
  axios.defaults.adapter = demoAdapter;
  const admin = getDemoRole() === "admin";

  writeLoginSession(
    {
      userId: admin ? 1 : 2,
      role_id: admin ? 0 : 1,
      name: admin ? "admin_user" : "xiaoming",
      expiresAt: 4102444800000,
    },
    false,
  );
}

/**
 * The node page gets live metrics over a WebSocket; the demo
 * plays plausible ones for the demo nodes instead.
 */
export function startDemoRealtime(
  onMessage: (m: Record<string, unknown>) => void,
) {
  let stopped = false;
  let timer = 0;
  const totals: Record<number, [number, number]> = {};

  void (async () => {
    fixtures ??= await loadFixtures();
    const nodes = (fixtures.admin["node/list"]?.[0]?.res.data ?? []) as Array<{
      id: number;
    }>;
    const tick = () => {
      if (stopped) return;
      const t = Date.now() / 1000;

      for (const n of nodes) {
        const wave = 0.5 + 0.5 * Math.sin(t / 40 + n.id);
        const inSpeed = Math.round(
          (8 + 40 * wave + 6 * Math.random()) * 131072,
        );
        const outSpeed = Math.round(inSpeed * (0.9 + 0.2 * Math.random()));
        const [inTotal, outTotal] = totals[n.id] ?? [
          n.id * 7.3e11,
          n.id * 6.9e11,
        ];

        totals[n.id] = [inTotal + inSpeed * 3, outTotal + outSpeed * 3];
        onMessage({ id: n.id, type: "status", data: 1 });
        onMessage({
          id: n.id,
          type: "metric",
          data: {
            cpuUsage: Math.round((6 + 30 * wave + 5 * Math.random()) * 10) / 10,
            memoryUsage: Math.round((32 + 12 * wave) * 10) / 10,
            diskUsage: 23.5,
            netInBytes: totals[n.id][0],
            netOutBytes: totals[n.id][1],
            netInSpeed: inSpeed,
            netOutSpeed: outSpeed,
            load1: Math.round((0.2 + 1.2 * wave) * 100) / 100,
            load5: Math.round((0.3 + wave) * 100) / 100,
            load15: Math.round((0.4 + 0.8 * wave) * 100) / 100,
            tcpConns: Math.round(120 + 500 * wave),
            udpConns: Math.round(12 + 50 * wave),
            uptime: 86400 * 21 + Math.round(t % 86400),
          },
        });
      }
      timer = window.setTimeout(tick, 3000);
    };

    tick();
  })();

  return () => {
    stopped = true;
    window.clearTimeout(timer);
  };
}
