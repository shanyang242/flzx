import test from "node:test";
import assert from "node:assert/strict";

import {
  convertNyItemToForwardInput,
  isForwardTarget,
  parseNyFormatData,
} from "./import-format.ts";

test("parseNyFormatData parses concatenated ny JSON objects", () => {
  const input =
    '{"dest":["151.241.129.52:23609"],"listen_port":20224,"name":"灵玥-JP-Lpt【三网通用】"}{"dest":["64.81.33.2:24577"],"listen_port":41034,"name":"Yolo-US-Lpt【三网通用】"}';

  const result = parseNyFormatData(input);

  assert.equal(result.length, 2);
  assert.equal(result[0].error, undefined);
  assert.equal(result[1].error, undefined);
  assert.deepEqual(result[0].parsed?.dest, ["151.241.129.52:23609"]);
  assert.equal(result[0].parsed?.listen_port, 20224);
  assert.equal(result[1].parsed?.name, "Yolo-US-Lpt【三网通用】");
});

test("parseNyFormatData parses newline-separated ny JSON objects", () => {
  const input = [
    '{"dest":["1.1.1.1:1000","2.2.2.2:2000"],"listen_port":3000,"name":"A"}',
    '{"dest":["3.3.3.3:4000"],"listen_port":5000,"name":"B"}',
  ].join("\n");

  const result = parseNyFormatData(input);

  assert.equal(result.length, 2);
  assert.equal(result[0].error, undefined);
  assert.equal(result[1].error, undefined);
  assert.deepEqual(result[0].parsed?.dest, ["1.1.1.1:1000", "2.2.2.2:2000"]);
  assert.equal(result[0].parsed?.listen_port, 3000);
});

test("parseNyFormatData returns validation errors for invalid fields", () => {
  const input =
    '{"dest":[],"listen_port":0,"name":""}{"dest":["bad-address"],"listen_port":80,"name":"ok"}';

  const result = parseNyFormatData(input);

  assert.equal(result.length, 2);
  assert.match(result[0].error || "", /dest数组为空|listen_port|name/);
  assert.match(result[1].error || "", /目标地址格式错误/);
});

test("parseNyFormatData allows missing listen_port for auto assignment", () => {
  const input = '{"dest":["1.1.1.1:1000"],"name":"No Port"}';

  const result = parseNyFormatData(input);

  assert.equal(result.length, 1);
  assert.equal(result[0].error, undefined);
  assert.equal(result[0].parsed?.listen_port, null);
});

test("parseNyFormatData supports ny alias fields", () => {
  const input =
    '{"dst":["2.2.2.2:2000"],"listenPort":"3000","forward_name":"Alias A"}\n{"target":"3.3.3.3:4000,4.4.4.4:5000","port":6000,"forwardName":"Alias B"}';

  const result = parseNyFormatData(input);

  assert.equal(result.length, 2);
  assert.equal(result[0].error, undefined);
  assert.equal(result[1].error, undefined);
  assert.deepEqual(result[0].parsed?.dest, ["2.2.2.2:2000"]);
  assert.equal(result[0].parsed?.listen_port, 3000);
  assert.equal(result[0].parsed?.name, "Alias A");
  assert.deepEqual(result[1].parsed?.dest, ["3.3.3.3:4000", "4.4.4.4:5000"]);
  assert.equal(result[1].parsed?.listen_port, 6000);
  assert.equal(result[1].parsed?.name, "Alias B");
});

test("convertNyItemToForwardInput maps ny fields correctly", () => {
  const mapped = convertNyItemToForwardInput({
    dest: ["1.1.1.1:1111", "2.2.2.2:2222"],
    listen_port: 3333,
    name: "  Forward Name  ",
  });

  assert.deepEqual(mapped, {
    name: "Forward Name",
    inPort: 3333,
    remoteAddr: "1.1.1.1:1111,2.2.2.2:2222",
    strategy: "round",
  });
});

test("convertNyItemToForwardInput keeps null inPort for auto assignment", () => {
  const mapped = convertNyItemToForwardInput({
    dest: ["1.1.1.1:1111"],
    listen_port: null,
    name: "No Port",
  });

  assert.deepEqual(mapped, {
    name: "No Port",
    inPort: null,
    remoteAddr: "1.1.1.1:1111",
    strategy: "round",
  });
});

test("text and NY imports accept the same IPv6 and mixed targets", () => {
  const dest = [
    "[2001:db8::1]:443",
    "[::ffff:192.0.2.1]:80",
    "[::1]:1",
    "example.org:65535",
    "192.0.2.1:443",
  ];

  assert.ok(dest.every(isForwardTarget));
  const [result] = parseNyFormatData(
    JSON.stringify({ dest, name: "IPv6", listen_port: 32100 }),
  );

  assert.deepEqual(result.parsed?.dest, dest);
  for (const target of [
    "::1:443",
    "[::1]:0",
    "[:::]:443",
    "[::1]:65536",
    "999.0.0.1:80",
    "bad host:1",
    "[192.0.2.1]:80",
    "a:12x",
  ]) {
    assert.equal(isForwardTarget(target), false, target);
    assert.ok(
      parseNyFormatData(JSON.stringify({ dest: [target], name: "bad" }))[0]
        .error,
    );
  }
});

test("parseNyFormatData rejects names containing newlines or pipe delimiters", () => {
  for (const badName of ["a|b", "line1\n127.0.0.1:80|evil|30001", "line1\rline2"]) {
    const [res] = parseNyFormatData(
      JSON.stringify({ dest: ["192.0.2.1:443"], name: badName }),
    );

    assert.ok(res.error, `expected error for ${JSON.stringify(badName)}`);
  }
});
