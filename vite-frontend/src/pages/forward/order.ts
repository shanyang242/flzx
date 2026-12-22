import { loadStoredOrder } from "../../utils/order-storage.ts";

export interface ForwardOrderItem {
  id: number;
  userId?: number;
  inx?: number;
}

export const FORWARD_ORDER_KEY = "forward-order";

export const getUserScopedForwards = <T extends ForwardOrderItem>(
  forwards: T[],
  currentUserId: number | null,
): T[] => {
  if (currentUserId === null) {
    return forwards;
  }

  return forwards.filter((item) => item.userId === currentUserId);
};

export const sortForwardsWithFallbackOrder = <T extends ForwardOrderItem>(
  forwards: readonly T[],
  fallbackOrder: readonly number[] = [],
): T[] => {
  if (forwards.length === 0) {
    return [];
  }

  const sortedByDb = [...forwards].sort((a, b) => {
    const aInx = a.inx ?? 0;
    const bInx = b.inx ?? 0;

    if (aInx !== bInx) {
      return aInx - bInx;
    }

    return (a.id ?? 0) - (b.id ?? 0);
  });

  if (
    fallbackOrder.length > 0 &&
    sortedByDb.every((f) => f.inx === undefined || f.inx === 0)
  ) {
    const forwardMap = new Map(sortedByDb.map((f) => [f.id, f]));
    const localSorted: T[] = [];
    const included = new Set<number>();

    fallbackOrder.forEach((id) => {
      const forward = forwardMap.get(id);

      if (forward && !included.has(id)) {
        localSorted.push(forward);
        included.add(id);
      }
    });

    sortedByDb.forEach((forward) => {
      if (!included.has(forward.id)) {
        localSorted.push(forward);
      }
    });

    return localSorted;
  }

  return sortedByDb;
};

export const buildForwardOrder = <T extends ForwardOrderItem>(
  forwards: T[],
  currentUserId: number | null,
): { order: number[]; fromDatabase: boolean } => {
  const userForwards = getUserScopedForwards(forwards, currentUserId);

  const hasDbOrdering = userForwards.some(
    (item) => item.inx !== undefined && item.inx !== 0,
  );

  if (hasDbOrdering) {
    const dbOrder = [...userForwards]
      .sort((a, b) => {
        const diff = (a.inx ?? 0) - (b.inx ?? 0);

        return diff !== 0 ? diff : a.id - b.id;
      })
      .map((item) => item.id);

    return { order: dbOrder, fromDatabase: true };
  }

  return {
    order: loadStoredOrder(
      FORWARD_ORDER_KEY,
      userForwards.map((item) => item.id),
    ),
    fromDatabase: false,
  };
};

/**
 * Moves `activeId` onto `overId` within `visibleIds`, then writes the reordered
 * visible items back into the exact positions they occupied in `fullOrderedIds`
 * so hidden/filtered items keep their relative positions and indices.
 */
export const reorderForwardsPreservingHiddenSlots = (
  fullOrderedIds: readonly number[],
  visibleIds: readonly number[],
  activeId: number,
  overId: number,
): number[] | null => {
  if (activeId === overId) {
    return null;
  }

  const oldVisibleIndex = visibleIds.indexOf(activeId);
  const newVisibleIndex = visibleIds.indexOf(overId);

  if (
    oldVisibleIndex === -1 ||
    newVisibleIndex === -1 ||
    oldVisibleIndex === newVisibleIndex
  ) {
    return null;
  }

  const reorderedVisible = [...visibleIds];
  const [moved] = reorderedVisible.splice(oldVisibleIndex, 1);

  reorderedVisible.splice(newVisibleIndex, 0, moved);

  const baseFull = [...fullOrderedIds];
  const fullSet = new Set(baseFull);

  reorderedVisible.forEach((id) => {
    if (!fullSet.has(id)) {
      baseFull.push(id);
      fullSet.add(id);
    }
  });

  const visibleSet = new Set(reorderedVisible);
  let visibleCursor = 0;
  let changed = false;

  const nextFullOrder = baseFull.map((id) => {
    if (!visibleSet.has(id)) {
      return id;
    }
    const replacement = reorderedVisible[visibleCursor];

    visibleCursor += 1;
    if (replacement !== id) {
      changed = true;
    }

    return replacement;
  });

  return changed ? nextFullOrder : null;
};

// Send a permutation of the affected positions, not a snapshot of every
// rule's rank. The server checks the original ranks and fills the same slots.
export const planForwardMove = (
  ordered: readonly ForwardOrderItem[],
  visibleIds: readonly number[],
  activeId: number,
  overId: number,
) => {
  const byId = new Map(ordered.map((item) => [item.id, item]));

  if (visibleIds.some((id) => !byId.has(id))) return null;

  const order = reorderForwardsPreservingHiddenSlots(
    ordered.map((item) => item.id),
    visibleIds,
    activeId,
    overId,
  );

  if (!order) return null;

  const changed = new Set(order.filter((id, i) => id !== ordered[i].id));

  // Old all-zero lists can have a local order different from the database's
  // id tie-break. Persist that order on the first drag for these owners only.
  if (ordered.every((item) => !item.inx)) {
    const owners = new Set([...changed].map((id) => byId.get(id)?.userId));
    const scoped = order.filter((id) => owners.has(byId.get(id)?.userId));
    const byDatabase = [...scoped].sort((a, b) => a - b);

    scoped.forEach((id, i) => {
      if (id !== byDatabase[i]) changed.add(id);
    });
  }

  const move = order
    .filter((id) => changed.has(id))
    .map((id) => ({ id, expectedInx: byId.get(id)?.inx ?? 0 }));

  return { order, move };
};
