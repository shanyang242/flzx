import type { DiagnosisEntry, DiagnosisProgress } from "@/utils/diagnosis";

import { Alert } from "@/shadcn-bridge/heroui/alert";
import { Button } from "@/shadcn-bridge/heroui/button";
import {
  Modal,
  ModalBody,
  ModalContent,
  ModalFooter,
  ModalHeader,
} from "@/shadcn-bridge/heroui/modal";
import { Spinner } from "@/shadcn-bridge/heroui/spinner";
import {
  getDiagnosisQualityDisplay,
  getDiagnosisSummaryCounts,
} from "@/utils/diagnosis";

export interface DiagnosisProgressBannerProps {
  progress: DiagnosisProgress;
}

export function DiagnosisProgressBanner({
  progress,
}: DiagnosisProgressBannerProps) {
  return (
    <div className="flex items-center justify-between border-b border-divider pb-3">
      <div className="flex items-center gap-2 text-sm text-default-600">
        <Spinner size="sm" />
        <span>
          正在诊断 {progress.completed}/
          {progress.total > 0 ? progress.total : "?"}
        </span>
      </div>
      <span className="text-xs font-normal text-default-400">流式更新中</span>
    </div>
  );
}

export interface DiagnosisSummaryBarProps {
  progress: DiagnosisProgress;
  results: readonly DiagnosisEntry[];
}

export function DiagnosisSummaryBar({
  progress,
  results,
}: DiagnosisSummaryBarProps) {
  const counts = getDiagnosisSummaryCounts(results, progress);

  return (
    <div className="grid grid-cols-3 divide-x divide-divider border-y border-divider">
      <div className="py-3 text-center">
        <div className="text-2xl font-semibold tabular-nums text-foreground">
          {counts.total}
        </div>
        <div className="mt-1 text-xs text-default-500">总测试数</div>
      </div>
      <div className="py-3 text-center">
        <div className="text-2xl font-semibold tabular-nums text-success">
          {counts.success}
        </div>
        <div className="mt-1 text-xs text-default-500">成功</div>
      </div>
      <div className="py-3 text-center">
        <div className="text-2xl font-semibold tabular-nums text-danger">
          {counts.failed}
        </div>
        <div className="mt-1 text-xs text-default-500">失败</div>
      </div>
    </div>
  );
}

const formatDiagnosisTarget = (
  targetIp: string,
  targetPort?: number,
): string => {
  return targetPort !== undefined ? `${targetIp}:${targetPort}` : targetIp;
};

export interface DiagnosisResultsListProps {
  results: readonly DiagnosisEntry[];
  sectionTitle?: string;
}

export function DiagnosisResultsList({
  results,
  sectionTitle = "入口测试",
}: DiagnosisResultsListProps) {
  if (results.length === 0) {
    return null;
  }

  return (
    <>
      {/* 桌面端表格展示 */}
      <div className="hidden space-y-3 md:block">
        <div>
          <div className="pb-1.5">
            <h3 className="text-sm font-semibold text-foreground">
              {sectionTitle}
            </h3>
          </div>
          <table className="w-full text-sm">
            <thead className="border-b border-divider text-default-500">
              <tr>
                <th className="py-2 pr-3 text-left text-xs font-normal">
                  路径
                </th>
                <th className="w-20 px-3 py-2 text-center text-xs font-normal">
                  状态
                </th>
                <th className="w-24 px-3 py-2 text-center text-xs font-normal">
                  延迟(ms)
                </th>
                <th className="w-24 px-3 py-2 text-center text-xs font-normal">
                  丢包率
                </th>
                <th className="w-20 px-3 py-2 text-center text-xs font-normal">
                  质量
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-divider">
              {results.map((result, index) => {
                const isDiagnosing = Boolean(result.diagnosing);
                const isSuccess = result.success === true;
                const quality = getDiagnosisQualityDisplay(
                  result.averageTime,
                  result.packetLoss,
                );

                return (
                  <tr key={index} className="hover:bg-default-50">
                    <td className="py-2 pr-3">
                      <div className="flex items-center gap-2">
                        {isDiagnosing ? (
                          <Spinner size="sm" />
                        ) : (
                          <span
                            className={`flex h-5 w-5 items-center justify-center text-sm ${
                              isSuccess ? "text-success" : "text-danger"
                            }`}
                          >
                            {isSuccess ? "✓" : "✗"}
                          </span>
                        )}
                        <div className="min-w-0 flex-1">
                          <div className="truncate font-medium text-foreground">
                            {result.description}
                          </div>
                          <div className="truncate text-xs text-default-500">
                            {formatDiagnosisTarget(
                              result.targetIp,
                              result.targetPort,
                            )}
                          </div>
                          {!isSuccess && !isDiagnosing && (
                            <div className="mt-0.5 break-all text-xs text-danger">
                              {result.message || "连接失败"}
                            </div>
                          )}
                        </div>
                      </div>
                    </td>
                    <td className="px-3 py-2 text-center">
                      <span
                        className={`text-xs ${
                          isDiagnosing
                            ? "text-default-400"
                            : isSuccess
                              ? "text-default-600"
                              : "text-danger"
                        }`}
                      >
                        {isDiagnosing ? "诊断中" : isSuccess ? "成功" : "失败"}
                      </span>
                    </td>
                    <td className="px-3 py-2 text-center">
                      {isSuccess ? (
                        <span className="tabular-nums text-foreground">
                          {result.averageTime?.toFixed(0)}
                        </span>
                      ) : (
                        <span className="text-default-400">-</span>
                      )}
                    </td>
                    <td className="px-3 py-2 text-center">
                      {isSuccess ? (
                        <span
                          className={`tabular-nums ${
                            (result.packetLoss || 0) > 0
                              ? "text-warning"
                              : "text-foreground"
                          }`}
                        >
                          {result.packetLoss?.toFixed(1)}%
                        </span>
                      ) : (
                        <span className="text-default-400">-</span>
                      )}
                    </td>
                    <td className="px-3 py-2 text-center">
                      {isSuccess && quality ? (
                        <span
                          className={`whitespace-nowrap text-xs ${
                            quality.color === "warning"
                              ? "text-warning"
                              : quality.color === "danger"
                                ? "text-danger"
                                : "text-default-600"
                          }`}
                        >
                          {quality.text}
                        </span>
                      ) : (
                        <span className="text-default-400">-</span>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </div>

      {/* 移动端卡片展示 */}
      <div className="space-y-3 md:hidden">
        <div className="space-y-2">
          <div className="border-b border-divider pb-1.5">
            <h3 className="text-sm font-semibold text-foreground">
              {sectionTitle}
            </h3>
          </div>
          {results.map((result, index) => {
            const isDiagnosing = Boolean(result.diagnosing);
            const isSuccess = result.success === true;
            const quality = getDiagnosisQualityDisplay(
              result.averageTime,
              result.packetLoss,
            );

            return (
              <div
                key={index}
                className="border-b border-divider py-3 last:border-b-0"
              >
                <div className="flex items-start gap-2">
                  <span className="flex h-5 w-4 shrink-0 items-center justify-center">
                    {isDiagnosing ? (
                      <Spinner size="sm" />
                    ) : (
                      <span
                        className={`text-sm ${
                          isSuccess ? "text-success" : "text-danger"
                        }`}
                      >
                        {isSuccess ? "✓" : "✗"}
                      </span>
                    )}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="break-words text-sm text-foreground">
                      {result.description}
                    </div>
                    <div className="mt-0.5 break-all text-xs text-default-400">
                      {formatDiagnosisTarget(
                        result.targetIp,
                        result.targetPort,
                      )}
                    </div>
                    <div
                      className={`mt-1 text-xs tabular-nums ${
                        isSuccess
                          ? "text-default-600"
                          : isDiagnosing
                            ? "text-default-400"
                            : "text-danger"
                      }`}
                    >
                      {isSuccess
                        ? [
                            `${result.averageTime?.toFixed(0)} ms`,
                            `丢包 ${result.packetLoss?.toFixed(1)}%`,
                            quality?.text,
                          ]
                            .filter(Boolean)
                            .join(" · ")
                        : isDiagnosing
                          ? result.message || "诊断中…"
                          : result.message || "连接失败"}
                    </div>
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </>
  );
}

export interface SharedDiagnosisModalProps {
  error?: string | null;
  isOpen: boolean;
  loading: boolean;
  onOpenChange: (open: boolean) => void;
  onRetry?: () => void | Promise<void>;
  progress: DiagnosisProgress;
  results: readonly DiagnosisEntry[] | null;
  sectionTitle?: string;
  subjectName?: string | null;
  subjectTypeLabel?: string;
  title: string;
}

/** Shared modal view for streaming forward and tunnel diagnosis results. */
export function SharedDiagnosisModal({
  error,
  isOpen,
  loading,
  onOpenChange,
  onRetry,
  progress,
  results,
  sectionTitle = "入口测试",
  subjectName,
  subjectTypeLabel,
  title,
}: SharedDiagnosisModalProps) {
  const hasEntries =
    Boolean(results && results.length > 0) || progress.total > 0;
  const showActiveView = Boolean(
    loading || error || progress.timedOut || hasEntries,
  );

  return (
    <Modal
      classNames={{
        base: "!w-[calc(100%-32px)] !mx-auto sm:!w-full overflow-hidden",
      }}
      isOpen={isOpen}
      placement="center"
      scrollBehavior="inside"
      size="4xl"
      onOpenChange={onOpenChange}
    >
      <ModalContent>
        {() => (
          <>
            <ModalHeader closable className="flex flex-col gap-0.5">
              <h2 className="text-base font-semibold">{title}</h2>
              {subjectName && (
                <div className="flex min-w-0 items-center gap-2">
                  <span className="min-w-0 truncate text-xs font-normal text-default-500">
                    {subjectName}
                  </span>
                  {subjectTypeLabel && (
                    <span className="shrink-0 text-xs font-normal text-default-400">
                      {subjectTypeLabel}
                    </span>
                  )}
                </div>
              )}
            </ModalHeader>
            <ModalBody className="bg-transparent">
              {showActiveView ? (
                <div className="space-y-4">
                  {loading && <DiagnosisProgressBanner progress={progress} />}

                  {progress.timedOut && (
                    <Alert
                      color="warning"
                      description="诊断超时（单条30秒 / 整体2分钟），以下为当前已完成结果。"
                      title="诊断超时"
                      variant="flat"
                    />
                  )}

                  {error && !progress.timedOut && (
                    <Alert
                      color="danger"
                      description={error}
                      title="诊断失败"
                      variant="flat"
                    />
                  )}

                  {hasEntries && results && (
                    <>
                      <DiagnosisSummaryBar
                        progress={progress}
                        results={results}
                      />

                      <DiagnosisResultsList
                        results={results}
                        sectionTitle={sectionTitle}
                      />
                    </>
                  )}
                </div>
              ) : (
                <div className="py-16 text-center">
                  <div className="mx-auto mb-4 flex h-16 w-16 items-center justify-center">
                    <svg
                      aria-hidden="true"
                      className="h-8 w-8 text-default-400"
                      fill="none"
                      stroke="currentColor"
                      viewBox="0 0 24 24"
                    >
                      <path
                        d="M9.75 9.75l4.5 4.5m0-4.5l-4.5 4.5M21 12a9 9 0 11-18 0 9 9 0 0118 0z"
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        strokeWidth={1.5}
                      />
                    </svg>
                  </div>
                  <h3 className="text-sm font-semibold text-foreground">
                    暂无诊断数据
                  </h3>
                </div>
              )}
            </ModalBody>
            <ModalFooter className="border-t border-divider">
              {onRetry && (
                <Button color="primary" isLoading={loading} onPress={onRetry}>
                  重新诊断
                </Button>
              )}
            </ModalFooter>
          </>
        )}
      </ModalContent>
    </Modal>
  );
}
