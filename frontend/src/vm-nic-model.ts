import type { VMNICModel } from "./api";

export const defaultNICModel: VMNICModel = "virtio-net-pci";

const labels: Record<VMNICModel, string> = {
  "virtio-net-pci": "VirtIO",
  e1000: "Intel PRO/1000 MT",
  e1000e: "Intel 82574L",
  rtl8139: "Realtek RTL8139",
};

export function nicModelLabel(model?: VMNICModel): string {
  return labels[model ?? defaultNICModel];
}
