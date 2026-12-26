import assert from "node:assert/strict";
import test from "node:test";
import { execFileSync } from "node:child_process";
import { createHash, generateKeyPairSync, verify } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { archiveFrontend, baseline, checkArchiveRequest, checkRefresh, compose, frontendChanges, plan, promotions,
  refreshFrontend, refreshNotes } from "./release.mjs";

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

test("same-version frontend refresh requires an explicit request for the latest full release on main", () => {
  const request = { component: "frontend-refresh", version };
  assert.deepEqual(plan(request, [version]), { component: "frontend", tag: version, version, refresh: true });
  assert.throws(() => plan(request, []));
  assert.throws(() => plan(request, [version, "frontend-" + version]));
  assert.throws(() => plan({ ...request, pushedTag: version }, [version]));
  assert.throws(() => plan({ pushedTag: "frontend-" + version }, [version]));
  const env = { VERSION: version, GITHUB_EVENT_NAME: "workflow_dispatch",
    GITHUB_SHA: "head", GITHUB_REF: "refs/heads/main", RELEASE_ID: "17" };
  const release = { tag_name: version, id: 17, assets: [{ name: "docker-compose-v4.yml" }, { name: "install.sh" }] };
  checkRefresh(env, release, "head");
  for (const invalid of [{ id: 18 }, { tag_name: "1.0.0" }, { draft: true }, { immutable: true },
    { prerelease: true }, { assets: [] }]) {
    assert.throws(() => checkRefresh(env, { ...release, ...invalid }, "head"));
  }
  assert.throws(() => checkRefresh(env, release, "newer"));
  assert.throws(() => checkRefresh({ ...env, GITHUB_REF: "refs/tags/main" }, release, "head"));
  assert.throws(() => checkRefresh({ ...env, GITHUB_EVENT_NAME: "push" }, release, "head"));
});

test("full release can pin an explicitly selected old frontend without moving its numeric tag", () => {
  const env = { COMPONENT: "full", GITHUB_EVENT_NAME: "workflow_dispatch",
    GITHUB_REF: "refs/heads/main", ARCHIVE_FRONTEND_DIGEST: digest };
  checkArchiveRequest({});
  checkArchiveRequest(env);
  for (const invalid of [{ COMPONENT: "frontend" }, { GITHUB_EVENT_NAME: "push" },
    { GITHUB_REF: "refs/heads/other" }, { ARCHIVE_FRONTEND_DIGEST: "invalid" }]) {
    assert.throws(() => checkArchiveRequest({ ...env, ...invalid }));
  }
  assert.throws(() => plan({ version, component: "full" }, ["frontend-" + version]));
  const image = prefix + "/" + names.frontend;
  const alias = image + ":" + version + "-rev-eeeeeeeeeeee";
  const writes = [];
  const docker = args => {
    if (args[0] === "inspect") return "Digest: " + digest + "\n";
    writes.push(args);
  };
  assert.throws(() => archiveFrontend(image, version, "sha256:" + "a".repeat(64), docker));
  assert.deepEqual(writes, []);
  archiveFrontend(image, version, digest, docker);
  assert.deepEqual(writes, [["create", "-t", alias, image + "@" + digest]]);
  assert.throws(() => archiveFrontend(image, version, digest, args =>
    args[1] === alias ? "Digest: sha256:" + "b".repeat(64) : docker(args)), /Digest mismatch/);
});

test("refresh archives both indexes before moving only frontend tags", () => {
  const image = prefix + "/" + names.frontend;
  const previous = "sha256:" + "a".repeat(64);
  const tags = new Map([[image + ":" + version, previous], [image + ":latest", previous]]);
  const writes = [];
  const docker = ([cmd, ...args]) => {
    if (cmd === "inspect") return "Name:      " + args[0] + "\nDigest:    " + tags.get(args[0]) + "\n";
    assert.equal(cmd, "create");
    const source = args.pop();
    assert.ok(source.startsWith(image + "@"));
    while (args.length) {
      assert.equal(args.shift(), "-t");
      const tag = args.shift();
      writes.push(tag);
      tags.set(tag, source.slice(image.length + 1));
    }
  };
  assert.throws(() => refreshFrontend(image, version, "", docker));
  tags.set(image + ":latest", digest);
  assert.throws(() => refreshFrontend(image, version, digest, docker));
  assert.deepEqual(writes, []);
  tags.set(image + ":latest", previous);
  assert.throws(() => refreshFrontend(image, version, digest, args => {
    if (args[0] === "inspect") return docker(args);
  }), /No index digest/);
  assert.deepEqual(writes, []);
  assert.equal(refreshFrontend(image, version, digest, docker), previous);
  assert.deepEqual(writes, ["1.2.3-rev-aaaaaaaaaaaa", "1.2.3-rev-eeeeeeeeeeee", version, "latest"]
    .map(tag => image + ":" + tag));
  assert.equal(tags.get(writes[0]), previous);
  for (const target of writes.slice(1)) assert.equal(tags.get(target), digest);
});

test("refresh notes preserve the full release and replace only the last frontend notice", () => {
  const update = "前端更新（2026-12-23）\n\n- 新图标";
  const changes = "## 1.2.3\n\n2026-12-22\n\n### " + update + "\n\n### 节点\n\n- 原说明\n\n## 1.0.3\n";
  assert.equal(frontendChanges(changes, version), update);
  assert.throws(() => frontendChanges(changes, "1.0.3"));
  const env = { VERSION: version, GITHUB_REPOSITORY: "example/flzx", GITHUB_SHA: "abc",
    PREVIOUS: "sha256:" + "a".repeat(64), FRONTEND: digest };
  const body = "## 更新内容\n\n- 备份数据\n";
  const notes = refreshNotes(body, update, env);
  assert.ok(notes.endsWith(body));
  assert.ok(notes.includes("--no-deps --pull always frontend"));
  assert.ok(notes.includes("1.2.3-rev-aaaaaaaaaaaa"));
  assert.equal(refreshNotes(notes, update, env), notes);
});

test("standalone backend requires a trusted installer from a full release", () => {
  const release = { tag_name: "1.0.3", assets: [{ name: "install.sh", digest }] };
  assert.deepEqual(baseline("backend", release), { baseline: "1.0.3", install_sha: digest.slice(7) });
  assert.throws(() => baseline("backend", { ...release, assets: [] }));
  assert.throws(() => baseline("frontend", { ...release, tag_name: "agent-1.2.3" }));
});

test("online agent releases pin the signing key and authenticate the complete installer", t => {
  const cwd = scratch(t);
  const signer = resolve(".github/scripts/agent-sign.mjs");
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  const env = { ...process.env, FLZX_AGENT_SIGNING_KEY: privateKey.export({ format: "pem", type: "pkcs8" }) };
  const run = (...args) => execFileSync(process.execPath, [signer, ...args], { cwd, env, stdio: "pipe" });
  const raw = Buffer.from(publicKey.export({ format: "jwk" }).x, "base64url");
  assert.equal(run("public").toString().trim(), raw.toString("hex"));
  mkdirSync(join(cwd, "artifacts"));
  const path = join(cwd, "artifacts", "install.sh");
  const installer = readFileSync("install.sh");
  writeFileSync(path, installer);
  assert.throws(() => run("sign", "0".repeat(64)), /does not match/);
  run("sign", raw.toString("hex"));
  const signature = readFileSync(path + ".sig");
  assert.equal(verify(null, installer, publicKey, signature), true);
  assert.equal(verify(null, installer.subarray(1), publicKey, signature), false);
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
    assert.match(script, /^UPDATE_PROTOCOL="1"$/m);
    assert.ok(script.includes('REPO="example/flzx"'));
    assert.ok(script.includes('PINNED_VERSION="' + tag + '"'));
    for (const arch of ["amd64", "arm64"]) {
      assert.ok(script.includes('PINNED_SHA256_' + arch.toUpperCase() + '="' + hash(arch) + '"'));
    }
    assert.equal(read(join(out, "outputs")).trim(), "install_sha=" + hash(script));
    execFileSync("bash", ["-c", "sha256sum -c flzx-agent-amd64.sha256 flzx-agent-arm64.sha256 install.sh.sha256"], { cwd: out });
  });
}
