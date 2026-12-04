import type { VMBootDevice, VMBootOrder } from "./api";
import type { Translate } from "./i18n";

const orders = ["disk,cdrom,network", "disk,network,cdrom", "cdrom,disk,network", "cdrom,network,disk",
  "network,disk,cdrom", "network,cdrom,disk"] as const satisfies readonly VMBootOrder[];

export function bootDeviceName(device: VMBootDevice, t: Translate) {
  if (device === "disk") return t("Systemdisk", "System disk");
  if (device === "cdrom") return t("CD/DVD (ISO)", "CD/DVD (ISO)");
  return t("Netværk (PXE)", "Network (PXE)");
}

export function bootDevices(order: VMBootOrder) {
  return order.split(",") as VMBootDevice[];
}

export function VMBootOrderSelect({ value, t }: { value?: VMBootOrder; t: Translate }) {
  return <label>{t("Opstartsorden", "Boot order")}
    <select name="bootOrder" defaultValue={value ?? ""}>
      <option value="">{t("Automatisk", "Automatic")}</option>
      {orders.map(order => <option key={order} value={order}>
        {bootDevices(order).map(device => bootDeviceName(device, t)).join(" → ")}
      </option>)}
    </select>
  </label>;
}
