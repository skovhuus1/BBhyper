import { EjectionStatus, mediaKey, useISOEjection } from "./iso-ejection";
import { StudioIndex } from "./studio-index";
import { StudioExplorer } from "./studio-explorer";
import { UserGuide } from "./user-guide";
import { SelfService } from "./self-service";
import { InventoryAccess } from "./inventory-access";
import { Docker } from "./docker";
import { Activity, lazy, Suspense, useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type FormEvent, type MouseEvent, type ReactNode } from "react";
import { api, downloadHostSupportBundle, type Host, type Inventory, type Resource, type Session, type VMPowerAction } from "./api";
import { scopedInventory, type Scope } from "./inventory-scope";
import type { ConsoleKind } from "./console-dialog";
import { errorText, type Language, type Translate } from "./i18n";
import { MediaImports } from "./media";
import { GuestNetworks } from "./network";
import Storage from "./storage";
import { CreateVM, FinishVMInstallation, Jobs, RecentJobs, portGroupLabel } from "./vms";
import { powerActionName, powerActionsFor, VMPower } from "./vm-power";
import { VMEdit } from "./vm-edit";
import { useVMGuestAgent, vmNetworkAddresses } from "./vm-guest-agent";
import { VMNetworkDetails } from "./vm-network-details";
import { VMSettingsDetails } from "./vm-settings-details";
import { VMMemoryTarget } from "./vm-memory-target";
import { VMMemoryHotplug } from "./vm-memory-hotplug";
import { VMCPUHotplug } from "./vm-cpu-hotplug";
import { VMExport } from "./vm-export";
import { VMDiskResize } from "./vm-disk-resize";
import { VMDataDisks } from "./vm-data-disks";
import { VMStorageMove } from "./vm-storage-move";
import { VMLocalReplication } from "./vm-local-replication";
import { VMPeerReplication } from "./vm-peer-replication";
import { DiskLimitValues, VMDiskLimits } from "./vm-disk-limits";
import { VMDelete } from "./vm-delete";
import { ContainerControls, ContainerCreation } from "./containers";
import { HostSSHAccess } from "./host-ssh-access";
import { HostRestartAction } from "./host-restart";
import { Dashboard, hostUptime, Meter, useHostHistory } from "./dashboard";
import { VMConsolePreview } from "./vm-console-preview";
import { PageSummary } from "./page-summary";
import { NotificationCenter } from "./notification-center";

const SerialConsole = lazy(() => import("./console"));
const GraphicalConsole = lazy(() => import("./graphical-console"));
const MetricHistory = lazy(() => import("./metric-history"));
const MetricsExport = lazy(() => import("./metrics-export"));
const Notifications = lazy(() => import("./notifications"));
const UpdateCenter = lazy(() => import("./update-center"));
const HostPairing = lazy(() => import("./host-pairing"));
const NodePreflight = lazy(() => import("./node-preflight"));
const NodeBMCInspection = lazy(() => import("./node-bmc-inspection"));
const PXERegistration = lazy(() => import("./managed-host-profile").then(module => ({ default: module.PXERegistrationPanel })));
const PhysicalDisks = lazy(() => import("./physical-disks"));
const NamespaceBackups = lazy(() => import("./backups").then(module => ({ default: module.NamespaceBackups })));
const Backups = lazy(() => import("./backups"));
const VMSnapshotWorkspace = lazy(() => import("./backups").then(module => ({ default: module.VMSnapshotWorkspace })));
const LocalAccounts = lazy(() => import("./local-accounts"));
const AuditLog = lazy(() => import("./audit-log"));
const Quorum = lazy(() => import("./quorum"));
const RecoveryCenter = lazy(() => import("./recovery-center"));

type View = "docker" | "overview" | "datacenters" | "hosts" | "quorum" | "network" | "storage" | "disks" | "media" | "backups" | "recovery" | "jobs" | "audit" | "metrics" | "monitor" | "alerts" | "updates" | "accounts" | "tokens";
type Cluster = { id: string; name: string; hosts: Host[] };
type Site = { id: string; name: string; standalone: Host[]; clusters: Map<string, Cluster> };
type Change = (path: string, data?: object) => Promise<boolean>;
type VMView = "details" | "power" | "console" | "configuration" | "network" | "storage" | "snapshots" | "history";
type PowerRequest = { id: string; action: VMPowerAction };
type ResourceMenuItem = { id: string; label: string; icon: string; run: () => void };

const all: Scope = { kind: "all" };
const empty: Inventory = { hosts: [], resources: [] };
const kinds = [
  ["host", "Værter", "Hosts", "Vært", "Host"],
  ["vm", "VM’er", "VMs", "Virtuel maskine", "Virtual machine"],
  ["container", "LXC-containere", "LXC containers", "LXC-container", "LXC container"],
  ["storage", "Lager", "Storage", "Lager", "Storage"],
] as const;

const statusLabels: Record<string, [string, string]> = {
  reachable: ["Forbundet", "Reachable"], unreachable: ["Utilgængelig", "Unreachable"],
  running: ["Kører", "Running"], stopped: ["Stoppet", "Stopped"], suspended: ["Suspenderet", "Suspended"], paused: ["På pause", "Paused"],
  stopping: ["Lukker ned", "Shutting down"], crashed: ["Styrtet", "Crashed"],
  "storage-full": ["Disk fuld", "Disk full"], "storage-error": ["Diskfejl", "Disk error"],
  online: ["Online", "Online"], offline: ["Offline", "Offline"], unknown: ["Ukendt", "Unknown"],
  available: ["Tilgængeligt", "Available"], unavailable: ["Utilgængeligt", "Unavailable"],
};

function kindLabel(resource: Resource, t: Translate) {
  const kind = kinds.find(([name]) => name === resource.kind);
  return kind ? t(kind[3], kind[4]) : resource.kind;
}

function formatTime(value: string | null, language: Language, timeOnly = false) {
  if (!value) return "—";
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return "—";
  const locale = language === "da" ? "da-DK" : "en-GB";
  return timeOnly ? date.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" }) :
    date.toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" });
}

function statusOf(resource: Resource) {
  if (resource.stale) return "unknown";
  if (resource.storageFault) return resource.storageFault === "no-space" ? "storage-full" : "storage-error";
  return resource.paused ? "paused" : resource.status;
}

function isActive(resource: Resource) {
  return ["online", "running", "available"].includes(statusOf(resource));
}

function sameScope(scope: Scope, other: Scope) {
  return scope.kind === "all" ? other.kind === "all" : other.kind !== "all" && scope.kind === other.kind && scope.id === other.id;
}

function glyph(name: string) {
  return <span aria-hidden="true" className={"symbol symbol-" + name} />;
}

export function Brand() {
  return <div className="brand"><span className="brand-mark" aria-hidden="true"><svg width="32" height="32" viewBox="0 0 32 32" fill="none"><path fill="#9584ff" d="M1 8 16 0 31 8 16 16Z"/><path fill="#6450e9" d="m1 12 15 8 15-8v6l-15 8-15-8Z"/><path fill="#55e8ce" d="m1 21 15 8 15-8v4l-15 7-15-7Z"/></svg></span><span>BBHyper</span></div>;
}

function Status({ value, t }: { value: string; t: Translate }) {
  const label = statusLabels[value] ? t(...statusLabels[value]) : value;
  return <span className="status" data-state={value}><i aria-hidden="true" />{label}</span>;
}

export function Workspace({ user, csrf, t, language, preferences, onLogout, sessionError }: {
  user: NonNullable<Session["user"]>;
  csrf?: string;
  t: Translate;
  language: Language;
  preferences: ReactNode;
  onLogout: () => Promise<void>;
  sessionError: unknown;
}) {
  const accountName = user.username || user.email;
  const canRead = user.permissions.includes("inventory.read");
  const canManage = user.permissions.includes("connections.manage");
  const canManageSSH = user.permissions.includes("hosts.ssh.manage");
  const supportCSRF = user.permissions.includes("hosts.support.download") ? csrf : undefined;
  const canOpenHostConsole = user.permissions.includes("hosts.console.root");
  const canManageQuorum = user.permissions.includes("clusters.quorum.manage");
  const canReadRecoveryDisks = user.permissions.includes("backups.restore");
  const canExerciseReplicas = user.permissions.includes("vms.recovery.exercise");
  const canOpenRecovery = canExerciseReplicas || (canRead && (canManageQuorum || canReadRecoveryDisks));
  const canInspectNodes = user.permissions.includes("nodes.preflight");
  const canReadDisks = user.permissions.includes("hardware.disks.read");
  const canEnrollNodes = user.permissions.includes("nodes.enroll");
  const canLaunchBMC = user.permissions.includes("nodes.install-bmc");
  const canApprovePXE = user.permissions.includes("nodes.install-pxe");
  const canCreateVM = user.permissions.includes("vms.create");
  const canPowerVM = user.permissions.includes("vms.power");
  const canEditVM = user.permissions.includes("vms.edit");
  const canExportVM = user.permissions.includes("vms.export");
  const canResizeVMDisk = user.permissions.includes("vms.disk.resize");
  const canMoveVMStorage = user.permissions.includes("vms.storage.move");
  const canMoveLiveVMStorage = user.permissions.includes("vms.storage.live_move");
  const canSetVMDiskLimits = user.permissions.includes("vms.disk.limits");
  const canManageZFS = user.permissions.includes("storage.zfs.manage");
  const canManageLocalDatastores = user.permissions.includes("storage.local.manage");
  const canManageMultipath = user.permissions.includes("storage.multipath.manage");
  const canDeleteVM = user.permissions.includes("vms.delete");
  const canDeleteDisk = user.permissions.includes("vms.delete.disk");
  const canManageContainers = user.permissions.includes("containers.manage");
  const canDocker = canRead && canManageContainers && user.permissions.includes("hosts.console.root");
  const canUsePrivilegedContainers = user.permissions.includes("containers.privileged");
  const canManagePortGroups = user.permissions.includes("network.portgroups.manage");
  const canFinishInstallation = user.permissions.includes("vms.install.finish");
  const canOpenConsole = user.permissions.includes("vms.console");
  const canReadMetrics = user.permissions.includes("metrics.read");
  const canManageAPITokens = user.permissions.includes("api.tokens.manage");
  const canManageMetricTokens = user.permissions.includes("metrics.tokens.manage");
  const canReadAlerts = user.permissions.includes("notifications.read");
  const canImport = user.permissions.includes("media.import");
  const canDeleteISO = user.permissions.includes("media.delete");
  const canReadJobs = user.permissions.includes("tasks.read");
  const canReadAudit = user.permissions.includes("audit.read");
  const recoveryCSRF = canReadRecoveryDisks && canCreateVM && canReadJobs ? csrf : undefined;
  const canReadBackups = user.permissions.includes("backups.read");
  const [hasNamespaces, setHasNamespaces] = useState(false);
  useEffect(() => {
    if (canReadBackups) return;
    let active = true;
    const load = () => void api<unknown[]>("/backup-namespaces").then(rows => {
      if (active) setHasNamespaces(Array.isArray(rows) && rows.length > 0);
    }, () => { if (active) setHasNamespaces(false); });
    load();
    const timer = setInterval(load, 60000);
    return () => { active = false; clearInterval(timer); };
  }, [canReadBackups, user.id]);
  const [vmSearch, setVMSearch] = useState("");
  const [vmState, setVMState] = useState("");
  const [vmHostFilter, setVMHostFilter] = useState("");
  const canManageUpdates = user.permissions.includes("updates.manage");
  const canReadAccounts = user.permissions.includes("users.read");
  const [view, setView] = useState<View>(canRead ? "overview" : canReadBackups ? "backups" : canInspectNodes ? "hosts" : canReadDisks ? "disks" : canReadJobs ? "jobs" : canReadAudit ? "audit" : canReadAccounts ? "accounts" : "overview");
  const [data, setData] = useState<Inventory | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  const [supportDownload, setSupportDownload] = useState<string>();
  const [busy, setBusy] = useState("");
  const [scopeSelection, setScope] = useState<Scope>();
  const homeHost = data?.hosts.length === 1 ? data.hosts[0] : undefined;
  const scope: Scope = scopeSelection ?? (view === "overview" && homeHost ? { kind: "host", id: homeHost.id } : all);
  const [kind, setKind] = useState("");
  const [query, setQuery] = useState("");
  const [selectedID, setSelectedID] = useState("");
  const [consoleHost, setConsoleHost] = useState<Pick<Host, "id" | "name">>();
  const [updateFocus, setUpdateFocus] = useState<{ hostId: string }>();
  const [vmWindow, setVMWindow] = useState<{ id: string; view: VMView; power?: PowerRequest; diskId?: string }>();
  const [networkSetup, setNetworkSetup] = useState<{ vmID: string; hostID: string; previousView: View }>();
  const [networkJobs, setNetworkJobs] = useState(() => new Map<string, string>());
  const [resourceMenu, setResourceMenu] = useState<{ kind: "vm" | "host"; id: string; x: number; y: number; trigger: HTMLElement }>();
  const [showForm, setShowForm] = useState(false);
  const [showVM, setShowVM] = useState<boolean | "import" | { hostID: string; exportID: string } | { hostID: string; diskName: string }>(false);
  const vmExportSource = typeof showVM === "object" && "exportID" in showVM ? showVM : undefined;
  const vmDiskSource = typeof showVM === "object" && "diskName" in showVM ? showVM : undefined;
  const [showContainer, setShowContainer] = useState(false);
  const [jobID, setJobID] = useState("");
  const [runningJobs, setRunningJobs] = useState(0);
  const jobWorkspace = useId();
  const jobTrail = useRef(0);
  const jobReturn = useRef<{ target: HTMLElement | null; scroll: number }>(null);
  const jobBack = useRef<HTMLButtonElement>(null);
  const closingJob = useRef(false);
  const activeView = jobID ? "jobs" : view;
  const showingJobs = activeView === "jobs";
  const search = useRef<HTMLInputElement>(null);
  const mobileMenuButton = useRef<HTMLButtonElement>(null);
  const [navigationOpen, setNavigationOpen] = useState(false);
  const inventoryTree = useId();
  const [inventoryOpen, setInventoryOpen] = useState(true);
  const [railHidden, setRailHidden] = useState(() => localStorage.getItem("bbhyper-rail") === "hidden");
  const [refreshing, setRefreshing] = useState(false);
  const [inventoryError, setInventoryError] = useState<unknown>(null);
  const [refreshed, setRefreshed] = useState<Date>();
  const inventorySequence = useRef(0);
  const [hostDetailID, setHostDetailID] = useState<string>();
  const refreshInventory = useCallback(() => {
    const order = ++inventorySequence.current;
    setRefreshing(true);
    return api<Inventory>("/inventory").then(result => {
      if (order !== inventorySequence.current) return;
      setData(result);
      setInventoryError(null);
      setRefreshed(new Date());
    }, error => {
      if (order === inventorySequence.current) setInventoryError(error);
    }).finally(() => {
      if (order === inventorySequence.current) setRefreshing(false);
    });
  }, []);

  useEffect(() => {
    function restoreJob(event: PopStateEvent) {
      closingJob.current = false;
      const job = event.state?.bbhyperJob;
      setJobID(job?.page === performance.timeOrigin && job?.workspace === jobWorkspace &&
        job?.trail === jobTrail.current && typeof job.id === "string" ? job.id : "");
    }
    window.addEventListener("popstate", restoreJob);
    return () => window.removeEventListener("popstate", restoreJob);
  }, [jobWorkspace]);

  useLayoutEffect(() => {
    if (jobID) {
      jobBack.current?.focus({ preventScroll: true });
      window.scrollTo({ top: 0, behavior: "instant" });
    } else if (jobReturn.current) {
      const { target, scroll } = jobReturn.current;
      target?.focus({ preventScroll: true });
      window.scrollTo({ top: scroll, behavior: "instant" });
    }
  }, [jobID]);

  useEffect(() => {
    if (!canRead) return;
    let active = true;
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const order = inventorySequence.current;
        const result = await api<Inventory>("/inventory");
        if (active && order === inventorySequence.current) { setData(result); setInventoryError(null); setRefreshed(new Date()); }
      } catch (error) {
        if (active) setInventoryError(error);
      } finally {
        if (active) next = setTimeout(read, 15_000);
      }
    }
    void read();
    return () => { active = false; clearTimeout(next); };
  }, [canRead]);

  useEffect(() => {
    if (!canReadJobs) return;
    let active = true;
    let reading = false;
    let refreshRequested = false;
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      if (document.hidden) return;
      if (reading) { refreshRequested = true; return; }
      refreshRequested = false;
      reading = true;
      try {
        const result = await api<{running: number; active?: number}>("/jobs/running-count");
        if (active) setRunningJobs(result.active ?? result.running);
      } catch {
        if (active) setRunningJobs(-1);
      } finally {
        reading = false;
        if (active && !document.hidden) next = setTimeout(read, refreshRequested ? 0 : 2000);
      }
    }
    function onVisibilityChange() {
      clearTimeout(next);
      void read();
    }
    window.addEventListener("bbhyper:job-change", onVisibilityChange);
    document.addEventListener("visibilitychange", onVisibilityChange);
    void read();
    return () => {
      active = false;
      clearTimeout(next);
      window.removeEventListener("bbhyper:job-change", onVisibilityChange);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [canReadJobs]);

  useEffect(() => {
    if (!canRead) return;
    function focusSearch(event: KeyboardEvent) {
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        search.current?.focus();
      }
    }
    window.addEventListener("keydown", focusSearch);
    return () => window.removeEventListener("keydown", focusSearch);
  }, [canRead]);

  async function change(path: string, input?: object) {
    if (busy) return false;
    setBusy(path);
    setFailure(null);
    let successful = false;
    try {
      await api(path, "POST", input, csrf);
      successful = true;
    } catch (error) {
      setFailure(error);
    } finally {
      await refreshInventory();
      setBusy("");
    }
    return successful;
  }

  function chooseScope(next: Scope, resourceID = "") {
    setNavigationOpen(false);
    clearJobNavigation();
    setNetworkSetup(undefined);
    setScope(next);
    setView("overview");
    setKind("");
    setQuery("");
    setSelectedID(resourceID);
    setShowVM(false);
    setShowContainer(false);
  }

  function navigate(next: View, nextScope?: Scope) {
    setNavigationOpen(false);
    clearJobNavigation();
    setNetworkSetup(undefined);
    setUpdateFocus(undefined);
    if (next === "storage") refreshInventory();
    setView(next);
    setScope(nextScope ?? (next === "overview" ? undefined : all));
    setKind("");
    setQuery("");
    setSelectedID("");
    setVMWindow(undefined);
    setResourceMenu(undefined);
    setShowForm(false);
    setShowVM(false);
    setShowContainer(false);
  }

  function openHostUpdate(hostId: string) {
    navigate("updates");
    setUpdateFocus({ hostId });
  }

  function connect() {
    navigate("hosts");
    setShowForm(true);
  }

  function clearJobNavigation() {
    jobTrail.current++;
    jobReturn.current = null;
    setJobID("");
  }

  function showJob(id: string) {
    if (!canReadJobs || id === jobID || closingJob.current) return;
    const state = {
      ...window.history.state,
      bbhyperJob: { page: performance.timeOrigin, workspace: jobWorkspace, trail: jobTrail.current, id },
    };
    if (jobID) {
      window.history.replaceState(state, "");
    } else {
      const target = document.activeElement;
      jobReturn.current = { target: target instanceof HTMLElement ? target : null, scroll: window.scrollY };
      window.history.pushState(state, "");
    }
    setResourceMenu(undefined);
    setShowForm(false);
    setShowVM(false);
    setShowContainer(false);
    window.dispatchEvent(new Event("bbhyper:job-change"));
    setJobID(id);
  }

  function closeJob() {
    if (closingJob.current) return;
    closingJob.current = true;
    window.history.back();
  }

  function openVM(id: string, view: VMView = "details", power?: PowerRequest, diskId?: string) {
    if (jobID) clearJobNavigation();
    setResourceMenu(undefined);
    setVMWindow({ id, view, power, diskId });
  }

  function openPortGroups(vm: Resource) {
    setNetworkSetup({ vmID: vm.id, hostID: vm.hostId, previousView: view });
    setVMWindow(undefined);
    setView("network");
  }

  function returnToVMNetwork() {
    if (!networkSetup) return;
    refreshInventory();
    setNetworkSetup(undefined);
    setView(networkSetup.previousView);
    openVM(networkSetup.vmID, "network");
  }

  function openResourceMenu(event: MouseEvent, kind: "vm" | "host", id: string, anchored: boolean) {
    event.preventDefault();
    event.stopPropagation();
    const area = event.currentTarget as HTMLElement;
    const clicked = event.target instanceof Element ? event.target.closest<HTMLElement>("button") : null;
    const trigger = clicked ?? area.querySelector<HTMLElement>("button") ?? area;
    const rect = trigger.getBoundingClientRect();
    setResourceMenu({
      kind, id, trigger,
      x: anchored || !event.clientX ? rect.left : event.clientX,
      y: anchored || !event.clientY ? rect.bottom : event.clientY,
    });
  }

  function openVMMenu(event: MouseEvent, vm: Resource, anchored = false) {
    openResourceMenu(event, "vm", vm.id, anchored);
  }

  function openHostMenu(event: MouseEvent, host: Host, anchored = false) {
    openResourceMenu(event, "host", host.id, anchored);
  }

  const closeResourceMenu = useCallback((restoreFocus = false) => {
    if (restoreFocus) resourceMenu?.trigger.focus();
    setResourceMenu(undefined);
  }, [resourceMenu]);

  const ejections=useISOEjection(data,canReadJobs,refreshInventory);
  const inventory = data ?? empty;
  const byID = new Map(inventory.hosts.map(host => [host.id, host]));
  const sites = new Map<string, Site>();
  const clusters = new Map<string, Cluster>();
  const roots = new Map<string, Resource>();
  const guestsByHost = new Map<string, Resource[]>();
  for (const host of inventory.hosts) {
    let site = sites.get(host.datacenterId);
    if (!site) {
      site = { id: host.datacenterId, name: host.datacenter, standalone: [], clusters: new Map() };
      sites.set(site.id, site);
    }
    if (host.clusterId && host.cluster) {
      let cluster = clusters.get(host.clusterId);
      if (!cluster) {
        cluster = { id: host.clusterId, name: host.cluster, hosts: [] };
        clusters.set(cluster.id, cluster);
        site.clusters.set(cluster.id, cluster);
      }
      cluster.hosts.push(host);
    } else {
      site.standalone.push(host);
    }
  }
  for (const resource of inventory.resources) {
    if (resource.kind === "host") {
      roots.set(resource.hostId, resource);
    }
    if (resource.kind === "vm" || resource.kind === "container") {
      const guests = guestsByHost.get(resource.hostId) ?? [];
      guests.push(resource);
      guestsByHost.set(resource.hostId, guests);
    }
  }

  const { hosts, resources: scoped } = scopedInventory(inventory, scope);
  const queryText = query.trim().toLocaleLowerCase(language);
  const matchingScope = scoped.filter(resource => (!kind || resource.kind === kind) &&
    [resource.name, resource.node, resource.externalId, byID.get(resource.hostId)?.name].some(value =>
      String(value ?? "").toLocaleLowerCase(language).includes(queryText)));
  const isVMList = kind === "vm";
  const activeVMHost = hosts.some(host => host.id === vmHostFilter) ? vmHostFilter : "";
  const vmStatuses = [...new Set(matchingScope.map(statusOf))].sort();
  const searchVM = vmSearch.trim().toLocaleLowerCase(language);
  const filtered = isVMList ? matchingScope.filter(vm =>
    (!vmState || statusOf(vm) === vmState) && (!activeVMHost || vm.hostId === activeVMHost) &&
    [vm.name, vm.externalId, byID.get(vm.hostId)?.name].some(value => value?.toLocaleLowerCase(language).includes(searchVM))) : matchingScope;
  const selected = filtered.find(resource => resource.id === selectedID) ?? filtered[0];
  const formatVMCapacity = new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB", { maximumFractionDigits: 1 });
  const guestCapacity = (bytes?: number) => bytes == null ? "—" : formatVMCapacity.format(bytes / 2 ** 30) + " GiB";
  const windowVM = inventory.resources.find(resource => resource.id === vmWindow?.id && resource.kind === "vm");
  const menuVM = resourceMenu?.kind === "vm" ? inventory.resources.find(resource => resource.id === resourceMenu.id && resource.kind === "vm") : undefined;
  const menuHost = resourceMenu?.kind === "host" ? byID.get(resourceMenu.id) : undefined;
  const scopeHost = scope.kind === "host" ? byID.get(scope.id) : undefined;
  const hostDetail = hosts.find(host => host.id === hostDetailID) ?? scopeHost ?? hosts[0];
  const openHostConsole = canOpenHostConsole ? setConsoleHost : undefined;
  const scopeConsole = scopeHost?.capabilities.hostConsole && openHostConsole ? scopeHost : undefined;
  const siteCount = new Set(hosts.map(host => host.datacenterId)).size;
  const clusterCount = new Set(hosts.flatMap(host => host.clusterId ? [host.clusterId] : [])).size;
  const scopeName = scope.kind === "all" ? t("Alle datacentre", "All datacenters") :
    scope.kind === "datacenter" ? sites.get(scope.id)?.name :
      scope.kind === "cluster" ? clusters.get(scope.id)?.name : byID.get(scope.id)?.name;
  const mostRecent = hosts.reduce<string | null>((latest, item) =>
    item.lastContact && (!latest || Date.parse(item.lastContact) > Date.parse(latest)) ? item.lastContact : latest, null);
  const reachable = inventory.hosts.filter(host => host.status === "reachable").length;
  const currentScope = activeView === "overview" || activeView === "datacenters" ? scope : undefined;
  const showDashboard = !kind && !queryText && (!selectedID || selectedID === (scopeHost && roots.get(scopeHost.id)?.id));
  const pageLabels: Record<View, string> = {
    overview: kind === "vm" ? t("Virtuelle maskiner", "Virtual machines") :
      kind === "container" ? t("LXC-containere", "LXC containers") : t("Oversigt", "Overview"),
    datacenters: t("Datacentre", "Datacenters"), hosts: t("Værter", "Hosts"), quorum: t("Klyngequorum", "Cluster quorum"),
    docker: "Docker", network: t("Netværk", "Networking"), storage: t("Lager", "Storage"), disks: t("Fysiske diske", "Physical disks"),
    media: t("Installationsmedier", "Installation media"), backups: t("Backup og gendannelse", "Backup and recovery"),
    recovery: t("Gendannelsescenter", "Recovery Center"), jobs: t("Opgaver", "Jobs"), audit: t("Auditlog", "Audit log"),
    metrics: t("Målingseksport", "Metrics export"),
    tokens: t("API-tokens", "API tokens"),
    accounts: t("Brugere og rettigheder", "Users and permissions"), monitor: t("Overvågning", "Monitoring"), alerts: t("Alarmer", "Alerts"), updates: t("Opdateringscenter", "Update Center"),
  };
  const pathHost = scope.kind === "cluster" ? clusters.get(scope.id)?.hosts[0] : scopeHost;
  const pathSiteID = scope.kind === "datacenter" ? scope.id : pathHost?.datacenterId;
  const pathClusterID = scope.kind === "cluster" ? scope.id : pathHost?.clusterId;
  const pathSite = pathSiteID ? sites.get(pathSiteID) : undefined;
  const pathCluster = pathClusterID ? clusters.get(pathClusterID) : undefined;
  const breadcrumbs: { label: string; scope: Scope }[] = [
    { label: t("Alle datacentre", "All datacenters"), scope: all },
    ...(pathSite ? [{ label: pathSite.name, scope: { kind: "datacenter" as const, id: pathSite.id } }] : []),
    ...(pathCluster ? [{ label: pathCluster.name, scope: { kind: "cluster" as const, id: pathCluster.id } }] : []),
    ...(scopeHost ? [{ label: scopeHost.name, scope: { kind: "host" as const, id: scopeHost.id } }] : []),
  ];
  const supportLabel = t("Hent diagnostikpakke", "Download support bundle");
  const quickActions = [
    ...(canCreateVM ? [{icon:"add", label:t("Opret VM", "Create VM"), run:() => { setShowVM(!showVM); setShowContainer(false); }}] : []),
    ...(canCreateVM ? [{icon:"vm",label:t("Importér VM","Import VM"),run:()=>{setShowContainer(false);setShowVM("import")}}] : []),
    ...(canDocker ? [{icon:"container",label:"Docker",run:()=>navigate("docker",scope)}] : []),
    ...(canManageContainers ? [{icon:canDocker?"vm":"container", label:t("Opret LXC", "Create LXC"), run:() => { setShowContainer(!showContainer); setShowVM(false); }}] : []),
    ...(scopeConsole ? [{icon:"remote", label:t("Åbn værtskonsol", "Open host console"), run:() => openHostConsole?.(scopeConsole)}] : []),
    ...(scopeHost && supportCSRF && !supportDownload ? [{icon:"list", label:supportLabel, run:() => void downloadDiagnostics(scopeHost)}] : []),
    ...(canReadDisks ? [{icon:"storage", label:t("Fysiske diske", "Physical disks"), run:() => navigate("disks", scope)}] : []),
    {icon:"link", label:t("Konfigurer gæstenetværk", "Configure guest networks"), run:() => navigate("network", scope)},
    ...((canImport || canDeleteISO) ? [{icon:"storage", label:t("Installationsmedier", "Installation media"), run:() => navigate("media", scope)}] : []),
    ...(canManageUpdates ? [{icon:"update", label:t("Opdateringer", "Updates"), run:() => navigate("updates")}] : []),
    ...(canManage && !canReadDisks ? [{icon:"host", label:t("Tilslut vært", "Connect host"), run:connect}] : []),
  ];

  function hostBranch(host: Host) {
    const root = roots.get(host.id);
    const hostScope: Scope = { kind: "host", id: host.id };
    const guests = guestsByHost.get(host.id) ?? [];
    return <TreeBranch key={host.id} title={host.name} icon="host" initialOpen={inventory.hosts.length === 1} active={currentScope && sameScope(currentScope,hostScope) && !kind && (!selectedID || selectedID === root?.id)}
      onSelect={() => chooseScope(hostScope,root?.id)} onMenu={(event, anchored) => openHostMenu(event, host, anchored)} t={t}>
      {(["vm", "container"] as const).map(guestKind => {
        const members = guests.filter(guest => guest.kind === guestKind);
        const title = guestKind === "vm" ? t("Virtuelle maskiner", "Virtual machines") : t("LXC-containere", "LXC containers");
        return <TreeBranch key={guestKind} title={title + " (" + members.length + ")"} icon={guestKind} initialOpen
          active={activeView === "overview" && kind === guestKind && sameScope(scope, hostScope)}
          onSelect={() => { navigate("overview", hostScope); setKind(guestKind); }} t={t}>
          {members.length ? members.map(guest =>
            <button key={guest.id} className="tree-select tree-leaf" aria-current={activeView === "overview" && (vmWindow?.id === guest.id || selectedID === guest.id) ? "true" : undefined}
              title={guest.name} aria-haspopup={guestKind === "vm" ? "dialog" : undefined}
              onContextMenu={guestKind === "vm" ? event => openVMMenu(event, guest) : undefined}
              onClick={() => { setNavigationOpen(false); if (guestKind === "vm") openVM(guest.id); else chooseScope(hostScope, guest.id); }}>
              {glyph(guestKind)}<span>{guest.name}</span>
            </button>) : null}
        </TreeBranch>;
      })}
    </TreeBranch>;
  }

  function renderDetails(selected?: Resource, mode: VMView = "details", power?: PowerRequest, inWorkspace = false, diskId?: string) {
    const selectedHost = selected ? byID.get(selected.hostId) : undefined;
    const ejectJob=selected&&ejections.jobs.get(selected.id);
    const hostVMs = (selectedHost && guestsByHost.get(selectedHost.id) || []).filter(resource => resource.kind === "vm");
    const diskMove = storageMoveMode(selected, selectedHost);
    function onNetworkQueued(id: string) {
      if (!selected) return;
      setNetworkJobs(previous => new Map(previous).set(selected.id, id));
      if (!canReadJobs) refreshInventory();
    }
    return <ResourceDetails key={selected?.id + "/" + mode} resource={selected} host={selectedHost} hostVMs={hostVMs} t={t} language={language} mode={mode}
              selectView={inWorkspace && selected ? view => openVM(selected.id, view) : undefined}
              canOpenConsole={canOpenConsole}
              canReadMetrics={canReadMetrics}
              networkRateCSRF={canManagePortGroups ? csrf : undefined} networkEditCSRF={canEditVM ? csrf : undefined}
              networkJobID={selected && networkJobs.get(selected.id)}
              openNetworkJob={canReadJobs ? showJob : undefined} refreshInventory={refreshInventory}
              onNetworkQueued={onNetworkQueued}
              powerAction={canPowerVM && selected?.kind === "vm" && byID.get(selected.hostId)?.capabilities.vmPower ?
                <VMPower key={power?.id} vm={selected} csrf={csrf} initialRequest={power} t={t}
                  onJob={showJob} onSettled={refreshInventory} /> : null}
              containerActions={canManageContainers && selected?.containerManaged && selectedHost?.status === "reachable" &&
                selectedHost.capabilities.containerManagement && (!selected.containerPrivileged || canUsePrivilegedContainers) ?
                <ContainerControls resource={selected} csrf={csrf} t={t} onQueued={showJob} /> : null}
              editAction={canEditVM && selected?.kind === "vm" && selectedHost?.capabilities.vmEdit ?
                <VMEdit vm={selected} host={selectedHost} hostVMs={hostVMs} csrf={csrf} t={t} onQueued={showJob} initiallyOpen={mode === "configuration"} /> : null}
              memoryAction={mode === "configuration" && canEditVM && csrf && selected?.kind === "vm" && !selected.stale &&
                selectedHost?.status === "reachable" ? <>
                  {selectedHost.capabilities.vmMemoryHotplug &&
                    <VMMemoryHotplug key={selected.configurationRevision + "/hotplug"} vm={selected} csrf={csrf} t={t} onQueued={showJob} />}
                  {selectedHost.capabilities.vmMemoryBalloon && selected.status === "running" && !selected.paused &&
                    <VMMemoryTarget key={selected.configurationRevision + "/balloon"} vm={selected} csrf={csrf} t={t} onQueued={showJob} />}
                </> : null}
              cpuAction={mode === "configuration" && canEditVM && csrf && selected?.kind === "vm" && !selected.stale &&
                selectedHost?.status === "reachable" && selectedHost.capabilities.vmCpuHotplug ?
                <VMCPUHotplug key={selected.configurationRevision} vm={selected} csrf={csrf} t={t} onQueued={showJob} /> : null}
              networkEditAction={mode === "network" && canEditVM && selected?.kind === "vm" && selectedHost?.capabilities.vmEdit ?
                <VMEdit vm={selected} host={selectedHost} csrf={csrf} t={t} onQueued={onNetworkQueued} networkOnly
                  openPortGroups={canManagePortGroups && selectedHost.capabilities.portGroupManagement ?
                    () => openPortGroups(selected) : undefined} /> : undefined}
              exportAction={canExportVM && selected?.kind === "vm" && selectedHost?.status === "reachable" && selectedHost.capabilities.vmExport ?
                <VMExport vm={selected} csrf={csrf} t={t} onQueued={showJob} /> : null}
              dataDiskAction={mode === "storage" && selected?.kind === "vm" ?
                <VMDataDisks vm={selected} host={selectedHost} hostVMs={hostVMs} csrf={canEditVM ? csrf : undefined}
                  canAllocate={canResizeVMDisk} canDeleteDisk={canDeleteDisk}
                  moveCSRF={(selected.status === "running" ? canMoveLiveVMStorage : canMoveVMStorage) ? csrf : undefined}
                  resizeCSRF={canResizeVMDisk ? csrf : undefined}
                  backupResetCSRF={user.permissions.includes("backups.create") ? csrf : undefined}
                  selectedDiskId={diskId} t={t} onQueued={showJob} /> : null}
              resizeDiskAction={canResizeVMDisk && selected?.kind === "vm" && selectedHost?.status === "reachable" && selectedHost.capabilities.vmDiskResize ?
                <VMDiskResize vm={selected} csrf={csrf} t={t} onQueued={showJob} /> : null}
              storageMoveAction={diskMove && selected && selectedHost ?
                <VMStorageMove key={diskMove} vm={selected} host={selectedHost} csrf={csrf} t={t} onQueued={showJob}
                  initiallyOpen={mode === "storage"} live={diskMove === "live"} /> : null}
              localReplicationAction={mode === "storage" && user.permissions.includes("vms.storage.replicate") &&
                selected?.kind === "vm" && selectedHost && (selected.systemDiskZfsPoolGuid ?
                  selectedHost.capabilities.vmLocalReplication : selectedHost.capabilities.vmQcow2Replication) ?
                <VMLocalReplication key={selected.id} vm={selected} host={selectedHost} csrf={csrf} t={t}
                  onJob={canReadJobs ? showJob : undefined} /> : null}
              peerReplicationAction={mode === "storage" && user.permissions.includes("vms.storage.replicate.peer") &&
                selected?.kind === "vm" && selectedHost ?
                <VMPeerReplication key={selected.id} vm={selected} host={selectedHost} hosts={hosts} csrf={csrf} t={t}
                  onJob={canReadJobs ? showJob : undefined} /> : null}
              diskLimitsAction={canSetVMDiskLimits && selected?.kind === "vm" && selectedHost?.status === "reachable" && selectedHost.capabilities.vmDiskLimits ?
                <VMDiskLimits vm={selected} csrf={csrf} t={t} onQueued={showJob} /> : null}
              deleteAction={canDeleteVM && selected?.kind === "vm" && selectedHost?.capabilities.vmDelete ?
                <VMDelete vm={selected} csrf={csrf} t={t} canDeleteDisk={canDeleteDisk} onQueued={showJob} /> : null}
              installationAction={selected&&ejectJob?
                <EjectionStatus job={ejectJob} t={t} dismiss={()=>ejections.dismiss(selected.id)}
                  open={canReadJobs?()=>showJob(ejectJob.id):undefined} refresh={refreshInventory}/>:
                canFinishInstallation && selected?.kind === "vm" && (selected.iso || selected.externalISO) && !selected.stale &&
                (!selected.ubuntuInstallPhase || selected.ubuntuInstallPhase === "verified") &&
                byID.get(selected.hostId)?.capabilities.vmFinishInstallation ?
                <FinishVMInstallation key={mediaKey(selected)}
                  resource={selected} csrf={selectedHost?.status==="reachable"?csrf:undefined} t={t} onQueued={id=>ejections.watch(selected,id)} /> : null}
              onHost={id => {
              navigate("hosts");
              setScope({ kind: "host", id });
            }} />;
  }

  const createForms = <>
          {showVM && canCreateVM && <CreateVM canManageIP={canManagePortGroups} importMode={showVM==="import"} key={vmDiskSource?.diskName ?? vmExportSource?.exportID ?? (showVM==="import"?"import":"create")}
            hosts={hosts.filter(host => host.status === "reachable" && host.capabilities.vmCreate && (showVM!=="import"||host.capabilities.vmDiskImport))}
            exportSource={vmExportSource} restoredDisk={vmDiskSource}
            isoSources={inventory.hosts.filter(host => host.status === "reachable" && (host.capabilities.isoShared || host.capabilities.isoPeer))}
            csrf={csrf} t={t} onClose={() => setShowVM(false)} onCreated={showJob} canImport={canImport} />}
          {showContainer && canManageContainers && <ContainerCreation hosts={hosts.filter(host => host.status === "reachable" && host.capabilities.containerManagement)}
            csrf={csrf} t={t} canPrivileged={canUsePrivilegedContainers} onClose={() => setShowContainer(false)} onQueued={showJob} />}
  </>;

  function storageMoveMode(vm: Resource | undefined, host: Host | undefined) {
    if (vm?.kind !== "vm" || vm.stale || host?.status !== "reachable") return undefined;
    const local = !vm.clustered && !vm.systemDiskUnavailable &&
      (vm.systemDiskZfsPoolGuid ? host.capabilities.vmMixedStorageMove && host.capabilities.vmFileStorageMove && !vm.storagePolicy :
        host.capabilities.vmFileStorageMove || host.capabilities.vmMixedStorageMove);
    const zfs = Boolean(vm.systemDiskZfsPoolGuid);
    if (canMoveLiveVMStorage && (local || zfs && host.capabilities.vmStorageLiveMove) &&
      vm.status === "running" && !vm.paused) return "live";
    if (canMoveVMStorage && (local || zfs && host.capabilities.vmStorageMove) &&
      (vm.status === "stopped" || vm.status === "failed")) return "offline";
    return undefined;
  }

  function vmMenuItems(vm: Resource): ResourceMenuItem[] {
    const item = (view: VMView, label: string, icon: string) => ({ id: view, label, icon, run: () => openVM(vm.id, view) });
    const items: ResourceMenuItem[] = [item("details", t("Åbn VM", "Open VM"), "vm")];
    const host = byID.get(vm.hostId);
    if (canPowerVM && csrf && host?.status === "reachable" && host.capabilities.vmPower) {
      for (const action of powerActionsFor(vm)) {
        items.push({ id: action, label: powerActionName(action, t), icon: "bolt",
          run: () => openVM(vm.id, "power", { id: crypto.randomUUID(), action }) });
      }
    }
    if (canOpenConsole && host?.status === "reachable" && !vm.stale && (vm.status === "running" || vm.paused)) {
      items.push(item("console", t("Åbn konsol", "Open console"), "remote"));
    }
    if (canEditVM && host?.capabilities.vmEdit) {
      items.push(item("configuration", t("Redigér konfiguration", "Edit configuration"), "list"));
    }
    const diskMove = storageMoveMode(vm, host);
    if (diskMove) {
      items.push(item("storage", diskMove === "live" ? t("Flyt systemdisk under drift", "Move system disk live") :
        t("Flyt systemdisk", "Move system disk"), "storage"));
    }
    if (canReadMetrics) items.push(item("history", t("Statistik", "Stats"), "pulse"));
    return items;
  }


  async function downloadDiagnostics(host: Host) {
    if (!supportCSRF || supportDownload) return;
    setSupportDownload(host.id);
    setFailure(null);
    try {
      const archive = await downloadHostSupportBundle(host.id, supportCSRF);
      const url = URL.createObjectURL(archive);
      const link = document.createElement("a");
      link.href = url;
      link.download = "BBHyper-support-" + host.id + ".zip";
      document.body.append(link);
      link.click();
      link.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (error) {
      setFailure(error);
    } finally {
      setSupportDownload(undefined);
    }
  }

  function hostMenuItems(host: Host): ResourceMenuItem[] {
    const hostScope: Scope = { kind: "host", id: host.id };
    const page = (view: View, label: string, icon: string) => ({ id: view, label, icon, run: () => navigate(view, hostScope) });
    return [
      { id: "overview", label: t("Værtsstatus", "Host status"), icon: "host",
        run: () => { closeResourceMenu(); chooseScope(hostScope, roots.get(host.id)?.id); } },
      ...(openHostConsole && host.capabilities.hostConsole ? [{ id: "console", label: t("Åbn værtskonsol", "Open host console"),
        icon: "remote", run: () => openHostConsole(host) }] : []),
      ...(supportCSRF && !supportDownload ? [{ id: "support", label: supportLabel, icon: "list",
        run: () => { closeResourceMenu(true); void downloadDiagnostics(host); } }] : []),
      page("hosts", t("Værtstilslutning", "Host connections"), "link"),
      page("quorum", t("Klyngequorum", "Cluster quorum"), "cluster"),
      page("storage", t("Lager", "Storage"), "storage"),
      page("network", t("Gæstenetværk", "Guest networks"), "link"),
      ...(canReadDisks ? [page("disks", t("Fysiske diske", "Physical disks"), "storage")] : []),
    ];
  }

  const menuName = menuVM?.name ?? menuHost?.name;
  const contextMenu = resourceMenu && menuName && <ResourceContextMenu
    key={resourceMenu.kind + "/" + resourceMenu.id + "/" + resourceMenu.x + "/" + resourceMenu.y}
    name={menuName} x={resourceMenu.x} y={resourceMenu.y} close={closeResourceMenu}
    choices={menuVM ? vmMenuItems(menuVM) : menuHost ? hostMenuItems(menuHost) : []} />;

  return <div className="shell" data-rail-hidden={railHidden || undefined}>
    <header className="global-bar platform-bar">
      <button type="button" className="platform-icon desktop-rail-toggle" aria-controls="platform-navigation" aria-expanded={!railHidden}
        aria-label={railHidden ? t("Vis navigation", "Show navigation") : t("Skjul navigation", "Hide navigation")}
        onClick={() => {
          localStorage.setItem("bbhyper-rail", railHidden ? "open" : "hidden");
          setRailHidden(!railHidden);
        }}>{glyph("list")}</button>
      <button ref={mobileMenuButton} type="button" className="platform-icon platform-navigation-toggle"
        aria-label={t("Navigation", "Navigation")} aria-expanded={navigationOpen} aria-controls="platform-navigation"
        onClick={() => setNavigationOpen(open => !open)}>{glyph("list")}</button>
      <Brand />
      <span className="platform-title">{t("Virtualiseringsplatform", "Virtualization platform")}</span>
      {canRead && <label className="global-search">
        {glyph("search")}
        <input ref={search} type="search" aria-label={t("Søg i hele infrastrukturen", "Search all infrastructure")}
          placeholder={t("Søg i hele platformen…", "Search the platform…")} value={query} onChange={event => {
            clearJobNavigation();
            setNavigationOpen(false);
            setQuery(event.target.value);
            setScope(all);
            setKind("");
            setView("overview");
          }} />
        <kbd aria-hidden="true">Ctrl + K</kbd>
      </label>}
      <div className="header-account">
        <StudioIndex key={activeView} t={t}/>
        <UserGuide t={t} links={{
          ...(canRead ? { overview: () => navigate("overview",scope), network: () => navigate("network",scope), storage: () => navigate("storage",scope) } : {}),
          ...(canManage && canApprovePXE && canRead ? { hosts: () => navigate("hosts") } : {}),
          ...(canRead && canReadMetrics ? { monitor: () => navigate("monitor",scope) } : {}),
          ...(canDocker ? { docker: () => navigate("docker",scope) } : {}),
          ...(canReadBackups ? { backups: () => navigate("backups") } : {}),
          ...(canManageUpdates ? { updates: () => navigate("updates") } : {}),
          ...(canReadJobs ? { jobs: () => navigate("jobs") } : {}),
        }} />
        {canReadAlerts && <NotificationCenter csrf={user.permissions.includes("notifications.ack") ? csrf : undefined}
          t={t} language={language} openAlerts={() => navigate("alerts")} />}
        <details className="account">
          <summary aria-label={t("Konto", "Account")} title={accountName}>
            <span className="avatar" aria-hidden="true">{accountName.slice(0, 2).toUpperCase()}</span>
            <span className="account-name">{accountName.split("@")[0]}</span><span className="caret" aria-hidden="true">⌄</span>
          </summary>
          <div className="account-menu"><span>{accountName}</span>{preferences}<button type="button" className="secondary" onClick={onLogout}>{t("Log ud", "Sign out")}</button></div>
        </details>
      </div>
    </header>
    <div className="app-body">
      <aside className="rail" id="platform-navigation" data-expanded={navigationOpen}
        onKeyDown={event => {
          if (event.key === "Escape" && navigationOpen) {
            setNavigationOpen(false);
            mobileMenuButton.current?.focus();
          }
        }}>
        {canRead && <nav className="rail-overview" aria-label={t("Forside", "Home")}>
          <button type="button" className="nav-item" aria-current={activeView === "overview" && !scopeSelection && !kind && !queryText ? "page" : undefined}
            onClick={() => navigate("overview")}>{glyph("overview")}{t("Oversigt", "Overview")}</button>
        </nav>}
        {canRead && <div className="rail-inventory">
          <h2><button type="button" aria-expanded={inventoryOpen} aria-controls={inventoryTree}
            onClick={() => setInventoryOpen(open => !open)}>{glyph("cluster")}{t("Inventar", "Inventory")}<span aria-hidden="true">{inventoryOpen ? "⌃" : "⌄"}</span></button></h2>
          <nav id={inventoryTree} hidden={!inventoryOpen} className="tree" aria-label={t("Ressourcetræ", "Resource tree")}>
            <button type="button" className="tree-select tree-root" aria-current={activeView === "datacenters" && currentScope?.kind === "all" && !selectedID ? "page" : undefined} onClick={() => navigate("datacenters")}>
              {glyph("site")}<span>{t("Alle datacentre", "All datacenters")}</span>
            </button>
            {[...sites.values()].map(site => {
              const siteScope: Scope = { kind: "datacenter", id: site.id };
              return <TreeBranch key={site.id} title={site.name} icon="site" initialOpen active={currentScope && sameScope(currentScope,siteScope)} onSelect={() => chooseScope(siteScope)} t={t}>
                {[...site.clusters.values()].map(cluster => {
                  const clusterScope: Scope = { kind: "cluster", id: cluster.id };
                  return <TreeBranch key={cluster.id} title={cluster.name} icon="cluster" initialOpen active={currentScope && sameScope(currentScope,clusterScope)} onSelect={() => chooseScope(clusterScope)} t={t}>
                    {cluster.hosts.map(hostBranch)}
                  </TreeBranch>;
                })}
                {site.standalone.map(hostBranch)}
              </TreeBranch>;
            })}
          </nav>
        </div>}
        <nav className="workspaces" aria-label={t("Arbejdsområder", "Workspaces")}>
          {(canRead || canInspectNodes || canApprovePXE) && <button className="nav-item" aria-current={activeView === "hosts" ? "page" : undefined} onClick={() => navigate("hosts")}>{glyph("host")}{t("Værter", "Hosts")}</button>}
          {canRead && <button className="nav-item" aria-current={activeView === "overview" && kind === "vm" ? "page" : undefined} onClick={() => { navigate("overview", scope); setKind("vm"); }}>{glyph("vm")}{t("Virtuelle maskiner", "Virtual machines")}</button>}
          {canRead && <button className="nav-item" aria-current={activeView === "network" ? "page" : undefined} onClick={() => navigate("network", scope)}>{glyph("link")}{t("Gæstenetværk", "Guest networks")}</button>}
          {canReadMetrics && canRead && <button className="nav-item" aria-current={activeView === "monitor" ? "page" : undefined}
            onClick={() => navigate("monitor", scope)}>{glyph("pulse")}{t("Overvågning", "Monitoring")}</button>}
          {(canReadJobs || canReadAudit) && <button className="nav-item"
            aria-current={showingJobs || activeView === "audit" ? "page" : undefined} onClick={() => {
              if (jobID && view === "jobs") closeJob();
              else navigate(canReadJobs ? "jobs" : "audit");
            }}>
            {glyph("list")}{canReadJobs && canReadAudit ? t("Opgaver og hændelser", "Jobs and events") :
              canReadJobs ? pageLabels.jobs : pageLabels.audit}
            {canReadJobs && <span className="nav-job-count" title={runningJobs < 0 ? t("Kunne ikke hente antal", "Count unavailable") : t("Igangværende og i kø","Active and queued")} aria-live="polite">{runningJobs < 0 ? "(?)" : runningJobs > 0 ? `(${runningJobs})` : ""}</span>}
          </button>}
          {(canRead || canReadDisks || canImport || canDeleteISO) && <WorkspaceGroup title={t("Infrastruktur", "Infrastructure")} icon="cluster"
            active={activeView === "overview" && kind === "container" ? "containers" :
              ["docker","storage", "disks", "media", "quorum"].includes(activeView) ? activeView : undefined}>
            {canDocker && <button className="nav-item" aria-current={activeView === "docker" ? "page" : undefined} onClick={() => navigate("docker",scope)}>{glyph("container")}Docker</button>}
            {canRead && <button className="nav-item" aria-current={activeView === "overview" && kind === "container" ? "page" : undefined} onClick={() => { navigate("overview", scope); setKind("container"); }}>{glyph("container")}LXC</button>}
            {canRead && <button className="nav-item" aria-current={activeView === "storage" ? "page" : undefined} onClick={() => navigate("storage")}>{glyph("storage")}{t("Lager", "Storage")}</button>}
            {canReadDisks && <button className="nav-item" aria-current={activeView === "disks" ? "page" : undefined} onClick={() => navigate("disks")}>{glyph("storage")}{t("Fysiske diske", "Physical disks")}</button>}
            {(canImport || canDeleteISO) && <button className="nav-item" aria-current={activeView === "media" ? "page" : undefined} onClick={() => navigate("media")}>{glyph("storage")}{t("Installationsmedier", "Installation media")}</button>}
            {canRead && <button className="nav-item" aria-current={activeView === "quorum" ? "page" : undefined} onClick={() => navigate("quorum")}>{glyph("cluster")}{t("Klyngequorum", "Cluster quorum")}</button>}
          </WorkspaceGroup>}
          {(canReadBackups || hasNamespaces || canOpenRecovery || canReadAlerts || canManageMetricTokens || canManageUpdates) &&
            <WorkspaceGroup title={t("Drift", "Operations")} icon="bolt"
              active={["backups", "recovery", "alerts", "metrics", "updates"].includes(activeView) ? activeView : undefined}>
              {(canReadBackups || hasNamespaces) && <button className="nav-item" aria-current={activeView === "backups" ? "page" : undefined} onClick={() => navigate("backups")}>{glyph("backup-datastore")}{t("Backup og gendannelse", "Backup and recovery")}</button>}
              {canOpenRecovery && <button className="nav-item" aria-current={activeView === "recovery" ? "page" : undefined} onClick={() => navigate("recovery")}>{glyph("list")}{t("Gendannelsescenter", "Recovery Center")}</button>}
              {canReadAlerts && <button className="nav-item" aria-current={activeView === "alerts" ? "page" : undefined} onClick={() => navigate("alerts")}>{glyph("alert")}{t("Alarmer", "Alerts")}</button>}
              {canManageMetricTokens && <button className="nav-item" aria-current={activeView === "metrics" ? "page" : undefined} onClick={() => navigate("metrics")}>{glyph("overview")}{t("Målingseksport", "Metrics export")}</button>}
              {canManageUpdates && <button className="nav-item" aria-current={activeView === "updates" ? "page" : undefined} onClick={() => navigate("updates")}>{glyph("update")}{t("Opdateringer", "Updates")}</button>}
            </WorkspaceGroup>}
          {(canReadAccounts || canManageAPITokens) && <WorkspaceGroup title={t("Administration", "Administration")} icon="host"
            active={activeView === "accounts" || activeView === "tokens" ? activeView : undefined}>
            {canManageAPITokens && <button className="nav-item" aria-current={activeView === "tokens" ? "page" : undefined}
              onClick={() => navigate("tokens")}>{glyph("host")}{t("API-tokens", "API tokens")}</button>}
            {canReadAccounts && <button className="nav-item" aria-current={activeView === "accounts" ? "page" : undefined}
              onClick={() => navigate("accounts")}>{glyph("host")}{t("Brugere og rettigheder", "Users and permissions")}</button>}
          </WorkspaceGroup>}
        </nav>
        {canRead && <div className="rail-foot" role="status">
          <i className="connection-dot" data-state={reachable === inventory.hosts.length && reachable > 0 ? "reachable" : "unknown"} aria-hidden="true" />
          {data ? t(reachable + "/" + inventory.hosts.length + " værter tilgængelige", reachable + "/" + inventory.hosts.length + " hosts reachable") : t("Indlæser inventar…", "Loading inventory…")}
        </div>}
      </aside>
      <main className="workspace" id="workspace">
        {canRead && <nav className="platform-breadcrumbs" aria-label={t("Placering", "Location")}>
          <ol>
            {breadcrumbs.map(({ label, scope: itemScope }) => <li key={itemScope.kind}>
              {itemScope.kind === "all" && glyph("overview")}
              <button type="button" onClick={() => chooseScope(itemScope)}>{label}</button>
            </li>)}
            {!(activeView === "overview" && showDashboard && scopeHost) && <li aria-current="page">{pageLabels[activeView]}</li>}
          </ol>
          <div className="inventory-refresh">
            <span role="status">{refreshed && t("Opdateret ", "Refreshed ") + refreshed.toLocaleTimeString(language === "da" ? "da-DK" : "en-GB")}</span>
            <button type="button" onClick={refreshInventory} disabled={refreshing} aria-busy={refreshing}>
              {glyph("update")}{refreshing ? t("Henter…", "Loading…") : t("Opdatér inventar", "Refresh inventory")}
            </button>
          </div>
        </nav>}
        {canRead && scope.kind !== "all" && activeView !== "jobs" && <nav className="platform-context" aria-label={t("Ressourcevisninger", "Resource views")}>
          <a href="#workspace" aria-current={activeView === "overview" && !kind ? "page" : undefined}
            onClick={event => { event.preventDefault(); chooseScope(scope); }}>{glyph("overview")}{t("Oversigt", "Overview")}</a>
          <a href="#workspace" aria-current={activeView === "overview" && kind === "vm" ? "page" : undefined}
            onClick={event => { event.preventDefault(); navigate("overview", scope); setKind("vm"); }}>{glyph("vm")}{t("Virtuelle maskiner", "Virtual machines")}</a>
          {canDocker && <a href="#workspace" aria-current={activeView==="docker"?"page":undefined}
            onClick={event=>{event.preventDefault();navigate("docker",scope);}}>{glyph("container")}Docker</a>}
          <a href="#workspace" aria-current={activeView === "overview" && kind === "container" ? "page" : undefined}
            onClick={event => { event.preventDefault(); navigate("overview", scope); setKind("container"); }}>{glyph("container")}LXC</a>
          {([{ id: "hosts", icon: "host" }, { id: "storage", icon: "storage" }, { id: "network", icon: "link" },
            { id: "quorum", icon: "cluster" }, ...(canReadMetrics ? [{ id: "monitor", icon: "pulse" } as const] : []),
            ...(canManageUpdates ? [{ id: "updates", icon: "update" } as const] : [])] as const)
            .map(({ id, icon }) => <a key={id} href="#workspace" aria-current={activeView === id ? "page" : undefined}
              onClick={event => { event.preventDefault(); navigate(id, scope); }}>{glyph(icon)}{pageLabels[id]}</a>)}
        </nav>}
        {canReadJobs && canReadAudit && !jobID && (view === "audit" || view === "jobs") &&
          <nav className="platform-context" aria-label={t("Opgaver og hændelser", "Jobs and events")}>
            <a href="#workspace" aria-current={view === "jobs" ? "page" : undefined}
              onClick={event => { event.preventDefault(); navigate("jobs", scope); }}>{glyph("list")}{pageLabels.jobs}</a>
            <a href="#workspace" aria-current={view === "audit" ? "page" : undefined}
              onClick={event => { event.preventDefault(); navigate("audit"); }}>{glyph("overview")}{pageLabels.audit}</a>
          </nav>}
        {view === "overview" && !canCreateVM && csrf && <SelfService key={"self-"+user.id} csrf={csrf} t={t} />}
        {(!canRead || (!canPowerVM && view === "overview")) && <InventoryAccess controlsOnly={canRead} key={user.id} csrf={csrf} t={t} />}
        {inventoryError !== null && <p role="alert" className="error">{errorText(inventoryError,t)}</p>}
        {sessionError !== null && <p role="alert" className="error">{errorText(sessionError,t)}</p>}
        {failure !== null && <p role="alert" className="error">{errorText(failure,t)}</p>}
        {view !== "jobs" && <Activity mode={jobID ? "hidden" : "visible"}>
        {(view === "overview" || view === "datacenters") && canRead ? showDashboard ? (showVM && canCreateVM || showContainer && canManageContainers) ? createForms :
          <Dashboard hosts={hosts} resources={scoped} loaded={data !== null} scopeName={scopeName} siteCount={siteCount}
            clusterCount={clusterCount} lastContact={mostRecent} canReadMetrics={canReadMetrics} actions={quickActions}
            t={t} language={language} onFilter={setKind} onDocker={canDocker ? ()=>navigate("docker",scope) : undefined} onHost={host => chooseScope({ kind: "host", id: host.id }, roots.get(host.id)?.id)}
            selectedHost={scopeHost} datacenterOverview={view === "datacenters" || scope.kind === "datacenter"} recentJobs={canReadJobs && <RecentJobs csrf={canReadAlerts && user.permissions.includes("notifications.ack") ? csrf : undefined} hosts={hosts}
              scope={scope} language={language} t={t} onSelect={showJob} onAll={() => navigate("jobs")} />}
            onHostMenu={openHostMenu} onVM={openVM} onVMMenu={openVMMenu}
            renderStatus={value => <Status value={value} t={t} />} statusOf={statusOf}>
              {(view === "datacenters" || scope.kind === "datacenter") && data && hosts.length > 0 && <InfrastructureTopology hosts={hosts} t={t}
                onDatacenter={id => chooseScope({ kind: "datacenter", id })}
                onHost={host => chooseScope({ kind: "host", id: host.id }, roots.get(host.id)?.id)} />}
            </Dashboard> : <>
          <header className="page-heading">
            <div><p className="breadcrumb">{t("Infrastruktur", "Infrastructure")} <span aria-hidden="true">/</span> {scopeName ?? "—"}</p><h1>{kind === "vm" || kind === "container" ? pageLabels.overview : t("Driftsoverblik", "Operations overview")}</h1></div>
            {(scopeConsole || (scopeHost && supportCSRF) || canCreateVM || canManage || canManageContainers) && <div className="vm-heading-actions">
              {scopeConsole && <button className="secondary" type="button" onClick={() => openHostConsole?.(scopeConsole)}>{t("Åbn værtskonsol", "Open host console")}</button>}
              {scopeHost && supportCSRF && <button className="secondary" type="button" disabled={Boolean(supportDownload)}
                onClick={() => void downloadDiagnostics(scopeHost)}>{supportDownload === scopeHost.id ?
                  t("Henter diagnostik…", "Downloading support bundle…") : supportLabel}</button>}
              {canManage && <button type="button" className={canCreateVM ? "secondary" : "primary"} onClick={connect}>{t("Tilslut vært", "Connect host")}</button>}
              {canManageContainers && <button type="button" className="secondary" aria-expanded={showContainer}
                onClick={() => { setShowContainer(!showContainer); setShowVM(false); }}>{t("Opret LXC", "Create LXC")}</button>}
              {canCreateVM && <button type="button" className="secondary" aria-expanded={showVM==="import"} onClick={()=>{setShowContainer(false);setShowVM(showVM==="import"?false:"import")}}>{t("Importér VM","Import VM")}</button>}
              {canCreateVM && <button type="button" className="primary" aria-expanded={Boolean(showVM)&&showVM!=="import"} onClick={() => { setShowVM(showVM==="import"||!showVM); setShowContainer(false); }}>
                <span aria-hidden="true">+</span> {t("Opret VM", "Create VM")}
              </button>}
            </div>}
          </header>
          {createForms}
          {isVMList ? <PageSummary label={t("VM-overblik", "VM overview")} items={[
            {label:t("Virtuelle maskiner", "Virtual machines"), value:matchingScope.length, icon:"vm"},
            {label:t("Kører", "Running"), value:matchingScope.filter(vm => statusOf(vm) === "running").length, icon:"pulse"},
            {label:t("Stoppet", "Stopped"), value:matchingScope.filter(vm => statusOf(vm) === "stopped").length, icon:"host"},
          ]} /> : <>
          <div className="scope-summary">
            <span>{siteCount} {t(siteCount === 1 ? "datacenter" : "datacentre", siteCount === 1 ? "datacenter" : "datacenters")}</span>
            <span>{clusterCount} {t(clusterCount === 1 ? "klynge" : "klynger", clusterCount === 1 ? "cluster" : "clusters")}</span>
            {mostRecent && <span className="latest">{t("Seneste kontakt", "Last contact")} <strong>{formatTime(mostRecent,language,true)}</strong></span>}
          </div>
          <div className="metrics" aria-label={t("Ressourcestatus", "Resource status")}>
            {kinds.map(([id, da, en]) =>
              <Metric key={id} id={id} title={t(da,en)} resources={scoped.filter(resource => resource.kind === id)}
                available={hosts.length > 0} pressed={kind === id} onSelect={() => setKind(kind === id ? "" : id)} t={t} />)}
          </div>
          </>}
          <div className={isVMList ? "resource-fleet" : "inventory-layout"}>
            <section className="surface" aria-label={isVMList ? t("VM-inventar", "VM inventory") : t("Ressourcer", "Resources")}>
              <header className="section-heading"><h2>{isVMList ? t("VM-inventar", "VM inventory") : t("Ressourcer", "Resources")}</h2><span className="counter">{filtered.length}</span></header>
              {isVMList ? <div className="filters fleet-filters">
                <label><span className="sr-only">{t("Søg i VM’er", "Search VMs")}</span>
                  <input type="search" value={vmSearch} onChange={event => setVMSearch(event.currentTarget.value)}
                    placeholder={t("Søg på navn eller vært…", "Search by name or host…")} />
                </label>
                <label>{t("Status", "Status")} <select value={vmState} onChange={event => setVMState(event.currentTarget.value)}>
                  <option value="">{t("Alle", "All")}</option>
                  {vmState && !vmStatuses.includes(vmState) && <option value={vmState}>{t(...(statusLabels[vmState] ?? [vmState, vmState]))}</option>}
                  {vmStatuses.map(status => <option key={status} value={status}>{t(...(statusLabels[status] ?? [status, status]))}</option>)}
                </select></label>
                {hosts.length > 1 && <label>{t("Vært", "Host")} <select value={activeVMHost} onChange={event => setVMHostFilter(event.currentTarget.value)}>
                  <option value="">{t("Alle", "All")}</option>
                  {hosts.map(host => <option key={host.id} value={host.id}>{host.name}</option>)}
                </select></label>}
              </div> : <div className="filters" aria-label={t("Ressourcetyper", "Resource types")}>
                <button className="filter" type="button" aria-pressed={kind === ""} onClick={() => setKind("")}>{t("Alle", "All")}</button>
                {kinds.map(([id, da, en]) => <button key={id} className="filter" type="button" aria-pressed={kind === id} onClick={() => setKind(id)}>{t(da,en)}</button>)}
              </div>}
              <StudioExplorer label={t("Ressourcekort","Resource map")} t={t} entries={filtered.map(r=>({
                id:r.id,title:r.name,note:byID.get(r.hostId)?.name,icon:r.kind,
                path:[{label:t("Vært","Host"),value:byID.get(r.hostId)?.name},{label:kindLabel(r,t),value:r.name},
                  {label:"Status",value:<Status value={r.status} t={t}/>},...(r.kind==="vm"?[{label:"IP",value:r.networkObservedIps?.join(", ")}]:[])],
                action:t("Vis detaljer","View details"),open:()=>r.kind==="vm"?openVM(r.id):setSelectedID(r.id)
              }))}/>
              <div className="table-wrap">
                <table className="resource-table">
                  <thead><tr><th scope="col">{t("Navn", "Name")}</th><th scope="col">{t("Placering", "Location")}</th><th scope="col">Status</th>
                    {isVMList && <><th scope="col">vCPU</th><th scope="col">RAM</th><th scope="col">{t("Systemdisk", "System disk")}</th>
                      <th scope="col">{t("Handlinger", "Actions")}</th></>}
                  </tr></thead>
                  <tbody>{filtered.map(resource => {
                    const host = byID.get(resource.hostId);
                    return <tr key={resource.id} data-selected={resource.id === selected?.id}
                      onContextMenu={resource.kind === "vm" ? event => openVMMenu(event, resource) :
                        resource.kind === "host" && host ? event => openHostMenu(event, host) : undefined}>
                      <td><button className="resource-link" type="button"
                        aria-haspopup={resource.kind === "vm" ? "dialog" : undefined}
                        aria-pressed={resource.kind === "vm" ? undefined : resource.id === selected?.id}
                        onClick={() => resource.kind === "vm" ? openVM(resource.id) : setSelectedID(resource.id)}>
                        <span className="resource-icon">{glyph(resource.kind)}</span>
                        <span><strong>{resource.kind === "host" ? host?.name ?? resource.name : resource.name}</strong><small>{kindLabel(resource,t)}</small></span>
                      </button>{!isVMList && resource.kind === "vm" &&
                        <button className="vm-menu-trigger" type="button" aria-haspopup="menu" aria-label={t("Handlinger for ", "Actions for ") + resource.name}
                          onClick={event => openVMMenu(event, resource, true)}>···</button>}
                        {resource.kind === "host" && host && <button className="vm-menu-trigger" type="button" aria-haspopup="menu"
                          aria-label={t("Handlinger for ", "Actions for ") + host.name}
                          onClick={event => openHostMenu(event, host, true)}>···</button>}</td>
                      <td>{host?.name || resource.node || "—"}<small>{host?.datacenter}</small></td>
                      <td><Status value={statusOf(resource)} t={t} /></td>
                      {isVMList && <>
                        <td>{!resource.stale ? resource.actualVcpus ?? resource.cpuCapacity ?? "—" : "—"}</td>
                        <td>{!resource.stale ? guestCapacity(resource.totalMemory) : "—"}</td>
                        <td>{!resource.stale ? guestCapacity(resource.totalDisk) : "—"}</td>
                        <td className="fleet-actions">
                          {canOpenConsole && host?.status === "reachable" && !resource.stale && (resource.status === "running" || resource.paused) &&
                            <button type="button" className="vm-menu-trigger" aria-label={t("Åbn konsol for ", "Open console for ") + resource.name}
                              onClick={() => openVM(resource.id, "console")}>{glyph("remote")}</button>}
                          <button type="button" className="vm-menu-trigger" aria-haspopup="menu" aria-label={t("Handlinger for ", "Actions for ") + resource.name}
                            onClick={event => openVMMenu(event, resource, true)}>···</button>
                        </td>
                      </>}
                    </tr>;
                  })}</tbody>
                </table>
              </div>
              {!filtered.length && <p className="empty">{data ? t("Ingen ressourcer matcher visningen.", "No resources match this view.") : t("Ingen ressourcer indlæst.", "No resources loaded.")}</p>}
            </section>
            {!isVMList && renderDetails(selected)}
          </div>
        </> : view === "hosts" && (canRead || canInspectNodes) ?
          <>
            <HostConnections allHosts={inventory.hosts} hosts={hosts} resources={scoped} selectedHost={hostDetail?.id} onSelectHost={setHostDetailID}
              canReadMetrics={canReadMetrics} refresh={refreshInventory} loaded={data !== null} canRead={canRead} canManage={canManage}
              canManageSSH={canManageSSH} canInspectNodes={canInspectNodes} canEnrollNodes={canEnrollNodes} canLaunchBMC={canLaunchBMC}
              canApprovePXE={canApprovePXE} csrf={csrf} showForm={showForm} setShowForm={setShowForm} busy={busy} change={change}
              clearScope={scope.kind === "all" ? undefined : () => setScope(all)} onHostMenu={openHostMenu} onConsole={openHostConsole}
              openJob={canReadJobs ? showJob : undefined} openUpdate={canManageUpdates ? openHostUpdate : undefined} t={t} language={language} />
            {hostDetail && canRead && <Dashboard hosts={[hostDetail]} resources={scoped.filter(item => item.hostId === hostDetail.id)}
              selectedHost={hostDetail} hostDetails loaded={data !== null} scopeName={hostDetail.name} siteCount={1} clusterCount={hostDetail.clusterId ? 1 : 0}
              lastContact={hostDetail.lastContact} canReadMetrics={canReadMetrics} actions={[]} t={t} language={language}
              hostTabs={<nav className="platform-context host-detail-tabs" aria-label={t("Værtsvisninger", "Host views")}>
                <a href="#workspace" aria-current="page" onClick={event => event.preventDefault()}>{glyph("overview")}{t("Oversigt", "Overview")}</a>
                {canReadDisks && <a href="#workspace" onClick={event => { event.preventDefault(); navigate("disks", {kind: "host", id: hostDetail.id}); }}>
                  {glyph("storage")}{t("Hardware", "Hardware")}</a>}
                <a href="#workspace" onClick={event => { event.preventDefault(); navigate("network", {kind: "host", id: hostDetail.id}); }}>
                  {glyph("link")}{t("Netværk", "Networking")}</a>
                <a href="#workspace" onClick={event => { event.preventDefault(); navigate("storage", {kind: "host", id: hostDetail.id}); }}>
                  {glyph("storage")}{t("Lager", "Storage")}</a>
                <a href="#workspace" onClick={event => { event.preventDefault(); navigate("overview", {kind: "host", id: hostDetail.id}); setKind("vm"); }}>
                  {glyph("vm")}{t("Virtuelle maskiner", "Virtual machines")}</a>
                {canReadJobs && <a href="#workspace" onClick={event => { event.preventDefault(); navigate("jobs", {kind: "host", id: hostDetail.id}); }}>
                  {glyph("list")}{t("Opgaver", "Jobs")}</a>}
              </nav>}
              hostLinks={{ disks: canReadDisks ? () => navigate("disks", {kind: "host", id: hostDetail.id}) : undefined,
                network: () => navigate("network", {kind: "host", id: hostDetail.id}) }}
              onFilter={filter => { navigate("overview", {kind: "host", id: hostDetail.id}); setKind(filter); }}
              onHost={host => chooseScope({kind: "host", id: host.id}, roots.get(host.id)?.id)}
              recentJobs={canReadJobs && <RecentJobs csrf={canReadAlerts && user.permissions.includes("notifications.ack") ? csrf : undefined} hosts={[hostDetail]} scope={{kind:"host", id:hostDetail.id}} language={language} t={t} onSelect={showJob}
                onAll={() => navigate("jobs", {kind: "host", id: hostDetail.id})} />}
              onHostMenu={openHostMenu} onVM={openVM} onVMMenu={openVMMenu}
              renderStatus={value => <Status value={value} t={t} />} statusOf={statusOf} />}
          </> :
          view === "quorum" && canRead ? <Suspense fallback={<p className="empty" role="status">{t("Henter klynger…", "Loading clusters…")}</p>}>
            <Quorum hosts={hosts} loaded={data !== null} language={language} t={t}
              csrf={canManageQuorum && canReadJobs ? csrf : undefined} onQueued={showJob} />
          </Suspense> :
          view === "docker" && canDocker ? showVM && canCreateVM ? <CreateVM canManageIP={canManagePortGroups} dockerMode
            hosts={hosts.filter(h=>h.status==="reachable" && h.capabilities.vmDocker && h.capabilities.vmCreate)}
            isoSources={[]} csrf={csrf} t={t} onClose={()=>setShowVM(false)} onCreated={id=>{setShowVM(false);showJob(id);}} canImport={canImport} /> :
            <Docker hosts={hosts} resources={scoped} csrf={csrf} t={t} setup={canCreateVM && hosts.some(h=>h.status==="reachable" && h.capabilities.vmDocker && h.capabilities.vmCreate)}
              onSetup={()=>setShowVM(true)} onVMs={()=>{navigate("overview",scope);setKind("vm");}}/> :
          view === "network" && canRead ? <GuestNetworks editCSRF={canEditVM && canReadJobs ? csrf : undefined} openVM={id=>openVM(id,"network")} key={networkSetup?.vmID} hosts={hosts} resources={scoped} canReadMetrics={canReadMetrics}
            language={language} canManage={canManagePortGroups} canManageGateway={canManage} onInventoryChanged={refreshInventory}
            canMirror={user.permissions.includes("network.mirrors.manage")}
            initialHostID={networkSetup?.hostID} onReturn={networkSetup ? returnToVMNetwork : undefined} csrf={csrf} t={t} onQueued={showJob}
            recentJobs={canReadJobs && <RecentJobs csrf={canReadAlerts && user.permissions.includes("notifications.ack") ? csrf : undefined} hosts={hosts} scope={scope} kindPrefix="network." language={language} t={t}
              onSelect={showJob} onAll={() => navigate("jobs", scope)} />} /> :
          view === "storage" && canRead ? <Storage hosts={hosts} resources={scoped} loaded={data !== null}
            language={language} t={t} csrf={canManageZFS && canReadJobs ? csrf : undefined}
            onOpenVM={(id, diskId) => openVM(id, "storage", undefined, diskId)}
            canReadMetrics={canReadMetrics} canReadRecoveryDisks={canReadRecoveryDisks} recoveryCSRF={recoveryCSRF}
            recoveryAnalysisCSRF={canReadRecoveryDisks ? csrf : undefined}
            policyCSRF={canManageZFS ? csrf : undefined} multipathCSRF={canManageMultipath && canReadJobs ? csrf : undefined} onQueued={showJob} /> :
          view === "disks" && canReadDisks ? <Suspense fallback={<p className="empty" role="status">{t("Henter diskinventar…", "Loading disk inventory…")}</p>}>
            <PhysicalDisks key={scope.kind === "host" ? scope.id : ""} initialHost={scope.kind === "host" ? scope.id : ""}
              inventoryHosts={hosts} resources={scoped} canReadMetrics={canReadMetrics}
              storageCSRF={canManageLocalDatastores && canReadJobs ? csrf : undefined}
              onVM={id => openVM(id, "storage")} onQueued={showJob} language={language} t={t} />
          </Suspense> :
          view === "media" && (canImport || canDeleteISO) ? <MediaImports hosts={inventory.hosts.filter(host => host.status === "reachable")}
            initialHost={scopeHost?.id ?? ""} canImport={canImport} canDelete={canDeleteISO} csrf={csrf} t={t} onQueued={showJob} /> :
          view === "backups" && !canReadBackups && hasNamespaces ? <Suspense fallback={null}>
            <NamespaceBackups language={language} csrf={csrf} t={t} />
          </Suspense> :
          view === "backups" && canReadBackups ? <Suspense fallback={<p className="empty" role="status">{t("Henter backup…", "Loading backups…")}</p>}>
            <Backups manageScopes={user.permissions.includes("roles.manage") && user.permissions.includes("backups.retention") && canReadAccounts} language={language} t={t} csrf={csrf} canVerify={user.permissions.includes("backups.verify")}
              canCreate={user.permissions.includes("backups.create")} canRestore={user.permissions.includes("backups.restore")}
              canCheck={user.permissions.includes("backups.test")} canCopy={user.permissions.includes("backups.copy")}
              canRetain={user.permissions.includes("backups.retention")}
              canManageRepositories={user.permissions.includes("backups.repositories.manage")}
              openJob={canReadJobs ? showJob : undefined} openDiskImport={canCreateVM && canRead ? (hostID, diskName) => {
                chooseScope(all);
                setShowVM({hostID, diskName});
              } : undefined} />
          </Suspense> :
          view === "recovery" && canOpenRecovery ? <Suspense fallback={<p className="empty" role="status">{t("Indlæser gendannelsescenter…", "Loading Recovery Center…")}</p>}>
            <RecoveryCenter hosts={hosts} resources={inventory.resources} loaded={data !== null} canReadQuorum={canRead && canManageQuorum}
              canReadDisks={canRead && canReadRecoveryDisks} language={language} t={t} csrf={csrf}
              recoveryCSRF={recoveryCSRF} canExerciseReplicas={canExerciseReplicas}
              canScheduleReplication={user.permissions.includes("vms.storage.replicate.peer")}
              showExerciseJob={canReadJobs ? showJob : undefined} onQueued={showJob} />
          </Suspense> :
          view === "monitor" && canReadMetrics && canRead ?
            <Monitoring hosts={hosts} resources={scoped} language={language} t={t}
              openAlerts={canReadAlerts ? () => navigate("alerts", scope) : undefined}
              openExport={canManageMetricTokens ? () => navigate("metrics", scope) : undefined} /> :
          view === "metrics" && canManageMetricTokens ? <Suspense fallback={<p className="empty" role="status">{t("Henter målingseksport…", "Loading metrics export…")}</p>}>
            <MetricsExport csrf={csrf} language={language} t={t} />
          </Suspense> :
          view === "alerts" && canReadAlerts ? <Suspense fallback={<p className="empty" role="status">{t("Henter alarmer…", "Loading alerts…")}</p>}>
            <Notifications csrf={csrf} hosts={inventory.hosts} resources={inventory.resources} language={language} t={t}
              canAck={user.permissions.includes("notifications.ack")} canManage={user.permissions.includes("notifications.manage")}
              openResource={(id, resourceId) => {
                if (resourceId && inventory.resources.some(resource => resource.id === resourceId && resource.kind === "vm")) {
                  openVM(resourceId);
                } else {
                  chooseScope({ kind: "host", id }, resourceId);
                }
              }} openJob={showJob} />
          </Suspense> :
          view === "updates" && canManageUpdates ? <Suspense fallback={<p className="empty" role="status">{t("Indlæser opdateringer…", "Loading updates…")}</p>}>
            <UpdateCenter canPower={canPowerVM && canReadJobs && canRead} csrf={csrf} hosts={inventory.hosts} language={language} t={t} openJob={canReadJobs ? showJob : undefined} focus={updateFocus} />
          </Suspense> :
          view === "audit" && canReadAudit ? <Suspense fallback={<p className="empty" role="status">{t("Henter auditlog…", "Loading audit log…")}</p>}>
            <AuditLog language={language} t={t} />
          </Suspense> :
          view === "tokens" && canManageAPITokens ? <Suspense fallback={<p className="empty" role="status">{t("Henter tokens…", "Loading tokens…")}</p>}>
            <MetricsExport key="tokens" apiMode csrf={csrf} language={language} t={t} />
          </Suspense> :
          view === "accounts" && canReadAccounts ? <Suspense fallback={<p className="empty" role="status">{t("Henter brugere…", "Loading users…")}</p>}>
            <LocalAccounts hosts={inventory.hosts} self={user.id} csrf={csrf} permissions={user.permissions} language={language} t={t} />
          </Suspense> :
          <p>{t("Din rolle har ingen arbejdsområder.", "Your role has no workspaces.")}</p>}
        </Activity>}
        {showingJobs && canReadJobs && <Jobs hosts={inventory.hosts} resources={inventory.resources} id={jobID} language={language} t={t}
            onSelect={showJob} onBack={closeJob} backButton={jobBack}
            openHostUpdate={canManageUpdates ? openHostUpdate : undefined}
            backLabel={view === "jobs" ? t("Tilbage til opgaver", "Back to jobs") :
              view === "updates" ? t("Tilbage til opdateringer", "Back to updates") : t("Tilbage", "Back")}
            canManagePortGroups={canManagePortGroups} canCreateVM={canCreateVM} canExportVM={canExportVM} canDeleteVM={canDeleteVM} canDeleteDisk={canDeleteDisk} canDeleteISO={canDeleteISO} canResizeVMDisk={canResizeVMDisk}
            canSetVMDiskLimits={canSetVMDiskLimits} canMoveVMStorage={canMoveVMStorage} canMoveLiveVMStorage={canMoveLiveVMStorage}
            canTransferVMDataDisk={canEditVM && canMoveVMStorage} canRemoveVMDataDisk={canEditVM && canDeleteDisk}
            canManageZFS={canManageZFS} canManageLocalDatastores={canManageLocalDatastores}
            canManageMultipath={canManageMultipath} canManageContainers={canManageContainers}
            canUsePrivilegedContainers={canUsePrivilegedContainers} canManageQuorum={canManageQuorum}
            canManageSnapshots={user.permissions.includes("backups.create")} canRestoreSnapshots={user.permissions.includes("backups.restore")}
            canExerciseReplicas={canExerciseReplicas} csrf={csrf}
            onImportExport={canRead ? (hostID, exportID) => {
              chooseScope(all);
              setShowVM({hostID, exportID});
            } : undefined} />}
      </main>
    </div>
    {(!vmWindow || jobID) && contextMenu}
    {consoleHost && canOpenHostConsole && <Suspense fallback={<p role="status" className="empty">{t("Indlæser konsol…", "Loading console…")}</p>}>
      <SerialConsole key={consoleHost.id} host={consoleHost} t={t} onClose={() => setConsoleHost(undefined)} />
    </Suspense>}
    {vmWindow && !jobID && <VMWindow key={vmWindow.id} title={windowVM?.name ?? t("Virtuel maskine", "Virtual machine")}
      placement={windowVM && byID.get(windowVM.hostId)} t={t} onClose={() => { setResourceMenu(undefined); setVMWindow(undefined); }}
      view={vmWindow.view} status={windowVM && statusOf(windowVM)}
      showConsole={canOpenConsole} showStats={canReadMetrics}
      showSnapshots={Boolean(canReadBackups && windowVM && byID.get(windowVM.hostId)?.capabilities.vmFilesystemSnapshots)}
      selectView={view => openVM(vmWindow.id, view)}
      onMenu={windowVM ? (event, anchored) => openVMMenu(event, windowVM, anchored) : undefined}>
      {windowVM && vmWindow.view === "snapshots" && canReadBackups ?
        <Suspense fallback={<p role="status" className="empty">{t("Indlæser snapshots…", "Loading snapshots…")}</p>}>
          <VMSnapshotWorkspace vm={windowVM} language={language} t={t}
            scheduleCSRF={user.permissions.includes("backups.create") ? csrf : undefined}
            restoreCSRF={user.permissions.includes("backups.restore") ? csrf : undefined}
            openJob={canReadJobs ? showJob : undefined} />
        </Suspense> : windowVM ? renderDetails(windowVM, vmWindow.view, vmWindow.power, true, vmWindow.diskId) : <p className="empty" role="status">{t("VM’en findes ikke længere i inventaret.", "The VM is no longer in the inventory.")}</p>}
      {contextMenu}
    </VMWindow>}
  </div>;
}

function InfrastructureTopology({ hosts, t, onDatacenter, onHost }: {
  hosts: Host[]; t: Translate; onDatacenter: (id: string) => void; onHost: (host: Host) => void;
}) {
  const sites = new Map<string, { name: string; hosts: Host[] }>();
  for (const host of hosts) {
    const site = sites.get(host.datacenterId) ?? { name: host.datacenter, hosts: [] };
    site.hosts.push(host);
    sites.set(host.datacenterId, site);
  }
  return <section className="surface infrastructure-topology" aria-label={t("Infrastrukturtopologi", "Infrastructure topology")}>
    <header className="section-heading"><h2>{t("Infrastrukturtopologi", "Infrastructure topology")}</h2></header>
    <ul className="infrastructure-sites">
      {[...sites].map(([id, site]) => <li key={id}>
        <button type="button" className="infrastructure-site" onClick={() => onDatacenter(id)}>
          {glyph("site")}<strong>{site.name}</strong>
          <small>{site.hosts.filter(host => host.status === "reachable").length} / {site.hosts.length} {t("forbundet", "reachable")}</small>
        </button>
        <ul className="infrastructure-hosts">
          {site.hosts.map(host => <li key={host.id}>
            <button type="button" className="infrastructure-node" aria-label={t("Se vært ", "View host ") + host.name} onClick={() => onHost(host)}>
              {glyph("host")}<span>{host.cluster && <small>{host.cluster}</small>}{host.name}</span><Status value={host.status} t={t} />
            </button>
          </li>)}
        </ul>
      </li>)}
    </ul>
  </section>;
}

function Monitoring({ hosts, resources, language, t, openAlerts, openExport }: {
  hosts: Host[]; resources: Resource[]; language: Language; t: Translate;
  openAlerts?: () => void; openExport?: () => void;
}) {
  const [selectedSite, setSelectedSite] = useState("");
  const [selectedCluster, setSelectedCluster] = useState("");
  const [selectedHost, setSelectedHost] = useState("");
  const [selectedVM, setSelectedVM] = useState("");
  const measuredResources = resources.filter(resource => resource.kind === "host" || resource.kind === "vm");
  const measuredHostIDs = new Set(measuredResources.map(resource => resource.hostId));
  const measuredHosts = hosts.filter(host => measuredHostIDs.has(host.id));
  const sites = new Map(measuredHosts.map(host => [host.datacenterId, host.datacenter]));
  const siteID = sites.has(selectedSite) ? selectedSite : "";
  const siteHosts = measuredHosts.filter(host => !siteID || host.datacenterId === siteID);
  const clusters = new Map(siteHosts.flatMap(host => host.clusterId && host.cluster ? [[host.clusterId, host.cluster] as const] : []));
  const clusterID = clusters.has(selectedCluster) ? selectedCluster : "";
  const scopeHostIDs = new Set(siteHosts.filter(host => !clusterID || host.clusterId === clusterID).map(host => host.id));
  const options = siteID || clusterID ? measuredResources.filter(resource => scopeHostIDs.has(resource.hostId)) : measuredResources;
  const hostID = options.some(item => item.hostId === selectedHost) ? selectedHost : options[0]?.hostId;
  const guests = options.filter(item => item.hostId === hostID && item.kind === "vm");
  const hostResource = options.find(item => item.hostId === hostID && item.kind === "host");
  const resource = guests.find(item => item.id === selectedVM) ?? hostResource ?? guests[0];
  return <>
    <header className="page-heading monitoring-heading">
      <div className="page-heading-identity">
        <span className="page-heading-icon">{glyph("pulse")}</span>
        <div><h1>{t("Overvågning", "Monitoring")}</h1>
          <p>{t("CPU, hukommelse, disk og netværk for værter og VM’er.", "CPU, memory, disk, and network metrics for hosts and VMs.")}</p></div>
      </div>
      {(openAlerts || openExport) && <div className="vm-heading-actions">
        {openAlerts && <button className="secondary" type="button" onClick={openAlerts}>{t("Se alarmer", "View alerts")}</button>}
        {openExport && <button className="secondary" type="button" onClick={openExport}>{t("Målingseksport", "Metrics export")}</button>}
      </div>}
    </header>
    {resource ? <Suspense fallback={<p role="status" className="empty">{t("Henter målinger…", "Loading measurements…")}</p>}>
      <MetricHistory resource={resource} language={language} t={t} overviewFilters={<div className="monitoring-picker">
        {sites.size > 1 && <label>{t("Datacenter", "Datacenter")}
          <select aria-label={t("Datacenter", "Datacenter")} value={siteID}
            onChange={event => { setSelectedSite(event.currentTarget.value); setSelectedCluster(""); }}>
            <option value="">{t("Alle datacentre", "All datacenters")}</option>
            {[...sites].map(([id, name]) => <option key={id} value={id}>{name}</option>)}
          </select>
        </label>}
        {clusters.size > 0 && <label>{t("Klynge", "Cluster")}
          <select aria-label={t("Klynge", "Cluster")} value={clusterID} onChange={event => setSelectedCluster(event.currentTarget.value)}>
            <option value="">{t("Alle klynger og værter", "All clusters and hosts")}</option>
            {[...clusters].map(([id, name]) => <option key={id} value={id}>{name}</option>)}
          </select>
        </label>}
        <label>{t("Vært", "Host")}
          <select aria-label={t("Vært", "Host")} value={hostID}
            onChange={event => { setSelectedHost(event.currentTarget.value); setSelectedVM(""); }}>
            {[...new Set(options.map(item => item.hostId))].map(id => <option key={id} value={id}>
              {hosts.find(host => host.id === id)?.name ?? options.find(item => item.hostId === id)?.node ?? id}
            </option>)}
          </select>
        </label>
        <label>{t("Virtuel maskine", "Virtual machine")}
          <select aria-label={t("Virtuel maskine", "Virtual machine")} value={resource.kind === "vm" ? resource.id : ""}
            onChange={event => setSelectedVM(event.currentTarget.value)} disabled={!guests.length}>
            {hostResource && <option value="">{t("Værtens målinger", "Host metrics")}</option>}
            {guests.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
          </select>
        </label>
      </div>} />
    </Suspense> : <p className="empty">{t("Tilslut en vært for at se målinger.", "Connect a host to see measurements.")}</p>}
  </>;
}

function ResourceContextMenu({ name, x, y, close, choices }: {
  name: string; x: number; y: number; close: (restoreFocus?: boolean) => void; choices: ResourceMenuItem[];
}) {
  const menu = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const element = menu.current;
    if (!element) return;
    element.showPopover?.();
    const margin = 8;
    element.style.left = Math.max(margin, Math.min(x, innerWidth - element.offsetWidth - margin)) + "px";
    element.style.top = Math.max(margin, Math.min(y, innerHeight - element.offsetHeight - margin)) + "px";
    element.querySelector("button")?.focus();
    function dismiss(event: PointerEvent) {
      if (event.target instanceof Node && !element?.contains(event.target)) close();
    }
    const resize = () => close();
    document.addEventListener("pointerdown", dismiss);
    window.addEventListener("resize", resize);
    return () => {
      element.hidePopover?.();
      document.removeEventListener("pointerdown", dismiss);
      window.removeEventListener("resize", resize);
    };
  }, [x, y, close]);
  return <div ref={menu} popover="manual" className="surface vm-context-menu" role="menu" aria-label={name}
    onKeyDown={event => {
      if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); close(true); return; }
      if (event.key === "Tab") { close(); return; }
      if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
      event.preventDefault();
      const buttons = Array.from(event.currentTarget.querySelectorAll("button"));
      const active = buttons.indexOf(document.activeElement as HTMLButtonElement);
      const next = (active + (event.key === "ArrowDown" ? 1 : -1) + buttons.length) % buttons.length;
      buttons[next]?.focus();
    }}>
    <p role="presentation">{name}</p>
    {choices.map(({ id, label, icon, run }) => <button key={id} type="button" role="menuitem" onClick={run}>{glyph(icon)}{label}</button>)}
  </div>;
}

function VMWindow({ title, placement, children, t, onClose, onMenu, view, status, showConsole, showStats, showSnapshots, selectView }: {
  title: string; placement?: Host; children: ReactNode; t: Translate; onClose: () => void;
  onMenu?: (event: MouseEvent, anchored?: boolean) => void;
  view: VMView; status?: string; showConsole: boolean; showStats: boolean; showSnapshots: boolean; selectView: (view: VMView) => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const pressedBackdrop = useRef(false);
  const active = view === "power" ? "details" : view;
  const tabs: { view: VMView; label: string; icon: string }[] = [
    { view: "details", label: t("Overblik", "Overview"), icon: "vm" },
  ];
  if (showConsole) tabs.push({ view: "console", label: t("Konsol", "Console"), icon: "remote" });
  if (showStats) tabs.push({ view: "history", label: t("Statistik", "Stats"), icon: "pulse" });
  tabs.push(
    { view: "configuration", label: t("Indstillinger", "Settings"), icon: "list" },
    { view: "network", label: t("Netværk", "Network"), icon: "link" },
    { view: "storage", label: t("Lager", "Storage"), icon: "storage" },
  );
  if (showSnapshots || active === "snapshots") tabs.push({ view: "snapshots", label: t("Snapshots", "Snapshots"), icon: "storage" });
  useLayoutEffect(() => {
    const element = dialog.current;
    if (!element) return;
    const trigger = document.activeElement;
    element.showModal();
    element.querySelector<HTMLButtonElement>('#vm-tab-network[aria-selected="true"]')?.focus();
    return () => {
      element.close();
      if (trigger instanceof HTMLElement && trigger.isConnected) trigger.focus({ preventScroll: true });
    };
  }, []);
  function contextMenu(event: MouseEvent) {
    const target = event.target;
    if (!(target instanceof Element) || target.closest("dialog") !== dialog.current ||
      target.closest("input, textarea, select, [contenteditable], a")) return;
    onMenu?.(event);
  }
  function isBackdrop(event: MouseEvent<HTMLDialogElement>) {
    if (event.target !== event.currentTarget) return false;
    const area = event.currentTarget.getBoundingClientRect();
    return event.clientX < area.left || event.clientX >= area.right ||
      event.clientY < area.top || event.clientY >= area.bottom;
  }
  return <dialog ref={dialog} className="surface vm-window" aria-labelledby="vm-window-title" onCancel={event => {
    event.preventDefault();
    onClose();
  }} onPointerDown={event => { pressedBackdrop.current = isBackdrop(event); }}
    onClick={event => {
      if (pressedBackdrop.current && isBackdrop(event)) onClose();
      pressedBackdrop.current = false;
    }}>
    <header className="vm-window-heading" onContextMenu={contextMenu}>
      <div className="vm-window-identity">
        <span className="vm-window-icon">{glyph("vm")}</span>
        <div>
          {placement && <p className="vm-placement">{placement.datacenter} <span aria-hidden="true">›</span> {placement.name}</p>}
          <div className="vm-window-name"><h2 id="vm-window-title">{title}</h2>{status && <Status value={status} t={t} />}</div>
        </div>
      </div>
      <div className="vm-heading-actions">
        {view !== "console" && <StudioIndex key={view} t={t}/>}
          {showConsole && view !== "console" && <button className="primary" type="button"
          onClick={() => selectView("console")}>{glyph("remote")}{t("Konsol", "Console")}</button>}
        {onMenu && <button className="vm-menu-trigger" type="button" aria-haspopup="menu"
          aria-label={t("Handlinger for ", "Actions for ") + title} onClick={event => onMenu(event, true)}>···</button>}
        <button className="secondary" type="button" onClick={onClose}>{t("Luk", "Close")}</button>
      </div>
    </header>
    <div className="vm-workspace-tabs" role="tablist" aria-label={t("VM-menu", "VM menu")} onKeyDown={event => {
      if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
      event.preventDefault();
      const current = tabs.findIndex(tab => tab.view === active);
      const next = event.key === "Home" ? 0 : event.key === "End" ? tabs.length - 1 :
        (current + (event.key === "ArrowRight" ? 1 : -1) + tabs.length) % tabs.length;
      event.currentTarget.querySelectorAll<HTMLButtonElement>("[role=tab]")[next]?.focus();
      selectView(tabs[next].view);
    }}>
      {tabs.map(tab => <button key={tab.view} id={"vm-tab-" + tab.view} type="button" role="tab"
        aria-selected={active === tab.view} tabIndex={active === tab.view ? 0 : -1} aria-controls="vm-tab-content"
        onClick={() => selectView(tab.view)}>{glyph(tab.icon)}{tab.label}</button>)}
    </div>
    <div className="vm-window-content" id="vm-tab-content" role="tabpanel" aria-labelledby={"vm-tab-" + active}
      onContextMenu={active === "console" ? undefined : contextMenu}>{children}</div>
  </dialog>;
}

function WorkspaceGroup({ title, icon, active, children }: { title: string; icon: string; active?: string; children: ReactNode }) {
  const disclosure = useRef<HTMLDetailsElement>(null);
  useLayoutEffect(() => {
    if (active && disclosure.current) disclosure.current.open = true;
  }, [active]);
  return <details ref={disclosure} name="bbhyper-workspace-groups" className="workspace-group" data-current={active ? true : undefined}>
    <summary className="nav-item">{glyph(icon)}<span>{title}</span></summary>
    <div className="workspace-group-items">{children}</div>
  </details>;
}

function TreeBranch({ title, icon, initialOpen = false, active, onSelect, onMenu, children, t }: {
  title: string; icon: string; initialOpen?: boolean; active?: boolean;
  onSelect: () => void; onMenu?: (event: MouseEvent, anchored?: boolean) => void; children: ReactNode; t: Translate;
}) {
  const [open, setOpen] = useState(initialOpen);
  return <div className="tree-branch">
    <div className="tree-row" data-active={active || undefined}
      onContextMenu={onMenu && (event => onMenu(event))}>
      {children ? <button className="tree-toggle" type="button" aria-expanded={open}
        aria-label={(open ? t("Fold sammen", "Collapse") : t("Fold ud", "Expand")) + " " + title} onClick={() => setOpen(!open)}>{open ? "▾" : "▸"}</button> :
        <span className="tree-toggle" aria-hidden="true" />}
      <button type="button" className="tree-select" title={title} aria-current={active ? "true" : undefined} onClick={onSelect}>{glyph(icon)}<span>{title}</span></button>
      {onMenu && <button type="button" className="vm-menu-trigger" aria-haspopup="menu"
        aria-label={t("Handlinger for ", "Actions for ") + title} onClick={event => onMenu(event, true)}>···</button>}
    </div>
    {children && open && <div className="tree-children">{children}</div>}
  </div>;
}

function Metric({ id, title, resources, available, pressed, onSelect, t }: {
  id: string; title: string; resources: Resource[]; available: boolean; pressed: boolean; onSelect: () => void; t: Translate;
}) {
  const active = resources.filter(isActive).length;
  const uncertain = resources.filter(resource => statusOf(resource) === "unknown").length;
  const inactive = resources.length - active - uncertain;
  const activeText = id === "host" ? active + " online" : id === "storage" ?
    t(active + (active === 1 ? " tilgængeligt" : " tilgængelige"), active + " available") : t(active + " kører", active + " running");
  const explanation = [
    activeText,
    inactive ? t(inactive + " øvrige", inactive + " other") : "",
    uncertain ? t(uncertain + " ukendte", uncertain + " unknown") : "",
  ].filter(Boolean).join(" · ");
  return <button type="button" className="metric surface" aria-pressed={pressed} onClick={onSelect}>
    <span className="metric-top">{glyph(id)}<span>{title}</span></span>
    <strong>{available ? resources.length : "—"}</strong>
    <span className="metric-bar" aria-hidden="true">
      {active > 0 && <i className="metric-active" style={{ flex: active }} />}
      {inactive > 0 && <i className="metric-inactive" style={{ flex: inactive }} />}
      {uncertain > 0 && <i className="metric-unknown" style={{ flex: uncertain }} />}
    </span>
    <small>{available ? explanation : t("Afventer forbindelse", "Awaiting connection")}</small>
  </button>;
}

function VMWorkspacePanel({ title, children, actions, icon, toolbar }: {
  title: string; children: ReactNode; actions?: ReactNode; icon?: string; toolbar?: ReactNode;
}) {
  return <section className="surface vm-workspace-panel">
    <header className="section-heading"><h3>{icon && glyph(icon)}{title}</h3>{toolbar}</header>
    <div className="vm-workspace-panel-body">{children}</div>
    {actions && <footer className="vm-workspace-actions">{actions}</footer>}
  </section>;
}

function AgentStatus({guest,t}:{guest:ReturnType<typeof useVMGuestAgent>;t:Translate}){
  return <>{guest.status}{guest.report?.agentVersion && " · "+guest.report.agentVersion}
    {(guest.state==="unresponsive"||guest.state==="disabled")&&<details className="agent-help">
      <summary>{t("Tilslut gæsteagent","Connect guest agent")}</summary>
      {guest.state==="disabled"&&<p>{t("Stop VM’en, vælg Tilslut QEMU Guest Agent under Indstillinger, og start VM’en igen.",
        "Stop the VM, enable QEMU Guest Agent under Settings and start the VM again.")}</p>}
      <p>{t("På Ubuntu eller Debian skal du logge ind i det installerede system via VM’ens konsol og køre følgende kommandoer.",
        "On Ubuntu or Debian, sign in to the installed system through the VM console and run the following commands.")}</p>
      <pre><code>{"sudo apt update\nsudo apt install -y qemu-guest-agent\nsudo systemctl start qemu-guest-agent\nsystemctl is-active qemu-guest-agent"}</code></pre>
      <p>{t("Når tjenesten viser active, skal status her skifte til Installeret og kører.",
        "When the service reports active, the status here should change to Installed and running.")}</p>
    </details>}
  </>;
}

function ResourceDetails({ resource, host, hostVMs, t, language, onHost, installationAction, powerAction, containerActions, editAction, memoryAction, cpuAction, networkEditAction, exportAction, dataDiskAction, resizeDiskAction, storageMoveAction, localReplicationAction, peerReplicationAction, diskLimitsAction, deleteAction, canOpenConsole, canReadMetrics, networkRateCSRF, networkEditCSRF, networkJobID, openNetworkJob, onNetworkQueued, refreshInventory, mode, selectView }: {
  resource?: Resource; host?: Host; hostVMs: Resource[]; t: Translate; language: Language; onHost: (id: string) => void;
  installationAction?: ReactNode;
  powerAction?: ReactNode;
  containerActions?: ReactNode;
  editAction?: ReactNode;
  memoryAction?: ReactNode;
  cpuAction?: ReactNode;
  networkEditAction?: ReactNode;
  exportAction?: ReactNode;
  dataDiskAction?: ReactNode;
  resizeDiskAction?: ReactNode;
  storageMoveAction?: ReactNode;
  localReplicationAction?: ReactNode;
  peerReplicationAction?: ReactNode;
  diskLimitsAction?: ReactNode;
  deleteAction?: ReactNode;
  canOpenConsole: boolean;
  canReadMetrics: boolean;
  networkRateCSRF?: string;
  networkEditCSRF?: string;
  networkJobID?: string;
  openNetworkJob?: (id: string) => void;
  onNetworkQueued: (id: string) => void;
  refreshInventory: () => void;
  mode: VMView;
  selectView?: (view: VMView) => void;
}) {
  const [consoleKind, setConsoleKind] = useState<ConsoleKind | undefined>(mode === "console" ? "graphical" : undefined);
  const [showHistory, setShowHistory] = useState(mode === "history");
  const guest = useVMGuestAgent((mode === "details" || !selectView) && resource?.kind === "vm" ? resource : undefined, host, t);
  if (!resource) return <aside className="surface detail" aria-label={t("Detaljer", "Details")}>
    <header className="section-heading"><h2>{t("Detaljer", "Details")}</h2></header>
    <p className="empty">{t("Vælg en ressource i inventaret.", "Choose a resource in the inventory.")}</p>
  </aside>;
  const number = new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB", { maximumFractionDigits: 1 });
  const units = (bytes: number) => number.format(bytes / 2 ** 30) + " GiB";
  const allocation = (bytes: number) => {
    if (bytes >= 2 ** 30) return units(bytes);
    if (bytes >= 2 ** 20) return number.format(bytes / 2 ** 20) + " MiB";
    if (bytes >= 2 ** 10) return number.format(bytes / 2 ** 10) + " KiB";
    return number.format(bytes) + " B";
  };
  const portGroup = host?.capabilities.portGroups?.find(group => group.vlan === resource.networkVlan &&
    (!resource.networkGeneration || group.generation === resource.networkGeneration));
  const isVM = resource.kind === "vm";
  const showConsole = isVM && canOpenConsole && Boolean(host);
  const consoleAvailable = host?.status === "reachable" && !resource.stale && (resource.status === "running" || resource.paused);
  const vmTools = editAction || exportAction || resizeDiskAction || storageMoveAction || diskLimitsAction;
  const networkLabel = portGroup ? portGroupLabel(portGroup, t) :
    resource.networkVlan ? "VLAN " + resource.networkVlan : t("Frakoblet", "Disconnected");
  if (selectView && mode === "console") {
    return <section className="vm-workspace-console">
      {showConsole && consoleAvailable ? <>
        <div className="vm-console-modes" role="group" aria-label={t("Konsoltype", "Console type")}>
          <button type="button" aria-pressed={consoleKind === "graphical"} onClick={() => setConsoleKind("graphical")}>{t("Grafisk", "Graphical")}</button>
          <button type="button" aria-pressed={consoleKind === "serial"} onClick={() => setConsoleKind("serial")}>{t("Seriel", "Serial")}</button>
        </div>
        <Suspense fallback={<p role="status" className="empty">{t("Indlæser konsol…", "Loading console…")}</p>}>
          {consoleKind === "serial" ? <SerialConsole resource={resource} t={t} embedded /> : <GraphicalConsole resource={resource} t={t} embedded />}
        </Suspense>
      </> : <p className="empty">{t("Konsollen er tilgængelig, når VM’en kører og værten er forbundet.",
        "The console is available while the VM is running and its host is reachable.")}</p>}
    </section>;
  }
  if (selectView && mode === "history") {
    return canReadMetrics ? <Suspense fallback={<p role="status" className="empty">{t("Henter målinger…", "Loading measurements…")}</p>}>
      <MetricHistory resource={resource} language={language} t={t} embedded />
    </Suspense> : null;
  }
  if (selectView && mode === "configuration") {
    return <VMWorkspacePanel title={t("VM-indstillinger", "VM settings")}
      actions={(exportAction || deleteAction) && <>{exportAction}{deleteAction}</>}>
      <div className={editAction ? "vm-configuration-columns" : undefined}>
        <VMSettingsDetails key={resource.hostId + "/" + resource.externalId + "/" + resource.configurationRevision}
          vm={resource} host={host} hostVMs={hostVMs} memory={resource.totalMemory === undefined ? "—" : units(resource.totalMemory)}
          memoryAction={memoryAction} cpuAction={cpuAction} network={networkLabel} t={t} />
        {editAction && <section className="surface vm-configuration-editor">
          <header className="section-heading"><h4>{t("Rediger virtuel maskine", "Edit virtual machine")}</h4></header>
          <div className="vm-workspace-editor">{editAction}</div>
        </section>}
      </div>
    </VMWorkspacePanel>;
  }
  if (selectView && mode === "network") {
    return <VMWorkspacePanel title={t("Gæstenetværk", "Guest network")}>
      <VMNetworkDetails key={resource.hostId + "/" + resource.externalId}
        vm={resource} host={host} network={networkLabel} portGroup={portGroup} t={t}
        editConnection={networkEditAction}
        rateCSRF={networkRateCSRF} editCSRF={networkEditCSRF} onQueued={onNetworkQueued}
        jobID={networkJobID} openJob={openNetworkJob} onSettled={refreshInventory}
        openSettings={() => selectView("configuration")} />
    </VMWorkspacePanel>;
  }
  if (selectView && mode === "storage") {
    return <VMWorkspacePanel title={t("Diske og medier", "Disks and media")}>
      {!resource.stale && resource.storageFault && <p className="error" role="alert">
        {resource.storageFault === "no-space" ?
          t("VM’en er sat på pause, fordi lageret er fuldt.", "The VM is paused because its storage is full.") :
          t("VM’en er sat på pause efter en lagerfejl.", "The VM is paused after a storage error.")}
      </p>}
      {dataDiskAction}
      <dl className="properties">
        {resource.storagePolicy && <><dt>{t("Lagerpolitik", "Storage policy")}</dt><dd>{resource.storagePolicy.name}</dd></>}
        <dt>{t("Tilsluttet ISO", "Attached ISO")}</dt><dd className="digest">{resource.externalISO?.path ?? resource.iso ?? "—"}</dd>
        {resource.diskLimits && <DiskLimitValues limits={resource.diskLimits} t={t} />}
      </dl>
      {(resizeDiskAction || storageMoveAction || diskLimitsAction || installationAction) &&
        <div className="vm-workspace-tools">{resizeDiskAction}{storageMoveAction}{diskLimitsAction}{installationAction}</div>}
      {localReplicationAction}
      {peerReplicationAction}
    </VMWorkspacePanel>;
  }
  const ubuntuPhases: Record<string, [string, string]> = {
    ready: ["Klar", "Ready"],
    installing: ["Installerer Ubuntu", "Installing Ubuntu"],
    booting_installed_guest: ["Starter fra systemdisken", "Booting from the installed disk"],
    verified: ["Første opstart verificeret", "First boot verified"],
    installer_failed: ["Installationsfejl", "Installation failed"],
    guest_verification_failed: ["Fejl ved verificering af gæsten", "Guest verification failed"],
  };
  const utilization: { label: string; value: number; capacity: number; text: string }[] = [];
  if (!resource.stale && resource.memoryBytes !== undefined && resource.totalMemory && resource.totalMemory > 0) {
    utilization.push({ label: "RAM", value: resource.memoryBytes, capacity: resource.totalMemory, text: units(resource.memoryBytes) + " / " + units(resource.totalMemory) });
  }
  if (!resource.stale && resource.diskBytes !== undefined && resource.totalDisk && resource.totalDisk > 0) {
    utilization.push({ label: t("Lager", "Storage"), value: resource.diskBytes, capacity: resource.totalDisk, text: units(resource.diskBytes) + " / " + units(resource.totalDisk) });
  }
  if (selectView && isVM) {
    const openConsole = () => selectView("console");
    const ip = vmNetworkAddresses(resource, host, guest.report);
    const guestIPs = [...new Set([ip.primary, ...ip.additional].flatMap(adapter => adapter.addresses))];
    return <div className="vm-overview-grid" data-console={showConsole}>
      <div className="vm-overview-column">
        {showConsole && <VMWorkspacePanel title={t("Grafisk konsol", "Graphical console")} icon="remote"
          toolbar={<button type="button" className="workspace-link" disabled={!consoleAvailable} onClick={openConsole}>{t("Åbn konsol i stort format", "Open full-size console")}</button>}>
          {consoleAvailable ? <VMConsolePreview key={resource.hostId + "/" + resource.externalId} vm={resource} t={t} open={openConsole} /> :
            <div className="vm-overview-console">
              {glyph("remote")}
              <p>{t("Konsollen er tilgængelig, når VM’en kører og værten er forbundet.",
                "The console is available while the VM is running and its host is reachable.")}</p>
            </div>}
        </VMWorkspacePanel>}
        <div className="vm-overview-devices">
          <VMWorkspacePanel title={t("Lager", "Storage")} icon="storage"
            actions={<button type="button" className="secondary" onClick={() => selectView("storage")}>{t("Vis diske og medier", "View disks and media")}</button>}>
            <dl className="properties">
              <dt>{t("Systemdisk", "System disk")}</dt><dd>{resource.totalDisk == null ? "—" : units(resource.totalDisk)}</dd>
              <dt>{t("Datadiske", "Data disks")}</dt><dd>{resource.dataDisks?.length ?? 0}</dd>
              <dt>{t("Tilsluttet ISO", "Attached ISO")}</dt><dd className="digest">{resource.externalISO?.path ?? resource.iso ?? "—"}</dd>
            </dl>
            {installationAction}
          </VMWorkspacePanel>
          <VMWorkspacePanel title={t("Netværk", "Networking")} icon="link"
            actions={<button type="button" className="secondary" onClick={() => selectView("network")}>{t("Vis netkort", "View network adapters")}</button>}>
            <dl className="properties">
              <dt>{t("Portgruppe", "Port group")}</dt><dd>{networkLabel}</dd>
              <dt>{t("MAC-adresse", "MAC address")}</dt><dd className="mono">{resource.networkMac ?? "—"}</dd>
              <dt>{t("IP-adresser", "IP addresses")}</dt>
              <dd className="mono">{guestIPs.join(", ") || "—"}</dd>
            </dl>
          </VMWorkspacePanel>
        </div>
      </div>
      <div className="vm-overview-column">
        {utilization.length > 0 && <VMWorkspacePanel title={t("Seneste ressourceforbrug", "Latest resource usage")} icon="pulse"
          actions={canReadMetrics && <button type="button" className="secondary" onClick={() => selectView("history")}>{t("Åbn statistik", "Open stats")}</button>}>
          <div className="utilization">{utilization.map(({ label, value, capacity, text }) => <div key={label}>
            <div className="utilization-label"><strong>{label}</strong><span>{text}</span></div>
            <progress aria-label={label} value={Math.max(0, Math.min(value, capacity))} max={capacity} />
          </div>)}</div>
        </VMWorkspacePanel>}
        <VMWorkspacePanel title={t("VM-detaljer", "VM details")} icon="list"
          actions={<button type="button" className="secondary" onClick={() => selectView("configuration")}>{t("Åbn indstillinger", "Open settings")}</button>}>
          <dl className="properties">
            <dt>Status</dt><dd><Status value={statusOf(resource)} t={t} /></dd>
            <dt>vCPU</dt><dd>{resource.actualVcpus ?? resource.cpuCapacity ?? "—"}</dd>
            <dt>RAM</dt><dd>{resource.totalMemory === undefined ? "—" : units(resource.totalMemory)}</dd>
            <dt>Firmware</dt><dd>{resource.guestFirmware?.mode === "uefi" ? "UEFI" : "BIOS"}{resource.guestFirmware?.secureBoot ? " · Secure Boot" : ""}</dd>
            {host?.capabilities.vmGuestAgent && <>
              <dt>{t("Gæsteagent", "Guest agent")}</dt><dd><AgentStatus guest={guest} t={t}/></dd>
            </>}
            {host && <><dt>{t("Placering", "Location")}</dt><dd>{host.datacenter} / {host.name}</dd></>}
            <dt>{t("Observeret", "Observed")}</dt><dd>{formatTime(resource.observedAt, language)}</dd>
          </dl>
          {resource.stale && <p className="stale">{t("Sidst kendte observation.", "Last known observation.")}</p>}
          {host?.status === "reachable" && !host.capabilities.kvmDevice && <p className="stale">{host.capabilities.vmPower ?
            t("Værten bruger QEMU-softwareemulering, fordi KVM mangler.", "The host uses QEMU software emulation because KVM is unavailable.") :
            t("Opdatér værtens agent for at kunne starte VM’en uden KVM.", "Update the host agent to start the VM without KVM.")}</p>}
          {resource.ubuntuInstallPhase && <p className="empty">Ubuntu Autoinstall · {t(...(ubuntuPhases[resource.ubuntuInstallPhase] ?? ["Ukendt", "Unknown"]))}</p>}
        </VMWorkspacePanel>
        {powerAction && <VMWorkspacePanel title={t("Hurtige handlinger", "Quick actions")} icon="update">{powerAction}</VMWorkspacePanel>}
      </div>
    </div>;
  }
  return <aside className="surface detail" aria-label={t("Detaljer", "Details")} aria-live="polite">
    <header className="section-heading"><h2>{t("Detaljer", "Details")}</h2></header>
    <div className="detail-identity">
      <div className="detail-object">
        <span className="resource-icon large">{glyph(resource.kind)}</span>
        <div><small>{kindLabel(resource,t)}</small><h3>{resource.kind === "host" ? host?.name ?? resource.name : resource.name}</h3></div>
      </div>
      <div className="detail-status"><Status value={statusOf(resource)} t={t} /></div>
    </div>
    {showConsole && <div className="detail-console-actions">
      <button type="button" className="primary" disabled={!consoleAvailable} onClick={() => selectView ? selectView("console") : setConsoleKind("graphical")}>
        {glyph("remote")}{t("Åbn konsol", "Open console")}
      </button>
      {!selectView && <button type="button" className="secondary" disabled={!consoleAvailable} onClick={() => setConsoleKind("serial")}>
        {t("Seriel konsol", "Serial console")}
      </button>}
    </div>}
    {!powerAction && resource.kind === "vm" && host?.status === "reachable" && !host.capabilities.kvmDevice && !host.capabilities.vmPower &&
      <p className="stale">{t("Værtsagenten kan oprette VM’er, men den kan ikke starte dem uden KVM. Opdatér agenten for at bruge QEMU-softwareemulering.",
        "The host agent can create VMs but cannot start them without KVM. Update the agent to use QEMU software emulation.")}</p>}
    {isVM && host?.status === "reachable" && !host.capabilities.kvmDevice && host.capabilities.vmPower &&
      <p className="stale">{t("Værten bruger QEMU-softwareemulering til VM’er, fordi KVM mangler.", "The host uses QEMU software emulation for VMs because KVM is unavailable.")}</p>}
    {powerAction}
    {containerActions}
    {!selectView && vmTools && <details className="detail-vm-tools" open={mode === "configuration" || mode === "storage" || undefined}>
      <summary>{t("Konfiguration, lager og eksport", "Configuration, storage and export")}</summary>
      <div className="detail-vm-tools-body">{editAction}{resizeDiskAction}{storageMoveAction}{diskLimitsAction}{exportAction}</div>
    </details>}
    <dl className="properties">
      {resource.kind === "vm" && <><dt>UUID</dt><dd className="mono">{resource.externalId}</dd></>}
      {resource.kind === "container" && <><dt>{t("Administration", "Management")}</dt>
        <dd>{resource.containerManaged ? "BBHyper" : t("Ekstern LXC", "External LXC")}</dd></>}
      {resource.containerManaged && <><dt>{t("Rettigheder i gæsten", "Guest privileges")}</dt>
        <dd>{resource.containerPrivileged ? t("Privilegeret", "Privileged") : t("Uprivilegeret", "Unprivileged")}</dd></>}
      {resource.kind === "vm" && <><dt>{t("Lokalt gæstenetværk", "Local guest network")}</dt><dd>{networkLabel}</dd></>}
      {isVM && host?.capabilities.vmGuestAgent && <>
        <dt>{t("Gæsteagent", "Guest agent")}</dt>
        <dd><AgentStatus guest={guest} t={t}/></dd>
      </>}
      {resource.kind === "vm" && <><dt>Firmware</dt><dd>{resource.guestFirmware?.mode === "uefi" ? "UEFI" : "BIOS"}</dd></>}
      {resource.storagePolicy && <><dt>{t("Lagerpolitik", "Storage policy")}</dt>
        <dd>{resource.storagePolicy.name} · {t("revision", "revision")} {resource.storagePolicy.revision}</dd></>}
      {resource.guestFirmware?.secureBoot && <><dt>Secure Boot</dt><dd>{t("Aktiveret", "Enabled")}</dd></>}
      {resource.guestFirmware?.tpm2 && <><dt>{t("Virtuel TPM", "Virtual TPM")}</dt><dd>2.0</dd></>}
      {resource.installationFinished && !resource.ubuntuInstallPhase && <><dt>{t("Installation", "Installation")}</dt>
        <dd>{t("Bekræftet af administrator", "Confirmed by administrator")}</dd></>}
      {resource.ubuntuInstallPhase && <><dt>Ubuntu Autoinstall</dt>
        <dd>{t(...(ubuntuPhases[resource.ubuntuInstallPhase] ?? ["Ukendt", "Unknown"]))}</dd></>}
      {resource.kind === "vm" && (resource.iso || resource.externalISO) && <>
        <dt>{t("Tilsluttet ISO", "Attached ISO")}</dt><dd className="digest">{resource.externalISO?.path ?? resource.iso}</dd></>}
      {resource.kind === "vm" && resource.isoSha256 && <><dt>SHA256</dt><dd className="mono digest">{resource.isoSha256}</dd></>}
      {resource.kind === "vm" && resource.isoSha256 && <><dt>{t("ISO-opbevaring", "ISO retention")}</dt>
        <dd>{resource.isoTemporary ? t("Midlertidig", "Temporary") : t("Permanent", "Permanent")}</dd></>}
      {resource.externalISO && <><dt>{t("ISO-opbevaring", "ISO retention")}</dt><dd>{t("Eksternt medie", "External medium")}</dd></>}
      {resource.node && <><dt>{t("Værtsnavn", "Hostname")}</dt><dd>{resource.node}</dd></>}
      {host && <><dt>{t("Datacenter", "Datacenter")}</dt><dd>{host.datacenter}</dd></>}
      {host?.cluster && <><dt>{t("Klynge", "Cluster")}</dt><dd>{host.cluster}</dd></>}
      {!resource.stale && resource.cpuCapacity !== undefined && <><dt>{resource.kind === "vm" ? "vCPU" : "CPU"}</dt><dd>{resource.cpuCapacity}</dd></>}
      {!resource.stale && resource.kind === "vm" && resource.totalMemory !== undefined && <><dt>{t("RAM-grænse", "RAM limit")}</dt><dd>{units(resource.totalMemory)}</dd></>}
      {!resource.stale && resource.kind === "vm" && resource.totalDisk !== undefined && <>
        <dt>{t("Systemdiskens kapacitet", "System disk capacity")}</dt><dd>{units(resource.totalDisk)}</dd>
        {resource.diskAllocatedBytes !== undefined && <><dt>{t("Optaget på værten", "Allocated on host")}</dt>
          <dd>{allocation(resource.diskAllocatedBytes)}</dd></>}
        {resource.systemDiskDiscard !== undefined && <><dt>TRIM / Discard</dt>
          <dd>{resource.systemDiskDiscard ? t("Aktiveret", "Enabled") : t("Ikke tilgængelig på dette lager", "Unavailable on this storage")}</dd></>}
      </>}
      {!resource.stale && resource.diskLimits && <DiskLimitValues limits={resource.diskLimits} t={t} />}
      {!resource.stale && resource.memoryPressure !== undefined && <><dt>{t("Hukommelsesventetid (60 sek.)", "Memory stalls (60 sec)")}</dt>
        <dd>{new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB", { style: "percent", maximumFractionDigits: 2 }).format(resource.memoryPressure / 100)}</dd></>}
      {resource.kind === "host" && host && <><dt>{t("Linux-kerne", "Linux kernel")}</dt><dd>{host.kernel}</dd></>}
      <dt>{t("Observeret", "Observed")}</dt><dd>{formatTime(resource.observedAt,language)}</dd>
    </dl>
    {resource.stale && <p className="stale">{t("Tilstanden er ukendt. Sidste observation vises ovenfor.", "State is unknown. The last observation is shown above.")}</p>}
    {utilization.length > 0 && <div className="utilization">
      <h3>{t("Senest målt", "Last measured")}</h3>
      {utilization.map(({label,value,capacity,text}) => <div key={label}>
        <div className="utilization-label"><strong>{label}</strong><span>{text}</span></div>
        <progress aria-label={label} value={Math.max(0,Math.min(value,capacity))} max={capacity} />
      </div>)}
    </div>}
    {installationAction}
    {!selectView && canReadMetrics && ["host", "vm", "container"].includes(resource.kind) && <>
      <div className="detail-footer">
        <button type="button" className="secondary" onClick={() => setShowHistory(true)}>
          {t("Se forbrugshistorik", "View usage history")} <span aria-hidden="true">↗</span>
        </button>
      </div>
      {showHistory && <Suspense fallback={<p role="status" className="empty">{t("Henter målinger…", "Loading measurements…")}</p>}>
        <MetricHistory resource={resource} language={language} t={t} onClose={() => setShowHistory(false)} />
      </Suspense>}
    </>}
    {showConsole && consoleKind && <Suspense fallback={<p role="status" className="empty">{t("Indlæser konsol…", "Loading console…")}</p>}>
        {consoleKind === "serial" ? <SerialConsole resource={resource} t={t} onClose={() => setConsoleKind(undefined)} /> :
          <GraphicalConsole resource={resource} t={t} onClose={() => setConsoleKind(undefined)} />}
    </Suspense>}
    {host && <footer className="detail-footer"><button className="secondary" onClick={() => onHost(host.id)}>{t("Se værtsforbindelse", "View host connection")} <span aria-hidden="true">↗</span></button></footer>}
    {!selectView && deleteAction}
  </aside>;
}

function HostConnections({ allHosts, hosts, resources, selectedHost, onSelectHost, canReadMetrics, refresh, loaded, canRead, canManage, canManageSSH, canInspectNodes, canEnrollNodes, canLaunchBMC, canApprovePXE, csrf, showForm, setShowForm, busy, change, clearScope, onHostMenu, onConsole, openJob, openUpdate, t, language }: {
  allHosts: Host[]; hosts: Host[]; resources: Resource[]; selectedHost?: string; onSelectHost: (id: string) => void; canReadMetrics: boolean; refresh: () => void;
  loaded: boolean; canRead: boolean; canManage: boolean; showForm: boolean; setShowForm: (v: boolean) => void;
  canManageSSH: boolean; canInspectNodes: boolean; canEnrollNodes: boolean; canLaunchBMC: boolean; canApprovePXE: boolean; csrf?: string; busy: string; change: Change; clearScope?: () => void; t: Translate; language: Language;
  onHostMenu: (event: MouseEvent, host: Host, anchored?: boolean) => void;
  onConsole?: (host: Host) => void;
  openJob?: (id: string) => void;
  openUpdate?: (hostId: string) => void;
}) {
  const [panel, setPanel] = useState<"preflight" | "bmc" | "pxe" | "pair" | "credentials" | undefined>(!canRead && canInspectNodes ? "preflight" : undefined);
  const hostRecords = resources.filter(item => item.kind === "host");
  const history = useHostHistory(canReadMetrics, hostRecords.map(item => item.id).sort().join(","));
  const locale = new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB", { maximumFractionDigits: 1 });
  function togglePanel(next: "preflight" | "bmc" | "pxe" | "pair" | "credentials") {
    setPanel(current => current === next ? undefined : next);
    setShowForm(false);
  }
  async function addHost(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const form = event.currentTarget;
    if (await change("/hosts", Object.fromEntries(new FormData(form)))) {
      form.reset();
      setShowForm(false);
      clearScope?.();
    }
  }
  return <>
    <header className="page-heading">
      <div className="page-heading-identity">
        <span className="page-heading-icon">{glyph("host")}</span>
        <div><h1>{t("Værter", "Hosts")}</h1><p>{t("Fysiske værter i det valgte datacenter eller den valgte klynge.", "Physical hosts in the selected datacenter or cluster.")}</p></div>
      </div>
      <div className="form-actions">
        {canManage && canApprovePXE && canRead && csrf && <button type="button" className="primary" aria-expanded={panel==="pair"}
          onClick={()=>togglePanel("pair")}>{panel==="pair"?t("Luk tilslutningsguide","Close pairing guide"):t("Forbind værter","Connect hosts")}</button>}
        {canManage && canApprovePXE && canRead && csrf && <button type="button" className="secondary"
          aria-expanded={panel==="credentials"} onClick={()=>togglePanel("credentials")}>{t("Værtens BBhyper-token","Host BBhyper token")}</button>}
        {canInspectNodes && <button type="button" className="secondary" aria-expanded={panel === "preflight"}
          onClick={() => togglePanel("preflight")}>{panel === "preflight" ? t("Luk nodekontrol", "Close node inspection") : t("Kontrollér ny node", "Inspect a new node")}</button>}
        {canInspectNodes && <button type="button" className="secondary" aria-expanded={panel === "bmc"}
          onClick={() => togglePanel("bmc")}>
          {panel === "bmc" ? t("Luk BMC-kontrol", "Close BMC inspection") : t("Kontrollér BMC", "Inspect BMC")}
        </button>}
        {canApprovePXE && <button type="button" className="secondary" aria-expanded={panel === "pxe"} onClick={() => togglePanel("pxe")}>
          {panel === "pxe" ? t("Luk PXE", "Close PXE") : t("PXE-registrering", "PXE registration")}
        </button>}
        {canManage && <button type="button" className="secondary" aria-expanded={showForm}
          onClick={() => { setShowForm(!showForm); setPanel(undefined); }}>{showForm ? t("Luk", "Close") : t("Tilføj vært", "Add host")}</button>}
        {canRead && <button type="button" className="secondary" onClick={refresh}>{t("Opdatér værtsoverblik", "Refresh host overview")}</button>}
      </div>
    </header>
    {panel==="credentials" && canManage && canApprovePXE && canRead && csrf &&
      <LocalHostToken key={csrf+allHosts.find(h=>h.endpoint==="https://127.0.0.1:9450")?.id} csrf={csrf} local={allHosts.find(h=>h.endpoint==="https://127.0.0.1:9450")} t={t}/>}
    {panel==="pair" && canManage && canApprovePXE && canRead && csrf && <Suspense fallback={<p role="status">{t("Åbner tilslutningsguide…","Opening pairing guide…")}</p>}>
      <HostPairing hosts={allHosts} csrf={csrf} refresh={refresh} t={t}/>
    </Suspense>}
    {panel === "preflight" && canInspectNodes && <Suspense fallback={<p role="status">{t("Åbner nodekontrol…", "Opening node inspection…")}</p>}>
      <NodePreflight canEnroll={canEnrollNodes} csrf={csrf} t={t} language={language} />
    </Suspense>}
    {panel === "bmc" && canInspectNodes && <Suspense fallback={<p role="status">{t("Åbner BMC-kontrol…", "Opening BMC inspection…")}</p>}>
      <NodeBMCInspection canLaunch={canLaunchBMC} csrf={csrf} t={t} />
    </Suspense>}
    {panel === "pxe" && canApprovePXE && <Suspense fallback={<p role="status">{t("Åbner PXE-registrering…", "Opening PXE registration…")}</p>}>
      <PXERegistration csrf={csrf} t={t} />
    </Suspense>}
    {showForm && canManage && <form className="surface connection-form" onSubmit={addHost}>
      <header className="section-heading"><h2>{t("Tilslut BBhyper-vært", "Connect a BBhyper host")}</h2></header>
      <div className="fields">
        <label>{t("Navn", "Name")}<input name="name" required maxLength={160} /></label>
        <label>{t("Datacenter", "Datacenter")}<input name="datacenter" required maxLength={160} /></label>
        <label>{t("Klynge (valgfri)", "Cluster (optional)")}<input name="cluster" maxLength={160} /></label>
        <label>{t("Agentens HTTPS-adresse", "Agent HTTPS address")}<input name="endpoint" type="url" required placeholder="https://bbh-host-01.example.net:9450" /></label>
        <p className="full">{t("Åbn Værter → Værtens BBhyper-token på den server, du vil tilføje. Kopiér tokenet og TLS-certifikatet derfra.","On the server you want to add, open Hosts → Host BBhyper token. Copy the token and TLS certificate from there.")}</p>
        <label className="full">{t("Værtens BBhyper-token", "Host BBhyper token")}<input name="token" type="password" required maxLength={43} autoComplete="off" /></label>
        <label className="full">{t("Værtens TLS-certifikat i PEM-format", "Host TLS certificate in PEM format")}<textarea name="tlsCertificate" required rows={3} /></label>
        <div className="form-actions full"><button className="primary" disabled={Boolean(busy)}>{busy === "/hosts" ? t("Validerer…", "Validating…") : t("Validér og tilslut", "Validate and connect")}</button></div>
      </div>
    </form>}
    {canRead && <section className="surface">
      <header className="section-heading">
        <h2>{t("Tilsluttede værter", "Connected hosts")}</h2><span className="counter">{hosts.length}</span>
        {clearScope && <button className="secondary trailing" type="button" onClick={clearScope}>{t("Vis alle værter", "Show all hosts")}</button>}
      </header>
      <div className="table-wrap"><table>
        <thead><tr>{[t("Vært", "Host"), "Status", t("Model", "Model"), "CPU", "RAM", t("Sensorer", "Sensors"),
          t("Oppetid", "Uptime"), t("Hypervisor", "Hypervisor"), ...(canManageSSH ? ["SSH"] : []), t("Handlinger", "Actions")].map(label => <th key={label} scope="col">{label}</th>)}</tr></thead>
        <tbody>{hosts.map(host => {
          const live = host.status === "reachable";
          const record = hostRecords.find(item => item.hostId === host.id && !item.stale);
          const measures = record && history[record.id];
          const cpu = live && measures && !measures.stale ? measures.points.at(-1)?.cpuPercent ?? undefined : undefined;
          const memory = live && record?.totalMemory && record.memoryBytes != null ? 100 * record.memoryBytes / record.totalMemory : undefined;
          const hardware = host.capabilities.hostHardware;
          return <tr key={host.id} data-selected={host.id === selectedHost || undefined} onContextMenu={event => onHostMenu(event, host)}>
          <td><button type="button" className="dash-row-name host-list-name" aria-current={host.id === selectedHost ? "true" : undefined}
            onClick={() => onSelectHost(host.id)}>{glyph("host")}{host.name}</button>
            {host.capabilities.installationRole === "compute" && <small>{t("Virtualiseringsvært", "Virtualization host")}</small>}
            {host.capabilities.installationRole === "all-in-one" && <small>{t("Alt-i-én", "All-in-one")}</small>}
            {host.capabilities.installationRole === "backup" && <small>{t("Backupvært", "Backup host")}</small>}
            {host.capabilities.installationRole === "quorum" && <small>{t("Quorumvært", "Quorum host")}</small>}
            <small>{host.endpoint}</small>
          </td>
          <td><Status value={host.status} t={t} /></td>
          <td>{hardware?.model || "—"}<small>{host.datacenter}{host.cluster && " / " + host.cluster}</small></td>
          <td><Meter value={cpu} channel="cpu" /></td><td><Meter value={memory} channel="ram" /></td>
          <td>{live && hardware?.cpuTemperature != null ? locale.format(hardware.cpuTemperature) + " °C" : "—"}
            {live && hardware?.fans?.map(fan => <small key={fan.name}>
              {fan.name} · {fan.fault ? t("Sensorfejl", "Sensor fault") : fan.rpm != null ? locale.format(fan.rpm) + " RPM" : "—"}
              {fan.alarm && <strong> · {t("Alarm", "Alarm")}</strong>}
            </small>)}
            {live && hardware?.memoryErrors?.map(mc => <small key={"ecc-" + mc.name}>
              ECC {mc.name} · {t("Rettede", "Corrected")} {mc.corrected == null ? "—" : locale.format(mc.corrected)}
              {" · "}{t("Urettede", "Uncorrected")} {mc.uncorrected == null ? "—" : locale.format(mc.uncorrected)}
            </small>)}
            {live && hardware?.raid?.map(array => <small key={"md-" + array.name}>
              {array.name} · {array.level} · {array.state ? (array.state === "optimal" ? t("I orden", "Optimal") : array.state === "offline" ? t("Frakoblet", "Offline") : t("Nedsat redundans", "Degraded")) : t("Manglende diske", "Missing disks")+" "+array.degraded}
              {array.state && Object.keys(array.memberFaults ?? {}).length>0 && <> · {t("Kabinet og plads","Enclosure and slot")} {Object.keys(array.memberFaults ?? {}).join(", ")}</>}
              {Object.entries(array.memberFaults ?? {}).map(([name, fault]) => fault && <strong key={name}> · {t("Fejl", "Fault")} {name}</strong>)}
            </small>)}
            {live && hardware?.temperatures?.length ? <details>
              <summary>{t("Temperaturkanaler", "Temperature channels")} · {hardware.temperatures.length}</summary>
              {hardware.temperatures.map(sensor => <small key={sensor.name}>{sensor.name} {sensor.label} · {sensor.milliCelsius == null ? "—" : locale.format(sensor.milliCelsius / 1000)+" °C"}
                {sensor.fault ? <strong> · {t("Sensorfejl","Sensor fault")}</strong> : sensor.alarm && <strong> · {t("Temperaturalarm","Temperature alarm")}</strong>}
              </small>)}
            </details> : null}
            {live && hardware?.power?.map(sensor => <small key={"power-"+sensor.name}>
              {sensor.name} {sensor.label} · {sensor.microwatts == null ? "—" : locale.format(sensor.microwatts / 1e6)+" W"}
              {sensor.alarm === true && <strong> · {t("Alarm fra strømsensor","Power sensor alarm")}</strong>}
            </small>)}
            {live && hardware?.supplies?.map(psu => <small key={"psu-"+psu.name}>
              {[psu.name,psu.model,psu.serial].filter(Boolean).join(" · ")} · {psu.present===false ?
                <strong>{t("Mangler","Absent")}</strong> : psu.health==="Good" ? t("I orden","Healthy") :
                psu.health ? <strong>{psu.health}</strong> : t("Til stede · tilstand ukendt","Present · health unknown")}
            </small>)}
            {live && hardware?.mains?.map(supply => <small key={supply.name}>
              {[supply.name,supply.model,supply.serial].filter(Boolean).join(" · ")} · {supply.online ? t("Netstrøm tilsluttet", "Mains online") : <strong>{t("Netstrøm afbrudt", "Mains offline")}</strong>}
            </small>)}
          </td>
          <td>{live ? hostUptime(hardware?.uptimeSeconds, t) : "—"}</td>
          <td>{host.version ? "BBHyper " + host.version : "—"}<small>{live && [host.capabilities.qemu?.available && (host.capabilities.kvmDevice ? "KVM / QEMU" : "QEMU"),
            host.capabilities.lxc?.available && "LXC"].filter(Boolean).join(" · ")}</small></td>
          {canManageSSH && <td><HostSSHAccess host={host.id} csrf={csrf} t={t} /></td>}
          <td><div className="host-row-actions">
            {onConsole && host.capabilities.hostConsole && <button className="secondary" type="button"
              aria-label={t("Åbn konsol på ", "Open console on ") + host.name} onClick={() => onConsole(host)}>{t("Konsol", "Console")}</button>}
            {canManage && <button className="secondary" disabled={Boolean(busy)} onClick={() => change("/hosts/" + host.id + "/refresh")}>{busy.endsWith(host.id + "/refresh") ? t("Opdaterer…", "Refreshing…") : t("Opdatér", "Refresh")}</button>}
            {canManage && <HostRestartAction host={host} csrf={csrf} t={t} openJob={openJob} openUpdate={openUpdate} />}
            <button type="button" className="vm-menu-trigger" aria-haspopup="menu" aria-label={t("Handlinger for ", "Actions for ") + host.name}
              onClick={event => onHostMenu(event, host, true)}>···</button>
          </div></td>
        </tr>})}</tbody>
      </table></div>
      {!hosts.length && <p className="empty">{loaded ? t("Ingen værter er tilsluttet.", "No hosts are connected.") : t("Indlæser værter…", "Loading hosts…")}</p>}
    </section>}
  </>;
}

function LocalHostToken({csrf,local,t}:{csrf:string;local?:Host;t:Translate}){
  const [secret,setSecret]=useState<{token:string;certificate:string}>();
  const [busy,setBusy]=useState(false);
  const [notice,setNotice]=useState("");
  const request=useRef<AbortController|null>(null);
  function hide(){
    request.current?.abort();
    setSecret(undefined);setNotice("");setBusy(false);
  }
  useEffect(()=>{
    const onVisibility=()=>{if(document.hidden)hide()};
    document.addEventListener("visibilitychange",onVisibility);
    const timer=secret?setTimeout(hide,60000):undefined;
    return ()=>{clearTimeout(timer);request.current?.abort();document.removeEventListener("visibilitychange",onVisibility)};
  },[secret,local?.id,csrf]);
  async function reveal(){
    const controller=new AbortController();
    request.current=controller;setBusy(true);setNotice("");
    try{
      const data=await api<{token:string;certificate:string}>("/nodes/local-token","POST",{confirmed:true},csrf,{signal:controller.signal});
      if(!controller.signal.aborted)setSecret(data);
    }catch{
      if(!controller.signal.aborted)setNotice(t("Adgang kræver HTTPS og en lokal superadministrator.","HTTPS and a local super administrator are required."));
    }finally{if(!controller.signal.aborted)setBusy(false)}
  }
  async function copy(value:string){
    try{await navigator.clipboard.writeText(value);setNotice(t("Kopieret til udklipsholderen.","Copied to clipboard."))}
    catch{setNotice(t("Markér teksten og kopiér manuelt.","Select the text and copy manually."))}
  }
  return <section className="surface" aria-label={t("Lokal agent","Local agent")}>
    <h2>{t("Værtens BBhyper-token","Host BBhyper token")} · {local?.name??t("Lokal vært","Local host")}</h2>
    <p>{t("Brug Forbind værter til almindelig tilslutning. Ved manuel tilslutning skal du bruge token og TLS-certifikat fra den vært, du tilføjer. Hold tokenet hemmeligt.","Use Connect hosts for normal setup. For manual setup, use the token and TLS certificate of the host being added. Keep the token secret.")}</p>
    {!local?<p>{t("Åbn denne side på den nye vært. På en vært uden panel kan root læse ","Open this page on the new host. On a host without a panel, root can read ")}<code>/etc/bbhyper-agent/token</code>.</p>:
      !secret?<button className="secondary" type="button" disabled={busy} onClick={reveal}>{t("Vis lokalt token i 60 sekunder","Show local token for 60 seconds")}</button>:
      <><p>{t("Visningen skjules ved faneskift. Ryd udklipsholderen efter brug.","Switching tabs hides the token. Clear your clipboard after use.")}</p>
      <label>Token<input readOnly value={secret.token} autoComplete="off"/></label>
      <button type="button" className="secondary" onClick={()=>copy(secret.token)}>{t("Kopiér token","Copy token")}</button>
      <label>TLS (PEM)<textarea rows={4} readOnly value={secret.certificate}/></label>
      <button type="button" className="secondary" onClick={()=>copy(secret.certificate)}>{t("Kopiér certifikat","Copy certificate")}</button>
      <button type="button" className="secondary" onClick={hide}>{t("Skjul nu","Hide now")}</button></>}
    <p role="status">{notice}</p>
  </section>;
}
