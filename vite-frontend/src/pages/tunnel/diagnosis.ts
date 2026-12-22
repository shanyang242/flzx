import type { DiagnosisEntry } from "@/utils/diagnosis";

export type { DiagnosisEntry } from "@/utils/diagnosis";
export { getDiagnosisQualityDisplay } from "@/utils/diagnosis";

export interface DiagnosisResult {
  tunnelName: string;
  tunnelType: string;
  timestamp: number;
  results: DiagnosisEntry[];
}

export interface DiagnosisFallbackInput {
  tunnelName: string;
  description: string;
  message: string;
  targetIp?: string;
  targetPort?: number;
}

export const buildDiagnosisFallbackResult = ({
  tunnelName,
  description,
  message,
  targetIp = "-",
  targetPort = 443,
}: DiagnosisFallbackInput): DiagnosisResult => {
  return {
    tunnelName,
    tunnelType: "端口转发",
    timestamp: Date.now(),
    results: [
      {
        success: false,
        description,
        nodeName: "-",
        nodeId: "-",
        targetIp,
        targetPort,
        message,
      },
    ],
  };
};
