import { execFileSync } from "node:child_process";
import { appendFileSync, readFileSync, writeFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

const images = {
  frontend: "flzx-panel-frontend",
  backend: "flzx-panel-backend",
  agent: "flzx-agent",
};
const components = Object.keys(images);
const digestPattern = /^sha256:[0-9a-f]{64}$/;

function checkVersion(version) {
  if (!/^[0-9][0-9A-Za-z.-]{0,127}$/.test(version) ||
      version.includes("..") || version.endsWith(".") || version.endsWith(".lock")) {
    throw new Error("Use a numeric version without a v prefix, e.g. 1.0.4");
  }
}

// Component tags are distinct Git refs. A full release and a single-component
// release with the same number would overwrite the same numeric GHCR tag.
export function plan({ component = "full", version, pushedTag }, tags = []) {
  // Same-version promotion is opt-in and can never be inferred from a tag push.
  if (component === "frontend-refresh") {
    checkVersion(version);
    if (pushedTag || !/^\d+\.\d+\.\d+$/.test(version) || !tags.includes(version) ||
        tags.includes("frontend-" + version)) {
      throw new Error("Select the existing numeric full release for a frontend refresh");
    }
    return { component: "frontend", version, tag: version, refresh: true };
  }
  if (pushedTag) {
    component = components.find(c => pushedTag.startsWith(c + "-")) ?? "full";
    version = component === "full" ? pushedTag : pushedTag.slice(component.length + 1);
  }
  if (component !== "full" && !components.includes(component)) {
    throw new Error("Unknown release component");
  }
  checkVersion(version);
  const tag = component === "full" ? version : component + "-" + version;
  const selected = component === "full" ? components : [component];
  for (const ref of [version, ...selected.map(c => c + "-" + version)]) {
    if (tags.includes(ref) && ref !== pushedTag) {
      throw new Error("Version already in use by " + ref);
    }
  }
  return { component, version, tag };
}

// A standalone panel build uses the last full release for the companion
// image. A backend-only build also pins the digest of that release's installer.
export function baseline(component, release) {
  checkVersion(release.tag_name);
  const result = { baseline: release.tag_name };
  if (component === "backend") {
    const script = release.assets.find(a => a.name === "install.sh");
    if (!digestPattern.test(script?.digest)) {
      throw new Error("Missing trusted install.sh digest on the last full release");
    }
    result.install_sha = script.digest.slice(7);
  }
  return result;
}

export function compose(template, component, version, base, owner) {
  if (component === "agent") throw new Error("Agent releases have no panel Compose file");
  checkVersion(version);
  checkVersion(base);
  let yaml = template.replaceAll("ghcr.io/shanyang242/", "ghcr.io/" + owner + "/");
  for (const name of ["frontend", "backend"]) {
    const pin = component === "full" || component === name ? version : base;
    const prefix = "${FLZX_" + name.toUpperCase() + "_VERSION:-${FLZX_VERSION:-";
    const image = "ghcr.io/" + owner + "/" + images[name] + ":";
    yaml = yaml.replaceAll(prefix + "latest}}", prefix + pin + "}}")
               .replaceAll(prefix + "dev}}", prefix + pin + "}}");
    if (!yaml.includes(image + prefix + pin + "}}")) {
      throw new Error("Unexpected Compose template for " + name);
    }
  }
  return yaml;
}

// Validate every required scan result before promoting even one image.
export function promotions(component, version, prefix, digests) {
  const { component: scope } = plan({ component, version });
  return components.filter(c => scope === "full" || scope === c).map(c => {
    if (!digestPattern.test(digests[c])) throw new Error("Missing scanned digest for " + c);
    const image = prefix + "/" + images[c];
    const args = ["buildx", "imagetools", "create", "-t", image + ":" + version];
    if (scope === "full") args.push("-t", image + ":latest");
    return [...args, image + "@" + digests[c]];
  });
}

export function checkRefresh(env, latest, mainSha) {
  if (env.GITHUB_EVENT_NAME !== "workflow_dispatch" || env.GITHUB_REF !== "refs/heads/main" ||
      !mainSha || mainSha !== env.GITHUB_SHA ||
      latest.tag_name !== env.VERSION || !latest.id || latest.draft || latest.prerelease ||
      latest.immutable || (env.RELEASE_ID && String(latest.id) !== env.RELEASE_ID) ||
      !["docker-compose-v4.yml", "install.sh"].every(name => latest.assets.some(a => a.name === name))) {
    throw new Error("Refresh requires current main and the latest editable full release");
  }
}

function refreshTarget(env) {
  const api = path => execFileSync("gh", ["api", "repos/" + env.GITHUB_REPOSITORY + path], { encoding: "utf8" });
  const latest = JSON.parse(api("/releases/latest"));
  checkRefresh(env, latest, JSON.parse(api("/git/ref/heads/main")).object.sha);
  return latest;
}

// These aliases keep the original and replacement multi-arch indexes pullable.
function revision(version, digest) {
  if (!digestPattern.test(digest)) throw new Error("Expected an image index digest");
  return version + "-rev-" + digest.slice(7, 19);
}

function frontendIndex(image, docker) {
  const inspect = tag => {
    const info = docker(["inspect", image + ":" + tag]);
    const match = /^Digest:\s+(sha256:[0-9a-f]{64})\s*$/m.exec(info);
    if (!match) throw new Error("No index digest for " + tag);
    return match[1];
  };
  const tagIndex = (digest, tags) => {
    docker(["create", ...tags.flatMap(tag => ["-t", image + ":" + tag]), image + "@" + digest]);
    for (const tag of tags) {
      if (inspect(tag) !== digest) throw new Error("Digest mismatch for " + tag);
    }
  };
  return { inspect, tagIndex };
}

// A retired standalone frontend can still have a numeric GHCR tag. Keep its
// exact index and verify the rollback tag before changing any release tags.
export function checkArchiveRequest(env) {
  if (!env.ARCHIVE_FRONTEND_DIGEST) return;
  if (env.COMPONENT !== "full" || env.GITHUB_EVENT_NAME !== "workflow_dispatch" ||
      env.GITHUB_REF !== "refs/heads/main" || !digestPattern.test(env.ARCHIVE_FRONTEND_DIGEST)) {
    throw new Error("Archiving requires a full release on main and the previous frontend index digest");
  }
}

export function archiveFrontend(image, version, expected, docker) {
  const tag = revision(version, expected);
  const { inspect, tagIndex } = frontendIndex(image, docker);
  if (inspect(version) !== expected) throw new Error("Unexpected existing frontend digest for " + version);
  tagIndex(expected, [tag]);
  console.log("Verified frontend rollback tag", image + ":" + tag, expected);
}

export function refreshFrontend(image, version, next, docker) {
  const { inspect, tagIndex } = frontendIndex(image, docker);
  const candidate = revision(version, next);
  const previous = inspect(version);
  if (previous !== inspect("latest")) throw new Error("Version and latest differ. Check frontend tags first");
  if (previous === next) throw new Error("This frontend is already published");
  tagIndex(previous, [revision(version, previous)]);
  tagIndex(next, [candidate]);
  tagIndex(next, [version, "latest"]);
  return previous;
}

export function frontendChanges(changelog, version) {
  const section = changelog.replaceAll("\r\n", "\n").split(/^## /m).find(s => s.startsWith(version + "\n"));
  const changes = section?.split(/^### /m).find(s => s.startsWith("前端更新（"));
  if (!changes?.trim().includes("\n")) throw new Error("Missing dated frontend update for " + version);
  return changes.trim();
}

export function refreshNotes(body, changes, env) {
  const marker = "<!-- flzx-frontend -->";
  const original = body.replace(/\r\n/g, "\n").split(marker).at(-1).trimStart();
  const source = "https://github.com/" + env.GITHUB_REPOSITORY + "/tree/" + env.GITHUB_SHA + "/vite-frontend";
  return [
    "## " + changes,
    "在部署目录执行以下命令，只拉取并重建前端容器。",
    "```bash\ndocker compose -f docker-compose-v4.yml up -d --no-deps --pull always frontend\n```",
    "[前端源码](" + source + ") · 前端镜像固定标签 `" + revision(env.VERSION, env.FRONTEND) +
      "` · 上一版 `" + revision(env.VERSION, env.PREVIOUS) + "`",
    marker, original,
  ].join("\n\n");
}

function run(command, env) {
  const { COMPONENT: component, VERSION: version, BASELINE: base, GITHUB_REPOSITORY: repo } = env;
  const owner = repo.split("/")[0].toLowerCase();
  checkArchiveRequest(env);
  if (command === "plan") {
    const pushedTag = env.GITHUB_EVENT_NAME === "push" ? env.GITHUB_REF_NAME : undefined;
    const tags = execFileSync("git", ["tag", "--list"], { encoding: "utf8" }).split(/\r?\n/);
    const p = plan({ component, version, pushedTag }, tags);
    const out = { ...p, owner };
    if (p.refresh) {
      out.release_id = refreshTarget(env).id;
      frontendChanges(readFileSync("doc/changelog.md", "utf8"), version);
    } else if (["backend", "frontend"].includes(p.component)) {
      const latest = execFileSync("gh", ["api", "repos/" + repo + "/releases/latest"]);
      Object.assign(out, baseline(p.component, JSON.parse(latest)));
    }
    for (const [key, val] of Object.entries(out)) {
      appendFileSync(env.GITHUB_OUTPUT, key + "=" + val + "\n");
    }
    console.log("Release plan", out);
  } else if (env.REFRESH === "true") {
    if (component !== "frontend" || !env.RELEASE_ID) throw new Error("Only frontend may be refreshed");
    const latest = refreshTarget(env);
    if (command === "publish") {
      const previous = refreshFrontend(env.REGISTRY + "/" + owner + "/" + images.frontend,
        version, env.FRONTEND, args => execFileSync("docker", ["buildx", "imagetools", ...args], { encoding: "utf8" }));
      appendFileSync(env.GITHUB_OUTPUT, "previous=" + previous + "\n");
    } else if (command === "refresh-notes") {
      const changes = frontendChanges(readFileSync("doc/changelog.md", "utf8"), version);
      const body = refreshNotes(latest.body ?? "", changes, env);
      execFileSync("gh", ["api", "--method", "PATCH", "repos/" + repo + "/releases/" + latest.id,
        "--input", "-"], { input: JSON.stringify({ body }) });
    } else {
      throw new Error("Refresh does not replace release assets");
    }
  } else if (command === "compose") {
    const yaml = compose(readFileSync("docker-compose-v4.yml", "utf8"), component,
      version, base || version, owner);
    writeFileSync("artifacts/docker-compose-v4.yml", yaml);
  } else if (command === "publish") {
    const commands = promotions(component, version, env.REGISTRY + "/" + owner, {
      frontend: env.FRONTEND, backend: env.BACKEND, agent: env.AGENT,
    });
    if (env.ARCHIVE_FRONTEND_DIGEST) {
      archiveFrontend(env.REGISTRY + "/" + owner + "/" + images.frontend,
        version, env.ARCHIVE_FRONTEND_DIGEST,
        args => execFileSync("docker", ["buildx", "imagetools", ...args], { encoding: "utf8" }));
    }
    for (const args of commands) execFileSync("docker", args, { stdio: "inherit" });
  } else {
    throw new Error("Expected plan, compose or publish");
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  run(process.argv[2], process.env);
}
