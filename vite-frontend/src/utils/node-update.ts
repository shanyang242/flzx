import type { Node, NodeForm } from "@/pages/node/types";

export interface NodeEditSnapshot {
  form: NodeForm;
  node: Node;
}

export function nodeFields({ id: _id, serverHost, ...form }: NodeForm) {
  return {
    ...form,
    remark: form.remark.trim(),
    serverIp:
      form.serverIpV4.trim() || form.serverIpV6.trim() || serverHost.trim(),
  };
}

// Compare with the dialog's initial values, never a later background poll.
// Explicit clears (false, zero and empty text) must survive the diff.
export function nodeEditPayload(form: NodeForm, opened: NodeEditSnapshot) {
  const before = nodeFields(opened.form);
  const after = nodeFields(form);
  const changed = Object.entries(after).filter(
    ([key, value]) => before[key as keyof typeof before] !== value,
  );
  const fields: Partial<typeof after> = Object.fromEntries(changed);
  const expected: Partial<typeof before> = Object.fromEntries(
    changed.map(([key]) => [key, before[key as keyof typeof before]]),
  );

  // A legacy primary address may be displayed in the IPv4/IPv6 input even
  // though its dedicated column is empty. Guard the actual stored addresses.
  if (
    "serverIp" in fields ||
    "serverIpV4" in fields ||
    "serverIpV6" in fields
  ) {
    expected.serverIp = opened.node.serverIp;
    expected.serverIpV4 = opened.node.serverIpV4 || "";
    expected.serverIpV6 = opened.node.serverIpV6 || "";
  }
  if ("expiryTime" in fields || "renewalCycle" in fields) {
    expected.expiryTime = before.expiryTime;
    expected.renewalCycle = before.renewalCycle;
  }

  return { id: opened.node.id, ...fields, expected };
}

export function mergeNodeEdit(
  node: Node,
  { expected: _expected, ...changes }: ReturnType<typeof nodeEditPayload>,
): Node {
  return node.id === changes.id ? { ...node, ...changes } : node;
}
