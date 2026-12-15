interface TunnelChainNode {
  nodeId: number;
}

interface TunnelFormInput {
  name: string;
  type?: number;
  flow?: number;
  inNodeId: TunnelChainNode[];
  trafficRatio: number;
}

interface TunnelNodeInput {
  id: number;
  status: number;
}

export const createTunnelFormDefaults = () => {
  return {
    name: "",
    type: 1,
    inNodeId: [],
    flow: 1,
    trafficRatio: 1.0,
    inIp: "",
    ipPreference: "",
    status: 1,
  };
};

export const validateTunnelForm = (
  form: TunnelFormInput,
  nodes: TunnelNodeInput[],
  isEdit = false,
): Record<string, string> => {
  const errors: Record<string, string> = {};

  if (!form.name.trim()) {
    errors.name = "请输入隧道名称";
  } else if (form.name.length < 2 || form.name.length > 50) {
    errors.name = "隧道名称长度应在2-50个字符之间";
  }

  if (!form.inNodeId || form.inNodeId.length === 0) {
    errors.inNodeId = "请至少选择一个入口服务器";
  } else if (!isEdit) {
    // Only enforce online check for new tunnels. During edit the backend
    // allows existing offline nodes (user may be removing them).
    const offlineInNodes = form.inNodeId.filter((item) => {
      const node = nodes.find((n) => n.id === item.nodeId);

      return node && node.status !== 1;
    });

    if (offlineInNodes.length > 0) {
      errors.inNodeId = "所有入口服务器必须在线";
    }
  }

  if (form.flow !== undefined && form.flow !== 1 && form.flow !== 2) {
    errors.flow = "请选择有效的流量计算方式";
  }

  if (
    !Number.isFinite(form.trafficRatio) ||
    form.trafficRatio < 0 ||
    form.trafficRatio > 100
  ) {
    errors.trafficRatio = "流量倍率应在 0-100 之间";
  }

  return errors;
};

export const getTunnelFlowDisplay = (flow?: number) => {
  return flow === 2 ? "双向" : "单向";
};

export const getTunnelTypeDisplay = () => {
  return { text: "端口转发", color: "primary" };
};
