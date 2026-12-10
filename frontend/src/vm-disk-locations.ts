import type { DiskSnapshotDependencies, Host, Resource } from "./api";
import type { Translate } from "./i18n";

export type VMStoreKey = "host" | `mounted:${string}` | `zfs:${string}`;

export type VMDiskLocation = {
  id: string;
  name: string;
  virtualBytes?: number;
  allocatedBytes?: number;
  format: string;
  snapshotDependencies?: DiskSnapshotDependencies;
  storage: string;
  storeKey: VMStoreKey;
  device?: string;
  disks: string[];
  status: string;
};

export function vmDiskLocations(vm: Resource, host: Host | undefined, t: Translate): VMDiskLocation[] {
  const pool = host?.capabilities.zfs?.pools?.find(item => item.guid === vm.systemDiskZfsPoolGuid);
  const datastore = host?.capabilities.vmDataStores?.find(item => item.id === vm.systemDiskStorageId);
  const systemDisks = pool?.backingDisks ?? vm.systemDiskBacking?.disks ?? [];
  return [{
    id: vm.externalId,
    name: t("Systemdisk", "System disk"),
    virtualBytes: vm.totalDisk,
    allocatedBytes: vm.diskAllocatedBytes,
    format: vm.systemDiskZfsPoolGuid ? "RAW · OpenZFS" : "QCOW2",
    snapshotDependencies: vm.stale || vm.systemDiskUnavailable ? undefined : vm.systemDiskSnapshots,
    storeKey: vm.systemDiskZfsPoolGuid ? `zfs:${vm.systemDiskZfsPoolGuid}` :
      vm.systemDiskStorageId ? `mounted:${vm.systemDiskStorageId}` : "host",
    storage: vm.systemDiskZfsPoolGuid ? pool?.name ?? t("OpenZFS-pulje", "OpenZFS pool") : vm.systemDiskStorageId ?
      datastore?.name ?? t("Særskilt lokalt lager", "Separate local datastore") : t("Lokalt værtslager", "Local host storage"),
    device: vm.systemDiskBacking?.device,
    disks: systemDisks,
    status: vm.stale ? t("Status afventer", "Status pending") :
      vm.systemDiskUnavailable ? t("Lager utilgængeligt", "Datastore unavailable") :
      vm.storageFault === "no-space" ? t("Disk fuld", "Disk full") :
      vm.storageFault ? t("Diskfejl", "Disk error") :
      vm.status === "running" || vm.paused ? t("Tilsluttet", "Attached") :
      vm.status === "stopped" ? t("Tilsluttes ved opstart", "Attaches at boot") : t("Ukendt", "Unknown"),
  }, ...(vm.dataDisks ?? []).map<VMDiskLocation>(disk => ({
    id: disk.id,
    name: t("Datadisk", "Data disk") + " " + disk.slot,
    virtualBytes: disk.sizeGiB * 2 ** 30,
    allocatedBytes: disk.allocatedBytes,
    format: "QCOW2",
    snapshotDependencies: vm.stale ? undefined : disk.snapshotDependencies,
    storeKey: disk.storageId ? `mounted:${disk.storageId}` : "host",
    storage: disk.storageId ? host?.capabilities.vmDataStores?.find(store => store.id === disk.storageId)?.name ??
      t("Monteret lager", "Mounted storage") : t("Lokalt værtslager", "Local host storage"),
    device: disk.backing?.device,
    disks: disk.backing?.disks ?? [],
    status: vm.stale ? t("Status afventer", "Status pending") :
      disk.disconnected ? t("Frakoblet", "Disconnected") :
      disk.attached ? t("Tilsluttet", "Attached") :
      vm.status === "stopped" || vm.status === "failed" ?
        t("Tilsluttes ved opstart", "Attaches at boot") : t("Afventer værtens bekræftelse", "Waiting for host confirmation"),
  }))];
}

export function diskSnapshotText(disk: VMDiskLocation, t: Translate): string {
  const dependencies = disk.snapshotDependencies;
  if (!dependencies) return t("Snapshotstatus ukendt", "Snapshot status unknown");
  const number = new Intl.NumberFormat(t("da-DK", "en-GB"));
  const count = dependencies.snapshots;
  const snapshots = [
    !count ? t("Ingen disksnapshots", "No disk snapshots") :
      number.format(count) + " " + (disk.format === "QCOW2" ?
        count === 1 ? t("internt snapshot", "internal snapshot") : t("interne snapshots", "internal snapshots") :
        count === 1 ? "ZFS-snapshot" : "ZFS-snapshots"),
  ];
  if (dependencies.withClones) snapshots.push(number.format(dependencies.withClones) + " " + t("med afhængige kloner", "with dependent clones"));
  if (dependencies.withHolds) snapshots.push(number.format(dependencies.withHolds) + " " + t("med slettebeskyttelse", "with holds"));
  if (dependencies.bookmarks) snapshots.push(number.format(dependencies.bookmarks) + " " +
    (dependencies.bookmarks === 1 ? t("bogmærke", "bookmark") : t("bogmærker", "bookmarks")));
  return snapshots.join(" · ");
}
