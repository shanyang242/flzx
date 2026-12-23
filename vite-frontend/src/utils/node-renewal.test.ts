import assert from "node:assert/strict";
import test from "node:test";

import {
  getNodeExpiryReminder,
  getNodeRenewalSnapshot,
} from "../pages/node/renewal.ts";

const day = 86_400_000;
const date = (year: number, month: number, d: number) =>
  new Date(year, month - 1, d).getTime();

test("月末到期后，概览不会把服务器页已经顺延的日期报成过期", () => {
  const expiryTime = date(2026, 1, 31);
  const now = expiryTime + 3_600_000;
  const renewal = getNodeRenewalSnapshot(expiryTime, "month", 7, now);

  assert.equal(renewal.nextDueTime, date(2026, 3, 3));
  assert.equal(renewal.state, "scheduled");
  assert.equal(renewal.diffDays, 31);
  assert.equal(
    getNodeExpiryReminder({ expiryTime, renewalCycle: "month" }, now),
    undefined,
  );
});

test("到期点立即按周期顺延，后台写回前后两个页面得到同一个日期", () => {
  const cases: [number, string, number][] = [
    [date(2026, 2, 8), "month", date(2026, 3, 8)],
    [date(2024, 1, 31), "month", date(2024, 3, 2)],
    [date(2024, 2, 29), "year", date(2025, 3, 1)],
    [date(2026, 11, 10), "quarter", date(2027, 2, 10)],
    [date(2026, 12, 10), "2m", date(2027, 2, 10)],
  ];

  for (const [expiryTime, renewalCycle, next] of cases) {
    const before = getNodeRenewalSnapshot(
      expiryTime,
      renewalCycle,
      7,
      expiryTime - 1,
    );
    const at = getNodeRenewalSnapshot(expiryTime, renewalCycle, 7, expiryTime);

    assert.equal(before.nextDueTime, expiryTime);
    assert.equal(at.nextDueTime, next);
    for (const stored of [expiryTime, next]) {
      const now = next - 2 * day;
      const node = getNodeRenewalSnapshot(stored, renewalCycle, 7, now);

      assert.equal(node.state, "dueSoon");
      assert.deepEqual(
        getNodeExpiryReminder({ expiryTime: stored, renewalCycle }, now),
        {
          at: node.nextDueTime,
          days: 2,
        },
      );
    }
  }
});

test("漏过多期、关闭提醒和旧的一次性日期保留各自语义", () => {
  const now = date(2026, 8, 8);
  const node = { expiryTime: date(2026, 3, 10), renewalCycle: "month" };

  assert.deepEqual(getNodeExpiryReminder(node, now), {
    at: date(2026, 8, 10),
    days: 2,
  });
  assert.equal(
    getNodeExpiryReminder({ ...node, expiryReminderDismissed: 1 }, now),
    undefined,
  );
  assert.equal(getNodeExpiryReminder({}, now), undefined);
  assert.deepEqual(getNodeExpiryReminder({ expiryTime: now - day }, now), {
    at: now - day,
    days: -1,
  });
  assert.equal(
    getNodeExpiryReminder({ expiryTime: now + 30 * day }, now)?.days,
    30,
  );
  assert.equal(
    getNodeExpiryReminder({ expiryTime: now + 30 * day + 1 }, now),
    undefined,
  );
});
