// 获取面板地址列表
export async function getPanelAddresses(
  callback: string = "setPanelAddresses",
) {
  if (
    (window as any).JsInterface &&
    (window as any).JsInterface.getPanelAddresses
  ) {
    (window as any).JsInterface.getPanelAddresses(callback);
  } else if ((window as any).webkit && (window as any).webkit.messageHandlers) {
    (window as any).webkit.messageHandlers.getPanelAddresses.postMessage(
      callback,
    );
  }
}

export function isWebViewFunc() {
  if (
    (window as any).JsInterface !== undefined &&
    (window as any).JsInterface.getPanelAddresses !== undefined
  ) {
    return true;
  } else if (
    (window as any).webkit &&
    (window as any).webkit.messageHandlers &&
    (window as any).webkit.messageHandlers.getPanelAddresses !== undefined
  ) {
    return true;
  } else {
    return false;
  }
}
