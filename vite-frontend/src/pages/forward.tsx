import type { UserPackageApiData } from "@/api";
import type { Forward, Node, Tunnel } from "@/pages/forward/types";

import { useCallback, useEffect, useMemo, useState } from "react";
import toast from "react-hot-toast";
import { List, Table2 } from "lucide-react";

import {
  getForwardList,
  getNodeList,
  getTunnelList,
  getUserPackage,
  userTunnel,
} from "@/api";
import { BatchActionResultModal } from "@/components/batch-action-result-modal";
import {
  EmptyHint,
  PageHeader,
  PageToolbar,
  SelectionBar,
  ViewModeSwitch,
} from "@/components/page-kit";
import { PageLoadingState } from "@/components/page-state";
import {
  markPageCached,
  pageCached,
  useCachedState,
} from "@/hooks/use-cached-state";
import { useLocalStorageState } from "@/hooks/use-local-storage-state";
import { useI18n } from "@/i18n";
import {
  AddressListModal,
  BatchChangeTunnelModal,
  BatchDeleteModal,
  DeleteForwardModal,
  ResetFlowModal,
} from "@/pages/forward/confirm-modals";
import { DiagnosisModal } from "@/pages/forward/diagnosis-modal";
import { ForwardFilterModal } from "@/pages/forward/filter-modal";
import { ForwardActionSheet } from "@/pages/forward/forward-action-sheet";
import { ForwardFormModal } from "@/pages/forward/forward-form-modal";
import {
  ForwardCompactListView,
  ForwardGroupedListView,
  ForwardQuotaBanner,
  ForwardTableView,
  getAddressCount,
} from "@/pages/forward/forward-views";
import { mapForwardApiItems } from "@/pages/forward/grouping";
import { ExportModal, ImportModal } from "@/pages/forward/import-export";
import { buildForwardOrder, FORWARD_ORDER_KEY } from "@/pages/forward/order";
import { ForwardPageShell } from "@/pages/forward/sortable";
import { useForwardBatchActions } from "@/pages/forward/use-forward-batch-actions";
import { useForwardCrud } from "@/pages/forward/use-forward-crud";
import { useForwardGrouping } from "@/pages/forward/use-forward-grouping";
import { useForwardImportExport } from "@/pages/forward/use-forward-import-export";
import { Alert } from "@/shadcn-bridge/heroui/alert";
import { Button } from "@/shadcn-bridge/heroui/button";
import { Progress } from "@/shadcn-bridge/heroui/progress";
import { saveOrder } from "@/utils/order-storage";
import { getRoleId, getUserId } from "@/utils/session";

// A revisit shows the last data at once and reloads in the background.
const PAGE = "forward";

export default function ForwardPage({
  embedded = false,
}: {
  /** Shown as a tab inside another page: no header or page padding. */
  embedded?: boolean;
} = {}) {
  const { t: tr } = useI18n();
  const tokenUserId = getUserId();
  const tokenRoleId = getRoleId();
  const isAdmin = tokenRoleId === 0;
  const [userQuota, setUserQuota] = useState<
    UserPackageApiData["userInfo"] | null
  >(null);

  useEffect(() => {
    if (isAdmin) return;
    getUserPackage()
      .then((res) => {
        if (res.code === 0 && res.data?.userInfo) {
          setUserQuota(res.data.userInfo);
        }
      })
      .catch(() => {});
  }, [isAdmin]);

  const [viewMode, setViewMode] = useLocalStorageState<"list" | "table">(
    "forward-view-mode",
    "list",
  );
  const [loading, setLoading] = useState(true);
  const [forwards, setForwards] = useCachedState<Forward[]>(
    PAGE,
    "forwards",
    [],
  );
  const [tunnels, setTunnels] = useCachedState<Tunnel[]>(PAGE, "tunnels", []);
  const [allTunnels, setAllTunnels] = useCachedState<Tunnel[]>(
    PAGE,
    "allTunnels",
    [],
  );
  const [nodes, setNodes] = useCachedState<Node[]>(PAGE, "nodes", []);
  const [forwardOrder, setForwardOrder] = useCachedState<number[]>(
    PAGE,
    "forwardOrder",
    [],
  );
  const [sheetForwardId, setSheetForwardId] = useState<number | null>(null);

  const applyForwardList = useCallback(
    (items: Forward[]) => {
      setForwards(items);

      const currentUserId = getUserId();
      const { order, fromDatabase } = buildForwardOrder(items, currentUserId);

      setForwardOrder(order);

      if (fromDatabase) {
        saveOrder(FORWARD_ORDER_KEY, order);
      }
    },
    [setForwardOrder, setForwards],
  );

  const refreshForwardList = useCallback(
    async (lod = true) => {
      if (lod) {
        setLoading(true);
      }

      try {
        const forwardsRes = await getForwardList();

        if (forwardsRes.code === 0) {
          applyForwardList(mapForwardApiItems(forwardsRes.data || []));
        } else {
          toast.error(forwardsRes.msg || "获取规则列表失败");
        }
      } catch {
        toast.error("获取规则列表失败");
      } finally {
        if (lod) {
          setLoading(false);
        }
      }
    },
    [applyForwardList],
  );

  const loadData = useCallback(
    async (lod = true) => {
      setLoading(lod);
      try {
        // One round trip: the lists don't depend on each other.
        const [tunnelsRes, [allTunnelsRes, nodesRes]] = await Promise.all([
          userTunnel(),
          Promise.allSettled([getTunnelList(), getNodeList()]),
          refreshForwardList(false),
        ]);

        if (tunnelsRes.code === 0) {
          setTunnels(tunnelsRes.data || []);
        }

        if (
          allTunnelsRes.status === "fulfilled" &&
          allTunnelsRes.value.code === 0
        ) {
          setAllTunnels((allTunnelsRes.value.data || []) as Tunnel[]);
        }

        if (nodesRes.status === "fulfilled" && nodesRes.value.code === 0) {
          setNodes((nodesRes.value.data || []) as Node[]);
        }

        markPageCached(PAGE);
      } catch {
        toast.error("加载数据失败");
      } finally {
        setLoading(false);
      }
    },
    [refreshForwardList, setAllTunnels, setNodes, setTunnels],
  );

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const {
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
  } = useForwardGrouping({
    pageKey: PAGE,
    isAdmin,
    tokenUserId,
    forwards,
    setForwards,
    forwardOrder,
    setForwardOrder,
  });

  const {
    selectMode,
    setSelectMode,
    selectedIds,
    batchDeleteModalOpen,
    setBatchDeleteModalOpen,
    batchChangeTunnelModalOpen,
    setBatchChangeTunnelModalOpen,
    batchTargetTunnelId,
    setBatchTargetTunnelId,
    batchLoading,
    batchProgress,
    batchResultModal,
    handleBatchResultModalOpenChange,
    toggleSelect,
    removeSelectedId,
    selectAllIds,
    deselectAll,
    exitSelectMode,
    handleBatchDelete,
    handleBatchToggleService,
    handleBatchRedeploy,
    handleBatchChangeTunnel,
  } = useForwardBatchActions({ refreshForwardList });

  const {
    modalOpen,
    setModalOpen,
    deleteModalOpen,
    setDeleteModalOpen,
    resetFlowModalOpen,
    addressModalOpen,
    setAddressModalOpen,
    diagnosisModalOpen,
    setDiagnosisModalOpen,
    isEdit,
    submitLoading,
    deleteLoading,
    resetFlowLoading,
    diagnosisLoading,
    setDiagnosisLoading,
    forwardToDelete,
    forwardToResetFlow,
    currentDiagnosisForward,
    diagnosisError,
    diagnosisResult,
    diagnosisProgress,
    diagnosisAbortRef,
    addressModalTitle,
    addressList,
    form,
    setForm,
    setInIpTouched,
    errors,
    currentTunnelIpOptions,
    isCurrentTunnelMultiEntrance,
    portRangeText,
    handleAdd,
    handleEdit,
    handleDelete,
    handleResetFlow,
    handleResetFlowModalOpenChange,
    confirmResetFlow,
    confirmDelete,
    handleTunnelChange,
    handleSubmit,
    handleServiceToggle,
    handleDiagnose,
    showAddressModal,
    copyToClipboard,
    copyAddress,
    copyAllAddresses,
  } = useForwardCrud({
    forwards,
    setForwards,
    setForwardOrder,
    tunnels,
    allTunnels,
    nodes,
    refreshForwardList,
    removeSelectedId,
  });

  const {
    exportModalOpen,
    setExportModalOpen,
    exportData,
    setExportData,
    exportLoading,
    selectedTunnelForExport,
    setSelectedTunnelForExport,
    handleExport,
    executeExport,
    copyExportData,
    importModalOpen,
    setImportModalOpen,
    importData,
    setImportData,
    importLoading,
    importFormat,
    setImportFormat,
    selectedTunnelForImport,
    setSelectedTunnelForImport,
    importResults,
    setImportResults,
    handleImport,
    executeImport,
  } = useForwardImportExport({
    sortedForwards,
    refreshForwardList,
  });

  const selectAll = () => {
    selectAllIds(sortedForwards.map((f) => f.id));
  };

  const isAllSelected = useMemo(
    () =>
      sortedForwards.length > 0 && selectedIds.size === sortedForwards.length,
    [sortedForwards, selectedIds],
  );

  const sheetForward = useMemo(
    () => forwards.find((f) => f.id === sheetForwardId) ?? null,
    [forwards, sheetForwardId],
  );

  const addAction = { key: "add", label: tr("新建规则"), onPress: handleAdd };
  const filterCount = activeFilterCount - (searchParams.name.trim() ? 1 : 0);

  if ((loading && !pageCached(PAGE)) || !groupPreferenceHydrated) {
    return <PageLoadingState message="正在加载..." />;
  }

  return (
    <ForwardPageShell embedded={embedded}>
      {!embedded && (
        <PageHeader
          description={tr("把入口端口收到的流量经隧道转发到目标地址")}
          primary={addAction}
          title={tr("转发规则")}
        />
      )}

      {!isAdmin && userQuota && (
        <ForwardQuotaBanner
          forwardCount={forwards.length}
          userQuota={userQuota}
        />
      )}

      {selectMode ? (
        <SelectionBar
          actions={[
            {
              key: "enable",
              label: tr("启用"),
              disabled: batchLoading,
              onPress: () => handleBatchToggleService(true),
            },
            {
              key: "disable",
              label: tr("停用"),
              disabled: batchLoading,
              onPress: () => handleBatchToggleService(false),
            },
            {
              key: "redeploy",
              label: tr("重新下发"),
              disabled: batchLoading,
              onPress: handleBatchRedeploy,
            },
            {
              key: "tunnel",
              label: tr("换隧道"),
              disabled: batchLoading,
              onPress: () => setBatchChangeTunnelModalOpen(true),
            },
            {
              key: "delete",
              label: tr("删除"),
              danger: true,
              disabled: batchLoading,
              onPress: () => setBatchDeleteModalOpen(true),
            },
          ]}
          allSelected={isAllSelected}
          count={selectedIds.size}
          onExit={exitSelectMode}
          onToggleAll={() => (isAllSelected ? deselectAll() : selectAll())}
        />
      ) : (
        <PageToolbar
          more={[
            { key: "import", label: tr("导入"), onPress: handleImport },
            {
              key: "export",
              label: tr("导出"),
              disabled: exportLoading,
              onPress: handleExport,
            },
            {
              key: "batch",
              label: tr("批量操作"),
              disabled: sortedForwards.length === 0,
              onPress: () => setSelectMode(true),
            },
          ]}
          placeholder={tr("搜索规则名称")}
          primary={embedded ? addAction : undefined}
          search={searchParams.name}
          onSearch={(name) => setSearchParams((prev) => ({ ...prev, name }))}
        >
          <Button
            className="shrink-0"
            color={filterCount > 0 ? "primary" : "default"}
            size="sm"
            variant="flat"
            onPress={() => setIsSearchModalOpen(true)}
          >
            {filterCount > 0
              ? tr("筛选 · {count}", { count: filterCount })
              : tr("筛选")}
          </Button>
          <ViewModeSwitch
            ariaLabel={tr("视图模式")}
            options={[
              {
                key: "list",
                label: tr("分组"),
                icon: <List className="h-3.5 w-3.5" />,
              },
              {
                key: "table",
                label: tr("表格"),
                icon: <Table2 className="h-3.5 w-3.5" />,
              },
            ]}
            value={viewMode}
            onChange={setViewMode}
          />
        </PageToolbar>
      )}

      {batchProgress.active && (
        <div className="mb-3">
          <Alert
            color="primary"
            description={batchProgress.label}
            variant="flat"
          />
          <Progress
            aria-label={batchProgress.label}
            className="mt-3"
            color="primary"
            size="sm"
            value={batchProgress.percent}
          />
        </div>
      )}

      {forwards.length === 0 ? (
        <EmptyHint
          action={addAction}
          text={tr("还没有转发规则。新建一条，把入口端口的流量转发到目标地址")}
        />
      ) : sortedForwards.length === 0 ? (
        <EmptyHint
          action={{
            key: "reset",
            label: tr("清空条件"),
            onPress: () => {
              resetSearchParams();
            },
          }}
          text={tr("没有匹配的规则")}
        />
      ) : viewMode === "table" ? (
        <ForwardTableView
          forwards={sortedForwards}
          selectMode={selectMode}
          selectedIds={selectedIds}
          onOpenSheet={setSheetForwardId}
          onToggleSelect={toggleSelect}
          onToggleService={handleServiceToggle}
        />
      ) : compactMode ? (
        <ForwardCompactListView
          forwards={sortedForwards}
          selectMode={selectMode}
          selectedIds={selectedIds}
          sensors={sensors}
          sortableForwardIds={sortableForwardIds}
          onDragEnd={handleDragEnd}
          onOpenSheet={setSheetForwardId}
          onToggleSelect={toggleSelect}
          onToggleService={handleServiceToggle}
        />
      ) : (
        <ForwardGroupedListView
          collapsedTunnelGroups={sanitizedCollapsedTunnelGroups}
          groupedForwards={groupedForwards}
          isAdmin={isAdmin}
          selectMode={selectMode}
          selectedIds={selectedIds}
          sensors={sensors}
          tokenUserId={tokenUserId}
          onDragEnd={handleDragEnd}
          onOpenSheet={setSheetForwardId}
          onToggleGroupCollapsed={toggleTunnelGroupCollapsed}
          onToggleSelect={toggleSelect}
          onToggleService={handleServiceToggle}
        />
      )}

      <ForwardActionSheet
        forward={sheetForward}
        onClose={() => setSheetForwardId(null)}
        onCopyToClipboard={copyToClipboard}
        onDelete={handleDelete}
        onDiagnose={handleDiagnose}
        onEdit={handleEdit}
        onResetFlow={handleResetFlow}
        onShowAddressModal={showAddressModal}
        onToggleService={handleServiceToggle}
      />

      {/* 新增/编辑模态框 */}
      <ForwardFormModal
        currentTunnelIpOptions={currentTunnelIpOptions}
        errors={errors}
        form={form}
        getAddressCount={getAddressCount}
        handleSubmit={handleSubmit}
        handleTunnelChange={handleTunnelChange}
        isCurrentTunnelMultiEntrance={isCurrentTunnelMultiEntrance}
        isEdit={isEdit}
        modalOpen={modalOpen}
        portRangeText={portRangeText}
        setForm={setForm}
        setInIpTouched={setInIpTouched}
        setModalOpen={setModalOpen}
        submitLoading={submitLoading}
        tunnels={tunnels}
      />

      {/* 删除确认模态框 */}
      <DeleteForwardModal
        confirmDelete={confirmDelete}
        deleteLoading={deleteLoading}
        deleteModalOpen={deleteModalOpen}
        forwardToDelete={forwardToDelete}
        setDeleteModalOpen={setDeleteModalOpen}
      />

      {/* 规则流量清零确认模态框 */}
      <ResetFlowModal
        confirmResetFlow={confirmResetFlow}
        forwardToResetFlow={forwardToResetFlow}
        handleResetFlowModalOpenChange={handleResetFlowModalOpenChange}
        resetFlowLoading={resetFlowLoading}
        resetFlowModalOpen={resetFlowModalOpen}
      />

      {/* 地址列表弹窗 */}
      <AddressListModal
        addressList={addressList}
        addressModalOpen={addressModalOpen}
        addressModalTitle={addressModalTitle}
        copyAddress={copyAddress}
        copyAllAddresses={copyAllAddresses}
        setAddressModalOpen={setAddressModalOpen}
      />

      {/* 导出数据模态框 */}
      <ExportModal
        copyExportData={copyExportData}
        executeExport={executeExport}
        exportData={exportData}
        exportLoading={exportLoading}
        exportModalOpen={exportModalOpen}
        selectedTunnelForExport={selectedTunnelForExport}
        setExportData={setExportData}
        setExportModalOpen={setExportModalOpen}
        setSelectedTunnelForExport={setSelectedTunnelForExport}
        tunnels={tunnels}
      />

      {/* 导入数据模态框 */}
      <ImportModal
        executeImport={executeImport}
        importData={importData}
        importFormat={importFormat}
        importLoading={importLoading}
        importModalOpen={importModalOpen}
        importResults={importResults}
        selectedTunnelForImport={selectedTunnelForImport}
        setImportData={setImportData}
        setImportFormat={setImportFormat}
        setImportModalOpen={setImportModalOpen}
        setImportResults={setImportResults}
        setSelectedTunnelForImport={setSelectedTunnelForImport}
        tunnels={tunnels}
      />

      {/* 诊断结果模态框 */}
      <DiagnosisModal
        currentDiagnosisForward={currentDiagnosisForward}
        diagnosisAbortRef={diagnosisAbortRef}
        diagnosisError={diagnosisError}
        diagnosisLoading={diagnosisLoading}
        diagnosisModalOpen={diagnosisModalOpen}
        diagnosisProgress={diagnosisProgress}
        diagnosisResult={diagnosisResult}
        handleDiagnose={handleDiagnose}
        setDiagnosisLoading={setDiagnosisLoading}
        setDiagnosisModalOpen={setDiagnosisModalOpen}
      />

      {/* 批量删除确认模态框 */}
      <BatchDeleteModal
        batchDeleteModalOpen={batchDeleteModalOpen}
        batchLoading={batchLoading}
        handleBatchDelete={handleBatchDelete}
        selectedIds={selectedIds}
        setBatchDeleteModalOpen={setBatchDeleteModalOpen}
      />

      {/* 批量换隧道模态框 */}
      <BatchChangeTunnelModal
        batchChangeTunnelModalOpen={batchChangeTunnelModalOpen}
        batchLoading={batchLoading}
        batchTargetTunnelId={batchTargetTunnelId}
        handleBatchChangeTunnel={handleBatchChangeTunnel}
        selectedIds={selectedIds}
        setBatchChangeTunnelModalOpen={setBatchChangeTunnelModalOpen}
        setBatchTargetTunnelId={setBatchTargetTunnelId}
        tunnels={tunnels}
      />

      {/* 搜索与筛选五合一模态框 */}
      <ForwardFilterModal
        isSearchModalOpen={isSearchModalOpen}
        resetSearchParams={resetSearchParams}
        searchParams={searchParams}
        setIsSearchModalOpen={setIsSearchModalOpen}
        setSearchParams={setSearchParams}
        tunnels={tunnels}
      />

      <BatchActionResultModal
        failures={batchResultModal.failures}
        isOpen={batchResultModal.open}
        summary={batchResultModal.summary}
        title={batchResultModal.title}
        onOpenChange={handleBatchResultModalOpenChange}
      />
    </ForwardPageShell>
  );
}
