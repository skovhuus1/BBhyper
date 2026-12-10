import type { Resource } from "./api";
import type { Translate } from "./i18n";
import { PageSummary } from "./page-summary";
import { diskSnapshotText, type VMDiskLocation } from "./vm-disk-locations";

export type DatastoreVMDisk = { vm: Resource; disk: VMDiskLocation };

export function DatastoreVMDisks({ id, name, rows, current, unavailable, provisionableBytes, freeBytes,
  capacity, percentage, t, onOpenVM }: {
  id: string;
  name: string;
  rows: DatastoreVMDisk[];
  current: boolean;
  unavailable: boolean;
  provisionableBytes?: number;
  freeBytes?: number;
  capacity: (bytes?: number) => string;
  percentage: (ratio: number) => string;
  t: Translate;
  onOpenVM: (id: string, diskId: string) => void;
}) {
  const labels = {
    disk: t("Disk", "Disk"),
    vm: t("Virtuel maskine", "Virtual machine"),
    capacity: t("Kapacitet", "Capacity"),
    allocated: t("Optaget plads", "Allocated space"),
    format: t("Format", "Format"),
    backing: t("Bagvedliggende diske", "Backing disks"),
    status: "Status",
  };
  const inventoryCurrent = current && rows.every(({ vm }) => !vm.stale);
  const virtual = inventoryCurrent ? totalDiskBytes(rows, "virtualBytes") : undefined;
  const allocated = inventoryCurrent && !unavailable ? totalDiskBytes(rows, "allocatedBytes") : undefined;
  const ratio = !unavailable && virtual !== undefined && provisionableBytes && provisionableBytes > 0 ?
    virtual / provisionableBytes : undefined;
  return <section id={id} className="datastore-vm-disks" aria-labelledby={id + "-title"}>
    <header className="section-heading">
      <h3 id={id + "-title"}>{t("VM-diske", "VM disks")} · {name}</h3>
    </header>
    {!current && <p className="empty" role="status">{t("Viser senest kendte diskplaceringer.", "Showing the last known disk placements.")}</p>}
    {current && unavailable && <p className="empty" role="status">{t("Lageret er utilgængeligt.", "The datastore is unavailable.")}</p>}
    <PageSummary label={t("Kapacitet for ", "Capacity for ") + name} items={[
      { label: t("Tildelt VM-kapacitet", "Provisioned to VMs"), value: capacity(virtual), icon: "vm" },
      { label: t("Optaget af VM-diske", "Allocated to VM disks"), value: capacity(allocated), icon: "storage",
        note: inventoryCurrent && !unavailable && allocated === undefined ? t("Afventer diskaflæsning", "Waiting for disk measurements") : undefined },
      { label: t("Ledigt til nye diske", "Available for new disks"),
        value: capacity(current && !unavailable ? freeBytes : undefined), icon: "storage" },
      { label: t("Tildeling af lagerkapacitet", "Storage capacity provisioned"),
        value: ratio !== undefined ? percentage(ratio) : "—", icon: "pulse",
        note: ratio !== undefined && ratio > 1 ? t("Overprovisioneret", "Overprovisioned") : undefined },
    ]} />
    {rows.length === 0 ? <p className="empty">{t("Ingen registrerede VM-diske på lageret.", "No registered VM disks on this datastore.")}</p> :
      <div className="table-wrap update-table">
        <table className="resource-table vm-disk-table" role="table" aria-labelledby={id + "-title"}>
          <thead role="rowgroup"><tr role="row">
            {Object.values(labels).map(label => <th key={label} role="columnheader" scope="col">{label}</th>)}
          </tr></thead>
          <tbody role="rowgroup">{rows.map(({ vm, disk }) => {
            const cells = [
              { label: labels.vm, value: vm.name },
              { label: labels.capacity, value: capacity(disk.virtualBytes) },
              { label: labels.allocated, value: capacity(disk.allocatedBytes) },
              { label: labels.format, value: <>{disk.format}<small>{current && !unavailable ? diskSnapshotText(disk, t) :
                t("Snapshotstatus ukendt", "Snapshot status unknown")}</small></> },
              { label: labels.backing, value: disk.disks.length ? disk.disks.map(device => <code key={device}>{device}</code>) : "—" },
              { label: labels.status, value: current ? disk.status : t("Status afventer", "Status pending") },
            ];
            return <tr key={vm.id + "/" + disk.id} role="row">
              <th scope="row" role="rowheader"><button type="button" className="workspace-link" aria-haspopup="dialog"
                aria-label={t("Åbn ", "Open ") + disk.name + " · " + vm.name}
                onClick={() => onOpenVM(vm.id, disk.id)}>{disk.name}</button></th>
              {cells.map(({ label, value }) => <td role="cell" key={label}>
                <span className="update-cell-label" aria-hidden="true">{label}</span>
                <span className="update-cell-value">{value}</span>
              </td>)}
            </tr>;
          })}</tbody>
        </table>
      </div>}
  </section>;
}

function totalDiskBytes(rows: DatastoreVMDisk[], key: "virtualBytes" | "allocatedBytes"): number | undefined {
  let total = 0;
  for (const { disk } of rows) {
    const bytes = disk[key];
    if (bytes == null || !Number.isFinite(bytes) || bytes < 0) return undefined;
    total += bytes;
  }
  return total;
}
