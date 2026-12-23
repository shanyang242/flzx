import type { NodeEditSnapshot } from "./node-update.ts";

import assert from "node:assert/strict";
import test from "node:test";

import { mergeNodeEdit, nodeEditPayload, nodeFields } from "./node-update.ts";

const opened: NodeEditSnapshot = {
  node: {
    id: 7,
    name: "relay",
    serverIp: "192.0.2.1",
    ip: "192.0.2.1",
    port: "10000-65535",
    status: 1,
    connectionStatus: "online",
  },
  form: {
    id: 7,
    name: "relay",
    serverHost: "",
    serverIpV4: "192.0.2.1",
    serverIpV6: "",
    port: "10000-65535",
    remark: "",
    expiryTime: 0,
    renewalCycle: "",
    tcpListenAddr: "[::]",
    udpListenAddr: "[::]",
    blockHttp: false,
    blockTls: false,
    blockSocks: false,
    interfaceName: "",
    extraIPs: "",
  },
};

test("saving a remark omits old filter settings and legacy address defaults", () => {
  const edit = nodeEditPayload({ ...opened.form, remark: "  new  " }, opened);

  assert.deepEqual(edit, { id: 7, remark: "new", expected: { remark: "" } });
  const polled = { ...opened.node, blockTls: true };

  assert.deepEqual(mergeNodeEdit(polled, edit), { ...polled, remark: "new" });
  assert.deepEqual(nodeEditPayload(opened.form, opened), {
    id: 7,
    expected: {},
  });
});

test("clears preserve false, zero and empty strings with their old values", () => {
  const old = {
    blockTls: true,
    remark: "note",
    expiryTime: 1900000000000,
    renewalCycle: "month",
    extraIPs: "192.0.2.3",
  };

  assert.deepEqual(
    nodeEditPayload(opened.form, {
      ...opened,
      form: { ...opened.form, ...old },
    }),
    {
      id: 7,
      remark: "",
      blockTls: false,
      expiryTime: 0,
      renewalCycle: "",
      extraIPs: "",
      expected: old,
    },
  );
});

test("changing one schedule field also checks the original anchor", () => {
  const form = {
    ...opened.form,
    expiryTime: 1900000000000,
    renewalCycle: "month",
  };

  assert.deepEqual(
    nodeEditPayload({ ...form, renewalCycle: "year" }, { ...opened, form }),
    {
      id: 7,
      renewalCycle: "year",
      expected: { expiryTime: form.expiryTime, renewalCycle: "month" },
    },
  );
});

test("switching from a legacy IP to a host guards the stored address columns", () => {
  const form = { ...opened.form, serverIpV4: "", serverHost: "relay.example" };

  assert.deepEqual(nodeEditPayload(form, opened), {
    id: 7,
    serverIpV4: "",
    serverIp: "relay.example",
    expected: { serverIp: "192.0.2.1", serverIpV4: "", serverIpV6: "" },
  });
  const create = nodeFields(form);

  assert.equal(create.serverIp, "relay.example");
  assert.equal(create.blockTls, false);
  assert.equal("expected" in create, false);
  assert.equal("serverHost" in create, false);
});
