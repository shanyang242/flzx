// Checks the built online demo the way a visitor sees it: serves the build
// under /flzx/demo/, opens every page in headless Chrome as admin and user,
// and fails on page errors, pages that bounce to the login
// screen, and API calls the recording doesn't answer ("[demo] not
// recorded", see README.md). No dependencies: Chrome DevTools Protocol over
// Node's built-in WebSocket.
//
//   node scripts/demo/check.mjs <demo build dir>
//   CHROME=/path/to/chrome to pick the browser.
import { spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";

const dir = path.resolve(process.argv[2] || "dist-demo");
const BASE = "/flzx/demo/";
const ADMIN_PAGES = ["dashboard", "node", "forward", "tunnel", "user", "config", "profile"];
const USER_PAGES = ["dashboard", "forward", "profile"];
const SETTLE_MS = 2500;

const TYPES = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png", ".ico": "image/x-icon", ".json": "application/json", ".woff2": "font/woff2" };
const server = http.createServer((req, res) => {
  const url = decodeURIComponent(req.url.split("?")[0]);
  if (!url.startsWith(BASE)) return res.writeHead(404).end();
  let file = path.join(dir, url.slice(BASE.length));
  if (!file.startsWith(dir)) return res.writeHead(403).end();
  if (fs.existsSync(file) && fs.statSync(file).isDirectory()) file = path.join(file, "index.html");
  if (!fs.existsSync(file)) return res.writeHead(404).end();
  res.writeHead(200, { "Content-Type": TYPES[path.extname(file)] || "application/octet-stream" });
  fs.createReadStream(file).pipe(res);
});
await new Promise((r) => server.listen(0, "127.0.0.1", r));
const origin = `http://127.0.0.1:${server.address().port}`;

const onPath = (bin) => (process.env.PATH || "").split(path.delimiter).some((d) => fs.existsSync(path.join(d, bin)));
const chromeBin = process.env.CHROME || ["google-chrome", "chromium", "chromium-browser"].find(onPath) || "google-chrome";
const profile = fs.mkdtempSync(path.join(os.tmpdir(), "demo-check-"));
const chrome = spawn(chromeBin, ["--headless=new", "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage",
  "--remote-debugging-port=0", `--user-data-dir=${profile}`, "--window-size=1366,900", "about:blank"]);
const wsURL = await new Promise((resolve, reject) => {
  let err = "";
  chrome.stderr.on("data", (d) => {
    err += d;
    const m = err.match(/DevTools listening on (ws:\/\/\S+)/);
    if (m) resolve(m[1]);
  });
  chrome.on("exit", (code) => reject(new Error(`chrome exited (${code}): ${err}`)));
  setTimeout(() => reject(new Error("chrome did not start")), 30000);
});

const ws = new WebSocket(wsURL);
await new Promise((r) => ws.addEventListener("open", r, { once: true }));
let nextId = 0;
const pending = new Map();
const listeners = [];
ws.addEventListener("message", (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.id && pending.has(msg.id)) {
    const { resolve, reject } = pending.get(msg.id);
    pending.delete(msg.id);
    msg.error ? reject(new Error(msg.error.message)) : resolve(msg.result);
  } else if (msg.method) {
    for (const l of listeners) l(msg);
  }
});
const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
  const id = ++nextId;
  pending.set(id, { resolve, reject });
  ws.send(JSON.stringify({ id, method, params, ...(sessionId ? { sessionId } : {}) }));
});
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const { targetId } = await send("Target.createTarget", { url: "about:blank" });
const { sessionId } = await send("Target.attachToTarget", { targetId, flatten: true });
const page = (method, params) => send(method, params, sessionId);
await page("Page.enable");
await page("Runtime.enable");

let current = "";
const problems = [];
const notes = [];
listeners.push((msg) => {
  if (msg.sessionId !== sessionId) return;
  if (msg.method === "Runtime.exceptionThrown") {
    const d = msg.params.exceptionDetails;
    problems.push(`${current}: page error: ${d.exception?.description?.split("\n")[0] || d.text}`);
  }
  if (msg.method === "Runtime.consoleAPICalled") {
    const text = msg.params.args.map((a) => a.value ?? a.description ?? "").join(" ");
    if (text.startsWith("[demo] not recorded")) problems.push(`${current}: ${text}`);
    else if (msg.params.type === "error") notes.push(`${current}: console.error: ${text.slice(0, 200)}`);
  }
});
const evaluate = async (expression) => (await page("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true })).result.value;

async function visit(role, route) {
  current = `${role} #/${route}`;
  await page("Page.navigate", { url: `${origin}${BASE}#/${route}` });
  await sleep(SETTLE_MS);
  const state = await evaluate(`({ hash: location.hash, text: document.body.innerText.length })`);
  if (!state.hash.startsWith(`#/${route}`)) problems.push(`${current}: ended up at ${state.hash} (signed out?)`);
  else if (state.text < 40) problems.push(`${current}: blank page`);
}

current = "admin (first load)";
await page("Page.navigate", { url: `${origin}${BASE}` });
await sleep(SETTLE_MS);
for (const r of ADMIN_PAGES) {
  await visit("admin", r);
  await page("Emulation.setDeviceMetricsOverride", { width: 2048, height: 984, deviceScaleFactor: 1, mobile: false });
  const fits = await evaluate(`(async () => {
    await new Promise(requestAnimationFrame);
    const main = document.querySelector("main.admin-canvas");
    const title = main?.querySelector("h1");
    if (!title || main.scrollWidth > main.clientWidth + 1) return false;
    const inset = title.getBoundingClientRect().left - main.getBoundingClientRect().left;
    return inset > 0 && inset < main.clientWidth * 0.05;
  })()`);
  if (!fits) problems.push(`${current}: wide layout overflows or leaves excessive margins`);
  if (r === "forward") {
    const centered = await evaluate(`(() => {
      const rows = [...document.querySelectorAll("main .list-row")];
      return rows.length > 0 && rows.every(row => {
        const [source, target] = row.querySelectorAll(".forward-address > span");
        if (!source || !target) return false;
        const a = source.getBoundingClientRect(), b = target.getBoundingClientRect();
        const bounds = row.getBoundingClientRect();
        return Math.abs(a.top - b.top) < 1 && b.left - a.right >= 0 && b.left - a.right <= 16 &&
          Math.abs((a.left + b.right - bounds.left - bounds.right) / 2) <= 2;
      });
    })()`);
    if (!centered) problems.push(`${current}: endpoints should stay together at the center of the row`);
  }
  await page("Emulation.clearDeviceMetricsOverride");
}

// A toolbar can fit the viewport while its actual text field shrinks to zero.
// Check it with the clear button present, then verify the wide table can scroll.
await page("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
await visit("mobile", "dashboard");
// The demo has two upcoming renewals and an earlier, dismissed reminder.
const remindersUsable = await evaluate(`(async () => {
  const trigger = document.querySelector('button[title="到期提醒"]');
  if (!trigger || trigger.innerText.trim() !== "2") return false;
  const wait = () => new Promise(resolve => setTimeout(resolve, 350));
  const key = key => document.activeElement.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
  trigger.focus();
  key("ArrowDown");
  await wait();
  const menu = document.querySelector('[role="menu"][aria-label="到期提醒"]');
  const items = menu?.querySelectorAll('[role="menuitem"]');
  const rect = menu?.getBoundingClientRect();
  const ok = items?.length === 2 && items[0].innerText.includes("日本 东京") &&
    items[1].innerText.includes("香港 HKT") && rect.left >= 0 && rect.right <= innerWidth;
  key("Escape");
  await wait();
  return ok && !menu.isConnected && document.activeElement === trigger;
})()`);
if (!remindersUsable) problems.push("mobile dashboard: reminder count, order, bounds or focus restoration failed");
const chartUsable = await evaluate(`(async () => {
  const chart = document.querySelector('[role="group"][aria-label="近 24 小时流量"]');
  const preview = [...document.querySelectorAll("main button")].find(b => b.innerText.includes("近 24 小时流量"));
  if (!chart || !preview?.offsetWidth) return false;
  preview.click();
  if (!document.activeElement.contains(chart) || document.activeElement === document.body) return false;
  const bars = [...chart.querySelectorAll("button")];
  const entry = bars.filter(b => b.tabIndex === 0);
  if (bars.length !== 24 || entry.length !== 1) return false;
  entry[0].focus();
  for (const [key, index] of [["Home", 0], ["ArrowRight", 1], ["End", 23], ["ArrowLeft", 22]]) {
    document.activeElement.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
    await new Promise(requestAnimationFrame);
    if (document.activeElement !== bars[index]) return false;
  }
  return true;
})()`);
if (!chartUsable) problems.push("mobile dashboard: hourly chart shortcut or keyboard navigation failed");

// Open the actual edit dialog via a renewal reminder, then exercise the
// responsive layout and each independent switch without saving the draft.
async function openFilterDialog() {
  return evaluate(`(async () => {
    const trigger = document.querySelector('button[title="到期提醒"]');
    if (!trigger) return false;
    trigger.focus();
    trigger.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }));
    await new Promise(resolve => setTimeout(resolve, 350));
    const item = document.querySelector('[aria-label="到期提醒"][role="menu"] [role="menuitem"]');
    if (!item) return false;
    item.click();
    return true;
  })()`);
}
for (const width of [390, 1366]) {
  await page("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 1, mobile: width < 640 });
  if (width >= 640) await visit("desktop", "dashboard");
  const filterOpened = await openFilterDialog();
  await sleep(SETTLE_MS);
  const result = await evaluate(`(async () => {
    const frame = () => new Promise(requestAnimationFrame);
    await frame();
    const switches = ["HTTP", "TLS", "SOCKS"].map(name =>
      document.querySelector('[role="dialog"] [role="switch"][aria-label="屏蔽 ' + name + '"]'));
    if (!switches.every(el => el?.offsetWidth && !el.disabled)) return "switch missing or disabled";
    const boxes = switches.map(el => el.closest("label").getBoundingClientRect());
    if (boxes.some(b => b.left < 0 || b.right > innerWidth)) return "horizontal overflow";
    if ((boxes[0].top === boxes[1].top) !== (innerWidth >= 640)) return "wrong column count";
    const selected = () => switches.filter(el => el.getAttribute("aria-checked") === "true");
    for (const el of switches) {
      el.closest("label").click();
      await frame();
      if (selected().length !== 1 || selected()[0] !== el) return "independent selection";
      if (el.id.endsWith("Tls") && !document.body.innerText.includes("HTTPS")) return "TLS warning";
      el.click();
      await frame();
      if (selected().length) return "reset";
    }
    return "ok";
  })()`);
  if (!filterOpened || result !== "ok") problems.push(`node protocol switches at ${width}px: ${result}`);
  if (width === 390 && result === "ok") {
    await evaluate(`document.querySelector("#node-blockTls").click()`);
    await sleep(100);
    await page("Emulation.setDeviceMetricsOverride", { width: 1366, height: 844, deviceScaleFactor: 1, mobile: false });
    await sleep(350);
    const kept = await evaluate(`document.querySelector("#node-blockTls")?.getAttribute("aria-checked") === "true"`);
    if (!kept) problems.push("node: changing viewport lost an unsaved TLS selection");
  }
  await evaluate(`[...document.querySelectorAll('[role="dialog"] button')].find(b => b.innerText.trim() === '取消')?.click()`);
  await sleep(350);
}
await page("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
await visit("mobile", "node");
const focused = await evaluate(`(() => {
  const input = document.querySelector(".page-search input");
  input?.focus();
  return !!input && document.activeElement === input;
})()`);
if (!focused) problems.push("mobile node: search field missing");
else {
  await page("Input.insertText", { text: "203.0.113.11" });
  const fits = await evaluate(`(() => {
    const input = document.querySelector(".page-search input");
    return input?.value === "203.0.113.11" && input.clientWidth > 0 && input.scrollWidth <= input.clientWidth + 1;
  })()`);
  if (!fits) problems.push("mobile node: search query clipped");
  const cleared = await evaluate(`(async () => {
    const button = document.querySelector(".page-search button");
    button?.focus();
    button?.click();
    await new Promise(requestAnimationFrame);
    const input = document.querySelector(".page-search input");
    return input?.value === "" && document.activeElement === input;
  })()`);
  if (!cleared) problems.push("mobile node: clear did not return focus to search");
}
await visit("mobile", "forward");
const rowsFit = await evaluate(`(() => {
  const rows = document.querySelectorAll(".list-row");
  return rows.length > 0 && [...rows].every(row =>
    row.getBoundingClientRect().right <= innerWidth &&
    [...row.querySelectorAll("span, div, button")].every(el => !el.clientWidth || el.scrollWidth <= el.clientWidth + 1));
})()`);
if (!rowsFit) problems.push("mobile forward: missing or clipped rule data");
const restored = await evaluate(`(async () => {
  const row = document.querySelector(".list-row");
  if (!row) return false;
  row.focus();
  row.click();
  await new Promise(resolve => setTimeout(resolve, 350));
  if (!document.querySelector('[role="dialog"]')?.contains(document.activeElement)) return false;
  document.activeElement.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
  await new Promise(resolve => setTimeout(resolve, 350));
  return !document.querySelector('[role="dialog"]') && document.activeElement === row;
})()`);
if (!restored) problems.push("mobile forward: rule details did not restore focus");
await evaluate('document.querySelector(\'button[aria-label="表格"]\')?.click()');
await sleep(350);
const tableFits = await evaluate(`(() => {
  const container = document.querySelector("main table")?.parentElement;
  if (!container) return false;
  if (container.scrollWidth <= container.clientWidth) return true;
  container.scrollLeft = 80;
  return container.scrollLeft > 0 && ["auto", "scroll"].includes(getComputedStyle(container).overflowX);
})()`);
if (!tableFits) problems.push("mobile forward: table cannot scroll");

await visit("mobile", "config?section=notifications");
const alertsReadOnly = await evaluate(`(() => {
  const labels = ["服务器离线", "服务器恢复", "流量统计异常", "Realm 运行异常", "用户流量耗尽"];
  return labels.every(name => {
    const el = document.querySelector('#config-notifications [role="switch"][aria-label="' + name + '"]');
    return el?.offsetWidth && el.disabled && el.getAttribute("aria-checked") === "false";
  });
})()`);
if (!alertsReadOnly) problems.push("mobile notifications: operations alerts should be visible, off and read-only");

await visit("mobile", "config?section=appearance");
for (const mode of ["dark", "light", "system"]) {
  const applied = await evaluate(`(async () => {
    const choice = document.querySelector('input[name="appearance-mode"][value="${mode}"]');
    choice?.click();
    await new Promise(requestAnimationFrame);
    const dark = "${mode}" === "system" ? matchMedia("(prefers-color-scheme: dark)").matches : "${mode}" === "dark";
    return choice?.checked && document.documentElement.classList.contains("dark") === dark;
  })()`);
  if (!applied) problems.push(`mobile appearance: failed to apply ${mode}`);
}
await page("Emulation.clearDeviceMetricsOverride");

// Switch to normal user demo session (xiaoming) and verify user portal pages.
await evaluate(`(() => {
  localStorage.setItem("flzx-demo-role","user");
})()`);
await page("Page.reload");
await sleep(SETTLE_MS);
for (const r of USER_PAGES) await visit("user", r);

for (const n of notes) console.log(`note  ${n}`);
for (const p of problems) console.log(`FAIL  ${p}`);
console.log(problems.length
  ? `\n${problems.length} problem(s). Recording missing for new pages? See scripts/demo/README.md.`
  : `demo ok: ${ADMIN_PAGES.length} admin + ${USER_PAGES.length} user pages`);

// Chrome keeps writing its profile until it has exited; clean up after
// that, and never let cleanup decide the result.
ws.close();
server.close();
await new Promise((r) => {
  chrome.once("exit", r);
  chrome.kill();
  setTimeout(r, 5000);
});
try {
  fs.rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
} catch {
  // a leftover temp directory is harmless
}
process.exit(problems.length ? 1 : 0);
