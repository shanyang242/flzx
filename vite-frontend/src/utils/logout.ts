import toast from "react-hot-toast";

import Network from "@/api/network";
import { clearSession } from "@/utils/session";

export async function safeLogout(all = false) {
  const result = await Network.post(
    all ? "/session/logout-all" : "/session/logout",
  );

  if (result.code === 0 || result.code === 401) clearSession(true);
  else toast.error(result.msg || "退出失败，请重试");
}
