import type { Dispatch, SetStateAction } from "react";

import { Button } from "@/shadcn-bridge/heroui/button";
import { Input, Textarea } from "@/shadcn-bridge/heroui/input";
import { Select, SelectItem } from "@/shadcn-bridge/heroui/select";
import {
  Modal,
  ModalContent,
  ModalHeader,
  ModalBody,
  ModalFooter,
} from "@/shadcn-bridge/heroui/modal";
import { Chip } from "@/shadcn-bridge/heroui/chip";
import { Divider } from "@/shadcn-bridge/heroui/divider";
import { Accordion, AccordionItem } from "@/shadcn-bridge/heroui/accordion";
import { ChainTunnel, Node, TunnelForm } from "@/pages/tunnel/types";

export interface TunnelFormModalProps {
  errors: { [key: string]: string };
  form: TunnelForm;
  handleSubmit: () => Promise<void>;
  isEdit: boolean;
  mergeOrderedNodes: (
    currentNodes: ChainTunnel[],
    selectedNodeIds: number[],
    buildDefault: (nodeId: number) => ChainTunnel,
  ) => ChainTunnel[];
  modalOpen: boolean;
  nodes: Node[];
  setForm: Dispatch<SetStateAction<TunnelForm>>;
  setModalOpen: Dispatch<SetStateAction<boolean>>;
  submitLoading: boolean;
  toSelectedNodeIds: (keys: Iterable<unknown>) => number[];
}

/** Create or edit a realm port-forwarding tunnel. */
export function TunnelFormModal({
  errors,
  form,
  handleSubmit,
  isEdit,
  mergeOrderedNodes,
  modalOpen,
  nodes,
  setForm,
  setModalOpen,
  submitLoading,
  toSelectedNodeIds,
}: TunnelFormModalProps) {
  return (
    <Modal
      classNames={{
        base: "!w-[calc(100%-32px)] !mx-auto sm:!w-full overflow-hidden",
      }}
      isOpen={modalOpen}
      placement="center"
      scrollBehavior="inside"
      size="2xl"
      onOpenChange={setModalOpen}
    >
      <ModalContent>
        {(onClose) => (
          <>
            <ModalHeader className="flex flex-col gap-1">
              <h2 className="text-xl font-bold">
                {isEdit ? "编辑隧道" : "新增隧道"}
              </h2>
              <p className="text-small text-default-500">
                {isEdit
                  ? "修改入口服务器配置会触发 realm 重新下发"
                  : "创建基于 realm 的端口转发隧道"}
              </p>
            </ModalHeader>
            <ModalBody>
              <div className="space-y-4">
                <Input
                  errorMessage={errors.name}
                  isInvalid={!!errors.name}
                  label="隧道名称"
                  placeholder="请输入隧道名称"
                  value={form.name}
                  variant="bordered"
                  onChange={(e) =>
                    setForm((prev) => ({ ...prev, name: e.target.value }))
                  }
                />

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <Select
                    errorMessage={errors.flow}
                    isInvalid={!!errors.flow}
                    label="流量计算"
                    placeholder="请选择流量计算方式"
                    selectedKeys={[String(form.flow === 2 ? 2 : 1)]}
                    variant="bordered"
                    onSelectionChange={(keys) => {
                      const selectedKey = Array.from(keys)[0] as string;

                      if (selectedKey) {
                        setForm((prev) => ({
                          ...prev,
                          flow: parseInt(selectedKey, 10) === 2 ? 2 : 1,
                        }));
                      }
                    }}
                  >
                    <SelectItem key="1">单向计算（1x）</SelectItem>
                    <SelectItem key="2">双向计算（2x）</SelectItem>
                  </Select>

                  <Input
                    endContent={
                      <span className="pointer-events-none text-xs text-default-400">
                        x
                      </span>
                    }
                    errorMessage={errors.trafficRatio}
                    isInvalid={!!errors.trafficRatio}
                    label="流量倍率"
                    max={100}
                    min={0}
                    placeholder="1.0"
                    step="0.1"
                    type="number"
                    value={String(form.trafficRatio ?? 1)}
                    variant="bordered"
                    onChange={(e) => {
                      const raw = e.target.value;
                      const parsed = raw === "" ? 0 : Number.parseFloat(raw);

                      setForm((prev) => ({
                        ...prev,
                        trafficRatio: Number.isFinite(parsed) ? parsed : 0,
                      }));
                    }}
                  />
                </div>

                <Divider />
                <h3 className="text-lg font-semibold">入口配置</h3>

                <div className="space-y-2">
                  <Select
                    disabledKeys={nodes
                      .filter(
                        (node) =>
                          node.status !== 1 &&
                          !(
                            isEdit &&
                            form.inNodeId.some((ct) => ct.nodeId === node.id)
                          ),
                      )
                      .map((node) => node.id.toString())}
                    errorMessage={errors.inNodeId}
                    isInvalid={!!errors.inNodeId}
                    label="入口服务器"
                    placeholder="请选择入口服务器（可多选）"
                    selectedKeys={form.inNodeId.map((ct) =>
                      ct.nodeId.toString(),
                    )}
                    selectionMode="multiple"
                    variant="bordered"
                    onSelectionChange={(keys) => {
                      const selectedIds = toSelectedNodeIds(keys);

                      setForm((prev) => ({
                        ...prev,
                        inNodeId: mergeOrderedNodes(
                          prev.inNodeId,
                          selectedIds,
                          (nodeId) => ({ nodeId, chainType: 1 }),
                        ),
                      }));
                    }}
                  >
                    {nodes.map((node) => (
                      <SelectItem key={node.id} textValue={`${node.name}`}>
                        <div className="flex items-center justify-between">
                          <span>{node.name}</span>
                          <Chip
                            color={node.status === 1 ? "success" : "default"}
                            size="sm"
                            variant="flat"
                          >
                            {node.status === 1 ? "在线" : "离线"}
                          </Chip>
                        </div>
                      </SelectItem>
                    ))}
                  </Select>
                </div>

                <Accordion className="px-0" variant="light">
                  <AccordionItem
                    key="advanced"
                    aria-label="高级设置"
                    className="border-b-0 [&_[data-slot=accordion-trigger]]:no-underline [&_[data-slot=accordion-trigger]]:hover:no-underline"
                    title={
                      <span className="text-small text-default-500 font-medium">
                        高级设置
                      </span>
                    }
                  >
                    <div className="space-y-4 pb-2">
                      <Textarea
                        description="入口IP由系统自动从入口服务器采集，无需手动填写。支持多个IP，每行一个地址，留空则使用入口服务器IP"
                        errorMessage={errors.inIp}
                        isInvalid={!!errors.inIp}
                        label="入口IP"
                        maxRows={5}
                        minRows={3}
                        placeholder="一行一个IP地址或域名，例如:&#10;192.168.1.100&#10;example.com"
                        value={form.inIp}
                        variant="bordered"
                        onChange={(e) =>
                          setForm((prev) => ({
                            ...prev,
                            inIp: e.target.value,
                          }))
                        }
                      />
                    </div>
                  </AccordionItem>
                </Accordion>
              </div>
            </ModalBody>
            <ModalFooter>
              <Button variant="light" onPress={onClose}>
                取消
              </Button>
              <Button
                color="primary"
                isLoading={submitLoading}
                onPress={handleSubmit}
              >
                {submitLoading
                  ? isEdit
                    ? "更新中..."
                    : "创建中..."
                  : isEdit
                    ? "更新"
                    : "创建"}
              </Button>
            </ModalFooter>
          </>
        )}
      </ModalContent>
    </Modal>
  );
}
