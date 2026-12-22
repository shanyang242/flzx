import type { Dispatch, MutableRefObject, SetStateAction } from "react";
import type { ForwardDiagnosisResult } from "@/pages/forward/diagnosis";
import type { Forward } from "@/pages/forward/types";
import type { DiagnosisProgress } from "@/utils/diagnosis";

import { SharedDiagnosisModal } from "@/components/diagnosis-modal";

export interface DiagnosisModalProps {
  currentDiagnosisForward: Forward | null;
  diagnosisAbortRef: MutableRefObject<AbortController | null>;
  diagnosisError?: string | null;
  diagnosisLoading: boolean;
  diagnosisModalOpen: boolean;
  diagnosisProgress: DiagnosisProgress;
  diagnosisResult: ForwardDiagnosisResult | null;
  handleDiagnose: (forward: Forward) => Promise<void>;
  setDiagnosisLoading: Dispatch<SetStateAction<boolean>>;
  setDiagnosisModalOpen: Dispatch<SetStateAction<boolean>>;
}

/** Diagnosis results for one forward, streamed as they arrive. */
export function DiagnosisModal({
  currentDiagnosisForward,
  diagnosisAbortRef,
  diagnosisError,
  diagnosisLoading,
  diagnosisModalOpen,
  diagnosisProgress,
  diagnosisResult,
  handleDiagnose,
  setDiagnosisLoading,
  setDiagnosisModalOpen,
}: DiagnosisModalProps) {
  return (
    <SharedDiagnosisModal
      error={diagnosisError}
      isOpen={diagnosisModalOpen}
      loading={diagnosisLoading}
      progress={diagnosisProgress}
      results={diagnosisResult ? diagnosisResult.results : null}
      subjectName={currentDiagnosisForward?.name}
      subjectTypeLabel="规则服务"
      title="规则诊断结果"
      onOpenChange={(open) => {
        setDiagnosisModalOpen(open);
        if (!open) {
          diagnosisAbortRef.current?.abort();
          diagnosisAbortRef.current = null;
          setDiagnosisLoading(false);
        }
      }}
      onRetry={
        currentDiagnosisForward
          ? () => handleDiagnose(currentDiagnosisForward)
          : undefined
      }
    />
  );
}
