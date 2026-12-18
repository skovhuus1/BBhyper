import { StudioBoard } from "./studio-board";
import { StudioExplorer } from "./studio-explorer";
import { StaticAddress, type StaticSettings } from "./addresses";
import { GuestInternetChoice } from "./guest-internet-choice";
import { PageSummary } from "./page-summary";
import { Fragment, lazy, Suspense, useEffect, useId, useRef, useState, type FormEvent, type Ref } from "react";
import { api, RequestError, type CatalogImage, type CatalogSnapshot, type DiskImportSource, type ExternalISO, type GuestFirmware, type Host, type ISOJob, type Job, type JobDetail, type PeerISOSource, type PortGroupJob, type Resource, type VMImportRequest, type VMRequest, type VMStoragePolicy } from "./api";
import { errorText, jobErrorText, quorumMembershipLabel, type Language, type Translate } from "./i18n";
import { powerActionName } from "./vm-power";
import { DiskLimitValues } from "./vm-disk-limits";
import { containerActionName } from "./containers";
import { ISOBrowser } from "./iso-library";
import { DiskUpload } from "./disk-upload";
import { ISOUpload } from "./iso-upload";
import { ISOURLAuthFields, readISOURLAuth } from "./iso-url-auth";
import { ISOStoreField } from "./iso-store-field";
import { catalogHostError, catalogImageName } from "./catalog";
import { outstanding, TaskDuration, TaskProgress } from "./task-progress";
import { shutdownMilestones } from "./task-timing";
import { ScrubProperties } from "./zfs-scrub";
import { poolLayoutLabel } from "./zfs-pool-create";
import { nicModelLabel } from "./vm-nic-model";
import { NestedVirtualizationControl } from "./vm-nested-virtualization";
import { ReplicaExerciseReport } from "./replica-exercise-report";

const QuorumProvision = lazy(() => import("./quorum-provision"));
import { policyAllowsPool } from "./storage-policies";

function isWindowsISO(path: string) {
  const name = path.slice(path.lastIndexOf("/") + 1);
  return /\.iso$/i.test(name) && (
    /^(?:windows[ _-]?server(?=[ ._\d-])|(?:windows[ _-]?|win)1[01](?=[ ._-]))/i.test(name) ||
    /(?:^|_)server_eval_x64fre_/i.test(name)
  );
}

export function CreateVM({ importMode=false, canManageIP=false, dockerMode=false, hosts, isoSources, exportSource, restoredDisk, csrf, t, onClose, onCreated, canImport }: {
  importMode?: boolean;
  dockerMode?: boolean;
  canManageIP?: boolean;
  hosts: Host[];
  isoSources: Host[];
  exportSource?: { hostID: string; exportID: string };
  restoredDisk?: { hostID: string; diskName: string };
  csrf?: string;
  t: Translate;
  onClose: () => void;
  onCreated: (id: string) => void;
  canImport: boolean;
}) {
  const memoryLabelID = useId();
  const networkLabelID = useId();
  const systemDiskBusLabelID = useId();
  const [hostID, setHostID] = useState(exportSource?.hostID ?? restoredDisk?.hostID ?? hosts[0]?.id ?? "");
  const [vmName, setVMName] = useState("");
  const [step, setStep] = useState(0);
  const [staticSettings,setStaticSettings]=useState<StaticSettings>();
  const wizardTitle = useRef<HTMLHeadingElement>(null);
  const guided = !exportSource && !restoredDisk;
  const steps = [t("Navn og vært", "Name and host"), importMode?t("Diskkilde","Disk source"):t("Installationsmedie", "Installation media"),
    t("Beregning", "Compute"), t("Lager", "Storage"), t("Netværk", "Networking"), t("Gennemgang", "Review")];
  const finalStep = steps.length - 1;
  const [iso, setISO] = useState("");
  const [externalISO, setExternalISO] = useState<ExternalISO>();
  const [peerISO, setPeerISO] = useState<PeerISOSource>();
  const [browse, setBrowse] = useState(false);
  const [upload, setUpload] = useState(false);
  const [showDownloadOptions, setShowDownloadOptions] = useState(false);
  const [uploaded, setUploaded] = useState<string[]>([]);
  const [networkSelection, setNetworkSelection] = useState<{ vlan: number; generation?: string }>();
  const [images, setImages] = useState<CatalogImage[]>([]);
  const [keepISO, setKeepISO] = useState(false);
  const [uploadedStorageId, setUploadedStorageId] = useState<string>();
  const [start, setStart] = useState<boolean>();
  const [autoinstall, setAutoinstall] = useState(false);
  const [guestFirmware, setGuestFirmware] = useState<GuestFirmware>({});
  const [importing, setImporting] = useState(Boolean(importMode || dockerMode || exportSource || restoredDisk));
  const [zfsPoolGuid, setZFSPoolGuid] = useState("");
  const [systemDiskStorageId, setSystemDiskStorageId] = useState("");
  const [storagePolicies, setStoragePolicies] = useState<VMStoragePolicy[]>([]);
  const [storagePolicyId, setStoragePolicyId] = useState("");
  const [storagePoliciesError, setStoragePoliciesError] = useState<unknown>(null);
  const [storagePolicyRefresh, setStoragePolicyRefresh] = useState(0);
  const [diskName, setDiskName] = useState(restoredDisk?.diskName ?? "");
  const [diskSource, setDiskSource] = useState<DiskImportSource>();
  const [importNetworkSelections, setImportNetworkSelections] = useState<Record<number, string>>({});
  const [configureCloud, setConfigureCloud] = useState(dockerMode);
  const [diskBus, setDiskBus] = useState<VMImportRequest["diskBus"]>("sata");
  const [systemDiskBus, setSystemDiskBus] = useState<VMRequest["diskBus"]>();
  const [modernCPU, setModernCPU] = useState<boolean>();
  const [checkingDisk, setCheckingDisk] = useState(false);
  const [resources, setResources] = useState({vcpus: "2", memoryMiB: "2048", diskGiB: "20"});
  const overrides = useRef(new Set<keyof typeof resources>());
  const nameEdited = useRef(false);
  const firmwareEdited = useRef(false);
  const diskBusEdited = useRef(false);
  const [error, setError] = useState<unknown>(null);
  const busy = useRef(false);
  const [saving, setSaving] = useState(false);
  const pending = useRef<{ id: string; path: string; request: VMRequest | VMImportRequest } | null>(null);
  const host = hosts.find(item => item.id === hostID);
  const supportedPolicies = host?.capabilities.zfs?.vmPolicies;
  const selectedStoragePolicy = storagePolicies.find(policy => policy.id === storagePolicyId);
  const writableZFS = (host?.capabilities.zfs?.pools ?? []).filter(pool =>
    pool.health === "ONLINE" && pool.guid && pool.vmVolumeAvailableBytes !== undefined &&
    (!selectedStoragePolicy || supportedPolicies && policyAllowsPool(selectedStoragePolicy, pool)));
  const selectedZFSPool = writableZFS.find(pool => pool.guid === zfsPoolGuid);
  const mountedSystemStores = host?.capabilities.vmMountedSystemDisk ? host.capabilities.vmDataStores ?? [] : [];
  const selectedSystemStore = mountedSystemStores.find(store => store.id === systemDiskStorageId);
  const exportHost = hosts.find(item => item.id === exportSource?.hostID);
  const destinations = exportSource ? hosts.filter(item => item.id === exportSource.hostID ?
    item.capabilities.vmExportImport : item.capabilities.vmImportTransfer) : hosts;
  function placeOn(id:string){
    if(saving||checkingDisk||pending.current!==null||upload||id===hostID||!destinations.some(h=>h.id===id))return;
    setHostID(id);
    setBrowse(false);
    setUploaded([]);
    chooseISO("");
    setNetworkSelection(undefined);
    setGuestFirmware({});
    firmwareEdited.current = false;
    diskBusEdited.current = false;
    setImporting(Boolean(importMode || dockerMode || exportSource));
    setZFSPoolGuid("");
    setSystemDiskStorageId("");
    setDiskName("");
    setDiskSource(undefined);
    setDiskBus("sata");
    setSystemDiskBus(undefined);
    setModernCPU(undefined);
  }
  const diskImportAvailable = exportSource ?
    exportHost?.capabilities.vmExportImport && destinations.some(item => item.id === hostID) : host?.capabilities.vmDiskImport;
  const canCheckDisk = Boolean(diskImportAvailable && (exportSource || diskName.trim()) && csrf);
  const localMedia = Array.from(new Set([...(host?.capabilities.isoMedia ?? []), ...uploaded]));
  const portGroups = host?.capabilities.portGroups ?? [];
  const defaultLAN = portGroups.find(group => group.vlan === host?.capabilities.defaultLANVlan && !group.internetSharing);
  const selectedNetwork = networkSelection ?? (host?.status === "reachable" ?
    dockerMode ? defaultLAN ?? portGroups.find(group=>group.internetSharing) : !importing ? defaultLAN : undefined : undefined);
  const networkVlan = selectedNetwork?.vlan ?? 0;
  const networkGeneration = selectedNetwork?.generation;
  const networkChoice = portGroups.find(group => group.vlan === networkVlan && group.generation === networkGeneration);
  const networkLabel = (group: NonNullable<Host["capabilities"]["portGroups"]>[number]) => group === defaultLAN ?
    (host?.capabilities.defaultLANUntagged ? t("Utagget LAN (routerens DHCP)", "Untagged LAN (router DHCP)") : t("LAN (routerens DHCP)", "LAN (router DHCP)")) + " · " + group.name : portGroupLabel(group, t);
  const staleNetwork = networkVlan !== 0 && !networkChoice;
  const networkHelp = !host ? t("Vælg først en vært.", "Choose a host first.") :
    staleNetwork ? t("Netværket er ændret. Vælg igen.", "The network has changed. Choose again.") :
      !portGroups.length ? t("Værten har ingen portgrupper. Du kan tilslutte et netværk senere under VM → Netværk.",
        "This host has no port groups. You can connect a network later under VM → Network.") :
        defaultLAN && networkChoice === defaultLAN ?
          (host.capabilities.defaultLANLinkUp ?
            t("Gæsten får sin IP-adresse fra LAN-routeren, når DHCP er slået til i gæsten.", "The guest receives an IP address from the LAN router when DHCP is enabled in the guest.") :
            t("LAN-uplinket er nede. Gæsten kan få en IP-adresse fra routeren, når forbindelsen er tilbage.",
              "The LAN uplink is down. The guest can receive an IP address from the router when the link is restored.")) :
          host.capabilities.guestLANUplink && !defaultLAN ?
            t("Intet standard-LAN konfigureret. Konfigurér en LAN-uplink under Gæstenetværk → Fysiske uplinks for at bruge routerens DHCP.",
              "No default LAN configured. Configure a LAN uplink under Guest networks → Physical uplinks to use the router’s DHCP.") : undefined;
  const importAdapters = diskSource?.suggested?.additionalNetworkAdapters ?? [];
  const importAdaptersUnsupported = importing && Boolean(importAdapters.length || diskSource?.suggested?.primaryNicModel) &&
    !host?.capabilities.vmMultipleNetworkAdapters;
  const networkValue = (group: NonNullable<Host["capabilities"]["portGroups"]>[number]) => group.vlan + "/" + group.generation;
  const groupForImport = (value: string | undefined) => portGroups.find(group => group.generation && networkValue(group) === value);
  const staleImportNetwork = importing && importAdapters.some(({ slot }) => {
    const value = importNetworkSelections[slot];
    return value && !groupForImport(value);
  });
  const catalogAvailable = Boolean(host?.capabilities.catalogVM);
  const urlAvailable = Boolean(host?.capabilities.isoUrl && canImport);
  const useURL = iso === "url:";
  const selectedImage = images.find(image => iso === "catalog:" + image.id);
  const windowsMedia = selectedImage?.family === "windows" ||
    isWindowsISO(externalISO?.path ?? peerISO?.file.path ?? iso);
  const sataSupported = Boolean(host?.capabilities.vmCreateSATA);
  const newDiskBus = systemDiskBus ?? (windowsMedia && sataSupported ? "sata" : "virtio");
  const modernCPUSupported = Boolean(importing ? host?.capabilities.vmImportModernCPU : host?.capabilities.vmModernCPU);
  const importModernCPU = importing && Boolean(diskSource?.suggested?.modernCPU);
  const useModernCPU = modernCPU ?? (importModernCPU || (!importing && windowsMedia && modernCPUSupported));
  const availableFirmware = host?.capabilities.guestFirmware;
  const uefi = guestFirmware.mode === "uefi";
  const customFirmware = uefi || guestFirmware.tpm2;
  const ubuntuInstaller = Boolean(host?.capabilities.ubuntuAutoinstall && selectedImage?.family === "ubuntu" &&
    selectedImage.series === "24.04" && selectedImage.product === "Ubuntu Server");
  const ubuntuSupported = ubuntuInstaller && !customFirmware;
  const automatic = ubuntuSupported && autoinstall;
  const canStart = Boolean(host?.capabilities.vmPower || host?.capabilities.kvmDevice);
  const willDownload = Boolean(selectedImage || peerISO || useURL);
  const startVM = canStart && (start ?? willDownload);

  useEffect(() => {
    if (!supportedPolicies || exportSource) return;
    const request = new AbortController();
    void api<VMStoragePolicy[]>("/storage-policies", "GET", undefined, undefined, { signal: request.signal })
      .then(policies => {
        if (request.signal.aborted) return;
        setStoragePolicies(policies);
        setStoragePoliciesError(null);
      }, error => { if (!request.signal.aborted) setStoragePoliciesError(error); });
    return () => request.abort();
  }, [supportedPolicies, exportSource, storagePolicyRefresh]);

  useEffect(() => {
    if (!catalogAvailable) return;
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const catalog = await api<CatalogSnapshot>("/media/catalog");
        if (active) setImages(catalog.images.filter(image => image.architecture === "amd64"));
      } catch {
        // Existing local media remain selectable while the catalog API reconnects.
      } finally {
        if (active) timer = setTimeout(read, 15_000);
      }
    }
    void read();
    return () => { active = false; clearTimeout(timer); };
  }, [catalogAvailable]);

  function chooseISO(value: string, mediaName = value) {
    setShowDownloadOptions(false);
    setExternalISO(undefined);
    setPeerISO(undefined);
    setUploadedStorageId(undefined);
    setISO(value);
    setKeepISO(false);
    setAutoinstall(false);
    const recommended = images.find(item => value === "catalog:" + item.id)?.resources ??
      (isWindowsISO(mediaName) ? { vcpus: 2, memoryMiB: 4096, diskGiB: 64 } : undefined);
    if (!recommended) return;
    setResources(previous => ({
      vcpus: overrides.current.has("vcpus") ? previous.vcpus : String(recommended.vcpus),
      memoryMiB: overrides.current.has("memoryMiB") ? previous.memoryMiB : String(recommended.memoryMiB),
      diskGiB: overrides.current.has("diskGiB") ? previous.diskGiB : String(recommended.diskGiB),
    }));
  }

  function chooseAutoinstall(enabled: boolean) {
    setAutoinstall(enabled);
    if (enabled) {
      setResources(previous => ({
        ...previous,
        memoryMiB: String(Math.max(Number(previous.memoryMiB) || 0, 3072)),
        diskGiB: String(Math.max(Number(previous.diskGiB) || 0, 12)),
      }));
    }
  }

  function editResource(key: keyof typeof resources, value: string) {
    overrides.current.add(key);
    setResources(previous => ({ ...previous, [key]: value }));
  }

  const catalogOptions = images.map(image => {
    const incompatible = Boolean(catalogHostError(image, host));
    return <option key={image.id} value={"catalog:" + image.id} disabled={incompatible}>
      {catalogImageName(image, t)}{incompatible && t(" · kræver værtsopdatering", " · requires host update")}
    </option>;
  });

  async function checkDisk(transferred?:string) {
    if ((!canCheckDisk && !transferred) || busy.current) return;
    const name = transferred ?? diskName.trim();
    if (!exportSource && ((/\.(ovf|ova)$/i.test(name) && !host?.capabilities.vmPackageImport) ||
      (/\.xva(?:\.(?:gz|zst))?$/i.test(name) && !host?.capabilities.vmXvaImport))) {
      setError(new RequestError(409, "vm_import_unavailable"));
      return;
    }
    busy.current = true;
    setCheckingDisk(true);
    setConfigureCloud(dockerMode);
    setDiskSource(undefined);
    setError(null);
    try {
      const request = exportSource ? {exportId: exportSource.exportID} : {name};
      const source = await api<DiskImportSource>("/hosts/" + hostID + "/disk-imports/preview", "POST", request, csrf);
      const suggested = source.suggested;
      if (!diskBusEdited.current) setDiskBus(suggested?.diskBus ?? "sata");
      if (suggested) {
        if (suggested.name && !nameEdited.current) setVMName(suggested.name);
        setResources(previous => ({
          ...previous,
          vcpus: suggested.vcpus && !overrides.current.has("vcpus") ? String(suggested.vcpus) : previous.vcpus,
          memoryMiB: suggested.memoryMiB && !overrides.current.has("memoryMiB") ? String(suggested.memoryMiB) : previous.memoryMiB,
        }));
        if (suggested.guestFirmware && !firmwareEdited.current) setGuestFirmware(suggested.guestFirmware);
      }
      if (diskSource?.revision !== source.revision) setImportNetworkSelections({});
      setDiskSource(source);
    } catch (failure) {
      setError(failure);
    } finally {
      busy.current = false;
      setCheckingDisk(false);
    }
  }

  function showStep(next: number) {
    setStep(next);
    requestAnimationFrame(() => wizardTitle.current?.focus());
  }

  function showInvalidInput(field: HTMLInputElement) {
    const section = field.closest<HTMLElement>("[data-wizard-step]");
    if (guided && section) setStep(Number(section.dataset.wizardStep));
    const details = field.closest<HTMLDetailsElement>("details");
    if (details) details.open = true;
    requestAnimationFrame(() => field.reportValidity());
  }

  function advance(form: HTMLFormElement) {
    const active = form.querySelector('[data-wizard-step="' + step + '"]');
    const invalid = active?.querySelector<HTMLInputElement>(":is(input, select, textarea):invalid");
    if (invalid) showInvalidInput(invalid);
    else if (step === 3 && importing && !diskSource) {
      setError(new RequestError(409, "vm_import_changed"));
    } else if (step===4 && staticSettings?.loading) return;
    else if (step===4 && dockerMode && !networkVlan) {
      setError(new RequestError(400,"docker_setup"));
    } else if (step === 4 && staleImportNetwork) return;
    else showStep(step + 1);
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!pending.current && guided && step !== finalStep) {
      if (!browse && !upload && !checkingDisk) advance(event.currentTarget);
      return;
    }
    const invalid = event.currentTarget.querySelector<HTMLInputElement>(":is(input, select, textarea):invalid");
    if (!pending.current && invalid) {
      showInvalidInput(invalid);
      return;
    }
    if ((!host && !pending.current) || browse || upload || busy.current || staticSettings?.loading) return;
    if (!pending.current && importing && (!diskImportAvailable || !diskSource || importAdaptersUnsupported)) {
      setError(new RequestError(409, diskImportAvailable && !importAdaptersUnsupported ? "vm_import_changed" : "vm_import_unavailable"));
      return;
    }
    if (!pending.current && systemDiskStorageId && (!selectedSystemStore || importing && !host?.capabilities.vmMountedDiskImport)) {
      setError(new RequestError(409, importing ? "vm_import_datastore_unavailable" : "vm_system_datastore_unavailable"));
      return;
    }
    if (!pending.current && !importing && storagePolicyId) {
      if (!selectedStoragePolicy) {
        setError(new RequestError(404, "vm_storage_policy_missing"));
        return;
      }
      if (!supportedPolicies) {
        setError(new RequestError(409, "vm_zfs_pool_unavailable"));
        return;
      }
      const candidates = zfsPoolGuid ? writableZFS.filter(pool => pool.guid === zfsPoolGuid) : writableZFS;
      if (!candidates.length) {
        setError(new RequestError(409, "vm_storage_policy_mismatch"));
        return;
      }
      const allocationGiB = Number(resources.diskGiB) + selectedStoragePolicy.requirements.minimumFreeGiB;
      if (!candidates.some(pool => (pool.vmVolumeAvailableBytes ?? 0) >= allocationGiB * 2 ** 30)) {
        setError(new RequestError(409, "vm_disk_capacity"));
        return;
      }
    } else if (!pending.current && !importing && zfsPoolGuid) {
      if (!selectedZFSPool) {
        setError(new RequestError(409, "vm_zfs_pool_unavailable"));
        return;
      }
      if (Number(resources.diskGiB) * 2 ** 30 > (selectedZFSPool.vmVolumeAvailableBytes ?? 0)) {
        setError(new RequestError(409, "vm_disk_capacity"));
        return;
      }
    }
    if (!pending.current && iso.startsWith("catalog:") && (!catalogAvailable || !selectedImage)) {
      setError(new RequestError(404,"catalog_image_missing"));
      return;
    }
    const verificationError = selectedImage && catalogHostError(selectedImage, host);
    if (!pending.current && verificationError) {
      setError(new RequestError(409, verificationError));
      return;
    }
    if (!pending.current && (staleNetwork || staleImportNetwork)) {
      setError(new RequestError(409, "port_group_plan_changed"));
      return;
    }
    if (!pending.current && useURL && !urlAvailable) {
      setError(new RequestError(409, "iso_url_unavailable"));
      return;
    }
    if (!pending.current && !importing && newDiskBus === "sata" && !sataSupported) {
      setError(new RequestError(409, "vm_sata_unavailable"));
      return;
    }
    if (!pending.current && useModernCPU && !modernCPUSupported) {
      setError(new RequestError(409, "vm_modern_cpu_unavailable"));
      return;
    }
    if (!pending.current && ((uefi && !availableFirmware?.uefi) ||
      (guestFirmware.secureBoot && !availableFirmware?.secureBoot) || (guestFirmware.tpm2 && !availableFirmware?.tpm2))) {
      setError(new RequestError(409, "vm_firmware_unavailable"));
      return;
    }
    const form = new FormData(event.currentTarget);
    if (dockerMode && !pending.current && (!importing || !form.has("cloud-init") || !networkVlan)) {
      showStep(!networkVlan ? 4 : 3);
      setError(new RequestError(400,"docker_setup"));
      return;
    }
    const minimum = Number(form.get("memoryBalloonMinimumMiB"));
    if (!pending.current && minimum > Number(form.get("memory"))) {
      setError(new RequestError(400, "vm_memory_balloon_range"));
      return;
    }
    const profile = automatic && !pending.current ? {
      hostname: String(form.get("hostname") ?? "").trim(),
      username: String(form.get("username") ?? "").trim(),
      password: String(form.get("guest-password") ?? "") || undefined,
      sshKeys: String(form.get("ssh-keys") ?? "").split(/\r?\n/).map(key => key.trim()).filter(Boolean),
      network: ["guest-address", "guest-gateway", "guest-dns"].some(key => String(form.get(key) ?? "").trim()) ? {
        address: String(form.get("guest-address") ?? "").trim(),
        gateway: String(form.get("guest-gateway") ?? "").trim() || undefined,
        dns: String(form.get("guest-dns") ?? "").trim().split(/[,\s]+/).filter(Boolean),
      } : undefined,
      timezone: String(form.get("timezone") ?? "").trim(),
    } : undefined;
    if (profile && ((!profile.password && !profile.sshKeys.length) || (profile.network && (!profile.network.address || !profile.network.dns.length)))) {
      setError(new RequestError(400,"vm_autoinstall_profile"));
      return;
    }
    const hardware = {
      name: String(form.get("name") ?? "").trim(),
      vcpus: Number(form.get("vcpus")),
      memoryMiB: Number(form.get("memory")),
      modernCPU: useModernCPU || undefined,
      guestFirmware: customFirmware ? guestFirmware : undefined,
      networkVlan: networkVlan || undefined,
      networkGeneration,
    };
    const request = pending.current ?? {
      id: crypto.randomUUID(),
      path: "/hosts/" + hostID + (importing ? "/disk-imports" : "/vms"),
      request: importing && diskSource ? {
        ...hardware, source: diskSource, diskBus, systemDiskStorageId: systemDiskStorageId || undefined,
        cloudInit: form.has("cloud-init") ? {
          docker: dockerMode || undefined,
          hostname: String(form.get("cloud-hostname") ?? "").trim(),
          username: String(form.get("cloud-username") ?? "").trim(),
          sshKey: String(form.get("cloud-key") ?? "").trim().split(/\s+/).slice(0, 2).join(" "),
          address: String(form.get("cloud-address") ?? "").trim() || undefined,
          gateway: String(form.get("cloud-gateway") ?? "").trim() || undefined,
          dns: String(form.get("cloud-dns") ?? "").trim().split(/[,\s]+/).join(",") || undefined,
        } : undefined,
        additionalNetworks: importAdapters.length ? importAdapters.map(({ slot }) => {
          const group = groupForImport(importNetworkSelections[slot]);
          return { slot, vlan: group?.vlan ?? 0, generation: group?.generation };
        }) : undefined,
      } : {
        ...hardware,
        guestAgentEnabled: host?.capabilities.vmGuestAgent && form.has("guestAgentEnabled") ? true : undefined,
        nestedVirtualization: form.has("nestedVirtualization") || undefined,
        memoryBalloonMinimumMiB: minimum || undefined,
        diskGiB: Number(form.get("disk")),
        diskBus: newDiskBus === "sata" ? "sata" : undefined,
        zfsPoolGuid: zfsPoolGuid || undefined,
        systemDiskStorageId: systemDiskStorageId || undefined,
        storagePolicyId: storagePolicyId || undefined,
        storagePolicyRevision: selectedStoragePolicy?.revision,
        start: automatic || startVM,
        iso: selectedImage || externalISO || peerISO || useURL ? undefined : iso || undefined,
        isoStorageId: selectedImage || useURL || peerISO ? String(form.get("iso-storage") ?? "") || undefined : uploadedStorageId,
        isoUrl: useURL ? {
          url: String(form.get("iso-url") ?? "").trim(),
          name: String(form.get("iso-url-name") ?? "").trim() || undefined,
          sha256: String(form.get("iso-url-digest") ?? "").trim() || undefined,
          auth: readISOURLAuth(form),
        } : undefined,
        externalISO,
        peerISO,
        catalogImageId: selectedImage?.id,
        keepISO: selectedImage && keepISO ? true : undefined,
        autoinstall: profile,
      },
    };
    pending.current = request;
    busy.current = true;
    setSaving(true);
    setError(null);
    try {
      const job = await api<Job>(request.path, "POST", { id: request.id, ...request.request }, csrf);
      pending.current = null;
      onCreated(job.id);
    } catch (failure) {
      if (failure instanceof RequestError && failure.status < 500) pending.current = null;
      if (failure instanceof RequestError && failure.code === "vm_import_changed") setDiskSource(undefined);
      if (failure instanceof RequestError && ["vm_storage_policy_changed", "vm_storage_policy_missing"].includes(failure.code)) {
        setStoragePolicyRefresh(previous => previous + 1);
      }
      setError(failure);
    } finally {
      busy.current = false;
      setSaving(false);
    }
  }

  return <section className="surface create-vm-view" aria-labelledby="create-vm-heading">
    <header className="section-heading"><h2 id="create-vm-heading">{importMode?t("Importér VM","Import VM"):dockerMode ? t("Opret Docker-vært","Create Docker host") : exportSource ?
      t("Importér OVA som ny VM", "Import OVA as a new VM") : t("Opret virtuel maskine", "Create virtual machine")}</h2>
      {guided && <span className="wizard-count">{t("Trin", "Step")} {step + 1} / {steps.length}</span>}</header>
    {!destinations.length && <p className="empty">{importMode?
      t("Ingen tilgængelig vært understøtter diskimport i dette område. Kontrollér værtsvalg, forbindelse og version.","No reachable host supports disk import in this scope. Check the selected host, connection and version."):
      t("Der er ingen tilgængelig BBHyper-vært til VM-oprettelse i dette område.", "There is no available BBHyper host for VM creation in this scope.")}</p>}
    {exportSource && !exportHost?.capabilities.vmExportImport && <p className="empty">
      {t("Eksportværten er utilgængelig.", "The export host is unavailable.")}</p>}
    {error !== null && <p className="error" role="alert">{errorText(error,t)}</p>}
    <form onSubmit={submit} noValidate className={guided ? "vm-wizard" : undefined}>
      {guided && <ol className="vm-wizard-steps" aria-label={t("Oprettelsestrin", "Creation steps")}>
        {steps.map((label, index) => <li key={label}>
          <button type="button" aria-current={index === step ? "step" : undefined}
            disabled={saving || upload || browse || checkingDisk || pending.current !== null}
            onClick={event => {
              if (index > step && event.currentTarget.form) {
                const earlier = Array.from(event.currentTarget.form.querySelectorAll<HTMLElement>("[data-wizard-step]"))
                  .find(section => Number(section.dataset.wizardStep) < index && section.querySelector("input:invalid, select:invalid, textarea:invalid"));
                const invalid = earlier?.querySelector<HTMLInputElement>("input:invalid, select:invalid, textarea:invalid");
                if (invalid) return showInvalidInput(invalid);
              }
              showStep(index);
            }}>
            <span aria-hidden="true">{index + 1}</span>{label}
          </button>
        </li>)}
      </ol>}
      <div className={guided ? "vm-wizard-layout" : undefined}>
      <fieldset className={guided ? "fields vm-wizard-panel" : "fields vm-fields"} disabled={saving || checkingDisk || pending.current !== null}>
        {guided && <h3 ref={wizardTitle} tabIndex={-1}>{steps[step]}</h3>}
        <div className={guided ? "vm-wizard-fields vm-fields" : "vm-wizard-inline"} hidden={guided && step !== 0} data-wizard-step={0}>
        {destinations.length>1&&<details className="full">
          <summary>{t("Placér VM på en vært","Place VM on a host")}</summary>
          <p>{t("Værtsskift nulstiller valg af medier, lager og netværk i formularen.","Changing host resets media, storage and networking choices in this form.")}</p>
          <StudioBoard label={t("Placering","Placement")} t={t} disabled={upload||saving||checkingDisk||pending.current!==null}
            cards={[{id:"vm",title:vmName||t("Ny VM","New VM"),note:host?.name}]}
            targets={destinations.map(h=>({id:h.id,title:h.name,note:[h.datacenter,h.cluster,h.status].filter(Boolean).join(" · "),disabled:h.status!=="reachable"}))}
            allowed={(_,id)=>id!==hostID} move={(_,id)=>placeOn(id)}/>
        </details>}
        <label>{exportSource ? t("Destinationsvært", "Destination host") : t("Vært", "Host")}
          <select name="host" required value={hostID} disabled={upload} onChange={event=>placeOn(event.target.value)}>
          <option value="" disabled>{t("Vælg en vært", "Choose a host")}</option>
          {destinations.map(item => <option key={item.id} value={item.id}>{[item.datacenter,item.cluster,item.name].filter(Boolean).join(" / ")}</option>)}
        </select></label>
        <label>{t("VM-navn", "VM name")}<input name="name" required pattern=".*\S.*" placeholder={t("Fx webserver-01", "For example webserver-01")} maxLength={160} value={vmName} onChange={event => {
          nameEdited.current = true;
          setVMName(event.target.value);
        }} /></label>
        </div>
        <div className={guided ? "vm-wizard-fields vm-fields" : "vm-wizard-inline"} hidden={guided && step !== 1} data-wizard-step={1}>
        {dockerMode && <p className="field-note full">{t("Vælg en frisk Debian- eller Ubuntu-cloud-disk under Lager. Ved første opstart installeres Docker Engine og QEMU-gæsteagenten.","Select a fresh Debian or Ubuntu cloud disk under Storage. Docker Engine and QEMU guest agent install on first boot.")}</p>}
        {importMode && importing && <>
          {!canImport && <p className="field-note full">{t("Overførsel fra computer eller URL kræver rettigheden media.import.","Transfers from a computer or URL require media.import.")}</p>}
          {canImport && csrf && host && <DiskUpload key={hostID} host={hostID} csrf={csrf} t={t} lock={setUpload} disabled={checkingDisk||saving}
            clear={()=>{setDiskName("");setDiskSource(undefined);setError(null)}}
            onReady={name=>{setDiskName(name);void checkDisk(name)}}/>}
          {diskName && <p className="field-note full" role="status">{diskSource?t("Kontrolleret","Verified"):t("Fil på vært","Host file")} · <code>{diskName}</code></p>}
          <p className="field-note full">{t("Er filen allerede på værten? Gå til Lager og angiv filnavnet i importmappen. Kontrollér CPU, RAM og BIOS eller UEFI mod den oprindelige VM. Vælg SATA, hvis gæsten mangler VirtIO-drivere.","Already on the host? Go to Storage and enter the import folder filename. Match CPU, RAM and BIOS or UEFI to the original VM. Choose SATA if the guest lacks VirtIO drivers.")}</p>
        </>}
        {importing && !importMode && !dockerMode && <p className="field-note full">{t("VM’en starter fra den importerede disk. Vælg disken under Lager.", "The VM boots from the imported disk. Select it under Storage.")}</p>}
        {!importing && <>
        <label>{t("Installationsmedie", "Installation media")}<select name="iso" value={externalISO ? "external:" : peerISO ? "peer:" : uploadedStorageId ? "uploaded:" : iso} disabled={upload}
          onChange={event => { setBrowse(false); chooseISO(event.target.value); }}>
          <option value="">{t("Intet ISO", "No ISO")}</option>
          {(urlAvailable || useURL) && <option value="url:" disabled={!urlAvailable}>{t("Hent fra manuel URL", "Download from custom URL")}</option>}
          {externalISO && <option value="external:">{externalISO.path}</option>}
          {peerISO && <option value="peer:">{peerISO.file.path}</option>}
          {uploadedStorageId && <option value="uploaded:">{iso} · {host?.capabilities.localIsoStores?.find(store => store.id === uploadedStorageId)?.name ??
            t("Valgt ISO-lager", "Selected ISO datastore")}</option>}
          {localMedia.length ? <optgroup label={t("Lokale ISO-filer", "Local ISO files")}>
            {localMedia.map(file => <option key={file} value={file}>{file}</option>)}
          </optgroup> : null}
          {catalogAvailable && images.length > 0 && <optgroup label={t("OS-katalog", "OS catalog")}>
            {catalogOptions}
          </optgroup>}
        </select></label>
        {(catalogAvailable || urlAvailable) && <div className="full">
          <button type="button" className="secondary" disabled={browse || upload} aria-expanded={showDownloadOptions}
            aria-controls={showDownloadOptions ? "vm-iso-download" : undefined} onClick={() => setShowDownloadOptions(current => !current)}>
            {t("Hent ISO’er", "Download ISOs")}
          </button>
        </div>}
        {showDownloadOptions && <div className="full vm-iso-download" id="vm-iso-download">
          {catalogAvailable && images.length > 0 && <label>{t("Vælg ISO fra OS-kataloget", "Choose an ISO from the OS catalog")}
            <select value={selectedImage ? iso : ""} onChange={event => chooseISO(event.target.value)}>
              <option value="" disabled>{t("Vælg installationsmedie", "Choose installation media")}</option>
              {catalogOptions}
            </select>
          </label>}
          {catalogAvailable && !images.length && <p className="field-note">
            {t("OS-kataloget har ingen tilgængelige ISO’er.", "The OS catalog has no available ISOs.")}
          </p>}
          {urlAvailable && <button type="button" className="secondary" onClick={() => chooseISO("url:")}>
            {t("Brug en HTTPS-adresse", "Use an HTTPS URL")}
          </button>}
        </div>}
        {useURL && !browse && !upload && <>
          <label className="full">{t("ISO’ens HTTPS-adresse", "ISO HTTPS URL")}
            <input name="iso-url" type="url" required maxLength={4096} autoComplete="off" />
          </label>
          <label>{t("Filnavn (valgfrit)", "Filename (optional)")}<input name="iso-url-name" maxLength={128} /></label>
          <label>{t("SHA-256 (valgfrit)", "SHA-256 (optional)")}<input name="iso-url-digest" pattern="[0-9a-fA-F]{64}" maxLength={64} /></label>
          <ISOURLAuthFields t={t} />
          <p className="field-note full">{t("ISO’en gemmes permanent på værten, før VM’en oprettes.",
            "The host stores the ISO permanently before creating the VM.")}</p>
        </>}
        {!upload && host?.capabilities.isoLibrary && csrf && (
          browse ? <ISOBrowser key={host.id} host={host} sourceHosts={isoSources.filter(source => source.id !== host.id &&
            (host.capabilities.isoShared && source.capabilities.isoShared || host.capabilities.isoPeer && host.capabilities.isoImport && source.capabilities.isoPeer))}
            csrf={csrf} t={t}
            onClose={() => setBrowse(false)} onChoose={reference => {
              chooseISO("", reference.path);
              setExternalISO(reference);
              setBrowse(false);
            }} onCopy={source => {
              chooseISO("", source.file.path);
              setPeerISO(source);
              setBrowse(false);
            }} /> :
            <div className="full"><button type="button" className="secondary" onClick={() => setBrowse(true)}>
              {t("Gennemse ISO-lager", "Browse ISO storage")}
            </button></div>
        )}
        {peerISO && <p className="field-note full">{t("ISO’en kopieres midlertidigt fra kildeværten, før VM’en oprettes.",
          "The ISO is copied temporarily from the source host before the VM is created.")}</p>}
        {!browse && (upload || host?.capabilities.isoUpload) && csrf && canImport && (upload ?
          <ISOUpload key={hostID} hostID={hostID} host={host} csrf={csrf} t={t} onClose={() => setUpload(false)}
            onUploaded={(name, storageId) => { if (!storageId) setUploaded(files => [...files, name]); }} onChoose={(name, storageId) => {
              chooseISO(name);
              setUploadedStorageId(storageId);
              setUpload(false);
            }} /> : <div className="full"><button type="button" className="secondary" onClick={() => setUpload(true)}>
            {t("Upload ISO fra computer", "Upload ISO from computer")}
          </button></div>)}
        {(selectedImage || useURL || peerISO) && <ISOStoreField key={hostID} host={host} t={t} />}
        {selectedImage && <label className="vm-start full"><input name="keep-iso" type="checkbox" checked={keepISO} onChange={event => setKeepISO(event.target.checked)} />
          {t("Behold ISO’en permanent på værten", "Keep the ISO permanently on the host")}</label>}
        {ubuntuSupported && <label className="vm-start full"><input type="checkbox" checked={automatic} onChange={event => chooseAutoinstall(event.target.checked)} />
          {t("Installér Ubuntu automatisk", "Install Ubuntu automatically")}</label>}
        {automatic && <>
          <label>{t("Gæstens hostname", "Guest hostname")}<input name="hostname" autoComplete="off" maxLength={63} required /></label>
          <label>{t("Gæstens brugernavn", "Guest username")}<input name="username" autoComplete="off" maxLength={31} required /></label>
          <label>{t("Tidszone", "Time zone")}<input name="timezone" defaultValue="Etc/UTC" maxLength={80} required /></label>
          <label>{t("Gæstens adgangskode", "Guest password")}<input name="guest-password" type="password" autoComplete="new-password" minLength={12} maxLength={128} /></label>
          <label className="full">{t("Offentlige SSH-nøgler", "Public SSH keys")}
            <textarea name="ssh-keys" rows={3} maxLength={9607} placeholder={t("Én nøgle pr. linje", "One key per line")} /></label>
          <p className="field-note full">{t("Angiv en adgangskode på mindst 12 tegn eller en offentlig SSH-nøgle. Installationen kører offline.",
            "Enter a password of at least 12 characters or a public SSH key. Installation runs offline.")}</p>
        </>}
        <label className="vm-start full"><input name="start" type="checkbox" checked={automatic || startVM}
          disabled={automatic || !canStart} onChange={event => setStart(event.target.checked)} />
          {willDownload ? t("Start VM’en, når ISO’en er klar", "Start the VM when the ISO is ready") : t("Start VM’en efter oprettelse", "Start the VM after creation")}</label>
        </>}
        </div>
        <div className={guided ? "vm-wizard-fields vm-fields" : "vm-wizard-inline"} hidden={guided && step !== 2} data-wizard-step={2}>
        <label>vCPU<input name="vcpus" type="number" min={1} required value={resources.vcpus} onChange={event => editResource("vcpus",event.target.value)} /></label>
        <label>RAM (MiB)<input name="memory" type="number" min={automatic ? 3072 : 1} required value={resources.memoryMiB} onChange={event => editResource("memoryMiB",event.target.value)} /></label>
        {(modernCPUSupported || useModernCPU || importModernCPU) && <label className="vm-start">
          <input type="checkbox" checked={useModernCPU} onChange={event => setModernCPU(event.target.checked)} />
          {t("CPU til nyere Windows (SSE4.2 og POPCNT)", "CPU for recent Windows releases (SSE4.2 and POPCNT)")}
        </label>}
        {!modernCPUSupported && (importing ? useModernCPU : windowsMedia) && <p className="field-note full">
          {t("Nyere Windows-udgaver kræver, at værten kan give gæsten SSE4.2 og POPCNT.",
            "Recent Windows releases require a host that can expose SSE4.2 and POPCNT.")}
        </p>}
        <label>Firmware<select name="firmware" value={uefi ? "uefi" : "bios"} onChange={event => {
          firmwareEdited.current = true;
          const mode = event.target.value === "uefi" ? "uefi" : "bios";
          setGuestFirmware(previous => ({ ...previous, mode, secureBoot: mode === "uefi" && previous.secureBoot }));
          if (mode === "uefi") setAutoinstall(false);
        }}>
          <option value="bios">BIOS</option>
          <option value="uefi" disabled={!availableFirmware?.uefi}>UEFI</option>
        </select></label>
        {uefi && <label className="vm-start"><input type="checkbox" checked={Boolean(guestFirmware.secureBoot)}
          disabled={!availableFirmware?.secureBoot && !guestFirmware.secureBoot} onChange={event => {
            firmwareEdited.current = true;
            const secureBoot = event.target.checked;
            setGuestFirmware(previous => ({ ...previous, secureBoot }));
          }} />Secure Boot</label>}
        <label className="vm-start"><input type="checkbox" checked={Boolean(guestFirmware.tpm2)}
          disabled={!availableFirmware?.tpm2} onChange={event => {
            firmwareEdited.current = true;
            const tpm2 = event.target.checked;
            setGuestFirmware(previous => ({ ...previous, tpm2 }));
            if (tpm2) setAutoinstall(false);
          }} />{t("Virtuel TPM 2.0", "Virtual TPM 2.0")}</label>
        {!importing && host?.capabilities.vmGuestAgent && <label key={host.id} className="vm-start">
          <input type="checkbox" name="guestAgentEnabled" defaultChecked />
          {t("Tilslut QEMU Guest Agent", "Connect QEMU Guest Agent")}
        </label>}
        {!importing && host && <details className="full vm-create-advanced">
          <summary>{t("Avanceret virtualisering", "Advanced virtualization")}</summary>
          <NestedVirtualizationControl key={host.id} status={host.capabilities.vmNestedVirtualization} t={t} />
          {host.capabilities.vmMemoryBalloon && <label key={host.id + "/memory"} className="vm-create-memory-minimum">
            <span id={memoryLabelID}>{t("Minimum for dynamisk RAM (MiB)", "Dynamic RAM minimum (MiB)")}</span>
            <input name="memoryBalloonMinimumMiB" type="number" min={0} defaultValue={0}
              aria-labelledby={memoryLabelID} aria-describedby={memoryLabelID + "-help"} />
            <small className="field-note" id={memoryLabelID + "-help"}>{t("Brug 0 for fast RAM.", "Use 0 for fixed RAM.")}</small>
          </label>}
        </details>}
        {ubuntuInstaller && customFirmware && <p className="note full">{t(
          "Ubuntu Autoinstall bruger BIOS. Med den valgte firmware kan du installere Ubuntu fra ISO’en.",
          "Ubuntu Autoinstall uses BIOS. With the selected firmware, you can install Ubuntu from the ISO.",
        )}</p>}
        </div>
        <div className={guided ? "vm-wizard-fields vm-fields" : "vm-wizard-inline"} hidden={guided && step !== 3} data-wizard-step={3}>
        {!exportSource && !importing && (supportedPolicies || storagePolicyId) && (storagePolicies.length > 0 || storagePolicyId) &&
          <label>{t("Lagerpolitik", "Storage policy")}
            <select name="storage-policy" value={storagePolicyId} disabled={browse || upload} onChange={event => {
              setStoragePolicyId(event.target.value);
              setZFSPoolGuid("");
                setSystemDiskStorageId("");
              setError(null);
            }}>
              <option value="">{t("Ingen lagerpolitik", "No storage policy")}</option>
              {storagePolicies.map(policy => <option key={policy.id} value={policy.id} disabled={!supportedPolicies}>
                {policy.name} · {t("revision", "revision")} {policy.revision}
              </option>)}
              {storagePolicyId && !selectedStoragePolicy && <option value={storagePolicyId} disabled>
                {t("Utilgængelig lagerpolitik", "Unavailable storage policy")}</option>}
            </select>
          </label>}
        {!exportSource && !importing && supportedPolicies && storagePoliciesError !== null && <p className="field-note full" role="status">
          {t("Lagerpolitikker kunne ikke hentes.", "Storage policies could not be loaded.")}
        </p>}
        {!exportSource && !importMode && (host?.capabilities.vmDiskImport || importing || writableZFS.length > 0 || mountedSystemStores.length > 0 ||
          zfsPoolGuid || systemDiskStorageId || storagePolicyId) && <label>{t("Systemdisk", "System disk")}
          <select name="disk-mode" value={importing ? "import" : systemDiskStorageId ? "local:" + systemDiskStorageId :
            zfsPoolGuid || (storagePolicyId ? "automatic" : "new")} disabled={dockerMode || browse || upload} onChange={event => {
            const choice = event.target.value;
            const nextImport = choice === "import";
            const nextLocal = choice.startsWith("local:");
            setImporting(nextImport);
            setZFSPoolGuid(choice === "new" || choice === "automatic" || nextImport || nextLocal ? "" : choice);
            setSystemDiskStorageId(nextLocal ? choice.slice("local:".length) : "");
            if (nextImport || nextLocal) setStoragePolicyId("");
            if (nextImport !== importing) {
              setDiskSource(undefined);
              chooseISO("");
              setStart(undefined);
            }
            setError(null);
          }}>
            {storagePolicyId ? <option value="automatic">{t("Vælg pulje automatisk", "Select pool automatically")}</option> :
              <option value="new">{t("Lokal QCOW2-disk på værtslager", "Local QCOW2 disk on host storage")}</option>}
            {(host?.capabilities.vmDiskImport || importing) &&
              <option value="import" disabled={!host?.capabilities.vmDiskImport}>{t("Importér eksisterende disk", "Import an existing disk")}</option>}
            {zfsPoolGuid && !selectedZFSPool &&
              <option value={zfsPoolGuid} disabled>{t("Valgt OpenZFS-pulje er utilgængelig", "Selected OpenZFS pool is unavailable")}</option>}
            {systemDiskStorageId && !selectedSystemStore &&
              <option value={"local:" + systemDiskStorageId} disabled>{t("Valgt lager er utilgængeligt", "Selected datastore is unavailable")}</option>}
            {!storagePolicyId && mountedSystemStores.length > 0 && <optgroup label={t("Monterede lokale lagre", "Mounted local datastores")}>
              {mountedSystemStores.map(store => <option key={store.id} value={"local:" + store.id}>
                {store.name} · {(store.freeBytes / 2 ** 30).toLocaleString(t("da-DK", "en-GB"), { maximumFractionDigits: 1 })} GiB {t("ledig", "available")}
              </option>)}
            </optgroup>}
            {writableZFS.length > 0 && <optgroup label={t("OpenZFS-puljer", "OpenZFS pools")}>
              {writableZFS.map(pool => <option key={pool.guid} value={pool.guid}>
                {pool.name} · {(Math.floor((pool.vmVolumeAvailableBytes ?? 0) / 2 ** 30)).toLocaleString(t("da-DK", "en-GB"))} GiB {t("ledig", "available")}
                {pool.backingDisks?.length ? " · " + pool.backingDisks.join(", ") : ""}
              </option>)}
            </optgroup>}
          </select>
        </label>}
        {!importing && <label>{zfsPoolGuid || storagePolicyId ? t("OpenZFS-volumen (GiB)", "OpenZFS volume (GiB)") :
          t("Lokal QCOW2-disk (GiB)", "Local QCOW2 disk (GiB)")}<input name="disk" type="number" min={automatic ? 12 : 1} required value={resources.diskGiB} onChange={event => editResource("diskGiB",event.target.value)} /></label>}
        {!importing && (sataSupported || newDiskBus === "sata") &&
          <label><span id={systemDiskBusLabelID}>{t("Diskcontroller", "Disk controller")}</span>
            <select name="system-disk-bus" aria-labelledby={systemDiskBusLabelID} value={newDiskBus}
            onChange={event => setSystemDiskBus(event.target.value === "sata" ? "sata" : "virtio")}>
            <option value="virtio">VirtIO</option>
            <option value="sata" disabled={!sataSupported}>SATA (Windows)</option>
          </select></label>}
        {!importing && windowsMedia && !sataSupported &&
          <p className="field-note full">{t("Opdatér værten for at vælge SATA til Windows-installationen.",
            "Update the host to select SATA for Windows Setup.")}</p>}
        {importing && <>
          {host?.capabilities.vmCloudInit && diskSource && !diskSource.recovery && !diskSource.export && /\.(qcow2|raw)$/i.test(diskSource.name) && <>
            {dockerMode && <strong className="full">{t("Docker-vært · Vælg et net med internetadgang til installationen.","Docker host · Choose a network with internet access for installation.")}</strong>}
            {dockerMode ? <input type="hidden" name="cloud-init" value="1"/> : <label className="full"><input type="checkbox" name="cloud-init" checked={configureCloud}
              onChange={event => setConfigureCloud(dockerMode || event.target.checked)} />
              {t("Konfigurér et nyt Linux-cloud-image med cloud-init", "Configure a fresh Linux cloud image with cloud-init")}</label>}
            {configureCloud && <>
              <p className="field-note full">{t("Brug et ubrugt image med NoCloud. SSH-nøglen giver brugeren sudo uden adgangskode. Profilen gemmes i VM-definitionen.", "Use an unused NoCloud image. The SSH key grants the user passwordless sudo. The profile is saved in the VM definition.")}</p>
              <label>{t("Værtsnavn", "Hostname")}<input name="cloud-hostname" maxLength={63} required /></label>
              <label>{t("Brugernavn", "Username")}<input name="cloud-username" maxLength={31} required /></label>
              <label className="full">{t("Offentlig SSH-nøgle", "Public SSH key")}<input name="cloud-key" maxLength={1200} required /></label>
            </>}
          </>}
          {(host?.capabilities.vmMountedDiskImport || systemDiskStorageId) && <label>{t("Lager til den importerede disk", "Storage for the imported disk")}
            <select value={systemDiskStorageId} onChange={event => {
              setSystemDiskStorageId(event.target.value);
              setError(null);
            }}>
              <option value="">{t("Lokalt værtslager", "Local host storage")}</option>
              {systemDiskStorageId && !selectedSystemStore &&
                <option value={systemDiskStorageId}>{t("Valgt lager er utilgængeligt", "Selected datastore is unavailable")}</option>}
              {host?.capabilities.vmMountedDiskImport && mountedSystemStores.map(store => <option key={store.id} value={store.id}>
                {store.name} · {(store.freeBytes / 2 ** 30).toLocaleString(t("da-DK", "en-GB"), { maximumFractionDigits: 1 })} GiB {t("ledig", "available")}
              </option>)}
            </select>
          </label>}
          <label>{t("Diskcontroller", "Disk controller")}<select name="disk-bus" value={diskBus}
            onChange={event => {
              diskBusEdited.current = true;
              setDiskBus(event.target.value === "virtio" ? "virtio" : "sata");
            }}>
            <option value="sata">SATA</option><option value="virtio">VirtIO</option>
          </select></label>
          {exportSource ? <p className="field-note full">{t("Kildearkiv", "Source archive")}{" "}
            <code>BBHyper-{exportSource.exportID}.ova</code>
            {exportHost && <> · {exportHost.name}</>}
          </p> : <>
            <label className="full">{host?.capabilities.vmPackageImport ? t("Diskfil eller VM-eksport", "Disk file or VM export") :
              t("Diskfil på værten", "Disk file on host")}
              <input name="disk-file" required maxLength={255} value={diskName} onChange={event => {
                setDiskName(event.target.value);
                setDiskSource(undefined);
              }} />
            </label>
            <p className="field-note full">{t("Angiv filnavnet i værtens importmappe", "Enter the filename in the host import directory")}
              {" "}<code>/var/lib/bbhyper/content/disk-import</code>.</p>
          </>}
          <div className="full"><button type="button" className="secondary" disabled={!canCheckDisk}
            onClick={() => void checkDisk()}>{checkingDisk ? t("Kontrollerer…", "Checking…") :
              exportSource ? t("Kontrollér arkiv", "Check archive") : t("Kontrollér disk", "Check disk")}</button></div>
          {diskSource && <p className="field-note full" role="status">{t("Virtuel kapacitet", "Virtual capacity")}{" "}
            {diskSource.virtualBytes.toLocaleString(t("da-DK", "en-GB"))} {t("byte", "bytes")}</p>}
          {diskSource?.suggested?.sourceNetwork && <p className="field-note full">
            {t("Netværk i eksporten", "Network in the export")}{" "}<strong>{diskSource.suggested.sourceNetwork}</strong>
          </p>}
          {!!diskSource?.suggested?.dataDiskCount && <p className="field-note full">
            {t("Datadiske på værtens lokale lager","Data disks on local host storage")} · {diskSource.suggested.dataDiskCount} · {diskSource.suggested.dataDiskGiB} GiB.
            {" "}{t("Valget af destinationslager gælder systemdisken.","The selected destination applies to the system disk.")}
          </p>}
          {diskSource?.suggested?.manifest && <p className="field-note full">
            {t("Værten kontrollerer eksportens checksums under importen.", "The host verifies the export checksums during import.")}
          </p>}
        </>}
        </div>
        <div className={guided ? "vm-wizard-fields vm-fields" : "vm-wizard-inline"} hidden={guided && step !== 4} data-wizard-step={4}>
        <label><span id={networkLabelID}>{t("Netværk", "Network")}</span>
          <select name="network-vlan" value={staleNetwork ? "stale" : networkVlan}
            aria-labelledby={networkLabelID} aria-describedby={networkHelp ? networkLabelID + "-help" : undefined}
            disabled={!host || (!portGroups.length && !staleNetwork)} onChange={event => {
              const vlan = Number(event.target.value);
              setNetworkSelection({ vlan, generation: portGroups.find(group => group.vlan === vlan)?.generation });
            }}>
            <option value={0}>{t("Uden netværk", "No network")}</option>
            {portGroups.map(group => <option key={group.vlan} value={group.vlan}>{networkLabel(group)}</option>)}
            {staleNetwork && <option value="stale" disabled>{t("Ændret portgruppe", "Changed port group")} · VLAN {networkVlan}</option>}
          </select>
          {networkHelp && <small className="field-note" id={networkLabelID + "-help"}>{networkHelp}</small>}
        </label>
          {automatic && !importing && host?.capabilities.ubuntuStaticNetwork && Boolean(networkVlan) && <>
            <p className="field-note full">{t("Lad felterne stå tomme for DHCP. Statisk IPv4 kræver et præfiks og 1–3 DNS-servere.", "Leave blank for DHCP. Static IPv4 requires a prefix and 1–3 DNS servers.")}</p>
            <StaticAddress onChange={setStaticSettings} key={[host.id,networkVlan,networkGeneration,vmName].join("/")} host={host.id} vlan={networkVlan}
              generation={networkGeneration} name={vmName} prefix="guest" canManage={canManageIP && !networkChoice?.internetSharing} t={t}/>
          </>}
              {configureCloud && importing && host?.capabilities.vmCloudInit && diskSource && !diskSource.recovery && !diskSource.export && /\.(qcow2|raw)$/i.test(diskSource.name) && Boolean(networkVlan) && <>
                <p className="field-note full">{t("Udfyld IPv4 og DNS for statisk adresse, ellers bruges imagets standard.", "Set IPv4 and DNS for static addressing, or leave blank for image defaults.")}</p>
                <StaticAddress onChange={setStaticSettings} key={[host.id,networkVlan,networkGeneration,vmName].join("/")} host={host.id} vlan={networkVlan}
              generation={networkGeneration} name={vmName} prefix="cloud" canManage={canManageIP && !networkChoice?.internetSharing} t={t}/>
              </>}
        {host && <GuestInternetChoice host={host} vlan={networkVlan} generation={networkGeneration}
          choose={setNetworkSelection} t={t} />}
        {importAdapters.length > 0 && <fieldset className="full restore-network-fields" disabled={importAdaptersUnsupported}>
          <legend>{t("Ekstra netkort fra eksporten", "Additional adapters from the export")}</legend>
          {importAdapters.map(adapter => {
            const value = importNetworkSelections[adapter.slot] ?? "";
            return <label key={adapter.slot}>VIF #{adapter.slot} · {adapter.sourceNetwork || t("Frakoblet i eksporten", "Disconnected in the export")}
              <select value={value} onChange={event => {
                const next = event.target.value;
                setImportNetworkSelections(previous => ({ ...previous, [adapter.slot]: next }));
              }}>
                <option value="">{t("Frakoblet", "Disconnected")}</option>
                {value && !groupForImport(value) && <option value={value} disabled>{t("Ændret portgruppe", "Changed port group")}</option>}
                {portGroups.filter(group => group.generation).map(group =>
                  <option key={group.vlan} value={networkValue(group)}>{portGroupLabel(group, t)}</option>)}
              </select>
            </label>;
          })}
        </fieldset>}
        {importAdaptersUnsupported && <p className="field-note full">{t(
          "Opdatér destinationsværten for at importere eksportens netkort.", "Update the destination host to import the adapters from this export.")}</p>}
        {staleImportNetwork && <p className="error full" role="alert">{t("Vælg destinationsnetværket igen.", "Select the destination network again.")}</p>}
        </div>
        {guided && <div className="vm-wizard-fields vm-fields" hidden={step !== 5} data-wizard-step={5}>
        <p className="field-note full">{willDownload ?
          t("BBHyper henter den valgte ISO. VM’en afventer, indtil mediet er klar.", "BBHyper downloads the selected ISO. The VM waits until the media is ready.") :
          t("Gennemgå konfigurationen, og opret den virtuelle maskine.", "Review the configuration and create the virtual machine.")}</p>
        </div>}
      </fieldset>
      {guided && <aside className="surface vm-wizard-summary">
        <header className="section-heading"><h3>{t("Opsummering", "Summary")}</h3></header>
        <dl className="properties">
          <dt>{t("Navn", "Name")}</dt><dd>{vmName || "—"}</dd>
          <dt>{t("Vært", "Host")}</dt><dd>{host?.name ?? "—"}</dd>
          <dt>{t("Installationsmedie", "Installation media")}</dt>
          <dd>{externalISO?.path ?? peerISO?.file.path ?? (useURL ? t("Manuel URL", "Custom URL") :
            selectedImage?.filename ?? (iso || t("Intet ISO", "No ISO")))}</dd>
          <dt>vCPU</dt><dd>{resources.vcpus || "—"}</dd>
          <dt>RAM</dt><dd>{resources.memoryMiB ? resources.memoryMiB + " MiB" : "—"}</dd>
          <dt>{t("Lager", "Storage")}</dt><dd>{importing ? diskName || "—" : resources.diskGiB + " GiB"}</dd>
          {!importing && (sataSupported || newDiskBus === "sata") &&
            <><dt>{t("Diskcontroller", "Disk controller")}</dt><dd>{newDiskBus === "sata" ? "SATA" : "VirtIO"}</dd></>}
          <dt>{t("Netværk", "Network")}</dt><dd>{networkChoice ? networkLabel(networkChoice) : t("Uden netværk", "No network")}</dd>
          {staticSettings && <>
            <dt>IPv4</dt><dd>{staticSettings.loading ? t("Henter…","Loading…") : staticSettings.address || (importing?t("Image-standard","Image default"):"DHCP")}</dd>
            {staticSettings.gateway && <><dt>Gateway</dt><dd>{staticSettings.gateway}</dd></>}
            {staticSettings.dns && <><dt>DNS</dt><dd>{staticSettings.dns}</dd></>}
          </>}
        </dl>
      </aside>}
      </div>
      {!importing && host && !host.capabilities.kvmDevice && <p className="empty">{canStart
        ? t("Værten bruger QEMU-softwareemulering. Opstart kan tage længere tid.", "The host uses QEMU software emulation. Startup can take longer.")
        : t("Denne agent kan ikke starte VM’er uden KVM. Vælg en vært med KVM, eller opdatér agenten.", "This agent cannot start VMs without KVM. Select a KVM host or update the agent.")}</p>}
      <div className="vm-form-actions">
        <button type="button" className="secondary" disabled={saving} onClick={onClose}>{t("Luk", "Close")}</button>
        {guided && step > 0 && <button type="button" className="secondary"
          disabled={saving || checkingDisk || browse || upload || pending.current !== null}
          onClick={() => showStep(step - 1)}>{t("Tilbage", "Back")}</button>}
        {guided && step < finalStep ?
          <button type="submit" className="primary" disabled={saving || checkingDisk || browse || upload || !host}>{t("Næste", "Next")}</button> :
          <button type="submit" className="primary" disabled={saving || checkingDisk || browse || upload ||
            (!pending.current && (!host || (importing && (!diskSource || !diskImportAvailable || importAdaptersUnsupported || staleImportNetwork))))}>
            {saving ? t("Gemmer…", "Submitting…") : pending.current ? t("Gentag anmodning", "Retry request") :
              importing ? t("Importér VM", "Import VM") : t("Opret VM", "Create VM")}
          </button>}
      </div>
    </form>
  </section>;
}

export function portGroupLabel(group: { vlan: number; name: string; internetSharing?: boolean }, t: Translate) {
  if (group.internetSharing) return t("Internetdeling (NAT)", "Internet sharing (NAT)");
  const name = group.vlan === 1 ? t("Lokalt gæstenet", "Local guest network") : group.name;
  return name + " · VLAN " + group.vlan;
}

export function FinishVMInstallation({ resource, csrf, t, onQueued }: {
  resource: Resource;
  csrf?: string;
  t: Translate;
  onQueued: (id: string) => void;
}) {
  const [show, setShow] = useState(false);
  const [confirmed, setConfirmed] = useState(false);
  const [keepISO, setKeepISO] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const pending = useRef("");
  const busy = useRef(false);
  const title = t("Afslut installation og frakobl ISO", "Finish Installation & Eject ISO");

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!csrf || (!resource.iso && !resource.externalISO) || !confirmed || busy.current) return;
    busy.current = true;
    setSaving(true);
    setError(null);
    try {
      pending.current ||= crypto.randomUUID();
      const path = "/hosts/" + resource.hostId + "/vms/" + resource.externalId + "/finish-installation";
      const job = await api<Job>(path, "POST", {
        id: pending.current,
        confirmed,
        keepISO: keepISO || undefined,
        media: resource.externalISO ? { external: resource.externalISO } :
          { name: resource.iso, sha256: resource.isoSha256, temporary: resource.isoTemporary, storageId: resource.isoStorageId },
      }, csrf);
      onQueued(job.id);
    } catch (failure) {
      setError(failure);
    } finally {
      busy.current = false;
      setSaving(false);
    }
  }

  return <section className="detail-footer" aria-label={title}>
    {show ? <form className="installation-confirmation" onSubmit={submit}>
      <label>
        <input type="checkbox" checked={confirmed} disabled={saving} onChange={event => setConfirmed(event.target.checked)} />
        {t("Jeg bekræfter, at operativsystemet er installeret.", "I confirm that the operating system is installed.")}
      </label>
      {resource.isoCanPin && <label>
        <input type="checkbox" checked={keepISO} disabled={saving || pending.current !== ""}
          onChange={event => setKeepISO(event.target.checked)} />
        {t("Behold ISO’en på værten", "Keep ISO on this host")}
      </label>}
      {error !== null && <p className="error" role="alert">{errorText(error,t)}</p>}
      <div className="vm-heading-actions">
        <button type="submit" className="primary" disabled={!csrf || !confirmed || saving}>
          {saving ? t("Sætter i kø…", "Queuing…") : t("Frakobl ISO", "Eject ISO")}
        </button>
        <button type="button" className="secondary" disabled={saving} onClick={() => {
          setShow(false);
          setConfirmed(false);
          setError(null);
        }}>{t("Annuller", "Cancel")}</button>
      </div>
    </form> : <button type="button" disabled={!csrf} className="secondary" onClick={() => setShow(true)}>{title}</button>}
  </section>;
}

const states: Record<string, [string, string]> = {
  queued: ["I kø", "Queued"], running: ["Kører", "Running"], retrying: ["Prøver igen", "Retrying"],
  completed: ["Fuldført", "Completed"], failed: ["Fejlet", "Failed"], recovery_required: ["Kræver kontrol", "Needs review"],
  canceled: ["Annulleret", "Canceled"],
  cancel_requested: ["Annullering anmodet", "Cancellation requested"],
  cancel_rejected: ["Diskskiftet var allerede begyndt", "Disk cutover had already started"],
  stopped: ["Stoppet", "Stopped"], suspended: ["Sat på pause", "Paused"], stopping: ["Lukker ned", "Shutting down"],
  crashed: ["Styrtet", "Crashed"], unknown: ["Ukendt", "Unknown"],
  downloading: ["Henter ISO", "Downloading ISO"], creating: ["Opretter VM", "Creating VM"],
  awaiting_iso: ["Afventer ISO", "Waiting for ISO"],
  ubuntu_ready: ["Venter på installeren", "Waiting for installer"],
  ubuntu_installing: ["Installerer Ubuntu", "Installing Ubuntu"],
  ubuntu_booting: ["Starter fra systemdisken", "Starting from the system disk"],
  ubuntu_verified: ["Første opstart verificeret", "First boot verified"],
  iso_cleanup_pending: ["Afventer ISO-oprydning", "Waiting for ISO cleanup"],
  iso_cache_released: ["Midlertidig ISO fjernet", "Temporary ISO removed"],
  iso_cache_retained: ["Midlertidig ISO bevaret", "Temporary ISO retained"],
  iso_cache_pinned: ["ISO markeret til bevaring", "ISO pinned"],
  vxlan_peer: ["Første vært bekræftet", "First host confirmed"],
  vxlan_rollback: ["Tilbagefører første vært", "Rolling back first host"],
  vxlan_verify: ["Kontrollerer begge værter", "Checking both hosts"],
  container_on_host: ["Udføres på værten", "Running on host"],
  vm_import_transfer: ["Overfører VM-arkiv", "Transferring VM archive"],
  vm_import_on_host: ["Importeres på værten", "Importing on host"],
  vm_export_on_host: ["Eksporteres på værten", "Exporting on host"],
  vm_storage_move_on_host: ["Kopierer og kontrollerer systemdisk", "Copying and verifying the system disk"],
  vm_storage_move_paused: ["Flytning sat på pause", "Move paused"],
  vm_replication_on_host: ["Replikerer systemdisk på værten", "Replicating system disk on host"],
  vm_peer_replication_capture: ["Opretter kildepunkt", "Capturing source point"],
  vm_peer_replication_transfer: ["Overfører replikapunkt", "Transferring replica point"],
  vm_peer_replication_full_transfer: ["Skifter til fuld overførsel", "Switching to full transfer"],
  backup_verify_on_host: ["Kontrolleres på værten", "Verifying on host"],
  backup_retention_on_host: ["Behandles på værten", "Processing on host"],
  backup_create_on_host: ["Sikkerhedskopieres på værten", "Creating backup on host"],
  filesystem_snapshot_on_host: ["Værten tager snapshot", "Creating snapshot on host"],
  filesystem_restore_on_host: ["Værten gendanner VM fra snapshot", "Restoring VM from snapshot"],
  backup_restore_on_host: ["Gendannes på værten", "Restoring on host"],
  backup_file_prepare_on_host: ["Henter og verificerer backup", "Fetching and verifying backup"],
  backup_check_on_host: ["Testes på værten", "Checking on host"],
  backup_copy_on_host: ["Kopieres på værten", "Copying on host"],
  host_restart_waiting: ["Afventer værtsopstart", "Waiting for host startup"],
  vm_shutdown_dispatching: ["Kontakter værten", "Contacting host"],
  vm_shutdown_accepted: ["Værten behandler anmodningen", "Host is processing the request"],
  vm_shutdown_requested: ["Afventer at gæsten lukker ned", "Waiting for the guest to shut down"],
  zfs_scrub_on_host: ["Scrub på værten", "Scrubbing on host"],
  removed: ["Slettet", "Deleted"],
};

export function stateText(state: string, t: Translate) {
  return states[state] ? t(...states[state]) : state;
}

function jobState(job: Job) {
  if ((job.kind === "vm.replica.check" || job.kind === "vm.replica.network-check") &&
    job.phase && (job.status === "queued" || job.status === "running")) return job.phase;
  if (job.kind === "vm.power" && job.request.action === "shutdown" && job.status === "running" &&
      job.phase && shutdownMilestones.has(job.phase)) return job.phase;
  if (job.kind === "backup.retention" && job.phase && (job.status === "queued" || job.status === "running")) return job.phase;
  if (job.kind === "vm.filesystem.restore" && job.phase && (job.status === "queued" || job.status === "running")) return job.phase;
  if (job.kind === "host.restart" && job.phase && ["queued", "running", "retrying"].includes(job.status)) return job.phase;
  if (job.kind === "vm.storage.move") {
    if (job.status === "recovery_required") return "vm_storage_move_paused";
    if (job.phase === "vm_storage_move_on_host" && (job.status === "queued" || job.status === "running")) return job.phase;
  }
  if ((job.kind === "vm.storage.replicate" || job.kind === "vm.storage.replicate-peer") &&
      job.phase && (job.status === "queued" || job.status === "running")) return job.phase;
  if (job.kind === "storage.zfs.scrub" && job.phase && (job.status === "queued" || job.status === "running")) {
    return job.result?.state === "paused" ? "paused" : job.phase;
  }
  if ((job.kind === "container.change" || job.kind === "vm.import" || job.kind === "vm.export" || job.kind === "backup.verify" || job.kind === "backup.create" || job.kind === "vm.filesystem.snapshot" || job.kind === "backup.restore" || job.kind === "backup.restore-disk" || job.kind === "backup.prepare-files" || job.kind === "backup.check" || job.kind === "backup.copy") && job.phase && (job.status === "queued" || job.status === "running")) return job.phase;
  if (job.kind === "vm.create-with-media" && job.request.autoinstall && job.status === "queued" && job.phase?.startsWith("ubuntu_")) {
    return job.phase;
  }
  if (job.kind === "vm.create-with-media" && ["queued", "running", "retrying"].includes(job.status) &&
      (!job.phase || job.phase === "downloading")) return "awaiting_iso";
  if (job.status !== "running") return job.status;
  if (job.kind === "iso.download") return "downloading";
  if (job.kind === "vm.create-with-media" && job.phase) return job.phase;
  return job.status;
}

function jobLabel(job: Job, t: Translate) {
  if (job.kind === "host.restart") return t("Genstart vært", "Restart host");
  if (job.kind === "cluster.quorum.membership") return quorumMembershipLabel(job.request.kind, t);
  if (job.kind === "cluster.quorum.provision") return t("Klargør quorum-medlem", "Provision quorum member");
  if (job.kind === "network.vxlan.change") return job.request.remove ? t("Fjern VXLAN", "Remove VXLAN") : t("Forbind portgrupper", "Connect port groups");
  if (job.kind === "network.portgroup.create") return t("Opret portgruppe", "Create port group");
  if (job.kind === "network.portgroup.create-shared") return t("Opret fælles portgruppe", "Create shared port group");
  if (job.kind === "network.portgroup.rename") return t("Omdøb portgruppe", "Rename port group");
  if (job.kind === "network.portgroup.remove") return t("Fjern portgruppe", "Remove port group");
  if (job.kind === "network.uplink.change") return job.request.after ? t("Konfigurér fysisk port", "Configure physical port") : t("Frakobl fysisk port", "Disconnect physical port");
  if (job.kind === "iso.download") return t("ISO-download", "ISO download");
  if (job.kind === "iso.delete") return t("Slet ISO", "Delete ISO");
  if (job.kind === "vm.import") return job.request.source.recovery ?
    t("Gendan VM fra disk", "Recover VM from disk") : t("VM-import", "VM import");
  if (job.kind === "vm.export") return t("OVA-eksport", "OVA export");
  if (job.kind === "backup.verify") return t("Kontrollér backupintegritet", "Verify backup integrity");
  if (job.kind === "backup.retention") {
    if (job.request.operation === "apply") return t("Udløb af gendannelsespunkter", "Expire recovery points");
    if (job.request.operation === "protect") return t("Ændring af backupbeskyttelse", "Change backup protection");
    return t("Frigiv ubrugte backupblokke", "Reclaim unused backup blocks");
  }
  if (job.kind === "backup.create") return t("Opret VM-backup", "Create VM backup");
  if (job.kind === "vm.filesystem.snapshot") return t("Tag VM-snapshot", "Take VM snapshot");
  if (job.kind === "vm.filesystem.restore") return job.request.replaceOperationId ? t("Gendan denne VM fra snapshot", "Restore this VM from snapshot") : t("Gendan VM fra snapshot", "Restore VM from snapshot");
  if (job.kind === "backup.restore") return t("Gendan VM", "Restore VM");
  if (job.kind === "backup.restore-disk") return t("Gendan disk", "Restore disk");
  if (job.kind === "backup.prepare-files") return t("Klargør offsite-filer", "Prepare off-site files");
  if (job.kind === "backup.check") return t("Gendannelsestest", "Recovery check");
  if (job.kind === "vm.replica.check") return t("Isoleret replikaøvelse", "Isolated replica exercise");
  if (job.kind === "vm.replica.network-check") return t("Isoleret netværksøvelse", "Isolated network exercise");
  if (job.kind === "backup.copy") return t("Backupkopi", "Backup copy");
  if (job.kind === "vm.create-with-media" && job.request.autoinstall) return "Ubuntu Autoinstall";
  if (job.kind === "vm.finish-installation") return t("Afslut installation", "Finish installation");
  if (job.kind === "vm.power") return powerActionName(job.request.action,t);
  if (job.kind === "vm.edit") return job.request.dataDiskGiB !== undefined ? t("Tilføj datadisk", "Add data disk") :
    job.request.dataDiskController !== undefined ? t("Indstil datadiskcontroller", "Set data disk controller") :
    job.request.dataDiskTransfer ? t("Overdrag datadisk", "Transfer data disk") :
    job.request.dataDiskRemoval ? t("Slet datadisk", "Delete data disk") :
    job.request.dataDiskConnection ? (job.request.dataDiskConnection.action === "connect" ?
      t("Tilslut datadisk igen", "Reconnect data disk") : t("Frakobl datadisk", "Disconnect data disk")) :
    job.request.memoryTargetMiB !== undefined ? t("Justér VM-RAM", "Adjust VM RAM") :
    job.request.networkRateOnly ? t("Indstil VM-netværksgrænse", "Set VM network limit") : t("Redigér VM", "Edit VM");
  if (job.kind === "vm.disk.resize") return job.request.dataDiskId ?
    t("Udvid datadisk", "Extend data disk") : t("Udvid systemdisk", "Extend system disk");
  if (job.kind === "vm.storage.replicate") {
    if (job.request.live) return t("Replikér under drift", "Replicate while running");
    return job.request.destinationStoreId ? t("Replikér VM-diske", "Replicate VM disks") : t("Replikér systemdisk", "Replicate system disk");
  }
  if (job.kind === "vm.storage.replicate-peer") return t("Replikering mellem værter", "Replication between hosts");
  if (job.kind === "vm.storage.move") return job.request.automaticPolicyRevision ?
    t("Automatisk lagerbalancering", "Automatic storage balancing") : job.request.dataDiskId ?
      job.request.live ? t("Flyt datadisk under drift", "Move data disk live") : t("Flyt datadisk", "Move data disk") :
      job.request.live ? t("Flyt systemdisk under drift", "Move system disk live") : t("Flyt systemdisk", "Move system disk");
  if (job.kind === "vm.disk.limits") return t("Indstil diskens I/O-grænser", "Set disk I/O limits");
  if (job.kind === "storage.zfs.dataset.change") return job.request.action === "snapshot" ?
    t("Opret ZFS-snapshot", "Create ZFS snapshot") : t("Ændr ZFS-komprimering", "Change ZFS compression");
  if (job.kind === "storage.zfs.scrub") return "ZFS-scrub";
  if (job.kind === "storage.zfs.pool.create") return t("Opret ZFS-pulje", "Create ZFS pool");
  if (job.kind === "storage.local.change") return job.request.replaceId ? t("Omformatér lokalt lager", "Reformat local datastore") : job.request.detachId ?
    t("Afmontér lokalt lager", "Detach local datastore") : job.request.importId ?
      t("Tilslut eksisterende lager", "Attach existing datastore") : t("Opret lokalt lager", "Create local datastore");
  if (job.kind === "storage.multipath.path") return job.request.action === "fail" ?
    t("Tag SAN-sti ud af drift", "Take SAN path out of service") : t("Genaktivér SAN-sti", "Reinstate SAN path");
  if (job.kind === "vm.delete") return t("Slet VM", "Delete VM");
  if (job.kind === "container.change") return containerActionName(job.request.action,t);
  if (job.kind === "update.download") return t("Hent opdatering", "Download update");
  if (job.kind === "update.deliver") return t("Send opdateringspakke", "Send update package");
  if (job.kind === "update.plan") return t("Forhåndsvis nodeopdatering", "Preview node update");
  if (job.kind === "update.prepare") return t("Klargør nodeopdatering", "Prepare node update");
  if (job.kind === "update.boot") return bootActionName(job.request.action, t);
  return t("VM-oprettelse", "VM creation");
}

export function bootActionName(action: "schedule" | "cancel" | "reboot", t: Translate) {
  switch (action) {
    case "schedule": return t("Planlæg opdatering ved genstart", "Schedule update on reboot");
    case "cancel": return t("Annullér planlagt opdatering", "Cancel scheduled update");
    case "reboot": return t("Genstart og installér", "Reboot and install");
  }
}

function portGroupJob(job: Job): job is PortGroupJob {
  return job.kind === "network.portgroup.create" || job.kind === "network.portgroup.rename" || job.kind === "network.portgroup.remove";
}

type JobDetailsProps = {
  hosts: Host[];
  language: Language;
  t: Translate;
  canManagePortGroups: boolean;
  canCreateVM: boolean;
  canExportVM: boolean;
  canDeleteVM: boolean;
  canDeleteDisk: boolean;
  canDeleteISO: boolean;
  canResizeVMDisk: boolean;
  canMoveVMStorage: boolean;
  canMoveLiveVMStorage: boolean;
  canTransferVMDataDisk: boolean;
  canRemoveVMDataDisk: boolean;
  canSetVMDiskLimits: boolean;
  canManageZFS: boolean;
  canManageLocalDatastores: boolean;
  canManageMultipath: boolean;
  canManageContainers: boolean;
  canUsePrivilegedContainers: boolean;
  canManageQuorum: boolean;
  canManageSnapshots: boolean;
  canRestoreSnapshots: boolean;
  canExerciseReplicas: boolean;
  csrf?: string;
  openHostUpdate?: (hostId: string) => void;
  onImportExport?: (hostID: string, exportID: string) => void;
};

type RecentJobsProps = {
  hosts: Host[]; scope: import("./inventory-scope").Scope; language: Language; t: Translate;
  onSelect: (id: string) => void; onAll: () => void; kindPrefix?: string; csrf?: string;
};
type ReviewJob = Job & { reviewAlertId?: string };
type ReviewPage = { recent: ReviewJob[]; reviews: ReviewJob[]; total: number; page: number; pageSize: number };

export function RecentJobs(props: RecentJobsProps) {
  const { scope, kindPrefix } = props;
  const query = new URLSearchParams({ view: "dashboard", scope: scope.kind,
    target: scope.kind === "all" ? "" : scope.id, prefix: kindPrefix ?? "" }).toString();
  return <ScopedJobs key={query} {...props} query={query} />;
}

function ScopedJobs({ csrf, hosts, scope, language, t, onSelect, onAll, kindPrefix, query }: RecentJobsProps & { query: string }) {
  const [rows, setRows] = useState<ReviewPage | ReviewJob[]>();
  const [page, setPage] = useState(0);
  const [revision, refresh] = useState(0);
  const [saving, setSaving] = useState("");
  const [ackFailed, setAckFailed] = useState(false);
  const generation = useRef(0);
  async function acknowledge(job: ReviewJob) {
    if (!csrf || saving || !job.reviewAlertId) return;
    setSaving(job.id);
    setAckFailed(false);
    try {
      await api("/alerts/" + job.reviewAlertId + "/ack", "POST", undefined, csrf);
      window.dispatchEvent(new CustomEvent("bbhyper:alert-ack", { detail: job.reviewAlertId }));
    } catch {
      setAckFailed(true);
    } finally {
      setSaving("");
    }
  }
  useEffect(() => {
    function acknowledged(event: Event) {
      const id = (event as CustomEvent<string>).detail;
      generation.current++;
      const clear = (row: ReviewJob) => row.reviewAlertId === id ? { ...row, reviewAlertId: undefined } : row;
      setRows(old => {
        if (!old || Array.isArray(old)) return old?.map(clear);
        const reviews = old.reviews.filter(row => row.reviewAlertId !== id);
        return { ...old, recent: old.recent.map(clear), reviews, total: old.total - (old.reviews.length - reviews.length) };
      });
      refresh(value => value + 1);
    }
    window.addEventListener("bbhyper:alert-ack", acknowledged);
    return () => window.removeEventListener("bbhyper:alert-ack", acknowledged);
  }, []);
  const [unavailable, setUnavailable] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const version = generation.current;
        const jobs = await api<ReviewPage | ReviewJob[]>("/jobs?" + query + "&page=" + page, "GET", undefined, undefined, { signal: controller.signal });
        if (!controller.signal.aborted && version === generation.current) {
          setRows(jobs);
          if (!Array.isArray(jobs)) setPage(jobs.page);
          setUnavailable(false);
        }
      } catch {
        if (!controller.signal.aborted) setUnavailable(true);
      } finally {
        if (!controller.signal.aborted) next = setTimeout(read, 5000);
      }
    }
    void read();
    return () => { controller.abort(); clearTimeout(next); };
  }, [page, query, revision]);
  const hostNames = new Map(hosts.map(host => [host.id, host.name]));
  const [attentionOnly, setAttentionOnly] = useState(false);
  // A previous management version responds with its original flat array.
  const legacy = Array.isArray(rows) ? rows.filter(job => (scope.kind === "all" || hostNames.has(job.hostId) ||
    (job.kind === "vm.replica.network-check" && job.request.destinationHosts?.some(host => hostNames.has(host)))) &&
    (!kindPrefix || job.kind.startsWith(kindPrefix))) : undefined;
  const data = Array.isArray(rows) ? undefined : rows;
  const attention = data?.reviews ?? legacy?.filter(job => job.reviewAlertId);
  const total = data?.total ?? attention?.length ?? 0;
  const recent = attentionOnly ? attention : (data?.recent ?? legacy)?.slice(0, 4);
  const format = new Intl.DateTimeFormat(language === "da" ? "da-DK" : "en-GB", { dateStyle: "short", timeStyle: "short" });
  return <section className="surface dash-panel dashboard-jobs">
    <h2><span>{attentionOnly ? t("Opgaver til kontrol", "Jobs to review") : t("Seneste opgaver", "Recent jobs")}</span>
      {(attentionOnly || total > 0) && <button className="attention-filter" type="button"
        aria-pressed={attentionOnly} onClick={() => setAttentionOnly(!attentionOnly)}>
        {attentionOnly ? t("Vis seneste", "Show recent") : t("Kræver kontrol", "Needs review") + " (" + total + ")"}
      </button>}
      <button className="workspace-link" type="button" onClick={onAll}>{t("Vis alle opgaver", "View all jobs")}</button></h2>
    {ackFailed && <p role="alert">{t("Kunne ikke kvittere. Kontrollér opgaven igen.", "Could not acknowledge. Check the job again.")}</p>}
    {attentionOnly && csrf && !!attention?.length && <p>{t("Kvittering fjerner alarmen fra organisationens kontrolliste. Fejlen og historikken bevares.", "Acknowledging removes the alert from the organization’s review list. Its failure and history are retained.")}</p>}
    {unavailable && <p className="empty" role="status">{t("Opgaver kunne ikke opdateres.", "Jobs could not be refreshed.")}</p>}
    {attentionOnly && data && data.total > data.pageSize && <nav aria-label={t("Kontrolliste", "Review list")}>
      <button type="button" className="secondary" disabled={!data.page || !!saving}
        onClick={() => setPage(data.page - 1)}>{t("Forrige", "Previous")}</button>
      <span aria-live="polite"> {data.page * data.pageSize + 1}–{data.page * data.pageSize + data.reviews.length} / {total} </span>
      <button type="button" className="secondary" disabled={(data.page + 1) * data.pageSize >= total || !!saving}
        onClick={() => setPage(data.page + 1)}>{t("Næste", "Next")}</button>
    </nav>}
    {recent?.length ? <div className="table-wrap">
      <table>
        <thead><tr><th scope="col">{t("Opgave", "Job")}</th><th scope="col">{t("Mål", "Target")}</th>
          <th scope="col">Status</th><th scope="col">{t("Fremdrift", "Progress")}</th>
          <th scope="col">{t("Startet", "Started")}</th><th scope="col">{t("Varighed", "Duration")}</th></tr></thead>
        <tbody>{recent.map(job => {
          const target = "name" in job.request && typeof job.request.name === "string" && job.request.name.trim() ?
            job.request.name : hostNames.get(job.hostId);
          return <tr key={job.id} data-attention={Boolean(job.reviewAlertId) || undefined}>
            <td><button className="dash-row-name" type="button" onClick={() => onSelect(job.id)}>{jobLabel(job, t)}</button>
              {attentionOnly && csrf && job.reviewAlertId && <button className="secondary" type="button" disabled={!!saving}
                aria-label={t("Kvittér for ", "Acknowledge ") + jobLabel(job, t) + " · " + job.id}
                onClick={() => void acknowledge(job)}>{saving === job.id ? t("Kvitterer…", "Acknowledging…") : t("Kvittér", "Acknowledge")}</button>}
            </td>
            <td>{target ?? "—"}</td>
            <td><span className="status" data-state={job.status === "queued" && job.startedAt ? "running" : job.status}><i aria-hidden="true" />{stateText(jobState(job), t)}</span></td>
            <td><TaskProgress job={job} t={t} /></td>
            <td>{job.startedAt ? <time dateTime={job.startedAt}>{format.format(new Date(job.startedAt))}</time> : "—"}</td>
            <td><TaskDuration job={job} /></td>
          </tr>;
        })}</tbody>
      </table>
    </div> : !unavailable && <p className="empty">{rows && attentionOnly ? t("Ingen opgaver kræver kontrol.", "No jobs need review.") : rows ? t("Ingen opgaver endnu.", "No jobs yet.") : t("Indlæser opgaver…", "Loading jobs…")}</p>}
  </section>;
}

export function Jobs({ resources, id, onSelect, onBack, backButton, backLabel, ...detailsProps }: JobDetailsProps & {
  resources: Resource[];
  id: string;
  onSelect: (id: string) => void;
  onBack: () => void;
  backButton: Ref<HTMLButtonElement>;
  backLabel: string;
}) {
  const { hosts, language, t } = detailsProps;
  const [query, setQuery] = useState("");
  const [selectedStatus, setSelectedStatus] = useState("");
  const [rows, setRows] = useState<Job[] | null>(null);
  const [pages, setPages] = useState<string[]>([]);
  const [older, setOlder] = useState("");
  const before = pages.at(-1) ?? "";
  function navigate(stack: string[]) {
    setPages(stack);
    setRows(null);
    setOlder("");
    setFailure(null);
  }
  const [failure, setFailure] = useState<unknown>(null);
  useEffect(() => {
    const controller = new AbortController();
    const params = new URLSearchParams({ view: "history", before, status: selectedStatus });
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const page = await api<Job[] | { jobs: Job[]; next: string }>("/jobs?" + params, "GET", undefined, undefined, { signal: controller.signal });
        if (!controller.signal.aborted) {
          // A management node from before dev.164 returns the original job array.
          setRows(Array.isArray(page) ? page : page.jobs);
          setOlder(Array.isArray(page) ? "" : page.next);
          setFailure(null);
        }
      } catch (error) {
        if (!controller.signal.aborted) setFailure(error);
      } finally {
        if (!controller.signal.aborted) next = setTimeout(read, 2000);
      }
    }
    void read();
    return () => { controller.abort(); clearTimeout(next); };
  }, [before, selectedStatus]);

  const byID = new Map(hosts.map(host => [host.id, host.name]));
  const vmNames = new Map(resources.filter(resource => resource.kind === "vm")
    .map(resource => [resource.hostId + "/" + resource.externalId, resource.name]));
  const containerNames = new Map(resources.filter(resource => resource.containerManaged)
    .map(resource => [resource.hostId + "/" + resource.externalId, resource.name]));
  const title = (job: Job) => {
    if (job.kind === "host.restart") return byID.get(job.hostId) ?? job.hostId;
    if (job.kind === "network.uplink.change") return job.request.device.interface;
    if (job.kind === "cluster.quorum.membership") return job.request.peerUrl ?? job.request.memberId ?? job.request.clusterId;
    if (job.kind === "cluster.quorum.provision") return byID.get(job.hostId) ?? job.request.nodeId;
    if (job.kind === "backup.verify" || job.kind === "backup.check" || job.kind === "backup.copy" || job.kind === "backup.prepare-files") return job.request.pointId;
    if (job.kind === "vm.replica.check") return resources.find(vm => vm.kind === "vm" && vm.externalId === job.request.vmId)?.name ?? job.request.vmId;
    if (job.kind === "vm.replica.network-check") return byID.get(job.hostId) ?? job.hostId;
    if (job.kind === "backup.retention") return job.request.operation === "protect" ? job.request.change.pointId : job.request.repositoryId;
    if (job.kind === "backup.create" || job.kind === "vm.filesystem.snapshot") return vmNames.get(job.hostId + "/" + job.request.vmId) ?? job.request.vmId;
    if (job.kind === "backup.restore") return job.result?.vmName ?? job.request.name ?? job.request.pointId;
    if (job.kind === "backup.restore-disk") return job.result?.diskName ?? job.request.pointId;
    if (job.kind === "update.download" || job.kind === "update.deliver") return job.result?.manifest.version ?? t("Opdateringspakke", "Update package");
    if (job.kind === "update.plan" || job.kind === "update.prepare") return job.result?.version ?? t("Nodeopdatering", "Node update");
    if (job.kind === "update.boot") return job.result?.version ?? t("Opstartopdatering", "Boot update");
    if (job.kind === "iso.delete") return job.request.path;
    if (job.kind === "storage.zfs.dataset.change") return job.request.dataset;
    if (job.kind === "storage.zfs.pool.create") return job.request.name;
    if (job.kind === "storage.local.change") return job.request.name;
    if (job.kind === "storage.multipath.path") return "/dev/" + job.request.path;
    if (job.kind === "storage.zfs.scrub") return job.result?.pool ??
      hosts.find(host => host.id === job.hostId)?.capabilities.zfs?.pools?.find(pool => pool.guid === job.request.poolGuid)?.name ??
      job.request.poolGuid;
    if (job.kind === "vm.edit")
      return job.request.name || (vmNames.get(job.hostId + "/" + job.request.vmId) ?? job.request.vmId);
    if (job.kind === "vm.power" || job.kind === "vm.disk.resize" || job.kind === "vm.disk.limits" ||
        job.kind === "vm.export" || job.kind === "vm.storage.move" || job.kind === "vm.storage.replicate" || job.kind === "vm.storage.replicate-peer")
      return vmNames.get(job.hostId + "/" + job.request.vmId) ?? job.request.vmId;
    if (job.kind === "container.change") return job.request.name ??
      containerNames.get(job.hostId + "/bbhyper/" + job.request.containerId) ?? job.request.containerId;
    return job.request.name;
  };
  const format = (value: string) => new Date(value).toLocaleString(language === "da" ? "da-DK" : "en-GB");
  const statuses = ["queued", "running", "retrying", "completed", "failed", "recovery_required", "canceled"];
  const queryText = query.trim().toLocaleLowerCase(language);
  const filtered = rows?.filter(job => (!selectedStatus || job.status === selectedStatus || (selectedStatus === "active" && outstanding(job.status))) &&
    [job.id, job.actorId, job.errorCode, title(job), jobLabel(job, t), byID.get(job.hostId)].some(value => value?.toLocaleLowerCase(language).includes(queryText)));
  return <>
    <header className="page-heading jobs-heading">
      {id && <button className="secondary" type="button" ref={backButton} onClick={onBack}>
        <span aria-hidden="true">←</span> {backLabel}
      </button>}
      <h1>{t("Opgaver", "Jobs")}</h1>
    </header>
    {rows && <PageSummary label={t("Opgavestatus", "Job status")} items={[
      {label:t("Aktive", "Active"), value:rows.filter(job => outstanding(job.status) && (job.status !== "queued" || job.startedAt)).length, icon:"pulse"},
      {label:t("I kø", "Queued"), value:rows.filter(job => job.status === "queued" && !job.startedAt).length, icon:"list"},
      {label:t("Fuldført", "Completed"), value:rows.filter(job => job.status === "completed").length, icon:"overview"},
      {label:t("Fejlet", "Failed"), value:rows.filter(job => job.status === "failed").length, icon:"alert"},
    ]} />}
    {filtered&&<StudioExplorer timeline t={t} label={t("Opgaveforløb","Job timeline")} entries={[...filtered].reverse().map(j=>({
      id:j.id,title:title(j)||jobLabel(j,t),note:format(j.createdAt),icon:"list",
      path:[{label:t("Vært","Host"),value:byID.get(j.hostId)},{label:t("Opgave","Job"),value:jobLabel(j,t)},
        {label:"Status",value:j.status}],action:t("Vis detaljer","View details"),open:()=>onSelect(j.id)
    }))}/>}
    <div className="inventory-layout jobs-layout" data-open={id !== ""}>
      <section className="surface jobs-list">
        <header className="section-heading"><h2>{t("Opgaveliste", "Job list")}</h2>
          <nav className="job-pages" aria-label={t("Opgavehistorik", "Job history")}>
            {pages.length > 1 && <button className="secondary" type="button" onClick={() => navigate([])}>{t("Nyeste", "Latest")}</button>}
            <button type="button" className="secondary" disabled={!before} onClick={() => navigate(pages.slice(0, -1))}>{t("Nyere", "Newer")}</button>
            <span aria-live="polite">{t("Side", "Page")} {pages.length + 1}</span>
            <button type="button" className="secondary" disabled={!older} onClick={() => navigate([...pages, older])}>{t("Ældre", "Older")}</button>
          </nav>
        </header>
        <div className="filters jobs-filters">
          <label><span className="sr-only">{t("Søg på denne side", "Search this page")}</span>
            <input type="search" value={query} onChange={event => setQuery(event.currentTarget.value)}
              placeholder={t("Søg på denne side…", "Search this page…")} />
          </label>
          <label><span className="sr-only">{t("Filtrér efter status", "Filter by status")}</span>
            <select value={selectedStatus} onChange={event => { setSelectedStatus(event.currentTarget.value); navigate([]); }}>
              <option value="">{t("Alle statusser", "All statuses")}</option>
              <option value="active">{t("Alle igangværende inkl. kø", "All active and queued")}</option>
              {statuses.map(status => <option key={status} value={status}>{stateText(status, t)}</option>)}
            </select>
          </label>
        </div>
        {failure !== null && <p role="alert" className="error">{errorText(failure,t)}</p>}
        <div className="table-wrap">
          <table className="resource-table">
            <thead><tr><th scope="col">{t("Oprettet", "Created")}</th><th scope="col">{t("Opgave", "Job")}</th>
              <th scope="col">{t("Vært", "Host")}</th><th scope="col">Status</th>
              <th scope="col">{t("Fremdrift", "Progress")}</th><th scope="col">{t("Varighed", "Duration")}</th></tr></thead>
            <tbody>{filtered?.map(job => {
              return <tr key={job.id} data-selected={id === job.id} data-index-label={jobLabel(job,t) + " · " + title(job)}>
                <td><time dateTime={job.createdAt}>{format(job.createdAt)}</time></td>
                <td><button className="resource-link" type="button" aria-pressed={id === job.id} onClick={() => onSelect(job.id)}>
                  <span><strong>{jobLabel(job,t)}</strong><small>{title(job)}</small></span>
                </button></td>
                <td>{job.kind === "network.portgroup.create-shared" ? t(`${job.request.hosts.length} værter`, `${job.request.hosts.length} hosts`) :
                  job.kind === "update.download" ? t("Management", "Management") : byID.get(job.hostId) ?? "—"}
                  {job.kind === "network.vxlan.change" && " / " + (byID.get(job.request.second.hostId) ?? "—")}</td>
                <td><span className="status" data-state={job.status === "queued" && job.startedAt ? "running" : job.status}><i aria-hidden="true" />{stateText(jobState(job),t)}</span></td>
                <td><TaskProgress job={job} t={t} /></td>
                <td><TaskDuration job={job} /></td>
              </tr>;
            })}</tbody>
          </table>
        </div>
        {!filtered?.length && failure === null && <p className="empty">{!rows ? t("Indlæser opgaver…", "Loading jobs…") :
          rows.length ? t("Ingen opgaver matcher filtrene.", "No jobs match the filters.") : t("Ingen opgaver endnu.", "No jobs yet.")}</p>}
      </section>
      {id && <JobDetails key={id} id={id} title={title} byID={byID} resources={resources} format={format} onSelect={onSelect} {...detailsProps} />}
    </div>
  </>;
}

function JobDetails({ id, title, byID, resources, format, hosts, language, t, canManagePortGroups, canCreateVM, canExportVM, canDeleteVM, canDeleteDisk, canDeleteISO, canResizeVMDisk, canSetVMDiskLimits, canMoveVMStorage, canMoveLiveVMStorage, canTransferVMDataDisk, canRemoveVMDataDisk, canManageZFS, canManageLocalDatastores, canManageMultipath, canManageContainers, canUsePrivilegedContainers, canManageQuorum, canManageSnapshots, canRestoreSnapshots, canExerciseReplicas, csrf, openHostUpdate, onImportExport, onSelect }: JobDetailsProps & {
  id: string;
  title: (job: Job) => string;
  byID: ReadonlyMap<string, string>;
  resources: Resource[];
  format: (value: string) => string;
  onSelect: (id: string) => void;
}) {
  const [detail, setDetail] = useState<JobDetail | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  const [resumeFailure, setResumeFailure] = useState<unknown>(null);
  const [resuming, setResuming] = useState(false);
  const [poolClose, setPoolClose] = useState<{ id: string; name: string }>();
  const [quorumApproval, setQuorumApproval] = useState("");
  useEffect(() => {
    const request = new AbortController();
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const selected = await api<JobDetail>("/jobs/" + id, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setDetail(selected);
          setFailure(null);
        }
      } catch (error) {
        if (!request.signal.aborted) setFailure(error);
      } finally {
        if (!request.signal.aborted) next = setTimeout(read, 2000);
      }
    }
    void read();
    return () => { request.abort(); clearTimeout(next); };
  }, [id]);

  const cancelEvent = detail?.events.filter(entry => entry.status === "cancel_requested" || entry.status === "cancel_rejected").at(-1);
  const storageCancelRequested = cancelEvent?.status === "cancel_requested";
  async function resume() {
    const membership = detail?.kind === "cluster.quorum.membership";
    if (membership && quorumApproval !== id) return;
    setResuming(true);
    setResumeFailure(null);
    try {
      const path = membership ? "/jobs/" + id + "/resume-quorum-membership" :
        detail?.kind === "cluster.quorum.provision" ? "/jobs/" + id + "/resume-quorum-provision" :
        detail?.kind === "vm.delete" ? "/jobs/" + id + "/resume-deletion" :
        detail?.kind === "iso.delete" ? "/jobs/" + id + "/resume-iso-deletion" :
        detail?.kind === "vm.disk.resize" ? "/jobs/" + id + "/resume-disk-resize" :
        detail?.kind === "vm.disk.limits" ? "/jobs/" + id + "/resume-disk-limits" :
        detail?.kind === "vm.edit" && detail.request.dataDiskTransfer ? "/jobs/" + id + "/resume-vm-data-disk-transfer" :
        detail?.kind === "vm.edit" && detail.request.dataDiskRemoval ? "/jobs/" + id + "/resume-vm-data-disk-removal" :
        detail?.kind === "vm.storage.move" ? "/jobs/" + id + (detail.request.live ? "/resume-vm-live-storage-move" : "/resume-vm-storage-move") :
        detail?.kind === "storage.zfs.dataset.change" ? "/jobs/" + id + "/resume-zfs-change" :
        detail?.kind === "storage.zfs.scrub" ? "/jobs/" + id + "/resume-zfs-scrub" :
        detail?.kind === "storage.zfs.pool.create" ? "/jobs/" + id + "/resume-zfs-pool-create" :
        detail?.kind === "storage.local.change" ? "/jobs/" + id + "/resume-local-datastore-change" :
        detail?.kind === "storage.multipath.path" ? "/jobs/" + id + "/resume-multipath" :
        detail?.kind === "vm.import" ? "/jobs/" + id + "/resume-vm-import" :
        detail?.kind === "vm.export" ? "/jobs/" + id + "/resume-vm-export" :
        detail?.kind === "vm.filesystem.snapshot" ? "/jobs/" + id + "/filesystem-snapshot/resume" :
        detail?.kind === "vm.filesystem.restore" ? "/jobs/" + id + "/filesystem-snapshot-restore/resume" :
        (detail?.kind === "vm.replica.check" || detail?.kind === "vm.replica.network-check") ? "/jobs/" + id + "/resume-replica-exercise" :
        detail?.kind === "container.change" ? "/jobs/" + id + "/resume-container" :
        detail?.kind === "network.portgroup.create-shared" ? "/network/shared-port-groups/jobs/" + id + "/resume" : "/network/vxlan/jobs/" + id + "/resume";
      await api(path, "POST", membership ? { confirmed: true } : undefined, csrf);
      if (membership) setQuorumApproval("");
      const current = await api<JobDetail>("/jobs/" + id);
      setDetail(previous => previous?.id === current.id ? current : previous);
    } catch (error) {
      setResumeFailure(error);
    } finally {
      setResuming(false);
    }
  }
  async function cancelLiveStorageMove() {
    if (resuming || !csrf || detail?.kind !== "vm.storage.move" || !detail.request.live) return;
    const path = "/jobs/" + detail.id;
    setResuming(true);
    setResumeFailure(null);
    try {
      await api(path + "/cancel-vm-live-storage-move", "POST", undefined, csrf);
      const current = await api<JobDetail>(path);
      setDetail(previous => previous?.id === current.id ? current : previous);
    } catch (error) {
      setResumeFailure(error);
    } finally {
      setResuming(false);
    }
  }
  async function closePoolRecovery(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (resuming || !csrf || detail?.kind !== "storage.zfs.pool.create" ||
        poolClose?.id !== detail.id || poolClose.name !== detail.request.name) return;
    setResuming(true);
    setResumeFailure(null);
    try {
      await api("/jobs/" + detail.id + "/close-zfs-pool-recovery", "POST", { confirmation: poolClose.name }, csrf);
      setDetail(await api<JobDetail>("/jobs/" + detail.id));
      setPoolClose(undefined);
    } catch (error) {
      setResumeFailure(error);
    } finally {
      setResuming(false);
    }
  }
  const poolName = (hostID: string, guid?: string) =>
    hosts.find(host => host.id === hostID)?.capabilities.zfs?.pools?.find(pool => pool.guid === guid)?.name ?? guid ?? "—";
  const fileStoreName = (hostID: string, storageId?: string) => storageId ?
    hosts.find(host => host.id === hostID)?.capabilities.vmDataStores?.find(store => store.id === storageId)?.name ?? storageId :
    t("Lokalt værtslager", "Local host storage");
  return <aside className="surface detail" aria-label={t("Opgavens forløb", "Job history")}>
    {failure !== null && <p role="alert" className="error">{errorText(failure,t)}</p>}
    {!detail && failure === null && <p className="empty" role="status">{t("Indlæser opgave…", "Loading job…")}</p>}
    {detail && <>
        <header className="section-heading"><h2>{title(detail)}</h2></header>
        <dl className="properties">
          <dt>Status</dt><dd>{stateText(jobState(detail), t)}</dd>
          {outstanding(detail.status) && <><dt>{t("Fremdrift","Progress")}</dt><dd><TaskProgress job={detail} t={t} expanded /></dd></>}
          <dt>{t("Opgave-id", "Job ID")}</dt><dd className="mono digest">{detail.id}</dd>
          {detail.actorId && <><dt>{t("Bruger-id", "User ID")}</dt><dd className="mono digest">{detail.actorId}</dd></>}
          {detail.hostId && <><dt>{t("Vært", "Host")}</dt><dd>{byID.get(detail.hostId) ?? detail.hostId}</dd></>}
          <dt>{t("Oprettet", "Created")}</dt><dd>{format(detail.createdAt)}</dd>
          {detail.startedAt && <><dt>{t("Startet", "Started")}</dt><dd>{format(detail.startedAt)}</dd></>}
          {detail.finishedAt && <><dt>{t("Afsluttet", "Finished")}</dt><dd>{format(detail.finishedAt)}</dd></>}
          {detail.startedAt && <><dt>{t("Varighed", "Duration")}</dt><dd><TaskDuration job={detail} /></dd></>}
          {detail.errorCode && <><dt>{t("Fejl", "Error")}</dt><dd>{jobErrorText(detail.errorCode, t)}</dd></>}
        </dl>
        {detail.kind === "cluster.quorum.membership" && <>
          <dl className="properties">
            <dt>{t("Handling", "Action")}</dt><dd>{jobLabel(detail, t)}</dd>
            <dt>{t("Klynge-id", "Cluster ID")}</dt><dd className="mono digest">{detail.request.clusterId}</dd>
            {(detail.result?.memberId || detail.request.memberId) && <>
              <dt>{t("Medlems-id", "Member ID")}</dt><dd className="mono">{detail.result?.memberId ?? detail.request.memberId}</dd>
            </>}
          </dl>
          {csrf && canManageQuorum && detail.request.kind === "add-learner" && detail.status === "completed" && detail.result &&
            <Suspense fallback={null}><QuorumProvision key={detail.id} source={detail} hosts={hosts} csrf={csrf} t={t}
              onQueued={onSelect} /></Suspense>}
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure, t)}</p>}
          {canManageQuorum && detail.status === "recovery_required" && <div className="quorum-membership-form">
            <label className="checkbox"><input type="checkbox" checked={quorumApproval === detail.id}
              onChange={event => setQuorumApproval(event.target.checked ? detail.id : "")} />
              {t("Jeg godkender at genoptage den gemte medlemsændring.", "I approve resuming the stored membership change.")}
            </label>
            <button type="button" className="secondary" disabled={!csrf || resuming || quorumApproval !== detail.id} onClick={resume}>
              {t("Genoptag medlemsændring", "Resume membership change")}
            </button>
          </div>}
        </>}
        {detail.kind === "cluster.quorum.provision" && <>
          <dl className="properties">
            <dt>{t("Klynge-id", "Cluster ID")}</dt><dd className="mono digest">{detail.request.clusterId}</dd>
            <dt>{t("Medlems-id", "Member ID")}</dt><dd className="mono">{detail.request.memberId}</dd>
            <dt>{t("Peervært", "Peer host")}</dt><dd className="mono digest">{detail.request.peerUrl}</dd>
            {detail.result?.ready && <><dt>{t("Tjenestestatus", "Service status")}</dt>
              <dd>{t("Klar og bekræftet", "Ready and confirmed")}</dd></>}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canManageQuorum && detail.status === "recovery_required" && <button type="button" className="secondary"
            disabled={!csrf || resuming} onClick={resume}>{t("Genoptag klargøring", "Resume provisioning")}</button>}
        </>}
        {(detail.kind === "vm.create" || detail.kind === "vm.create-with-media") && detail.request.storagePlacement &&
          <dl className="properties">
            <dt>{t("Lagerpolitik", "Storage policy")}</dt>
            <dd>{detail.request.storagePlacement.policy.name} · {t("revision", "revision")} {detail.request.storagePlacement.policy.revision}</dd>
            <dt>{t("OpenZFS-pulje", "OpenZFS pool")}</dt>
            <dd>{hosts.find(host => host.id === detail.hostId)?.capabilities.zfs?.pools?.find(pool =>
              pool.guid === detail.request.storagePlacement?.poolGuid)?.name ?? detail.request.storagePlacement.poolGuid}</dd>
          </dl>}
        {detail.kind === "vm.export" && <>
          <dl className="properties">
            <dt>VM UUID</dt><dd className="mono">{detail.request.vmId}</dd>
            {detail.result && <>
              <dt>{t("Arkivstørrelse", "Archive size")}</dt>
              <dd>{detail.result.bytes.toLocaleString(language === "da" ? "da-DK" : "en-GB")} {t("byte", "bytes")}</dd>
              <dt>SHA-256</dt><dd className="mono digest">{detail.result.sha256}</dd>
            </>}
          </dl>
          {canExportVM && detail.status === "completed" && detail.result && <div className="vm-form-actions">
            <a href={"/api/v1/jobs/" + detail.id + "/export.ova"} download>{t("Hent OVA", "Download OVA")}</a>
            {canCreateVM && onImportExport && hosts.some(host =>
              host.id === detail.hostId && host.status === "reachable" && host.capabilities.vmExportImport) &&
              <button type="button" className="secondary" onClick={() => onImportExport(detail.hostId, detail.id)}>
                {t("Importér som ny VM", "Import as a new VM")}
              </button>}
          </div>}
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canExportVM && detail.status === "recovery_required" &&
            <button type="button" className="secondary" disabled={!csrf || resuming} onClick={resume}>
              {t("Genoptag VM-eksport", "Resume VM export")}
            </button>}
        </>}
        {detail.kind === "vm.import" && <>
          <dl className="properties">
            <dt>{t("Kildedisk", "Source disk")}</dt><dd className="digest">{detail.request.source.name}</dd>
            <dt>{t("Mållager", "Destination storage")}</dt>
            <dd>{fileStoreName(detail.hostId, detail.result?.systemDiskStorageId ?? detail.request.systemDiskStorageId)}</dd>
            {detail.request.source.recovery && <>
              <dt>{t("Tidligere VM-id", "Previous VM ID")}</dt><dd className="mono digest">{detail.request.source.recovery.vmId}</dd>
              <dt>{t("Netværk efter gendannelse", "Network after recovery")}</dt><dd>{t("Frakoblet", "Disconnected")}</dd>
            </>}
            {detail.request.source.export?.hostId && <>
              <dt>{t("Eksportvært", "Export host")}</dt>
              <dd>{hosts.find(host => host.id === detail.request.source.export?.hostId)?.name ?? detail.request.source.export.hostId}</dd>
            </>}
            <dt>{t("Virtuel kapacitet", "Virtual capacity")}</dt>
            <dd>{(detail.result?.virtualBytes ?? detail.request.source.virtualBytes).toLocaleString(language === "da" ? "da-DK" : "en-GB")} {t("byte", "bytes")}</dd>
            <dt>{t("Diskcontroller", "Disk controller")}</dt><dd>{detail.request.diskBus === "sata" ? "SATA" : "VirtIO"}</dd>
            <dt>Firmware</dt><dd>{detail.request.guestFirmware?.mode === "uefi" ? "UEFI" : "BIOS"}</dd>
            {(detail.request.networkVlan || detail.request.additionalNetworks?.length) ? <>
              <dt>{t("Destinationsnetværk", "Destination networks")}</dt>
              <dd><ul className="vm-network-addresses">
                {!!detail.request.networkVlan && <li>VIF #0 · VLAN {detail.request.networkVlan}</li>}
                {detail.request.additionalNetworks?.map(({slot, vlan}) => <li key={slot}>
                  VIF #{slot} · {vlan ? "VLAN " + vlan : t("Frakoblet", "Disconnected")}
                </li>)}
              </ul></dd>
            </> : null}
            {detail.result && <><dt>VM UUID</dt><dd className="mono">{detail.result.vmId}</dd></>}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canCreateVM && (!detail.request.source.recovery || canRestoreSnapshots) && detail.status === "recovery_required" &&
            <button type="button" className="secondary" disabled={!csrf || resuming} onClick={resume}>
              {detail.request.source.recovery ? t("Genoptag gendannelse", "Resume recovery") : t("Genoptag VM-import", "Resume VM import")}
            </button>}
        </>}
        {detail.kind === "vm.power" && <dl className="properties">
          <dt>{t("Handling", "Action")}</dt><dd>{jobLabel(detail,t)}</dd>
        </dl>}
        {detail.kind === "vm.edit" && <dl className="properties">
          <dt>VM UUID</dt><dd className="mono">{detail.request.vmId}</dd>
          {detail.request.dataDiskGiB !== undefined ? <>
            <dt>{t("Datadiskens kapacitet", "Data disk capacity")}</dt><dd>{detail.request.dataDiskGiB} GiB</dd>
          </> : detail.request.dataDiskController !== undefined ? <>
            <dt>{t("Live-tilslutning af datadiske", "Live data disk attachment")}</dt>
            <dd>{detail.request.dataDiskController ? t("Klargør", "Prepare") : t("Fjern klargøring", "Remove preparation")}</dd>
          </> : detail.request.dataDiskConnection ? <>
            <dt>{t("Datadiskens id", "Data disk ID")}</dt>
            <dd className="mono">{detail.request.dataDiskConnection.diskId}</dd>
          </> : detail.request.dataDiskTransfer ? <>
            <dt>{t("Kilde-VM", "Source VM")}</dt><dd className="mono">{detail.request.dataDiskTransfer.sourceVmId}</dd>
            <dt>{t("Datadiskens id", "Data disk ID")}</dt><dd className="mono">{detail.request.dataDiskTransfer.diskId}</dd>
          </> : detail.request.dataDiskRemoval ? <>
            <dt>{t("VM-navn", "VM name")}</dt><dd>{detail.request.dataDiskRemoval.confirmName}</dd>
            <dt>{t("Datadiskens id", "Data disk ID")}</dt><dd className="mono">{detail.request.dataDiskRemoval.diskId}</dd>
          </> : detail.request.memoryTargetMiB !== undefined ? <>
            <dt>{t("Mål for RAM", "RAM target")}</dt><dd>{detail.request.memoryTargetMiB} MiB</dd>
          </> : detail.request.networkRateOnly ? <>
            <dt>{t("Netkort", "Adapter")}</dt><dd>VIF #{detail.request.networkAdapterSlot ?? 0}</dd>
            <dt>{t("Udgående netværksgrænse", "Outbound network limit")}</dt>
            <dd>{detail.request.networkEgressKBps ? `${detail.request.networkEgressKBps} kB/s` : t("Ubegrænset", "Unlimited")}</dd>
          </> : detail.request.networkPolicyOnly && detail.request.guestPolicy ? <>
            <dt>{t("Netkort", "Adapter")}</dt><dd>VIF #{detail.request.networkAdapterSlot ?? 0}</dd>
            <dt>{t("Tilladte kilde-IP’er", "Allowed source IPs")}</dt>
            <dd>{detail.request.guestPolicy.allowedIPs.join(", ") || t("Alle", "All")}</dd>
            <dt>{t("Trafikregler", "Traffic rules")}</dt><dd>{detail.request.guestPolicy.rules.length}</dd>
          </> : <>
            <dt>vCPU</dt><dd>{detail.request.vcpus}</dd>
            {detail.request.startPolicy && <>
              <dt>{t("Automatisk værtsopstart", "Automatic start at host boot")}</dt>
              <dd>{detail.request.startPolicy.autostart ? t("Aktiveret", "Enabled") : t("Deaktiveret", "Disabled")}</dd>
              <dt>{t("Startforsinkelse", "Start delay")}</dt><dd>{detail.request.startPolicy.delaySeconds} s</dd>
            </>}
            {detail.request.nicModel && <><dt>{t("Netkorttype", "NIC model")}</dt><dd>{nicModelLabel(detail.request.nicModel)}</dd></>}
            {detail.request.cpuPolicy && <>
              <dt>{t("CPU-vægt", "CPU weight")}</dt><dd>{detail.request.cpuPolicy.weight}</dd>
              <dt>{t("CPU-loft", "CPU cap")}</dt><dd>{detail.request.cpuPolicy.quotaPercent > 0 ?
                String(detail.request.cpuPolicy.quotaPercent) + "%" : t("Ubegrænset", "Unlimited")}</dd>
            </>}
            {detail.request.cpuTopology && <>
              <dt>{t("Sokler × kerner × tråde", "Sockets × cores × threads")}</dt>
              <dd>{detail.request.cpuTopology.sockets ?
                `${detail.request.cpuTopology.sockets} × ${detail.request.cpuTopology.cores} × ${detail.request.cpuTopology.threads}` : t("Automatisk", "Automatic")}</dd>
            </>}
            <dt>RAM</dt><dd>{detail.request.memoryMiB} MiB</dd>
            <dt>{t("Portgruppe", "Port group")}</dt><dd>{detail.request.networkVlan || t("Frakoblet", "Disconnected")}</dd>
            {detail.request.storagePolicy && <><dt>{t("Lagerpolitik", "Storage policy")}</dt>
              <dd>{detail.request.storagePolicy.placement?.policy.name ?? t("Fjern tilknytning", "Remove assignment")}</dd></>}
          </>}
          {detail.result?.revision && <><dt>{t("Konfigurationsrevision", "Configuration revision")}</dt><dd className="mono digest">{detail.result.revision}</dd></>}
        </dl>}
        {detail.kind === "vm.edit" && detail.status === "recovery_required" &&
          (detail.request.dataDiskTransfer && canTransferVMDataDisk || detail.request.dataDiskRemoval && canRemoveVMDataDisk) &&
          <div className="vm-power-actions">
            {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure, t)}</p>}
            <button type="button" className="secondary" disabled={!csrf || resuming} onClick={resume}>
              {detail.request.dataDiskRemoval ? t("Genoptag sletning af datadisk", "Resume data disk deletion") :
                t("Genoptag diskoverdragelsen", "Resume disk transfer")}
            </button>
          </div>}
        {detail.kind === "vm.delete" && <>
          <dl className="properties">
            <dt>VM UUID</dt><dd className="mono">{detail.request.vmId}</dd>
            <dt>{t("Valg for VM-diske", "VM disk policy")}</dt>
            <dd>{detail.request.diskPolicy === "delete" ? t("Slet disk og lokal tilstand", "Delete disk and local state") : t("Behold disk", "Keep disk")}</dd>
            {detail.result && <>
              <dt>{t("Systemdisk", "System disk")}</dt>
              <dd>{detail.result.disk === "retained" ? t("Bevaret", "Retained") : detail.result.disk === "removed" ?
                t("Slettet", "Deleted") : t("Ingen disk fundet", "No disk found")}</dd>
              {Boolean(detail.result.dataDiskCount) && <>
                <dt>{t("Datadiske", "Data disks")}</dt>
                <dd>{detail.result.dataDiskCount} · {detail.request.diskPolicy === "delete" ? t("Slettet", "Deleted") : t("Bevaret", "Retained")}</dd>
              </>}
              {detail.result.diskPath && <><dt>{t("Sti på værten", "Path on host")}</dt><dd className="mono digest">{detail.result.diskPath}</dd></>}
              {detail.result.diskDataset && <><dt>OpenZFS</dt><dd className="mono digest">{detail.result.diskDataset}</dd></>}
              {detail.result.diskStorageId && <><dt>{t("Lokalt lager", "Local datastore")}</dt><dd>
                {hosts.find(item => item.id === detail.hostId)?.capabilities.vmDataStores?.find(store => store.id === detail.result?.diskStorageId)?.name ??
                  detail.result.diskStorageId}
              </dd></>}
            </>}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canDeleteVM && (detail.request.diskPolicy === "keep" || canDeleteDisk) && detail.status === "recovery_required" &&
            <button type="button" className="secondary" disabled={resuming || !csrf} onClick={resume}>
              {t("Genoptag sletningen", "Resume deletion")}
            </button>}
        </>}
        {detail.kind === "vm.storage.replicate-peer" && <dl className="properties">
          <dt>{t("Målvært", "Destination host")}</dt><dd>{byID.get(detail.request.destinationHostId) ?? detail.request.destinationHostId}</dd>
          <dt>{t("Mållager", "Destination datastore")}</dt><dd>
            {hosts.find(host => host.id === detail.request.destinationHostId)?.capabilities.vmDataStores
              ?.find(store => store.id === detail.request.destinationStoreId)?.name ?? detail.request.destinationStoreId}</dd>
          {detail.result && <>
            <dt>{t("Kildetidspunkt", "Source time")}</dt><dd>{format(detail.result.sourcePoint.capturedAt)}</dd>
            <dt>{t("Manifestets SHA-256", "Manifest SHA-256")}</dt><dd className="mono">{detail.result.sourcePoint.manifestSha256}</dd>
          </>}
          {detail.result?.receipt && <>
            <dt>{t("Bekræftet af målvært", "Confirmed by destination")}</dt><dd>{format(detail.result.receipt.confirmedAt)}</dd>
            <dt>{t("Overførsel", "Transfer")}</dt><dd>{detail.result.receipt.basePointId ? t("Inkrementel", "Incremental") : t("Fuld", "Full")}
              {" · " + new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB").format(detail.result.receipt.bytesReceived) + " B"}</dd>
          </>}
        </dl>}
        {detail.kind === "vm.storage.replicate" && <dl className="properties">
          <dt>{detail.request.destinationStoreId ? t("Mållager", "Destination datastore") : t("Målpulje", "Destination pool")}</dt>
          <dd>{detail.request.destinationStoreId ?
            hosts.find(host => host.id === detail.hostId)?.capabilities.vmDataStores
              ?.find(store => store.id === detail.request.destinationStoreId)?.name ?? detail.request.destinationStoreId :
            hosts.find(host => host.id === detail.hostId)?.capabilities.zfs?.pools
              ?.find(pool => pool.guid === detail.request.destinationPoolGuid)?.name ?? detail.request.destinationPoolGuid}</dd>
          {detail.result && <>
            <dt>{t("Kildetidspunkt", "Source time")}</dt><dd>{format(detail.result.capturedAt)}</dd>
            {"streamBytes" in detail.result ? <>
              <dt>{t("Overførsel", "Transfer")}</dt><dd>{detail.result.reused ? t("Punkt genbrugt", "Point reused") :
                (detail.result.incremental ? t("Inkrementel", "Incremental") : t("Fuld", "Full")) + " · " +
                new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB").format(detail.result.streamBytes) + " B"}</dd>
            </> : <>
              <dt>{t("Kørsel", "Capture")}</dt><dd>{detail.result.live ? t("Under drift", "Live") : t("Ved stoppet VM", "While stopped")}</dd>
              <dt>{t("Diskkopiering", "Disk copy")}</dt><dd>{t(
                `${detail.result.fullDisks} fulde · ${detail.result.incrementalDisks} inkrementelle`,
                `${detail.result.fullDisks} full · ${detail.result.incrementalDisks} incremental`)}</dd>
              <dt>{t("Nye komprimerede blokke", "New compressed blocks")}</dt><dd>{detail.result.reused ?
                t("Punkt genbrugt", "Point reused") :
                new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB").format(detail.result.chunkWrittenBytes) + " B"}</dd>
              <dt>{t("Replika-id", "Replica ID")}</dt><dd className="mono">{detail.result.replicaId}</dd>
              <dt>{t("Manifestets SHA-256", "Manifest SHA-256")}</dt><dd className="mono">{detail.result.manifestSha256}</dd>
            </>}
          </>}
        </dl>}
        {detail.kind === "vm.disk.resize" && <>
          <dl className="properties">
            <dt>VM UUID</dt><dd className="mono">{detail.request.vmId}</dd>
            {detail.request.dataDiskId && <><dt>{t("Datadiskens id", "Data disk ID")}</dt>
              <dd className="mono">{detail.request.dataDiskId}</dd></>}
            <dt>{t("Ønsket størrelse", "Requested size")}</dt><dd>{detail.request.diskGiB} GiB</dd>
            {detail.status === "completed" && detail.result && <>
              <dt>{t("Bekræftet størrelse", "Verified size")}</dt><dd>{detail.result.diskGiB} GiB</dd>
            </>}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canResizeVMDisk && detail.status === "recovery_required" &&
            <button type="button" className="secondary" onClick={resume} disabled={!csrf || resuming}>
              {t("Genoptag diskudvidelse", "Resume disk expansion")}
            </button>}
        </>}
        {detail.kind === "vm.disk.limits" && <>
          <dl className="properties">
            <dt>VM UUID</dt><dd className="mono">{detail.request.vmId}</dd>
            <DiskLimitValues limits={detail.result?.diskLimits ?? detail.request.diskLimits} t={t} />
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canSetVMDiskLimits && detail.status === "recovery_required" &&
            <button type="button" className="secondary" onClick={resume} disabled={!csrf || resuming}>
              {t("Genoptag ændring af I/O-grænser", "Resume disk I/O limit change")}
            </button>}
        </>}
        {detail.kind === "vm.storage.move" && <>
          <dl className="properties">
            {detail.request.dataDiskId && <>
              <dt>{t("Datadisk", "Data disk")}</dt><dd className="mono">{detail.request.dataDiskId}</dd>
            </>}
            <dt>{t("Kildelager", "Source storage")}</dt>
            <dd>{detail.request.sourcePoolGuid ? poolName(detail.hostId, detail.request.sourcePoolGuid) :
              fileStoreName(detail.hostId, detail.request.sourceStorageId)}</dd>
            <dt>{t("Mållager", "Destination storage")}</dt>
            <dd>{detail.request.destinationStorageId ? fileStoreName(detail.hostId, detail.request.destinationStorageId) :
              detail.result ? poolName(detail.hostId, detail.result.destination.poolGuid) :
              detail.request.destinationPoolGuid ? poolName(detail.hostId, detail.request.destinationPoolGuid) :
              t("Automatisk valg", "Automatic selection")}</dd>
            {detail.result && <>
              <dt>{t("Kilde", "Source")}</dt>
              <dd>{detail.result.sourceReleased ? t("Pladsen er frigivet", "Capacity released") : t("Bevaret", "Retained")}</dd>
            </>}
          </dl>
          {detail.request.live && storageCancelRequested && !["completed", "canceled", "failed"].includes(detail.status) &&
            <p role="status">{t("Annullering afventer værtens bekræftelse.", "Cancellation is awaiting confirmation from the host.")}</p>}
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          <div className="vm-power-actions">
            {(detail.request.live ? canMoveLiveVMStorage : canMoveVMStorage) && detail.status === "recovery_required" &&
              <button type="button" className="secondary" onClick={resume} disabled={!csrf || resuming}>
                {storageCancelRequested ? t("Genoptag oprydning", "Resume cleanup") : t("Genoptag diskflytning", "Resume disk move")}
              </button>}
            {canMoveLiveVMStorage && detail.request.live && !storageCancelRequested && cancelEvent?.status !== "cancel_rejected" && !detail.result &&
              ["queued", "running", "retrying", "recovery_required"].includes(detail.status) &&
              <button type="button" className="secondary" onClick={cancelLiveStorageMove} disabled={!csrf || resuming}>
                {t("Annullér liveflytning", "Cancel live move")}
              </button>}
          </div>
        </>}
        {detail.kind === "container.change" && <>
          <dl className="properties">
            <dt>{t("Handling", "Action")}</dt><dd>{jobLabel(detail,t)}</dd>
            <dt>Container UUID</dt><dd className="mono">{detail.request.containerId}</dd>
            {detail.request.template && <><dt>{t("Skabelon", "Template")}</dt><dd>{detail.request.template}</dd></>}
            {detail.result && <><dt>{t("Containertilstand", "Container state")}</dt><dd>{stateText(detail.result.state,t)}</dd></>}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canManageContainers && (!detail.request.targetPrivileged || canUsePrivilegedContainers) && detail.status === "recovery_required" &&
            <button type="button" className="secondary" disabled={resuming || !csrf} onClick={resume}>
              {t("Genoptag containeropgaven", "Resume container job")}
            </button>}
        </>}
        {detail.kind === "storage.multipath.path" && <>
          <dl className="properties">
            <dt>{t("Sti", "Path")}</dt><dd className="mono">/dev/{detail.request.path}</dd>
            <dt>{t("LUN-identitet", "LUN identity")}</dt><dd className="mono">{detail.request.wwid}</dd>
            {detail.result && <>
              <dt>{t("Bekræftet tilstand", "Verified state")}</dt>
              <dd>{detail.result.dmState === "active" ? t("Aktiv", "Active") : t("Ude af drift", "Out of service")}</dd>
            </>}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canManageMultipath && detail.status === "recovery_required" &&
            <button type="button" className="secondary" onClick={resume} disabled={!csrf || resuming}>
              {t("Genoptag ændring af SAN-sti", "Resume SAN path change")}
            </button>}
        </>}
        {detail.kind === "storage.zfs.dataset.change" && <>
          <dl className="properties">
            <dt>{t("Datasæt", "Dataset")}</dt><dd className="mono">{detail.request.dataset}</dd>
            {detail.request.action === "snapshot" ?
              <><dt>Snapshot</dt><dd className="mono">{detail.result?.snapshot || detail.request.snapshot}</dd></> :
              <><dt>{t("Komprimering", "Compression")}</dt><dd>{detail.request.previousCompression} → {detail.request.compression}</dd></>}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canManageZFS && detail.status === "recovery_required" &&
            <button type="button" className="secondary" disabled={!csrf || resuming} onClick={resume}>
              {t("Genoptag ZFS-opgaven", "Resume ZFS job")}
            </button>}
        </>}
        {detail.kind === "storage.zfs.scrub" && <>
          <dl className="properties">
            <dt>{t("ZFS-pulje", "ZFS pool")}</dt><dd className="mono">{title(detail)}</dd>
            <dt>{t("Puljens GUID", "Pool GUID")}</dt><dd className="mono">{detail.request.poolGuid}</dd>
          </dl>
          {detail.result && <ScrubProperties status={detail.result} language={language} t={t} />}
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canManageZFS && detail.status === "recovery_required" &&
            <button type="button" className="secondary" disabled={!csrf || resuming} onClick={resume}>
              {t("Genoptag scrubopgaven", "Resume scrub job")}
            </button>}
        </>}
        {detail.kind === "storage.local.change" && <>
          <dl className="properties">
            <dt>{t("Lokalt lager", "Local datastore")}</dt><dd>{detail.request.name}</dd>
            {detail.result?.filesystem && <>
              <dt>{t("Filsystem", "Filesystem")}</dt><dd>{detail.result.filesystem.type ?? "ext4"}</dd>
              <dt>UUID</dt><dd className="mono">{detail.result.filesystem.uuid}</dd>
            </>}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure, t)}</p>}
          {canManageLocalDatastores && detail.status === "recovery_required" &&
            <button type="button" className="secondary" disabled={!csrf || resuming} onClick={resume}>
              {t("Genoptag lagerændringen", "Resume datastore change")}
            </button>}
        </>}
        {detail.kind === "storage.zfs.pool.create" && <>
          <dl className="properties">
            <dt>{t("ZFS-pulje", "ZFS pool")}</dt><dd className="mono">{detail.request.name}</dd>
            <dt>{t("Diskopsætning", "Disk layout")}</dt><dd>{poolLayoutLabel(detail.request.layout,t)}</dd>
            <dt>{t("Valgte diske", "Selected disks")}</dt><dd>{detail.request.disks.length}</dd>
            {detail.result?.poolGuid && <><dt>{t("Puljens GUID", "Pool GUID")}</dt><dd className="mono">{detail.result.poolGuid}</dd></>}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canManageZFS && detail.status === "recovery_required" && <>
            <button type="button" className="secondary" disabled={!csrf || resuming} onClick={resume}>
              {t("Genoptag puljeoprettelsen", "Resume pool creation")}
            </button>
            <form className="fields" onSubmit={closePoolRecovery}>
              <p className="field-note full">{t("Afslut jobbet efter manuel kontrol af puljen og diskene for at frigive jobkøen på værten.",
                "Close the job after checking the pool and disks manually to release the host queue.")}</p>
              <label>{t("Bekræft puljens navn", "Confirm pool name")}
                <input value={poolClose?.id === detail.id ? poolClose.name : ""}
                  disabled={!csrf || resuming} required maxLength={63}
                  onChange={event => setPoolClose({ id: detail.id, name: event.target.value })} />
              </label>
              <div className="vm-form-actions full">
                <button type="submit" className="secondary"
                  disabled={!csrf || resuming || poolClose?.id !== detail.id || poolClose.name !== detail.request.name}>
                  {t("Afslut ubekræftet job", "Close unconfirmed job")}
                </button>
              </div>
            </form>
          </>}
        </>}
        {(detail.kind === "update.download" || detail.kind === "update.deliver") && <dl className="properties">
          <dt>{t("Manifest-id", "Manifest ID")}</dt><dd className="mono digest">{detail.request.manifestId}</dd>
          {detail.result && <>
            <dt>{t("Version", "Version")}</dt><dd>{detail.result.manifest.version}</dd>
            <dt>{t("Pakke", "Package")}</dt><dd>{detail.result.reused ? t("Verificeret cachekopi genbrugt", "Verified cached copy reused") :
              detail.kind === "update.deliver" ? t("Modtaget og verificeret på noden", "Received and verified on the node") : t("Hentet og verificeret", "Downloaded and verified")}</dd>
          </>}
        </dl>}
        {(detail.kind === "update.plan" || detail.kind === "update.prepare") && <dl className="properties">
          <dt>{t("Node", "Node")}</dt><dd>{byID.get(detail.hostId) ?? detail.hostId}</dd>
          <dt>{t("Plan-id", "Plan ID")}</dt><dd className="mono digest">{detail.result?.planId || detail.request.expectedPlan || "—"}</dd>
          {detail.status === "completed" && detail.result && <>
            <dt>{t("Versioner", "Versions")}</dt><dd>{detail.result.installedVersion} → {detail.result.version}</dd>
            <dt>{t("Konfiguration til gennemgang", "Configuration to review")}</dt>
            <dd>{detail.result.reviewConfig.length ? detail.result.reviewConfig.join(", ") : "—"}</dd>
            {detail.result.prepared && <><dt>{t("Backup", "Backup")}</dt><dd>{t("Klargjort på noden", "Prepared on the node")}</dd></>}
          </>}
        </dl>}
        {detail.kind === "update.boot" && <dl className="properties">
          <dt>{t("Node", "Node")}</dt><dd>{byID.get(detail.hostId) ?? detail.hostId}</dd>
          <dt>{t("Plan-id", "Plan ID")}</dt><dd className="mono digest">{detail.request.planId}</dd>
          {detail.status === "completed" && detail.result?.version && <><dt>{t("Version", "Version")}</dt><dd>{detail.result.version}</dd></>}
        </dl>}
        {detail.kind === "backup.verify" && <dl className="properties">
          <dt>{t("Gendannelsespunkt", "Recovery point")}</dt><dd className="mono">{detail.request.pointId}</dd>
          <dt>{t("Manifestets SHA-256", "Manifest SHA-256")}</dt><dd className="mono digest">{detail.request.manifestSha256}</dd>
          {detail.result && <><dt>{t("Kontrollerede filer", "Verified files")}</dt><dd>{detail.result.files}</dd></>}
        </dl>}
        {detail.kind === "backup.create" && <dl className="properties">
          <dt>{t("Kilde-VM", "Source VM")}</dt><dd className="mono">{detail.request.vmId}</dd>
          <dt>{t("Backupmål", "Backup repository")}</dt><dd className="mono">{detail.request.repositoryId}</dd>
          {detail.result && <><dt>{t("Gendannelsespunkt", "Recovery point")}</dt><dd className="mono">{detail.result.pointId}</dd></>}
        </dl>}
        {detail.kind === "vm.filesystem.snapshot" && <>
          <dl className="properties">
            <dt>{t("Kilde-VM", "Source VM")}</dt><dd>{title(detail)}</dd>
            <dt>{t("Bevarede generationer", "Generations kept")}</dt><dd>{detail.request.keep}</dd>
            {detail.result && <><dt>Snapshot</dt><dd className="mono">{detail.result.snapshot}</dd></>}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure, t)}</p>}
          {canManageSnapshots && detail.status === "recovery_required" && <button className="secondary" type="button"
            disabled={!csrf || resuming} onClick={resume}>{t("Genoptag snapshotkørsel", "Resume snapshot run")}</button>}
        </>}
        {detail.kind === "vm.filesystem.restore" && <>
          <dl className="properties">
            <dt>{t("Kilde-VM", "Source VM")}</dt><dd className="mono">{detail.request.sourceVmId}</dd>
            <dt>{t("Snapshotgeneration", "Snapshot generation")}</dt><dd className="mono">{detail.request.generationId}</dd>
            <dt>{detail.request.replaceOperationId ? t("Eksisterende VM","Existing VM") : t("Ny VM", "New VM")}</dt><dd>{detail.request.name} · <code>{detail.request.vmId}</code></dd>
            <dt>{t("Destinationsnetværk", "Destination network")}</dt><dd>{detail.request.replaceOperationId ? t("Uændret", "Unchanged") : t("Frakoblet", "Disconnected")}</dd>
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure, t)}</p>}
          {canRestoreSnapshots && (!detail.request.replaceOperationId || canDeleteDisk) && detail.status === "recovery_required" && <button className="secondary" type="button"
            disabled={!csrf || resuming} onClick={resume}>{t("Genoptag gendannelse", "Resume restore")}</button>}
        </>}
        {detail.kind === "backup.restore" && <dl className="properties">
          <dt>{t("Gendannelsespunkt", "Recovery point")}</dt><dd className="mono">{detail.request.pointId}</dd>
          <dt>{t("Destinationsnetværk", "Destination network")}</dt><dd>{detail.request.networkVlan ? `VLAN ${detail.request.networkVlan}` : t("Frakoblet", "Disconnected")}</dd>
          {detail.result && <><dt>{t("Gendannet VM", "Restored VM")}</dt><dd>{detail.result.vmName} · <code>{detail.result.vmId}</code></dd></>}
        </dl>}
        {detail.kind === "backup.restore-disk" && <dl className="properties">
          <dt>{t("Gendannelsespunkt", "Recovery point")}</dt><dd className="mono">{detail.request.pointId}</dd>
          <dt>{t("Disk", "Disk")}</dt><dd>{detail.request.diskId ?? t("Systemdisk", "System disk")}</dd>
          <dt>{t("Destination", "Destination")}</dt><dd>{detail.result?.storageName ?? detail.request.storageId ?? t("Diskimport på værten", "Disk import on host")}</dd>
          {detail.result && <><dt>{t("Gendannet fil", "Restored file")}</dt><dd className="mono">
            {detail.result.directory ? detail.result.directory + "/" + detail.result.diskName : detail.result.diskName}</dd></>}
        </dl>}
        {detail.kind === "backup.check" && <dl className="properties">
          <dt>{t("Gendannelsespunkt", "Recovery point")}</dt><dd className="mono">{detail.request.pointId}</dd>
          <dt>{t("Tidsgrænse", "Timeout")}</dt><dd>{detail.request.timeoutSeconds} s</dd>
          {detail.result && <><dt>{t("Testrapport", "Test report")}</dt><dd className="mono">{detail.result.id}</dd></>}
        </dl>}
        {detail.kind === "vm.replica.check" && <>
          <dl className="properties">
            <dt>{t("Gendannelsespunkt", "Recovery point")}</dt><dd className="mono">{detail.request.pointId}</dd>
            <dt>{t("Tidsgrænse", "Timeout")}</dt><dd>{detail.request.timeoutSeconds} s</dd>
          </dl>
          {detail.result && <ReplicaExerciseReport result={detail.result} t={t} />}
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canExerciseReplicas && detail.status === "recovery_required" &&
            <button type="button" className="secondary" disabled={resuming || !csrf} onClick={resume}>
              {t("Genoptag øvelse", "Resume exercise")}
            </button>}
        </>}
        {detail.kind === "vm.replica.network-check" && <>
          <dl className="properties">
            <dt>{t("VM’er", "VMs")}</dt><dd>{detail.request.vms.length}</dd>
            <dt>{t("Målt RPO", "Measured RPO")}</dt><dd>{detail.result?.actualRpoSeconds !== undefined ? detail.result.actualRpoSeconds + " s" : "—"}</dd>
            <dt>{t("Målt RTO", "Measured RTO")}</dt><dd>{detail.result?.actualRtoSeconds !== undefined ? detail.result.actualRtoSeconds + " s" : "—"}</dd>
          </dl>
          <ol className="recovery-plan-vms">{detail.request.vms.map((vm, index) => {
            const result = detail.result?.steps?.[index];
            const host = detail.request.destinationHosts?.[index];
            return <li key={vm.vmId}>
              <strong>{resources.find(item => item.kind === "vm" && item.externalId === vm.vmId)?.name ?? vm.vmId}</strong>
              {host && <small>{byID.get(host) ?? host}</small>}
              <small>{vm.segment} · {vm.ipv4}{result?.addressVerified ? " · " + t("Adresse bekræftet", "Address verified") : ""}</small>
              {result?.errorCode && <small>{errorText(new RequestError(409, result.errorCode), t)}</small>}
              {result?.result && <ReplicaExerciseReport result={result.result} t={t} />}
            </li>;
          })}</ol>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canExerciseReplicas && detail.status === "recovery_required" &&
            <button type="button" className="secondary" disabled={resuming || !csrf} onClick={resume}>
              {t("Genoptag øvelse", "Resume exercise")}
            </button>}
        </>}
        {detail.kind === "backup.copy" && <dl className="properties">
          <dt>{t("Gendannelsespunkt", "Recovery point")}</dt><dd className="mono">{detail.request.pointId}</dd>
          <dt>{t("Manifestets SHA-256", "Manifest SHA-256")}</dt><dd className="mono digest">{detail.request.manifestSha256}</dd>
          <dt>{t("Kopimål", "Copy destination")}</dt><dd className="mono">{detail.request.destinationRepositoryId}</dd>
          {detail.result && <><dt>{t("Verificerede filer", "Verified files")}</dt><dd>{detail.result.files}</dd></>}
        </dl>}
        {detail.kind === "backup.retention" && <dl className="properties">
          <dt>{t("Backupmål", "Repository")}</dt><dd className="mono">{detail.request.repositoryId}</dd>
          {detail.request.operation === "apply" && <><dt>{t("Godkendt forhåndsvisning", "Approved preview")}</dt><dd className="mono digest">{detail.request.run.planId}</dd></>}
          {detail.request.operation === "protect" && <><dt>{t("Gendannelsespunkt", "Recovery point")}</dt><dd className="mono">{detail.request.change.pointId}</dd></>}
          {detail.result?.operation === "apply" && <><dt>{t("Udløbne punkter", "Expired points")}</dt><dd>{detail.result.expiredCount}</dd></>}
          {detail.result?.collection && <><dt>{t("Frigivne blokke", "Reclaimed blocks")}</dt><dd>{detail.result.collection.removedChunks}</dd></>}
        </dl>}
        {detail.kind === "host.restart" && detail.result?.newBootId && <dl className="properties">
          <dt>{t("Bekræftet ny opstart", "Confirmed new boot")}</dt><dd className="mono">{detail.result.newBootId}</dd>
        </dl>}
        {(detail.kind === "vm.create" || detail.kind === "vm.create-with-media" || detail.kind === "vm.finish-installation" ||
          detail.kind === "vm.power") && detail.result && <dl className="properties">
          <dt>VM UUID</dt><dd className="mono">{detail.result.id}</dd>
          <dt>{t("VM-tilstand", "VM state")}</dt><dd>{stateText(detail.result.state,t)}</dd>
        </dl>}
        {detail.kind === "network.vxlan.change" && <>
          <dl className="properties">
            {[detail.request.first, detail.request.second].map(end => <Fragment key={end.hostId}>
              <dt>{byID.get(end.hostId) ?? end.hostId}</dt>
              <dd>VLAN {end.vlan} · {(end.after ?? end.before)?.local}</dd>
            </Fragment>)}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canManagePortGroups && detail.status === "recovery_required" &&
            <button type="button" className="secondary" onClick={resume} disabled={resuming}>{t("Genoptag VXLAN-opgaven", "Resume VXLAN job")}</button>}
        </>}
        {detail.kind === "network.portgroup.create-shared" && <>
          <dl className="properties">
            <dt>{t("Portgruppe", "Port group")}</dt><dd>{detail.request.name}</dd>
            <dt>VLAN</dt><dd>{detail.request.vlan}</dd>
            {detail.request.hosts.map(host => {
              const status = detail.result?.hosts.find(item => item.hostId === host.hostId);
              return <Fragment key={host.hostId}>
                <dt>{byID.get(host.hostId) ?? host.hostId}</dt>
                <dd>{status?.confirmed ? t("Bekræftet", "Confirmed") : status?.errorCode ?
                  errorText(new RequestError(409, status.errorCode), t) : t("Afventer bekræftelse", "Awaiting confirmation")}</dd>
              </Fragment>;
            })}
          </dl>
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canManagePortGroups && detail.status === "recovery_required" &&
            <button type="button" className="secondary" onClick={resume} disabled={resuming || !csrf}>
              {t("Genoptag portgruppeopgaven", "Resume port group task")}
            </button>}
        </>}
        {detail.kind === "network.uplink.change" && <dl className="properties">
          <dt>{t("Fysisk port", "Physical port")}</dt><dd>{detail.request.device.interface}</dd>
          <dt>{t("MAC-adresse", "MAC address")}</dt><dd className="mono">{detail.request.device.mac}</dd>
          <dt>{t("VLAN efter ændringen", "VLANs after the change")}</dt>
          <dd>{detail.request.after?.groups.map(group => group.vlan).join(", ") ?? t("Frakoblet", "Disconnected")}</dd>
        </dl>}
        {portGroupJob(detail) && <dl className="properties">
          <dt>{t("Handling", "Action")}</dt><dd>{jobLabel(detail,t)}</dd>
          {detail.request.previousName && <><dt>{t("Tidligere navn", "Previous name")}</dt><dd>{detail.request.previousName}</dd></>}
          <dt>{t("Virtuel switch", "Virtual switch")}</dt><dd>{detail.request.switch}</dd>
          <dt>VLAN</dt><dd>{detail.request.vlan}</dd>
        </dl>}
        {detail.kind === "iso.download" && <ISOProgress job={detail} t={t} language={language} />}
        {detail.kind === "iso.delete" && <>
          {detail.result && <dl className="properties">
            <dt>{t("Resultat", "Result")}</dt><dd>{detail.result.disposition === "removed" ?
              t("ISO’en er slettet fra biblioteket.", "The ISO was deleted from the library.") :
              t("Den valgte fil var allerede væk.", "The selected file was already absent.")}</dd>
          </dl>}
          {resumeFailure !== null && <p className="error" role="alert">{errorText(resumeFailure,t)}</p>}
          {canDeleteISO && detail.status === "recovery_required" &&
            <button type="button" className="secondary" disabled={!csrf || resuming} onClick={resume}>
              {t("Genoptag ISO-sletning", "Resume ISO deletion")}
            </button>}
        </>}
        {detail.kind === "vm.create-with-media" && <ISOProgress job={{
          request: detail.request.peer ? { ...detail.request.installation,
            source: hosts.find(host => host.id === detail.request.peer?.hostId)?.name ?? detail.request.peer.hostId } : detail.request.installation,
          result: detail.request.peer && !detail.installationMedia?.verified ? undefined : detail.installationMedia,
          progress: detail.progress, status: detail.status,
        }} t={t} language={language} />}
        {detail.kind === "vm.finish-installation" && <dl className="properties">
          <dt>{detail.status === "completed" ? t("Frakoblet ISO", "Ejected ISO") : t("Installationsmedie", "Installation media")}</dt>
          <dd className="digest">{detail.request.media.external?.path ?? detail.request.media.name}</dd>
        </dl>}
        <ol className="job-events">{detail.events.map((item, index) => <li key={index}>
          <strong>{stateText(item.status,t)}</strong> <time dateTime={item.at}>{format(item.at)}</time>
          {item.detail && <small>{jobErrorText(item.detail, t)}</small>}
          {detail.kind === "host.restart" && item.status === "failed" && item.detail === "host_restart_update_pending" &&
            index === detail.events.length - 1 && openHostUpdate &&
            <button type="button" className="secondary" onClick={() => openHostUpdate(detail.hostId)}>
              {t("Åbn opdateringen", "Open the update")}
            </button>}
        </li>)}</ol>
    </>}
  </aside>;
}

function ISOProgress({ job, t, language }: { job: Pick<ISOJob,"request" | "result" | "progress" | "status">; t: Translate; language: Language }) {
  const format = new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB", { maximumFractionDigits: 1 });
  const units = (amount: number) => format.format(amount / 2 ** 20) + " MiB";
  const progress = job.progress;
  const rate = progress?.bytesPerSecond;
  return <dl className="properties">
    <dt>{t("Kilde", "Source")}</dt><dd>{job.request.source}</dd>
    {job.request.catalog && <>
      <dt>{t("Udgave", "Release")}</dt><dd>{job.request.catalog.product} {job.request.catalog.version}</dd>
      <dt>{t("Kontrol af katalog", "Catalog verification")}</dt><dd>{job.request.catalog.microsoft
        ? (job.request.sha256 ? t("SHA-256 fra Microsoft", "SHA-256 from Microsoft") : t("Officielt HTTPS-link fra Microsoft", "Official Microsoft HTTPS link"))
        : job.request.catalog.signatureOnHost
        ? (job.result?.signer === job.request.catalog.signer
          ? t("Udgiverens ISO-signatur verificeret af værten", "Publisher ISO signature verified by the host")
          : t("Værten skal verificere ISO-signaturen", "The host must verify the ISO signature"))
        : job.request.catalog.signer
        ? t("Signeret af udgiveren", "Publisher signature verified")
        : t("Checksum fra den officielle HTTPS-kilde", "Checksum from the official HTTPS source")}</dd>
    </>}
    {progress && !job.result && <>
      <dt>{t("Hentet", "Downloaded")}</dt><dd>
        {units(progress.bytes)}{progress.total ? " / " + units(progress.total) : ""}
        {progress.total ? <progress aria-label={t("ISO-download", "ISO download")} value={progress.bytes} max={progress.total} /> : null}
      </dd>
      {job.status === "running" && rate ? <>
        <dt>{t("Hastighed", "Speed")}</dt><dd>{units(rate)}/s</dd>
        {progress.total ? <><dt>{t("Tid tilbage", "Time remaining")}</dt><dd>{format.format(Math.ceil((progress.total - progress.bytes) / rate))} s</dd></> : null}
      </> : null}
    </>}
    {job.result && <>
      <dt>{t("Størrelse", "Size")}</dt><dd>{units(job.result.bytes)}</dd>
      <dt>SHA256</dt><dd className="mono digest">{job.result.sha256}</dd>
      {job.result.sha512 && <><dt>SHA-512</dt><dd className="mono digest">{job.result.sha512}</dd></>}
      <dt>{t("Kontrol", "Verification")}</dt><dd>{job.result.verified
        ? (job.result.sha512 ? t("Matcher SHA-256 og SHA-512", "Matches SHA-256 and SHA-512") : t("Matcher angivet SHA256", "Matches supplied SHA256"))
        : t("SHA256 beregnet", "SHA256 calculated")}</dd>
      <dt>{t("Opbevaring", "Retention")}</dt><dd>{job.result.policy === "TEMPORARY" ? t("Midlertidig", "Temporary") : t("Permanent", "Permanent")}
        {job.result.reused ? " · " + t("genbrugt", "reused") : ""}</dd>
    </>}
  </dl>;
}
