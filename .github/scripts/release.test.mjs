import assert from "node:assert/strict";
import test from "node:test";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { baseline, compose, plan, promotions } from "./release.mjs";

const prefix = "ghcr.io/example";
const version = "1.2.3";
const names = { frontend: "flzx-panel-frontend", backend: "flzx-panel-backend", agent: "flzx-agent" };
const digest = "sha256:" + "e".repeat(64);
const template = readFileSync("docker-compose-v4.yml", "utf8");
const read = file => readFileSync(file, "utf8").replaceAll("\r\n", "\n");

function scratch(t) {
  const dir = mkdtempSync(join(tmpdir(), "flzx-release-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return dir;
}

function bash(file, args, options) {
  return execFileSync("bash", ["-c", read(file), file, ...args], { encoding: "utf8", ...options });
}

for (const component of ["full", ...Object.keys(names)]) {
  const tag = component === "full" ? version : component + "-" + version;
  const selected = component === "full" ? Object.keys(names) : [component];

  test(component + ": manual and tag-triggered releases promote only scanned images", () => {
    const expected = { component, version, tag };
    assert.deepEqual(plan({ component, version }), expected);
    assert.deepEqual(plan({ pushedTag: tag }, [tag]), expected);
    const digests = Object.fromEntries(selected.map(c => [c, digest]));
    const commands = promotions(component, version, prefix, digests);
    assert.equal(commands.length, selected.length);
    for (const [i, c] of selected.entries()) {
      const image = prefix + "/" + names[c];
      assert.deepEqual(commands[i], [
        "buildx", "imagetools", "create", "-t", image + ":" + version,
        ...(component === "full" ? ["-t", image + ":latest"] : []), image + "@" + digest,
      ]);
      assert.throws(() => promotions(component, version, prefix, { ...digests, [c]: "" }));
    }
  });

  test(component + ": release notes contain only published image references", t => {
    const changelog = join(scratch(t), "changelog.md");
    writeFileSync(changelog, "## " + tag + "\n\n2026-12-23\n\n- Changes here\n\n## 1.0.0\n\nOlder\n");
    const body = bash(".github/scripts/release-notes.sh",
      [version, "example/flzx", prefix, "HEAD", component],
      { env: { ...process.env, CHANGELOG: changelog.replaceAll("\\", "/"), INSTALL_SHA: digest.slice(7) } });
    assert.match(body, /Changes here/);
    assert.doesNotMatch(body, /Older|2026-12-23/);
    for (const [c, name] of Object.entries(names)) {
      assert.equal(body.includes("docker pull " + prefix + "/" + name + ":" + version), selected.includes(c));
    }
    if (selected.includes("agent")) assert.ok(body.includes("FLZX_AGENT_VERSION=" + tag));
  });

  if (component !== "agent") {
    test(component + ": Compose defaults to the correct pair of images", () => {
      const yaml = compose(template, component, version, "1.0.3", "example");
      for (const c of ["frontend", "backend"]) {
        const v = selected.includes(c) ? version : "1.0.3";
        assert.ok(yaml.includes(prefix + "/" + names[c] + ":${FLZX_" + c.toUpperCase() + "_VERSION:-${FLZX_VERSION:-" + v + "}}"));
      }
      assert.doesNotMatch(yaml, /shanyang242|:-latest|:-dev/);
      assert.ok(yaml.includes("FLZX_AGENT_VERSION: ${FLZX_AGENT_VERSION:-}"));
    });
  }
}

test("invalid versions and colliding image tags fail before building", () => {
  for (const bad of ["", "latest", "v1", "1;exit", "1.2\n3", "1/0", "1..0", "2.lock", "1."]) {
    assert.throws(() => plan({ version: bad }));
  }
  assert.throws(() => plan({ version, component: "unknown" }));
  assert.throws(() => plan({ version, component: "frontend" }, [version]));
  assert.throws(() => plan({ version, component: "full" }, ["agent-" + version]));
  assert.throws(() => plan({ version, component: "agent" }, ["agent-" + version]));
  assert.equal(plan({ version, component: "backend" }, ["frontend-" + version]).tag, "backend-" + version);
});

test("standalone backend requires a trusted installer from a full release", () => {
  const release = { tag_name: "1.0.3", assets: [{ name: "install.sh", digest }] };
  assert.deepEqual(baseline("backend", release), { baseline: "1.0.3", install_sha: digest.slice(7) });
  assert.throws(() => baseline("backend", { ...release, assets: [] }));
  assert.throws(() => baseline("frontend", { ...release, tag_name: "agent-1.2.3" }));
});

for (const tag of [version, "agent-" + version]) {
  test(tag + ": release installer is pinned to both architecture binaries", t => {
    const cwd = scratch(t);
    const bundle = resolve(".github/scripts/agent-bundle.sh");
    const hash = value => createHash("sha256").update(value).digest("hex");
    writeFileSync(join(cwd, "install.sh"), read("install.sh"));
    // The bundler copies install.sh into its output directory.
    const out = mkdtempSync(join(cwd, "output-"));
    for (const arch of ["amd64", "arm64"]) writeFileSync(join(out, "flzx-agent-" + arch), arch);
    bash(bundle, [tag, "example/flzx", out.replaceAll("\\", "/")], { cwd, env: { ...process.env, GITHUB_OUTPUT: "outputs" } });
    const script = read(join(out, "install.sh"));
    assert.ok(script.includes('REPO="example/flzx"'));
    assert.ok(script.includes('PINNED_VERSION="' + tag + '"'));
    for (const arch of ["amd64", "arm64"]) {
      assert.ok(script.includes('PINNED_SHA256_' + arch.toUpperCase() + '="' + hash(arch) + '"'));
    }
    assert.equal(read(join(out, "outputs")).trim(), "install_sha=" + hash(script));
    execFileSync("bash", ["-c", "sha256sum -c flzx-agent-amd64.sha256 flzx-agent-arm64.sha256 install.sh.sha256"], { cwd: out });
  });
}
