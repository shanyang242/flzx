import type { DiagnosisEntry } from "@/utils/diagnosis";

export type { DiagnosisEntry as ForwardDiagnosisEntry } from "@/utils/diagnosis";
export { getDiagnosisQualityDisplay as getForwardDiagnosisQualityDisplay } from "@/utils/diagnosis";

export interface ForwardDiagnosisResult {
  forwardName: string;
  timestamp: number;
  results: DiagnosisEntry[];
}

export interface ForwardDiagnosisFallbackInput {
  forwardName: string;
  remoteAddr: string;
  description: string;
  message: string;
}

const pickPrimaryTargetIp = (remoteAddr: string): string => {
  return remoteAddr.split(",")[0] || "-";
};

export const buildForwardDiagnosisFallbackResult = ({
  forwardName,
  remoteAddr,
  description,
  message,
}: ForwardDiagnosisFallbackInput): ForwardDiagnosisResult => {
  return {
    forwardName,
    timestamp: Date.now(),
    results: [
      {
        success: false,
        description,
        nodeName: "-",
        nodeId: "-",
        targetIp: pickPrimaryTargetIp(remoteAddr),
        message,
      },
    ],
  };
};
