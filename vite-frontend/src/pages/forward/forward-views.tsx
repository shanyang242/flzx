import type {
  DragEndEvent,
  SensorDescriptor,
  SensorOptions,
} from "@dnd-kit/core";
import type { UserPackageApiData } from "@/api";
import type {
  Forward,
  ForwardGroupCollapsedMap,
  ForwardUserGroup,
} from "@/pages/forward/types";

import { DndContext, pointerWithin } from "@dnd-kit/core";
import {
  rectSortingStrategy,
  SortableContext,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";

import { formatDate, ListGroup, ListRow } from "@/components/page-kit";
import { useI18n } from "@/i18n";
import {
  formatInAddress,
  formatRemoteAddress,
  hasMultipleAddresses,
} from "@/pages/forward/address";
import {
  buildTunnelGroupCollapseKey,
  buildTunnelGroupSortableId,
  UNCATEGORIZED_FORWARD_TUNNEL_NAME,
} from "@/pages/forward/grouping";
import {
  getForwardDisplayFlow,
  getForwardRowStatus,
  SortableForwardRow,
  SortableTunnelGroup,
} from "@/pages/forward/sortable";
import { Checkbox } from "@/shadcn-bridge/heroui/checkbox";
import { Chip } from "@/shadcn-bridge/heroui/chip";
import { Switch } from "@/shadcn-bridge/heroui/switch";
import { formatTraffic } from "@/utils/traffic";

export const getStatusDisplay = (status: number) => {
  switch (status) {
    case 1:
      return { color: "success", text: "正常" };
    case 0:
      return { color: "warning", text: "暂停" };
    case -1:
      return { color: "danger", text: "异常" };
    default:
      return { color: "default", text: "未知" };
  }
};

export const getStrategyDisplay = (strategy: string) => {
  switch (strategy) {
    case "hash":
      return { color: "primary", text: "IP 哈希" };
    case "round":
    default:
      return { color: "success", text: "轮询" };
  }
};

export const getAddressCount = (addressString: string): number => {
  if (!addressString) return 0;
  const addresses = addressString
    .split("\n")
    .map((addr) => addr.trim())
    .filter((addr) => addr);

  return addresses.length;
};

export const hasForwardFlow = (forward: Forward) =>
  getForwardDisplayFlow(forward) > 0 || forward.inFlow + forward.outFlow > 0;

export const getForwardFlowText = (incoming = 0, outgoing = 0): string =>
  incoming + outgoing > 0
    ? `↑${formatTraffic(outgoing)} ↓${formatTraffic(incoming)}`
    : formatTraffic(0);

interface ForwardRowRenderProps {
  forward: Forward;
  showTunnel: boolean;
  selectMode: boolean;
  selected: boolean;
  onOpenSheet: (forwardId: number) => void;
  onToggleSelect: (forwardId: number) => void;
  onToggleService: (forward: Forward) => Promise<void>;
}

function ForwardSortableListRow({
  forward,
  showTunnel,
  selectMode,
  selected,
  onOpenSheet,
  onToggleSelect,
  onToggleService,
}: ForwardRowRenderProps) {
  const statusDisplay = getStatusDisplay(forward.status);
  const canToggle = forward.status === 1 || forward.status === 0;
  const traffic = formatTraffic(getForwardDisplayFlow(forward));

  return (
    <SortableForwardRow id={forward.id}>
      {(handle) => (
        <ListRow
          inlineFooter
          badges={
            <>
              {forward.status !== 1 && (
                <Chip
                  className="shrink-0"
                  color={forward.status === -1 ? "danger" : "default"}
                  size="sm"
                  variant="flat"
                >
                  {statusDisplay.text}
                </Chip>
              )}
              {hasMultipleAddresses(forward.remoteAddr) && (
                <Chip className="shrink-0" size="sm" variant="flat">
                  {getStrategyDisplay(forward.strategy).text}
                </Chip>
              )}
            </>
          }
          footer={
            <div className="flex flex-wrap items-baseline gap-x-1 gap-y-0.5 text-xs tabular-nums text-muted-data [overflow-wrap:anywhere] sm:gap-x-1.5 sm:font-mono sm:text-[0.8125rem] @min-[44rem]:grid @min-[44rem]:grid-cols-[minmax(0,1fr)_minmax(0,1.5fr)]">
              <span>
                {formatInAddress(forward.inIp, forward.inPort) || "-"}
              </span>
              <span>
                →&nbsp;{formatRemoteAddress(forward.remoteAddr) || "-"}
              </span>
              {selectMode && (
                <span className="ml-auto whitespace-nowrap font-sans text-foreground @min-[44rem]:col-span-2">
                  {traffic}
                </span>
              )}
            </div>
          }
          meta={showTunnel && forward.tunnelName}
          right={
            <div className="flex flex-col-reverse items-center gap-1.5 sm:flex-row sm:gap-5">
              <button
                aria-label={`查看${forward.name}详情，流量 ${traffic}`}
                className="whitespace-nowrap text-right text-xs tabular-nums text-default-700 hover:underline sm:w-24 sm:text-sm"
                tabIndex={-1}
                type="button"
                onClick={() => onOpenSheet(forward.id)}
              >
                {traffic}
              </button>
              <span className="flex min-w-[4.25rem] items-center justify-end gap-2">
                {canToggle && (
                  <Switch
                    aria-label={`启用${forward.name}`}
                    className="relative before:absolute before:-inset-y-1.5 before:inset-x-0 sm:before:hidden"
                    isSelected={Boolean(forward.serviceRunning)}
                    size="sm"
                    onValueChange={() => void onToggleService(forward)}
                  />
                )}
                {handle}
              </span>
            </div>
          }
          selectMode={selectMode}
          selected={selected}
          status={getForwardRowStatus(forward.status)}
          statusTitle={statusDisplay.text}
          title={
            <span className="text-[0.9375rem] font-medium">{forward.name}</span>
          }
          onPress={() => onOpenSheet(forward.id)}
          onSelect={() => onToggleSelect(forward.id)}
        />
      )}
    </SortableForwardRow>
  );
}

export function ForwardQuotaBanner({
  forwardCount,
  userQuota,
}: {
  forwardCount: number;
  userQuota: NonNullable<UserPackageApiData["userInfo"]>;
}) {
  const { t: tr } = useI18n();

  return (
    <div className="mb-4 flex flex-wrap items-center justify-between gap-2 rounded-xl bg-content1 px-4 py-3 text-[0.8125rem] text-default-600 shadow-panel">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <span>
          {tr("中转流量：")}
          <strong className="text-foreground">
            {formatTraffic(userQuota.inFlow + userQuota.outFlow)}
          </strong>{" "}
          /{" "}
          {userQuota.flowLimitBytes > 0
            ? formatTraffic(userQuota.flowLimitBytes)
            : tr("不限")}
        </span>
        <span>
          {tr("规则数：")}
          <strong className="text-foreground">{forwardCount}</strong> /{" "}
          {userQuota.num > 0 ? userQuota.num : tr("不限")}
        </span>
        <span>
          {tr("到期：")}
          {userQuota.expTime > 0
            ? formatDate(userQuota.expTime)
            : tr("永不过期")}
        </span>
        {userQuota.flowResetTime > 0 && (
          <span>
            {tr("每月 {day} 号重置", { day: userQuota.flowResetTime })}
          </span>
        )}
      </div>
      <div className="flex items-center gap-1.5 empty:hidden">
        {userQuota.expired && (
          <Chip color="danger" size="sm" variant="flat">
            {tr("已到期")}
          </Chip>
        )}
        {userQuota.overQuota && (
          <Chip color="warning" size="sm" variant="flat">
            {tr("流量已用完")}
          </Chip>
        )}
      </div>
    </div>
  );
}

export function ForwardTableView({
  forwards,
  selectMode,
  selectedIds,
  onOpenSheet,
  onToggleSelect,
  onToggleService,
}: {
  forwards: Forward[];
  selectMode: boolean;
  selectedIds: Set<number>;
  onOpenSheet: (forwardId: number) => void;
  onToggleSelect: (forwardId: number) => void;
  onToggleService: (forward: Forward) => Promise<void>;
}) {
  const { t: tr } = useI18n();

  return (
    <div className="phone-card phone-card-fill overflow-x-auto rounded-xl bg-content1 shadow-panel">
      <table className="w-full min-w-[740px] text-left text-[0.8125rem]">
        <thead className="border-b border-divider bg-default-50/70 text-muted-data">
          <tr>
            {selectMode && <th className="w-9 px-3 py-2.5" />}
            <th className="px-3 py-2.5 font-medium">{tr("规则名称")}</th>
            <th className="px-3 py-2.5 font-medium">{tr("所属隧道")}</th>
            <th className="px-3 py-2.5 font-medium">{tr("入口 → 目标")}</th>
            <th className="px-3 py-2.5 text-right font-medium">{tr("流量")}</th>
            {!selectMode && (
              <th className="px-3 py-2.5 text-right font-medium">
                {tr("状态")}
              </th>
            )}
          </tr>
        </thead>
        <tbody className="divide-y divide-divider">
          {forwards.map((forward) => {
            const statusDisplay = getStatusDisplay(forward.status);
            const canToggle = forward.status === 1 || forward.status === 0;
            const selected = selectMode && selectedIds.has(forward.id);
            const rowStatus = getForwardRowStatus(forward.status);

            return (
              <tr
                key={forward.id}
                className={`cursor-pointer transition-colors ${
                  selected ? "bg-default-100" : "hover:bg-default-50"
                }`}
                onClick={() =>
                  selectMode
                    ? onToggleSelect(forward.id)
                    : onOpenSheet(forward.id)
                }
              >
                {selectMode && (
                  <td
                    className="px-3 py-2.5"
                    onClick={(e) => e.stopPropagation()}
                  >
                    <Checkbox
                      isSelected={selected}
                      onValueChange={() => onToggleSelect(forward.id)}
                    />
                  </td>
                )}
                <td className="max-w-[14rem] px-3 py-2.5">
                  <div className="flex items-center gap-2">
                    <span
                      className={`h-2 w-2 shrink-0 rounded-full ${
                        rowStatus === "ok"
                          ? "bg-success"
                          : rowStatus === "bad"
                            ? "bg-danger"
                            : rowStatus === "warn"
                              ? "bg-warning"
                              : "bg-default-300"
                      }`}
                      title={statusDisplay.text}
                    />
                    <button
                      aria-haspopup={selectMode ? undefined : "dialog"}
                      aria-pressed={selectMode ? selected : undefined}
                      className="table-name"
                      type="button"
                    >
                      {forward.name}
                    </button>
                  </div>
                </td>
                <td className="max-w-[10rem] truncate px-3 py-2.5 text-muted-data">
                  {forward.tunnelName || UNCATEGORIZED_FORWARD_TUNNEL_NAME}
                </td>
                <td className="max-w-[18rem] px-3 py-2.5 font-mono text-muted-data [overflow-wrap:anywhere]">
                  {formatInAddress(forward.inIp, forward.inPort) || "-"} →{" "}
                  {formatRemoteAddress(forward.remoteAddr) || "-"}
                </td>
                <td className="whitespace-nowrap px-3 py-2.5 text-right tabular-nums text-foreground">
                  {formatTraffic(getForwardDisplayFlow(forward))}
                </td>
                {!selectMode && (
                  <td
                    className="whitespace-nowrap px-3 py-2.5 text-right"
                    onClick={(e) => e.stopPropagation()}
                  >
                    {canToggle ? (
                      <Switch
                        aria-label={`启用${forward.name}`}
                        isSelected={Boolean(forward.serviceRunning)}
                        size="sm"
                        onValueChange={() => void onToggleService(forward)}
                      />
                    ) : (
                      <span className="text-muted-data">
                        {statusDisplay.text}
                      </span>
                    )}
                  </td>
                )}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

export function ForwardCompactListView({
  forwards,
  sortableForwardIds,
  sensors,
  selectMode,
  selectedIds,
  onDragEnd,
  onOpenSheet,
  onToggleSelect,
  onToggleService,
}: {
  forwards: Forward[];
  sortableForwardIds: number[];
  sensors: SensorDescriptor<SensorOptions>[];
  selectMode: boolean;
  selectedIds: Set<number>;
  onDragEnd: (event: DragEndEvent) => void;
  onOpenSheet: (forwardId: number) => void;
  onToggleSelect: (forwardId: number) => void;
  onToggleService: (forward: Forward) => Promise<void>;
}) {
  return (
    <DndContext
      collisionDetection={pointerWithin}
      sensors={sensors}
      onDragEnd={onDragEnd}
    >
      <SortableContext
        items={sortableForwardIds}
        strategy={rectSortingStrategy}
      >
        <ListGroup>
          {forwards.map((forward) => (
            <ForwardSortableListRow
              key={forward.id}
              forward={forward}
              selectMode={selectMode}
              selected={selectedIds.has(forward.id)}
              showTunnel={true}
              onOpenSheet={onOpenSheet}
              onToggleSelect={onToggleSelect}
              onToggleService={onToggleService}
            />
          ))}
        </ListGroup>
      </SortableContext>
    </DndContext>
  );
}

export function ForwardGroupedListView({
  groupedForwards,
  isAdmin,
  tokenUserId,
  collapsedTunnelGroups,
  sensors,
  selectMode,
  selectedIds,
  onDragEnd,
  onToggleGroupCollapsed,
  onOpenSheet,
  onToggleSelect,
  onToggleService,
}: {
  groupedForwards: ForwardUserGroup[];
  isAdmin: boolean;
  tokenUserId: number | null;
  collapsedTunnelGroups: ForwardGroupCollapsedMap;
  sensors: SensorDescriptor<SensorOptions>[];
  selectMode: boolean;
  selectedIds: Set<number>;
  onDragEnd: (event: DragEndEvent) => void;
  onToggleGroupCollapsed: (userId: number, tunnelKey: string) => void;
  onOpenSheet: (forwardId: number) => void;
  onToggleSelect: (forwardId: number) => void;
  onToggleService: (forward: Forward) => Promise<void>;
}) {
  const { t: tr } = useI18n();

  return (
    <div className="space-y-5 pt-1 sm:space-y-4">
      {groupedForwards.map((group) => {
        const isSelfGroup =
          isAdmin && tokenUserId !== null && group.userId === tokenUserId;
        const groupForwardCount = group.tunnels.reduce(
          (total, tunnel) => total + tunnel.items.length,
          0,
        );

        return (
          <section
            key={`group-${group.userId}-${group.userName}`}
            className="space-y-1 sm:rounded-xl sm:bg-content1 sm:px-3 sm:pb-1 sm:shadow-panel"
          >
            {groupedForwards.length > 1 && (
              <div className="flex items-center gap-2 px-1 sm:px-2 sm:pt-4">
                <span className="truncate text-[0.9375rem] font-medium">
                  {group.userName}
                </span>
                {isSelfGroup && (
                  <Chip size="sm" variant="flat">
                    {tr("我的")}
                  </Chip>
                )}
                <span className="shrink-0 text-xs tabular-nums text-muted-data">
                  {tr("{count} 条规则", { count: groupForwardCount })}
                </span>
              </div>
            )}
            <DndContext
              collisionDetection={pointerWithin}
              sensors={sensors}
              onDragEnd={onDragEnd}
            >
              <SortableContext
                items={group.tunnels.map((tunnel) =>
                  buildTunnelGroupSortableId(group.userId, tunnel.tunnelKey),
                )}
                strategy={verticalListSortingStrategy}
              >
                <div className="space-y-1.5 sm:divide-y sm:divide-divider">
                  {group.tunnels.map((tunnel) => (
                    <SortableTunnelGroup
                      key={`group-${group.userId}-${tunnel.tunnelKey}`}
                      collapsed={
                        collapsedTunnelGroups[
                          buildTunnelGroupCollapseKey(
                            group.userId,
                            tunnel.tunnelKey,
                          )
                        ] === true
                      }
                      groupUserId={group.userId}
                      sensors={sensors}
                      tunnel={tunnel}
                      onDragEnd={onDragEnd}
                      onToggleCollapsed={() =>
                        onToggleGroupCollapsed(group.userId, tunnel.tunnelKey)
                      }
                    >
                      {tunnel.items.map((forward) => (
                        <ForwardSortableListRow
                          key={forward.id}
                          forward={forward}
                          selectMode={selectMode}
                          selected={selectedIds.has(forward.id)}
                          showTunnel={false}
                          onOpenSheet={onOpenSheet}
                          onToggleSelect={onToggleSelect}
                          onToggleService={onToggleService}
                        />
                      ))}
                    </SortableTunnelGroup>
                  ))}
                </div>
              </SortableContext>
            </DndContext>
          </section>
        );
      })}
    </div>
  );
}
