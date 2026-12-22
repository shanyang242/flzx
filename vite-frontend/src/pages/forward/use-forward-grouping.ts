import type { Dispatch, SetStateAction } from "react";
import type { DragEndEvent } from "@dnd-kit/core";
import type {
  Forward,
  ForwardGroupCollapsedMap,
  ForwardGroupOrderMap,
  ForwardTunnelGroup,
  ForwardUserGroup,
} from "@/pages/forward/types";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import toast from "react-hot-toast";
import {
  KeyboardSensor,
  MouseSensor,
  TouchSensor,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import { arrayMove, sortableKeyboardCoordinates } from "@dnd-kit/sortable";

import { getConfigByName, updateConfig, updateForwardOrder } from "@/api";
import { pageCached, useCachedState } from "@/hooks/use-cached-state";
import {
  buildAvailableGroupData,
  buildForwardGroupCollapsedLocalKey,
  buildForwardGroupOrderLocalKey,
  buildForwardTunnelGroupKey,
  buildTunnelGroupCollapseKey,
  compareForwardTunnelNameAsc,
  compareForwardUserNameAsc,
  FORWARD_COMPACT_MODE_CONFIG_KEY,
  FORWARD_COMPACT_MODE_EVENT,
  FORWARD_GROUP_COLLAPSED_CONFIG_KEY,
  FORWARD_GROUP_ORDER_CONFIG_KEY,
  isSameGroupCollapsedMap,
  isSameGroupOrderMap,
  normalizeForwardTunnelName,
  normalizeForwardUserName,
  normalizeTunnelTrafficRatio,
  parseGroupCollapsedMap,
  parseGroupOrderMap,
  parsePreferenceMap,
  parseTunnelGroupSortableId,
  sanitizeGroupCollapsedMap,
  sanitizeGroupOrderMap,
  UNCATEGORIZED_FORWARD_TUNNEL_NAME,
  UNKNOWN_FORWARD_USER_NAME,
} from "@/pages/forward/grouping";
import {
  FORWARD_ORDER_KEY,
  reorderForwardsPreservingHiddenSlots,
  sortForwardsWithFallbackOrder,
} from "@/pages/forward/order";
import { saveOrder } from "@/utils/order-storage";

export interface ForwardSearchParams {
  name: string;
  userId: string;
  tunnelId: string;
  inPort: string;
  remoteAddr: string;
}

export interface UseForwardGroupingOptions {
  pageKey: string;
  isAdmin: boolean;
  tokenUserId: number | null;
  forwards: Forward[];
  setForwards: Dispatch<SetStateAction<Forward[]>>;
  forwardOrder: number[];
  setForwardOrder: Dispatch<SetStateAction<number[]>>;
}

/** Manages compact mode, search filters, user/tunnel grouping, collapse persistence, and DnD ordering. */
export function useForwardGrouping({
  pageKey,
  isAdmin,
  tokenUserId,
  forwards,
  setForwards,
  forwardOrder,
  setForwardOrder,
}: UseForwardGroupingOptions) {
  const [compactMode, setCompactMode] = useState(false);

  // 在非精简模式下（compactMode=false），管理员默认展示全部用户规则（与 2.1.8-beta9 行为一致）。
  // 精简模式下默认仅展示管理员本人规则，避免在表格里混看不清所属用户。
  const defaultSearchUserId = useMemo(() => {
    if (isAdmin) {
      if (!compactMode) {
        return "all";
      }

      return tokenUserId ? tokenUserId.toString() : "all";
    }

    return tokenUserId ? tokenUserId.toString() : "all";
  }, [compactMode, isAdmin, tokenUserId]);

  const [searchParams, setSearchParams] = useState<ForwardSearchParams>({
    name: "",
    userId: defaultSearchUserId,
    tunnelId: "all",
    inPort: "",
    remoteAddr: "",
  });
  const [isSearchModalOpen, setIsSearchModalOpen] = useState(false);

  const resetSearchParams = useCallback(() => {
    setSearchParams({
      name: "",
      userId: defaultSearchUserId,
      tunnelId: "all",
      inPort: "",
      remoteAddr: "",
    });
  }, [defaultSearchUserId]);

  const lastDefaultSearchUserIdRef = useRef(defaultSearchUserId);

  useEffect(() => {
    const previousDefault = lastDefaultSearchUserIdRef.current;

    lastDefaultSearchUserIdRef.current = defaultSearchUserId;

    if (!isAdmin || previousDefault === defaultSearchUserId) {
      return;
    }

    setSearchParams((prev) => {
      const hasOtherFilters =
        Boolean(prev.name.trim()) ||
        prev.tunnelId !== "all" ||
        Boolean(prev.inPort.trim()) ||
        Boolean(prev.remoteAddr.trim());

      if (hasOtherFilters) {
        return prev;
      }

      if (prev.userId !== previousDefault) {
        return prev;
      }

      return {
        ...prev,
        userId: defaultSearchUserId,
      };
    });
  }, [defaultSearchUserId, isAdmin]);

  const activeFilterCount =
    (searchParams.name.trim() ? 1 : 0) +
    (searchParams.userId !== defaultSearchUserId ? 1 : 0) +
    (searchParams.tunnelId !== "all" ? 1 : 0) +
    (searchParams.inPort.trim() ? 1 : 0) +
    (searchParams.remoteAddr.trim() ? 1 : 0);

  const [groupOrderMap, setGroupOrderMap] =
    useCachedState<ForwardGroupOrderMap>(pageKey, "groupOrderMap", {});
  const [collapsedTunnelGroups, setCollapsedTunnelGroups] =
    useCachedState<ForwardGroupCollapsedMap>(pageKey, "collapsedGroups", {});
  // A revisit keeps the cached grouping on screen while it reloads.
  const [groupPreferenceHydrated, setGroupPreferenceHydrated] = useState(() =>
    pageCached(pageKey),
  );

  const persistGroupOrderToLocal = useCallback(
    (nextOrderMap: ForwardGroupOrderMap) => {
      if (tokenUserId === null) {
        return;
      }

      try {
        localStorage.setItem(
          buildForwardGroupOrderLocalKey(tokenUserId),
          JSON.stringify(nextOrderMap),
        );
      } catch {}
    },
    [tokenUserId],
  );

  const persistGroupCollapsedToLocal = useCallback(
    (nextCollapsedMap: ForwardGroupCollapsedMap) => {
      if (tokenUserId === null) {
        return;
      }

      try {
        localStorage.setItem(
          buildForwardGroupCollapsedLocalKey(tokenUserId),
          JSON.stringify(nextCollapsedMap),
        );
      } catch {}
    },
    [tokenUserId],
  );

  const persistGroupOrderToGlobal = useCallback(
    async (nextOrderMap: ForwardGroupOrderMap): Promise<void> => {
      if (!isAdmin || tokenUserId === null) {
        return;
      }

      try {
        const currentRes = await getConfigByName(
          FORWARD_GROUP_ORDER_CONFIG_KEY,
        );
        const globalMap =
          parsePreferenceMap<ForwardGroupOrderMap>(
            currentRes.code === 0 && typeof currentRes.data?.value === "string"
              ? currentRes.data.value
              : null,
          ) || {};

        globalMap[tokenUserId.toString()] = nextOrderMap;

        const saveRes = await updateConfig(
          FORWARD_GROUP_ORDER_CONFIG_KEY,
          JSON.stringify(globalMap),
        );

        if (saveRes.code !== 0) {
          toast.error(saveRes.msg || "保存分组排序失败");
        }
      } catch {
        toast.error("保存分组排序失败");
      }
    },
    [isAdmin, tokenUserId],
  );

  const persistGroupCollapsedToGlobal = useCallback(
    async (nextCollapsedMap: ForwardGroupCollapsedMap): Promise<void> => {
      if (!isAdmin || tokenUserId === null) {
        return;
      }

      try {
        const currentRes = await getConfigByName(
          FORWARD_GROUP_COLLAPSED_CONFIG_KEY,
        );
        const globalMap =
          parsePreferenceMap<ForwardGroupCollapsedMap>(
            currentRes.code === 0 && typeof currentRes.data?.value === "string"
              ? currentRes.data.value
              : null,
          ) || {};

        globalMap[tokenUserId.toString()] = nextCollapsedMap;

        const saveRes = await updateConfig(
          FORWARD_GROUP_COLLAPSED_CONFIG_KEY,
          JSON.stringify(globalMap),
        );

        if (saveRes.code !== 0) {
          toast.error(saveRes.msg || "保存分组折叠状态失败");
        }
      } catch {
        toast.error("保存分组折叠状态失败");
      }
    },
    [isAdmin, tokenUserId],
  );

  useEffect(() => {
    let cancelled = false;

    const loadGroupPreferences = async () => {
      if (tokenUserId === null) {
        if (!cancelled) {
          setGroupOrderMap({});
          setCollapsedTunnelGroups({});
          setGroupPreferenceHydrated(true);
        }

        return;
      }

      let localOrderMap: ForwardGroupOrderMap = {};
      let localCollapsedMap: ForwardGroupCollapsedMap = {};

      try {
        localOrderMap = parseGroupOrderMap(
          localStorage.getItem(buildForwardGroupOrderLocalKey(tokenUserId)),
        );
      } catch {
        localOrderMap = {};
      }

      try {
        localCollapsedMap = parseGroupCollapsedMap(
          localStorage.getItem(buildForwardGroupCollapsedLocalKey(tokenUserId)),
        );
      } catch {
        localCollapsedMap = {};
      }

      if (isAdmin) {
        try {
          const [globalOrderRes, globalCollapsedRes] = await Promise.all([
            getConfigByName(FORWARD_GROUP_ORDER_CONFIG_KEY),
            getConfigByName(FORWARD_GROUP_COLLAPSED_CONFIG_KEY),
          ]);

          const globalOrderMap = parsePreferenceMap<ForwardGroupOrderMap>(
            globalOrderRes.code === 0 &&
              typeof globalOrderRes.data?.value === "string"
              ? globalOrderRes.data.value
              : null,
          );
          const globalCollapsedMap =
            parsePreferenceMap<ForwardGroupCollapsedMap>(
              globalCollapsedRes.code === 0 &&
                typeof globalCollapsedRes.data?.value === "string"
                ? globalCollapsedRes.data.value
                : null,
            );

          const globalOrderBucket = globalOrderMap?.[tokenUserId.toString()];
          const globalCollapsedBucket =
            globalCollapsedMap?.[tokenUserId.toString()];

          if (
            globalOrderBucket &&
            typeof globalOrderBucket === "object" &&
            !Array.isArray(globalOrderBucket)
          ) {
            localOrderMap = parseGroupOrderMap(
              JSON.stringify(globalOrderBucket),
            );
          }

          if (
            globalCollapsedBucket &&
            typeof globalCollapsedBucket === "object" &&
            !Array.isArray(globalCollapsedBucket)
          ) {
            localCollapsedMap = parseGroupCollapsedMap(
              JSON.stringify(globalCollapsedBucket),
            );
          }
        } catch {}
      }

      if (cancelled) {
        return;
      }

      setGroupOrderMap(localOrderMap);
      setCollapsedTunnelGroups(localCollapsedMap);
      persistGroupOrderToLocal(localOrderMap);
      persistGroupCollapsedToLocal(localCollapsedMap);
      setGroupPreferenceHydrated(true);
    };

    if (!pageCached(pageKey)) setGroupPreferenceHydrated(false);
    void loadGroupPreferences();

    return () => {
      cancelled = true;
    };
  }, [
    isAdmin,
    pageKey,
    persistGroupCollapsedToLocal,
    persistGroupOrderToLocal,
    setCollapsedTunnelGroups,
    setGroupOrderMap,
    tokenUserId,
  ]);

  useEffect(() => {
    const loadForwardCompactMode = async () => {
      try {
        const response = await getConfigByName(FORWARD_COMPACT_MODE_CONFIG_KEY);
        const enabled =
          response.code === 0 &&
          typeof response.data?.value === "string" &&
          response.data.value === "true";

        setCompactMode(enabled);
      } catch {
        setCompactMode(false);
      }
    };

    const handleCompactModeChanged = (event: Event) => {
      const customEvent = event as CustomEvent<{ enabled?: boolean }>;

      if (typeof customEvent.detail?.enabled === "boolean") {
        setCompactMode(customEvent.detail.enabled);
      }
    };

    void loadForwardCompactMode();
    window.addEventListener(
      FORWARD_COMPACT_MODE_EVENT,
      handleCompactModeChanged,
    );

    return () => {
      window.removeEventListener(
        FORWARD_COMPACT_MODE_EVENT,
        handleCompactModeChanged,
      );
    };
  }, []);

  const fullOrderedForwards = useMemo((): Forward[] => {
    if (!forwards || forwards.length === 0) {
      return [];
    }

    const reorderableForwards =
      !isAdmin && tokenUserId !== null
        ? forwards.filter((f) => f.userId === tokenUserId)
        : forwards;

    return sortForwardsWithFallbackOrder(reorderableForwards, forwardOrder);
  }, [forwards, forwardOrder, isAdmin, tokenUserId]);

  const orderedForwards = useMemo((): Forward[] => {
    if (!forwards || forwards.length === 0) {
      return [];
    }

    let filteredForwards = forwards;

    if (searchParams.userId !== "all") {
      const targetUserId = parseInt(searchParams.userId);

      filteredForwards = filteredForwards.filter(
        (f) => f.userId === targetUserId || (targetUserId === 0 && !f.userId),
      );
    }
    if (searchParams.tunnelId !== "all") {
      const targetTunnelId = parseInt(searchParams.tunnelId);

      filteredForwards = filteredForwards.filter(
        (f) => f.tunnelId === targetTunnelId,
      );
    }
    if (searchParams.name.trim()) {
      const lowerName = searchParams.name.toLowerCase();

      filteredForwards = filteredForwards.filter(
        (f) => f.name && f.name.toLowerCase().includes(lowerName),
      );
    }
    if (searchParams.inPort.trim()) {
      const targetPort = parseInt(searchParams.inPort.trim());

      if (!isNaN(targetPort)) {
        filteredForwards = filteredForwards.filter(
          (f) => f.inPort === targetPort,
        );
      }
    }
    if (searchParams.remoteAddr.trim()) {
      const lowerAddr = searchParams.remoteAddr.toLowerCase();

      filteredForwards = filteredForwards.filter(
        (f) => f.remoteAddr && f.remoteAddr.toLowerCase().includes(lowerAddr),
      );
    }

    return sortForwardsWithFallbackOrder(filteredForwards, forwardOrder);
  }, [forwards, forwardOrder, searchParams]);

  const availableGroupData = useMemo(
    () => buildAvailableGroupData(forwards),
    [forwards],
  );

  const sanitizedGroupOrderMap = useMemo(
    () =>
      sanitizeGroupOrderMap(
        groupOrderMap,
        availableGroupData.availableTunnelKeysByUser,
      ),
    [groupOrderMap, availableGroupData],
  );

  const sanitizedCollapsedTunnelGroups = useMemo(
    () =>
      sanitizeGroupCollapsedMap(
        collapsedTunnelGroups,
        availableGroupData.availableCollapseKeys,
      ),
    [collapsedTunnelGroups, availableGroupData],
  );

  useEffect(() => {
    if (!groupPreferenceHydrated || tokenUserId === null) {
      return;
    }

    if (forwards.length === 0) {
      return;
    }

    if (!isSameGroupOrderMap(groupOrderMap, sanitizedGroupOrderMap)) {
      setGroupOrderMap(sanitizedGroupOrderMap);
      persistGroupOrderToLocal(sanitizedGroupOrderMap);
      void persistGroupOrderToGlobal(sanitizedGroupOrderMap);
    }

    if (
      !isSameGroupCollapsedMap(
        collapsedTunnelGroups,
        sanitizedCollapsedTunnelGroups,
      )
    ) {
      setCollapsedTunnelGroups(sanitizedCollapsedTunnelGroups);
      persistGroupCollapsedToLocal(sanitizedCollapsedTunnelGroups);
      void persistGroupCollapsedToGlobal(sanitizedCollapsedTunnelGroups);
    }
  }, [
    groupPreferenceHydrated,
    tokenUserId,
    forwards,
    groupOrderMap,
    sanitizedGroupOrderMap,
    collapsedTunnelGroups,
    sanitizedCollapsedTunnelGroups,
    persistGroupCollapsedToGlobal,
    persistGroupCollapsedToLocal,
    persistGroupOrderToGlobal,
    persistGroupOrderToLocal,
    setCollapsedTunnelGroups,
    setGroupOrderMap,
  ]);

  const groupedForwards = useMemo((): ForwardUserGroup[] => {
    if (orderedForwards.length === 0) {
      return [];
    }

    type MutableForwardUserGroup = {
      userId: number;
      userName: string;
      tunnelMap: Map<string, ForwardTunnelGroup>;
    };

    const userGroupMap = new Map<number, MutableForwardUserGroup>();

    orderedForwards.forEach((forward) => {
      const userId = forward.userId ?? 0;
      const userName = normalizeForwardUserName(forward.userName);
      const tunnelName = normalizeForwardTunnelName(forward.tunnelName);
      const tunnelKey = buildForwardTunnelGroupKey(forward.tunnelName);

      let existingGroup = userGroupMap.get(userId);

      if (!existingGroup) {
        existingGroup = {
          userId,
          userName,
          tunnelMap: new Map<string, ForwardTunnelGroup>(),
        };
        userGroupMap.set(userId, existingGroup);
      } else if (
        existingGroup.userName === UNKNOWN_FORWARD_USER_NAME &&
        userName !== UNKNOWN_FORWARD_USER_NAME
      ) {
        existingGroup.userName = userName;
      }

      const existingTunnelGroup = existingGroup.tunnelMap.get(tunnelKey);

      if (!existingTunnelGroup) {
        existingGroup.tunnelMap.set(tunnelKey, {
          tunnelKey,
          tunnelName,
          tunnelTrafficRatio: normalizeTunnelTrafficRatio(
            forward.tunnelTrafficRatio,
          ),
          items: [forward],
        });

        return;
      }

      existingTunnelGroup.items.push(forward);

      if (
        existingTunnelGroup.tunnelName === UNCATEGORIZED_FORWARD_TUNNEL_NAME &&
        tunnelName !== UNCATEGORIZED_FORWARD_TUNNEL_NAME
      ) {
        existingTunnelGroup.tunnelName = tunnelName;
      }

      if (
        normalizeTunnelTrafficRatio(existingTunnelGroup.tunnelTrafficRatio) ===
          1 &&
        normalizeTunnelTrafficRatio(forward.tunnelTrafficRatio) !== 1
      ) {
        existingTunnelGroup.tunnelTrafficRatio = normalizeTunnelTrafficRatio(
          forward.tunnelTrafficRatio,
        );
      }
    });

    const groups = Array.from(userGroupMap.values()).map((group) => {
      const tunnels = Array.from(group.tunnelMap.values());
      const tunnelOrder = sanitizedGroupOrderMap[group.userId.toString()] || [];
      const tunnelOrderIndex = new Map<string, number>();

      tunnelOrder.forEach((key, index) => {
        tunnelOrderIndex.set(key, index);
      });

      tunnels.sort((a, b) => {
        const aIndex = tunnelOrderIndex.get(a.tunnelKey);
        const bIndex = tunnelOrderIndex.get(b.tunnelKey);

        if (aIndex !== undefined || bIndex !== undefined) {
          if (aIndex === undefined) {
            return 1;
          }

          if (bIndex === undefined) {
            return -1;
          }

          return aIndex - bIndex;
        }

        const nameCompare = compareForwardTunnelNameAsc(
          a.tunnelName,
          b.tunnelName,
        );

        if (nameCompare !== 0) {
          return nameCompare;
        }

        return compareForwardTunnelNameAsc(a.tunnelKey, b.tunnelKey);
      });

      return {
        userId: group.userId,
        userName: group.userName,
        tunnels,
      };
    });

    groups.sort((a, b) => {
      if (isAdmin && tokenUserId !== null) {
        const aIsSelf = a.userId === tokenUserId;
        const bIsSelf = b.userId === tokenUserId;

        if (aIsSelf !== bIsSelf) {
          return aIsSelf ? -1 : 1;
        }
      }

      const nameCompare = compareForwardUserNameAsc(a.userName, b.userName);

      if (nameCompare !== 0) {
        return nameCompare;
      }

      return a.userId - b.userId;
    });

    return groups;
  }, [orderedForwards, isAdmin, tokenUserId, sanitizedGroupOrderMap]);

  const sortedForwards = useMemo(() => {
    if (compactMode) {
      return orderedForwards;
    }

    return groupedForwards.flatMap((group) =>
      group.tunnels.flatMap((tunnel) => tunnel.items),
    );
  }, [compactMode, orderedForwards, groupedForwards]);

  const sortableForwardIds = useMemo(
    () => sortedForwards.map((f) => f.id).filter((id) => id > 0),
    [sortedForwards],
  );

  const sensors = useSensors(
    useSensor(MouseSensor, {
      activationConstraint: {
        distance: 8,
      },
    }),
    useSensor(TouchSensor, {
      activationConstraint: {
        delay: 250,
        tolerance: 8,
      },
    }),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    }),
  );

  const handleDragEnd = async (event: DragEndEvent) => {
    const { active, over } = event;

    if (!active || !over || active.id === over.id) return;

    const activeGroup = parseTunnelGroupSortableId(active.id);
    const overGroup = parseTunnelGroupSortableId(over.id);

    if (activeGroup && overGroup) {
      if (compactMode || !groupPreferenceHydrated) {
        return;
      }

      if (activeGroup.userId !== overGroup.userId) {
        return;
      }

      const userIdKey = activeGroup.userId.toString();
      const currentOrder = groupOrderMap[userIdKey] || [];
      const oldIndex = currentOrder.indexOf(activeGroup.tunnelKey);
      const newIndex = currentOrder.indexOf(overGroup.tunnelKey);

      if (oldIndex < 0 || newIndex < 0 || oldIndex === newIndex) {
        return;
      }

      const moved = arrayMove(currentOrder, oldIndex, newIndex);
      const nextOrderMap: ForwardGroupOrderMap = {
        ...groupOrderMap,
        [userIdKey]: moved,
      };

      setGroupOrderMap(nextOrderMap);
      persistGroupOrderToLocal(nextOrderMap);
      void persistGroupOrderToGlobal(nextOrderMap);

      return;
    }

    if (!forwards || forwards.length === 0) return;

    const activeId = Number(active.id);
    const overId = Number(over.id);

    if (isNaN(activeId) || isNaN(overId)) return;

    const activeForward = forwards.find((forward) => forward.id === activeId);
    const overForward = forwards.find((forward) => forward.id === overId);

    if (!activeForward || !overForward) return;

    const activeUserId = activeForward.userId ?? 0;
    const overUserId = overForward.userId ?? 0;
    const activeTunnelGroupKey = buildForwardTunnelGroupKey(
      activeForward.tunnelName,
    );
    const overTunnelGroupKey = buildForwardTunnelGroupKey(
      overForward.tunnelName,
    );

    let visibleScopeIds: number[];

    // 非精简模式仅允许在同一用户+隧道分组内拖拽，避免混排
    if (!compactMode) {
      if (
        activeUserId !== overUserId ||
        activeTunnelGroupKey !== overTunnelGroupKey
      ) {
        return;
      }
      const userGroup = groupedForwards.find(
        (group) => group.userId === activeUserId,
      );
      const tunnelGroup = userGroup?.tunnels.find(
        (tunnel) => tunnel.tunnelKey === activeTunnelGroupKey,
      );

      visibleScopeIds = tunnelGroup
        ? tunnelGroup.items.map((f) => f.id)
        : sortedForwards.map((f) => f.id);
    } else {
      visibleScopeIds = sortedForwards.map((f) => f.id);
    }

    const fullOrderedIds = fullOrderedForwards.map((f) => f.id);
    const newFullOrder = reorderForwardsPreservingHiddenSlots(
      fullOrderedIds,
      visibleScopeIds,
      activeId,
      overId,
    );

    if (newFullOrder) {
      const previousScopedOrder = forwardOrder;
      const ownForwardIds = new Set(
        forwards
          .filter((f) => tokenUserId === null || f.userId === tokenUserId)
          .map((f) => f.id),
      );
      const nextScopedOrder = newFullOrder.filter((id) =>
        ownForwardIds.has(id),
      );

      setForwardOrder(nextScopedOrder);
      saveOrder(FORWARD_ORDER_KEY, nextScopedOrder);

      try {
        const forwardsToUpdate = newFullOrder.map((id, index) => ({
          id,
          inx: index,
        }));
        const indexById = new Map<number, number>(
          forwardsToUpdate.map((item) => [item.id, item.inx]),
        );

        const response = await updateForwardOrder({
          forwards: forwardsToUpdate,
        });

        if (response.code === 0) {
          setForwards((prev) =>
            prev.map((forward) => {
              const updatedInx = indexById.get(forward.id);

              if (updatedInx !== undefined) {
                return { ...forward, inx: updatedInx };
              }

              return forward;
            }),
          );
        } else {
          setForwardOrder(previousScopedOrder);
          saveOrder(FORWARD_ORDER_KEY, previousScopedOrder);
          toast.error("保存排序失败：" + (response.msg || "未知错误"));
        }
      } catch {
        setForwardOrder(previousScopedOrder);
        saveOrder(FORWARD_ORDER_KEY, previousScopedOrder);
        toast.error("保存排序失败，请重试");
      }
    }
  };

  const toggleTunnelGroupCollapsed = (userId: number, tunnelKey: string) => {
    const collapseKey = buildTunnelGroupCollapseKey(userId, tunnelKey);
    const nextCollapsedMap: ForwardGroupCollapsedMap = {
      ...sanitizedCollapsedTunnelGroups,
    };

    if (nextCollapsedMap[collapseKey] === true) {
      delete nextCollapsedMap[collapseKey];
    } else {
      nextCollapsedMap[collapseKey] = true;
    }

    setCollapsedTunnelGroups(nextCollapsedMap);
    persistGroupCollapsedToLocal(nextCollapsedMap);
    void persistGroupCollapsedToGlobal(nextCollapsedMap);
  };

  return {
    compactMode,
    searchParams,
    setSearchParams,
    isSearchModalOpen,
    setIsSearchModalOpen,
    resetSearchParams,
    activeFilterCount,
    groupPreferenceHydrated,
    sanitizedCollapsedTunnelGroups,
    groupedForwards,
    sortedForwards,
    sortableForwardIds,
    sensors,
    handleDragEnd,
    toggleTunnelGroupCollapsed,
  };
}
