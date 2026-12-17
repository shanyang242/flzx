import test from "node:test";
import assert from "node:assert/strict";

import { validateNewPassword } from "./password.ts";

test("rejects blank passwords without stripping meaningful spaces", () => {
  assert.equal(validateNewPassword("      "), "密码不能为空");
  assert.equal(
    validateNewPassword("\t\u3000\u00a0\u0085\ufeff ", "新密码"),
    "新密码不能为空",
  );
  assert.equal(validateNewPassword(" pass "), null);
});

test("validateNewPassword counts Unicode characters for minimum and UTF-8 bytes for 72-byte ceiling", () => {
  assert.equal(validateNewPassword("12345"), "密码长度不能少于 6 个字符");
  assert.equal(validateNewPassword("你好"), "密码长度不能少于 6 个字符");
  assert.equal(validateNewPassword("你好世界啊"), "密码长度不能少于 6 个字符");
  assert.equal(
    validateNewPassword("😀😁😂🤣😃", "新密码"),
    "新密码长度不能少于 6 个字符",
  );

  assert.equal(validateNewPassword("123456"), null);
  assert.equal(validateNewPassword("你好世界测试"), null);
  assert.equal(validateNewPassword("😀😁😂🤣😃😄"), null);
  assert.equal(validateNewPassword("a".repeat(21), "新密码"), null);
  assert.equal(validateNewPassword("a".repeat(72)), null);
  assert.equal(validateNewPassword("中".repeat(24)), null);
  assert.equal(validateNewPassword("😀".repeat(18)), null);

  assert.equal(
    validateNewPassword("a".repeat(73)),
    "密码长度不能超过 72 个字节",
  );
  assert.equal(
    validateNewPassword("中".repeat(25), "新密码"),
    "新密码长度不能超过 72 个字节",
  );
  assert.equal(
    validateNewPassword("😀".repeat(19)),
    "密码长度不能超过 72 个字节",
  );
});
