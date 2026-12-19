import type { ReactNode } from "react";
import type { Host, Resource } from "./api";
import type { Translate } from "./i18n";
import { bootDeviceName, bootDevices } from "./vm-boot-order";
import { useVMGuestAgent } from "./vm-guest-agent";
import { nicModelLabel } from "./vm-nic-model";

function SettingsGroup({ title, facts, children }: { title: string; facts: [string, ReactNode][]; children?: ReactNode }) {
  return <section className="vm-settings-section">
    <h4>{title}</h4>
    <dl>{facts.map(([label, value]) => <div key={label}>
      <dt>{label}</dt><dd>{value}</dd>
    </div>)}</dl>
    {children}
  </section>;
}

export function VMSettingsDetails({ vm, host, hostVMs, memory, memoryAction, cpuAction, network, t }: {
  vm: Resource;
  host?: Host;
  hostVMs: Resource[];
  memory: string;
  memoryAction?: ReactNode;
  cpuAction?: ReactNode;
  network: string;
  t: Translate;
}) {
  const { status, report } = useVMGuestAgent(vm, host, t);
  const iso = vm.externalISO?.path ?? vm.iso;
  const isoStorageId = vm.isoStorageId ?? vm.externalISO?.store.match(/^local-iso-(.+)$/)?.[1];
  const isoDatastore = host?.capabilities.localIsoStores?.find(store => store.id === isoStorageId);
  const isoStorageLabel = isoDatastore?.name ?? (isoStorageId && t("Lager utilgængeligt", "Datastore unavailable"));
  const currentOrder = bootDevices(vm.bootOrder || (iso ? "cdrom,disk,network" : "disk,cdrom,network"));
  const unknown = t("Ukendt", "Unknown");
  const pci=vm.stale ? undefined : vm.pciReservation;
  const pciLabel=pci?.kind==="none" ? t("Ingen reservation","No reservation") :
    !pci || pci.kind==="unknown" || !pci.device || pci.group==null ?
      t("Ikke bekræftet · kontrollér værtens status og reservation","Unconfirmed · check host status and reservation") :
      <>{({gpu:"GPU",vgpu:"vGPU",vf:"SR-IOV VF"})[pci.kind]} · <span className="mono">{pci.device}</span> · IOMMU {pci.group}
        <small>{t("Reserveret på værten. Kontrollér driveren i gæsten før brug. Frigiv enheden før flytning.","Reserved on the host. Check the guest driver before use. Release the device before migration.")}</small></>;
  const balloon = vm.memoryBalloon;
  const memoryTarget = balloon?.targetMiB ?? (vm.totalMemory ?? 0) / 2 ** 20;
  const memoryActual = vm.stale ? undefined : vm.memoryActualBytes;
  const ram = (mib: number) => mib.toLocaleString(t("da-DK", "en-GB"), { maximumFractionDigits: 1 }) + " MiB";
  const cpuModel = vm.nestedVirtualization ? t("Værtens CPU", "Host CPU") :
    vm.modernCPU === true ? t("Windows-kompatibel (SSE4.2 og POPCNT)", "Windows-compatible (SSE4.2 and POPCNT)") :
    vm.modernCPU === false ? t("Standard", "Default") : unknown;
  return <div className="vm-settings-sections">
    <section className="vm-settings-section">
      <header><h4>{t("Opstartsorden", "Boot order")}</h4>
        <small>{vm.bootOrder ? t("Brugerdefineret", "Custom") : t("Automatisk", "Automatic")}</small>
      </header>
      <ol className="vm-boot-devices">{currentOrder.map(device => <li key={device}>
        <span>{bootDeviceName(device, t)}</span>
        {device === "cdrom" && <small>{iso ?? t("Intet medie", "No media")}{iso && isoStorageLabel && " · " + isoStorageLabel}</small>}
        {device === "network" && <small>{vm.bootOrder ? network : t("Deaktiveret i automatisk rækkefølge", "Disabled in automatic order")}</small>}
      </li>)}</ol>
    </section>
    {(host?.capabilities.vmStartPolicy || vm.startPolicy) && <section className="vm-settings-section">
      <h4>{t("Opstart og nedlukning", "Startup and shutdown")}</h4>
      <dl>
        <div><dt>{t("Automatisk værtsopstart", "Automatic start at host boot")}</dt>
          <dd>{vm.startPolicy?.autostart ? t("Aktiveret", "Enabled") : t("Deaktiveret", "Disabled")}</dd></div>
        <div><dt>{t("Startforsinkelse", "Start delay")}</dt><dd>{vm.startPolicy?.delaySeconds ?? 0} s</dd></div>
        {host?.capabilities.vmStartDependencies && <div><dt>{t("Start efter", "Start after")}</dt><dd>
          {vm.startPolicy?.dependencies?.length ? vm.startPolicy.dependencies.map(id =>
            hostVMs.find(candidate => candidate.externalId === id && !candidate.stale)?.name ??
              `${t("Utilgængelig VM", "Unavailable VM")} · ${id}`).join(", ") : t("Ingen afhængigheder", "No dependencies")}
        </dd></div>}
      </dl>
    </section>}
    <SettingsGroup title={t("Virtualisering og firmware", "Virtualization and firmware")} facts={[
      [t("Virtualiseringsmotor", "Virtualization engine"), host?.capabilities.kvmDevice ? "QEMU / KVM" : host?.capabilities.qemu?.available ? "QEMU" : unknown],
      [t("CPU-model", "CPU model"), cpuModel],
      [t("Systemdiskens controller", "System disk controller"), vm.systemDiskBus === "sata" ? "SATA" :
        vm.systemDiskBus === "virtio" ? "VirtIO" : unknown],
      [t("Opstartsfirmware", "Boot firmware"), vm.guestFirmware?.mode === "uefi" ? "UEFI" : "BIOS"],
      ["Secure Boot", vm.guestFirmware?.secureBoot ? t("Aktiveret", "Enabled") : t("Deaktiveret", "Disabled")],
      [t("Virtualisering inde i VM’en", "Virtualization inside this VM"),
        vm.nestedVirtualization ? t("Aktiveret", "Enabled") : t("Deaktiveret", "Disabled")],
      [t("Virtuel TPM", "Virtual TPM"), vm.guestFirmware?.tpm2 ? "2.0" : t("Ingen", "None")],
      [t("Skærmkort", "Display adapter"), "VGA"],
      [t("Netkorttype", "NIC model"), vm.networkVlan ? nicModelLabel(vm.nicModel) : t("Ingen", "None")],
    ]} />
    <SettingsGroup title={t("VM-grænser", "VM limits")} facts={[
      [t("Konfigurerede vCPU’er", "Configured vCPUs"), vm.cpuCapacity ?? unknown],
      ...(vm.cpuHotplugCapacity ? [
        [t("Reserverede vCPU-pladser", "Reserved vCPU slots"), vm.cpuHotplugCapacity],
        [t("Aktuelle vCPU’er", "Current vCPUs"), !vm.stale && vm.actualVcpus ? vm.actualVcpus : unknown],
      ] as [string, ReactNode][] : []),
      [t("Sokler × kerner × tråde", "Sockets × cores × threads"), vm.cpuTopology ?
        `${vm.cpuTopology.sockets} × ${vm.cpuTopology.cores} × ${vm.cpuTopology.threads}` : t("Automatisk", "Automatic")],
      ...((host?.capabilities.vmCpuPolicy || vm.cpuPolicy) ? [
        [t("CPU-vægt", "CPU weight"), vm.cpuPolicy?.weight ?? t("Værtens standard", "Host default")],
        [t("CPU-loft", "CPU cap"), vm.cpuPolicy ? vm.cpuPolicy.quotaPercent > 0 ?
          String(vm.cpuPolicy.quotaPercent) + "%" : t("Ubegrænset", "Unlimited") : t("Værtens standard", "Host default")],
      ] as [string, ReactNode][] : []),
      balloon ? [t("RAM-interval", "RAM range"), ram(balloon.minimumMiB) + " – " + ram((vm.totalMemory ?? 0) / 2 ** 20)] :
        [t("Konfigureret RAM", "Configured RAM"), memory],
      ...(vm.memoryHotplug ? [
        [t("Loft for RAM-udvidelse", "RAM expansion limit"), ram(vm.memoryHotplug.capacityMiB)],
        [t("RAM bekræftet af værten", "Host-confirmed RAM"),
          !vm.stale && vm.installedMemoryMiB ? ram(vm.installedMemoryMiB) : unknown],
      ] as [string, ReactNode][] : []),
      ...(balloon ? [
        [t("Gemt RAM-mål", "Saved RAM target"), ram(memoryTarget)],
        [t("Aktuel RAM-tildeling", "Current RAM allocation"), memoryActual ? ram(memoryActual / 2 ** 20) : unknown],
      ] as [string, ReactNode][] : []),
    ]}>{cpuAction}{memoryAction}</SettingsGroup>
    {host?.capabilities.vmProtection && <SettingsGroup title={t("Driftsbeskyttelse", "Operation protection")} facts={[
      [t("Sletning", "Deletion"), vm.protection?.delete ? t("Blokeret", "Blocked") : t("Tilladt", "Allowed")],
      [t("Nedlukning og hård genstart", "Shutdown and reset"), vm.protection?.shutdown ? t("Blokeret", "Blocked") : t("Tilladt", "Allowed")],
    ]} />}
    <SettingsGroup title={t("Gæste-OS", "Guest OS")} facts={[
      [t("Gæsteagent", "Guest agent"), status],
      [t("Agentversion", "Agent version"), report?.agentVersion || unknown],
      [t("Operativsystem", "Operating system"), report?.osName || unknown],
      [t("Kernel", "Kernel"), report?.kernelRelease || unknown],
    ]} />
    <SettingsGroup title={t("Tilsluttede enheder", "Attached devices")} facts={[
      [t("USB-enheder fra værten", "Host USB devices"), t("Ikke rapporteret af værten", "Not reported by the host")],
      [t("PCI- og GPU-reservation", "PCI and GPU reservation"), pciLabel],
    ]} />
    <SettingsGroup title={t("VM og placering", "VM and placement")} facts={[
      [t("Navn", "Name"), vm.name],
      [t("Oprettet af", "Created by"), vm.createdBy || unknown],
      [t("Vært", "Host"), host?.name || unknown],
      ["UUID", <span className="mono">{vm.externalId}</span>],
      [t("Lagerpolitik", "Storage policy"), vm.storagePolicy?.name || t("Ingen tilknytning", "No assignment")],
    ]} />
  </div>;
}
