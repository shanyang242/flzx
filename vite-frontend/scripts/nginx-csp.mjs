import { readFileSync, writeFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

import { loadEnv } from "vite";

const defaultSources = "connect-src 'self' https://challenges.cloudflare.com";

function trustedHost(value, allowPath) {
  // Only canonical host and port from the URL parser enter the Nginx header.
  if (!/^https:\/\/[a-z0-9.-]+(?::\d+)?(?:\/[^\s?#\\;,'"]*)?$/i.test(value)) {
    throw new Error("Expected an HTTPS panel address with an explicit host");
  }
  const url = new URL(value);

  if (
    !/^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$/i.test(url.hostname) ||
    url.hostname.includes("..") ||
    url.port === "0" ||
    (!allowPath && url.pathname !== "/")
  ) {
    throw new Error("Invalid panel origin");
  }

  return url.host;
}

export function renderNginx(template, env) {
  const hosts = new Set();
  const api = env.VITE_API_BASE || "";

  if (api && !/^\/(?!\/)[^\s\\?#]*$/.test(api)) {
    hosts.add(trustedHost(api, true));
  }
  const origins = env.FLZX_TRUSTED_PANEL_ORIGINS?.trim();

  if (origins) {
    for (const origin of origins.split(",")) {
      hosts.add(trustedHost(origin.trim(), false));
    }
  }

  const directives = template.match(/connect-src [^;]+/g);

  if (
    directives?.length !== 2 ||
    directives.some((d) => d !== defaultSources)
  ) {
    throw new Error("Unexpected Nginx connect-src template");
  }

  const sources = [defaultSources];

  for (const host of hosts) {
    sources.push(`https://${host}`, `wss://${host}`);
  }

  return template.replaceAll(defaultSources, sources.join(" "));
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href
) {
  const env = loadEnv("production", process.cwd(), ["VITE_", "FLZX_"]);
  const template = readFileSync("nginx.conf", "utf8");

  writeFileSync(process.argv[2], renderNginx(template, env));
}
