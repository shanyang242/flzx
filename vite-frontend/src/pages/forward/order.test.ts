import test from "node:test";
import assert from "node:assert/strict";

import {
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
