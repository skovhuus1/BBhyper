import { useState } from "react";
import { OrderBoard } from "./studio-board";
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
  const [selected,set]=useState<VMBootOrder|"">(value??"");
  const devices=bootDevices(selected||orders[0]);
  return <div className="studio-boot"><label>{t("Opstartsorden", "Boot order")}
    <select name="bootOrder" value={selected} onChange={event=>set(event.target.value as VMBootOrder|"")}>
      <option value="">{t("Automatisk", "Automatic")}</option>
      {orders.map(order => <option key={order} value={order}>
        {bootDevices(order).map(device => bootDeviceName(device, t)).join(" → ")}
      </option>)}
    </select>
  </label>
  <details>
    <summary>{t("Tilpas opstart grafisk","Arrange boot devices")}</summary>
    {!selected&&<p>{t("Automatisk er valgt. Flyt en enhed for at vælge en fast rækkefølge.","Automatic is selected. Move a device to set an explicit order.")}</p>}
    <OrderBoard t={t} label={t("Opstartsenheder","Boot devices")} cards={devices.map(id=>({id,title:bootDeviceName(id,t)}))}
      move={(from,to)=>{
        const next=[...devices];
        next.splice(to,0,...next.splice(from,1));
        const order=orders.find(item=>item===next.join(","));
        if(order)set(order);
      }}/>
  </details></div>;
}
