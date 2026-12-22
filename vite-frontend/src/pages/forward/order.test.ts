import test from "node:test";
import assert from "node:assert/strict";

import {
  planForwardMove,
  reorderForwardsPreservingHiddenSlots,
  sortForwardsWithFallbackOrder,
} from "./order.ts";

test("swapping filtered items in compact mode preserves hidden items and full order after clearing filter", () => {
  const initialForwards = [
    { id: 1, userId: 1, inx: 0 },
    { id: 2, userId: 1, inx: 1 },
    { id: 3, userId: 1, inx: 2 },
    { id: 4, userId: 1, inx: 3 },
  ];
  const fullOrderedIds = sortForwardsWithFallbackOrder(initialForwards).map(
    (f) => f.id,
  );

  // Filter matches only the 3rd and 4th items ([3, 4]) and swaps them.
  const nextFullOrder = reorderForwardsPreservingHiddenSlots(
    fullOrderedIds,
    [3, 4],
    4,
    3,
  );

  assert.deepEqual(nextFullOrder, [1, 2, 4, 3]);

  // Simulate persisted DB indices and clearing the filter.
  const indexById = new Map(nextFullOrder!.map((id, idx) => [id, idx]));
  const updatedForwards = initialForwards.map((f) => ({
    ...f,
    inx: indexById.get(f.id)!,
  }));
  const afterClearFilter = sortForwardsWithFallbackOrder(updatedForwards).map(
    (f) => f.id,
  );

  assert.deepEqual(afterClearFilter, [1, 2, 4, 3]);
});

test("swapping filtered items starting from all-zero initial DB indices still produces conflict-free full order", () => {
  const initialZeroInx = [
    { id: 1, userId: 1, inx: 0 },
    { id: 2, userId: 1, inx: 0 },
    { id: 3, userId: 1, inx: 0 },
    { id: 4, userId: 1, inx: 0 },
  ];
  const fullOrderedIds = sortForwardsWithFallbackOrder(
    initialZeroInx,
    [1, 2, 3, 4],
  ).map((f) => f.id);

  // Even when swapping first two or non-contiguous items [1, 3], all 4 items get distinct monotonic inx values.
  const swappedNonContiguous = reorderForwardsPreservingHiddenSlots(
    fullOrderedIds,
    [1, 3],
    3,
    1,
  );

  assert.deepEqual(swappedNonContiguous, [3, 2, 1, 4]);

  const indexById = new Map(swappedNonContiguous!.map((id, idx) => [id, idx]));
  const persisted = initialZeroInx.map((f) => ({
    ...f,
    inx: indexById.get(f.id)!,
  }));

  assert.deepEqual(
    sortForwardsWithFallbackOrder(persisted).map((f) => f.id),
    [3, 2, 1, 4],
  );
});

test("reorderForwardsPreservingHiddenSlots handles multi-item shifts and rejects no-op drags", () => {
  assert.deepEqual(
    reorderForwardsPreservingHiddenSlots(
      [10, 20, 30, 40, 50],
      [20, 40, 50],
      50,
      20,
    ),
    [10, 50, 30, 20, 40],
  );
  assert.equal(
    reorderForwardsPreservingHiddenSlots([1, 2, 3], [1, 2], 1, 1),
    null,
  );
  assert.equal(
    reorderForwardsPreservingHiddenSlots([1, 2, 3], [1, 2], 99, 1),
    null,
  );
});

test("a filtered drag only submits changed rules with their actual previous indices", () => {
  const items = [
    { id: 21, userId: 2, inx: -8 },
    { id: 22, userId: 2, inx: -5 },
    { id: 23, userId: 1, inx: 7 },
    { id: 25, userId: 1, inx: 10 },
    { id: 24, userId: 1, inx: 30 },
    { id: 26, userId: 1, inx: 50 },
  ];

  assert.deepEqual(planForwardMove(items, [23, 24, 26], 23, 24), {
    order: [21, 22, 24, 25, 23, 26],
    move: [
      { id: 24, expectedInx: 30 },
      { id: 23, expectedInx: 7 },
    ],
  });
  assert.equal(planForwardMove(items, [23, 99], 23, 99), null);
});

test("a list above the direct-write limit still sends just the affected pair", () => {
  const items = Array.from({ length: 2001 }, (_, i) => ({
    id: i + 1,
    userId: i < 1999 ? 2 : 1,
    inx: 0,
  }));

  assert.deepEqual(planForwardMove(items, [2000, 2001], 2001, 2000)?.move, [
    { id: 2001, expectedInx: 0 },
    { id: 2000, expectedInx: 0 },
  ]);
});

test("first drag preserves a cached all-zero order without including other owners", () => {
  const rows = [1, 2, 3, 4, 5].map((id) => ({
    id,
    userId: id === 1 ? 2 : 1,
    inx: 0,
  }));
  const ordered = sortForwardsWithFallbackOrder(rows, [4, 2, 3, 5]);
  const plan = planForwardMove(ordered, [2, 5], 5, 2);

  assert.deepEqual(plan?.order, [4, 5, 3, 2, 1]);
  assert.deepEqual(
    plan?.move.map((item) => item.id),
    [4, 5, 3, 2],
  );
});
