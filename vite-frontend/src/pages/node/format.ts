import { formatTraffic } from "@/utils/traffic";
// 格式化速度
export const formatSpeed = (bytesPerSecond: number): string => {
  if (!Number.isFinite(bytesPerSecond) || bytesPerSecond < 0) return "—";
  if (bytesPerSecond === 0) return "0 B/s";

  const k = 1024;
  const sizes = ["B/s", "KB/s", "MB/s", "GB/s", "TB/s"];
  const i = Math.max(
    0,
    Math.min(
      sizes.length - 1,
      Math.floor(Math.log(bytesPerSecond) / Math.log(k)),
    ),
  );

  return (
    parseFloat((bytesPerSecond / Math.pow(k, i)).toFixed(2)) + " " + sizes[i]
  );
};

// 格式化开机时间
export const formatUptime = (seconds: number): string => {
  if (seconds === 0) return "-";

  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);

  if (days > 0) {
    return `${days}天${hours}小时`;
  } else if (hours > 0) {
    return `${hours}小时${minutes}分钟`;
  } else {
    return `${minutes}分钟`;
  }
};

// 格式化流量

export const formatFlow = (bytes: number): string => {
  return formatTraffic(bytes);
};
