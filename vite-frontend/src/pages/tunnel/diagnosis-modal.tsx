import type { Dispatch, MutableRefObject, SetStateAction } from "react";
import type { DiagnosisResult } from "@/pages/tunnel/diagnosis";
import type { Tunnel } from "@/pages/tunnel/types";
import type { DiagnosisProgress } from "@/utils/diagnosis";

import { SharedDiagnosisModal } from "@/components/diagnosis-modal";

export interface TunnelDiagnosisModalProps {
  currentDiagnosisTunnel: Tunnel | null;
  diagnosisAbortRef: MutableRefObject<AbortController | null>;
  diagnosisError?: string | null;
  diagnosisLoading: boolean;
  diagnosisModalOpen: boolean;
  diagnosisProgress: DiagnosisProgress;
  diagnosisResult: DiagnosisResult | null;
  handleDiagnose: (tunnel: Tunnel) => Promise<void>;
  setDiagnosisLoading: Dispatch<SetStateAction<boolean>>;
  setDiagnosisModalOpen: Dispatch<SetStateAction<boolean>>;
}

/** Diagnosis results for one tunnel, streamed as they arrive. */
export function TunnelDiagnosisModal({
  currentDiagnosisTunnel,
  diagnosisAbortRef,
  diagnosisError,
  diagnosisLoading,
  diagnosisModalOpen,
  diagnosisProgress,
  diagnosisResult,
  handleDiagnose,
  setDiagnosisLoading,
  setDiagnosisModalOpen,
}: TunnelDiagnosisModalProps) {
  return (
    <SharedDiagnosisModal
      error={diagnosisError}
      isOpen={diagnosisModalOpen}
      loading={diagnosisLoading}
      progress={diagnosisProgress}
      results={diagnosisResult ? diagnosisResult.results : null}
      subjectName={currentDiagnosisTunnel?.name}
      subjectTypeLabel={diagnosisResult?.tunnelType || "端口转发"}
      title="隧道诊断结果"
      onOpenChange={(open) => {
        setDiagnosisModalOpen(open);
        if (!open) {
          diagnosisAbortRef.current?.abort();
          diagnosisAbortRef.current = null;
          setDiagnosisLoading(false);
        }
      }}
      onRetry={
        currentDiagnosisTunnel
          ? () => handleDiagnose(currentDiagnosisTunnel)
          : undefined
      }
    />
  );
}
