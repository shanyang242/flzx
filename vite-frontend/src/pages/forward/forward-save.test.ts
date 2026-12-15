import test from "node:test";
import assert from "node:assert/strict";

import {
  formatPortRanges,
  portForSave,
  tunnelPortRanges,
} from "./port-ranges.ts";
import { matchesForwardSave } from "./save-match.ts";

test("rollback, pending deployment and unrelated changes do not confirm a save", () => {
  const expected = {
    id: 31,
    name: "new name",
    tunnelId: 10,
    remoteAddr: "[::1]:443",
    strategy: "round",
    proxyProtocolReceive: 1,
    proxyProtocolSend: 2,
    inPort: 30001,
    inIp: "192.0.2.1",
  };
  const actual = {
    ...expected,
    status: 1,
    updatedTime: 200,
    inIp: "192.0.2.1:30001",
    listenIp: "192.0.2.1",
  };

  assert.ok(matchesForwardSave(actual, expected));
  for (const change of [
    { id: 32 },
    { savePending: true },
    { name: "old name" },
    { tunnelId: 11 },
    { remoteAddr: "[::1]:80" },
    { inPort: 31001 },
    { listenIp: "" },
    { strategy: "hash" },
    { proxyProtocolReceive: 0 },
    { proxyProtocolSend: 0 },
  ]) {
    assert.equal(
      matchesForwardSave({ ...actual, ...change }, expected),
      false,
      JSON.stringify(change),
    );
  }
  assert.ok(
    matchesForwardSave(actual, {
      ...expected,
      inIp: undefined,
      inPort: null,
      id: undefined,
    }),
  );
});

test("port ranges keep their gaps, empty intersections and legacy fallback", () => {
  const tunnel = {
    portRanges: [
      { min: 30000, max: 30010 },
      { min: 31000, max: 31000 },
    ],
    portRangeMin: 30000,
    portRangeMax: 31000,
  };

  assert.equal(
    formatPortRanges(tunnelPortRanges(tunnel)),
    "30000-30010、31000",
  );
  assert.deepEqual(tunnelPortRanges({ ...tunnel, portRanges: [] }), []);
  assert.deepEqual(tunnelPortRanges({ ...tunnel, portRanges: undefined }), [
    { min: 30000, max: 31000 },
  ]);
  assert.equal(tunnelPortRanges(undefined), null);
});

test("editing other fields preserves different ports on each entry", () => {
  const original = { tunnelId: 10, inPort: 30001 };

  assert.equal(portForSave(original, original), undefined);
  assert.equal(portForSave(original, { ...original, inPort: null }), undefined);
  assert.equal(portForSave(original, { ...original, inPort: 30002 }), 30002);
  assert.equal(portForSave(original, { ...original, tunnelId: 11 }), 30001);
  assert.equal(portForSave(undefined, original), 30001);
});
