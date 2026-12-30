import axios from "axios";

import {
  extractApiErrorMessage,
  isUnauthorizedError,
} from "@/api/error-message";
import { getPanelAddresses, isWebViewFunc } from "@/utils/panel";
import { clearSession } from "@/utils/session";

interface PanelAddress {
  name: string;
  address: string;
  inx: boolean;
}

export const PANEL_ADDRESS_CHANGED = "flzx:panel-address-changed";

const setPanelAddressesFunc = (newAddress: PanelAddress[]) => {
  const previous = baseURL;

  newAddress.forEach((item) => {
    if (item.inx) {
      baseURL = `${item.address}/api/v1/`;
      axios.defaults.baseURL = baseURL;
    }
  });
  if (previous !== baseURL)
    window.dispatchEvent(new Event(PANEL_ADDRESS_CHANGED));
};

function getWebViewPanelAddress() {
  (window as any).setAddresses = setPanelAddressesFunc;
  getPanelAddresses("setAddresses");
}

let baseURL: string = "";

const initializeBaseURL = () => {
  if (isWebViewFunc()) {
    getWebViewPanelAddress();
  } else {
    baseURL = import.meta.env.VITE_API_BASE
      ? `${import.meta.env.VITE_API_BASE}/api/v1/`
      : "/api/v1/";
    axios.defaults.baseURL = baseURL;
  }
};

initializeBaseURL();

interface ApiResponse<T = unknown> {
  code: number;
  msg: string;
  data: T;
  transportError?: boolean;
}

interface RequestOptions {
  timeout?: number;
  idempotencyKey?: string;
}

// 处理token失效的逻辑
function handleTokenExpired() {
  clearSession();

  // 跳转到登录页面
  if (window.location.pathname !== "/") {
    window.location.href = "/";
  }
}

// 检查响应是否为token失效
function isTokenExpired(response: ApiResponse<unknown>) {
  return (
    response &&
    response.code === 401 &&
    (response.msg === "未登录或token已过期" ||
      response.msg === "无效的token或token已过期" ||
      response.msg === "无法获取用户权限信息")
  );
}

function isPasswordChangeRequired(response: ApiResponse<unknown>) {
  return (
    response &&
    response.code === 403 &&
    response.msg === "请先修改默认用户名和密码"
  );
}

function handlePasswordChangeRequired() {
  if (window.location.pathname !== "/change-password") {
    window.location.href = "/change-password";
  }
}

const Network = {
  async post<T = unknown>(
    path: string,
    data: unknown = {},
    options: RequestOptions = {},
  ): Promise<ApiResponse<T>> {
    if (!baseURL) {
      return { code: -1, msg: "请先设置面板地址", data: null as T };
    }

    try {
      const response = await axios.post<ApiResponse<T>>(path, data, {
        timeout: options.timeout ?? 30000,
        withCredentials: true,
        headers: {
          "X-FLZX-Browser": "1",
          "Content-Type": "application/json",
          ...(options.idempotencyKey && {
            "Idempotency-Key": options.idempotencyKey,
          }),
        },
      });

      if (path !== "/session/current" && isTokenExpired(response.data)) {
        handleTokenExpired();
      } else if (isPasswordChangeRequired(response.data)) {
        handlePasswordChangeRequired();
      }

      return response.data;
    } catch (error) {
      if (isUnauthorizedError(error)) {
        handleTokenExpired();

        return { code: 401, msg: "未登录或token已过期", data: null as T };
      }

      return {
        code: -1,
        msg: extractApiErrorMessage(error),
        data: null as T,
        transportError: true,
      };
    }
  },
};

export default Network;
