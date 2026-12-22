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

function run(command, env) {
  const { COMPONENT: component, VERSION: version, BASELINE: base, GITHUB_REPOSITORY: repo } = env;
  const owner = repo.split("/")[0].toLowerCase();
  if (command === "plan") {
    const pushedTag = env.GITHUB_EVENT_NAME === "push" ? env.GITHUB_REF_NAME : undefined;
    const tags = execFileSync("git", ["tag", "--list"], { encoding: "utf8" }).split(/\r?\n/);
    const p = plan({ component, version, pushedTag }, tags);
    const out = { ...p, owner };
    if (["backend", "frontend"].includes(p.component)) {
      const latest = execFileSync("gh", ["api", "repos/" + repo + "/releases/latest"]);
      Object.assign(out, baseline(p.component, JSON.parse(latest)));
    }
    for (const [key, val] of Object.entries(out)) {
      appendFileSync(env.GITHUB_OUTPUT, key + "=" + val + "\n");
    }
    console.log("Release plan", out);
  } else if (command === "compose") {
    const yaml = compose(readFileSync("docker-compose-v4.yml", "utf8"), component,
      version, base || version, owner);
    writeFileSync("artifacts/docker-compose-v4.yml", yaml);
  } else if (command === "publish") {
    const commands = promotions(component, version, env.REGISTRY + "/" + owner, {
      frontend: env.FRONTEND, backend: env.BACKEND, agent: env.AGENT,
    });
    for (const args of commands) execFileSync("docker", args, { stdio: "inherit" });
  } else {
    throw new Error("Expected plan, compose or publish");
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  run(process.argv[2], process.env);
}
