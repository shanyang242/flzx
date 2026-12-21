import { useEffect, useState } from "react";
import { Laptop, Smartphone } from "lucide-react";
import toast from "react-hot-toast";

import Network from "@/api/network";
import { Button } from "@/shadcn-bridge/heroui/button";
import {
  Modal,
  ModalContent,
  ModalHeader,
  ModalBody,
  ModalFooter,
} from "@/shadcn-bridge/heroui/modal";
import { safeLogout } from "@/utils/logout";
import { getAdminFlag } from "@/utils/session";

interface Device {
  deviceId: string;
  current: boolean;
  agent: string;
  lastActive: number;
  createdAt: number;
  expiresAt: number;
}

function deviceName(agent: string) {
  const os = /iPhone|iPad|Android|Windows|Macintosh|Linux/i.exec(agent)?.[0];
  const browser = /Edg\//.test(agent)
    ? "Edge"
    : /Firefox|Chrome|Safari/i.exec(agent)?.[0];

  return [browser, os].filter(Boolean).join(" · ") || "未知浏览器";
}

export default function LoginDevices({ onClose }: { onClose: () => void }) {
  const [devices, setDevices] = useState<Device[]>([]);
  const [busy, setBusy] = useState(true);
  const [confirm, setConfirm] = useState(false);
  const [error, setError] = useState("");

  async function load() {
    setBusy(true);
    const result = await Network.post<Device[]>("/session/list");

    if (result.code === 0) {
      setDevices(result.data);
      setError("");
    } else setError(result.msg || "无法获取登录设备");
    setBusy(false);
  }
  useEffect(() => {
    void load();
  }, []);
  async function revoke(deviceId: string) {
    setBusy(true);
    const result = await Network.post("/session/revoke", { deviceId });

    if (result.code !== 0) toast.error(result.msg);
    else toast.success("该设备已退出");
    await load();
  }

  return (
    <Modal
      isOpen
      placement="center"
      scrollBehavior="inside"
      size="lg"
      onOpenChange={(v) => {
        if (!v) onClose();
      }}
    >
      <ModalContent>
        <ModalHeader>登录设备</ModalHeader>
        <ModalBody>
          <p className="text-sm text-default-500">
            登录最多保留 24 小时。
            {getAdminFlag() ? "管理员连续 30 分钟无操作会自动退出。" : ""}
          </p>
          {error ? (
            <Button variant="flat" onPress={() => void load()}>
              {error} · 重试
            </Button>
          ) : null}
          {busy && !devices.length ? <p role="status">正在读取设备…</p> : null}
          <ul className="divide-y divide-divider">
            {devices.map((device) => {
              const Icon = /Android|iPhone|Mobile/.test(device.agent)
                ? Smartphone
                : Laptop;

              return (
                <li
                  key={device.deviceId}
                  className="flex items-center gap-3 py-3"
                >
                  <Icon
                    aria-hidden
                    className="shrink-0 text-default-500"
                    size={20}
                  />
                  <div className="min-w-0 flex-1">
                    <div className="text-sm font-medium">
                      {deviceName(device.agent)}
                      {device.current && (
                        <span className="ml-2 text-xs text-success">本机</span>
                      )}
                    </div>
                    <div className="mt-1 text-xs text-default-500">
                      最近活动 {new Date(device.lastActive).toLocaleString()}
                    </div>
                    <div className="text-xs text-default-500">
                      登录时间 {new Date(device.createdAt).toLocaleString()}
                    </div>
                  </div>
                  {!device.current && (
                    <Button
                      color="danger"
                      isDisabled={busy}
                      size="sm"
                      variant="light"
                      onPress={() => void revoke(device.deviceId)}
                    >
                      退出
                    </Button>
                  )}
                </li>
              );
            })}
          </ul>
          {confirm && (
            <p className="text-sm text-danger">
              本机也将退出，继续使用需重新登录。
            </p>
          )}
        </ModalBody>
        <ModalFooter>
          <Button
            variant="light"
            onPress={() => (confirm ? setConfirm(false) : onClose())}
          >
            {confirm ? "取消" : "关闭"}
          </Button>
          <Button
            color="danger"
            isDisabled={busy}
            variant={confirm ? "solid" : "flat"}
            onPress={() => (confirm ? void safeLogout(true) : setConfirm(true))}
          >
            {confirm ? "确认全部退出" : "退出全部设备"}
          </Button>
        </ModalFooter>
      </ModalContent>
    </Modal>
  );
}
