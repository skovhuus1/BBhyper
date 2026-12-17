import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Resource, type VMBootOrder, type VMCPUPolicy, type VMCPUTopology, type VMEditJob, type VMEditSettings, type VMNICModel, type VMProtection, type VMStoragePolicy } from "./api";
import { errorText, type Translate } from "./i18n";
import { policyAllowsPool } from "./storage-policies";
import { VMBootOrderSelect } from "./vm-boot-order";
import { defaultNICModel, nicModelLabel } from "./vm-nic-model";
import { NestedVirtualizationControl } from "./vm-nested-virtualization";
import { portGroupLabel } from "./vms";
import { GuestInternetChoice } from "./guest-internet-choice";

type Settings = VMEditSettings;
type Submission = Settings & { id: string };
type Draft = Settings & { groups: NonNullable<Host["capabilities"]["portGroups"]> };
const noProtection: VMProtection = { delete: false, shutdown: false };
const defaultCPUPolicy: VMCPUPolicy = { weight: 100, quotaPercent: 0 };
const automaticTopology: VMCPUTopology = { sockets: 0, cores: 0, threads: 0 };
const unavailableNetwork = -1;

export function VMEdit({ vm, host, hostVMs = [], csrf, t, onQueued, initiallyOpen = false, networkOnly = false, plannedVlan, cancelPlan, openPortGroups }: {
  vm: Resource;
  host: Host;
  hostVMs?: Resource[];
  csrf?: string;
  t: Translate;
  onQueued: (jobId: string) => void;
  initiallyOpen?: boolean;
  networkOnly?: boolean;
  plannedVlan?: number;
  cancelPlan?: () => void;
  openPortGroups?: () => void;
}) {
  const [editBase, setEditBase] = useState<Draft | undefined>(() => initiallyOpen ? draft() : undefined);
  const networkLabelID = useId();
  const memoryLabelID = useId();
  const networkOpener = useRef<HTMLButtonElement>(null);
  const networkPicker = useRef<HTMLSelectElement>(null);
  const [protection, setProtection] = useState(vm.protection ?? noProtection);
  const [pickedVlan, setPickedVlan] = useState(plannedVlan ?? vm.networkVlan ?? 0);
  const [manualTopology, setManualTopology] = useState(!!vm.cpuTopology);
  const [startDependencies, setStartDependencies] = useState(vm.startPolicy?.dependencies ?? []);
  const [dependencyToAdd, setDependencyToAdd] = useState("");
  const [repeat, setRepeat] = useState<Submission>();
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [policies, setPolicies] = useState<VMStoragePolicy[]>();
  const [policyError, setPolicyError] = useState<unknown>(null);
  const [policyReload, setPolicyReload] = useState(0);
  const stopped = !vm.stale && vm.status === "stopped";
  const revision = vm.configurationRevision;
  const poolGUID = vm.systemDiskZfsPoolGuid;
  const pool = host.capabilities.zfs?.pools?.find(candidate => candidate.guid === poolGUID);
  const availableDependencies = hostVMs.filter(candidate =>
    candidate.kind === "vm" && candidate.externalId !== vm.externalId && !candidate.stale &&
    !startDependencies.includes(candidate.externalId));
  const hasNetwork = (vm.networkVlan ?? 0) > 0;
  const noPortGroups = !hasNetwork && !host.capabilities.portGroups?.length;
  const canReachHost = !vm.stale && host.status === "reachable";
  const needsPortGroup = Boolean(csrf) && canReachHost && noPortGroups;
  const networkBlocked = !csrf ? t("Sessionen kan ikke ændre VM’en.", "This session cannot edit the VM.") :
    !canReachHost ? t("Værten er utilgængelig.", "The host is unreachable.") :
    needsPortGroup ? t("Værten har ingen netværk at vælge.", "There are no networks to choose on this host.") :
    !stopped ? host.capabilities.vmNetworkHotplug && !vm.networkHotplug ?
      t("Stop VM’en for at skifte netværk eller klargøre flere netkort til brug under drift.", "Stop the VM to switch networks or enable live adapter attachment.") :
      t("Stop VM’en for at ændre dens netværk.", "Stop the VM to change its network.") :
      !revision || !vm.cpuCapacity || !vm.totalMemory ?
        t("VM-konfigurationen er utilgængelig.", "The VM configuration is unavailable.") : "";
  const multipleAdapters = (vm.additionalNetworkAdapters?.length ?? 0) > 0;
  const networkAction = multipleAdapters
    ? hasNetwork ? t("Skift primært netværk", "Change primary network") : t("Tilslut primært netværk", "Attach primary network")
    : hasNetwork ? t("Skift netværk", "Change network") : t("Tilslut netværk", "Attach network");
  const firstConnection = networkOnly && !hasNetwork;
  const base = editBase ?? (firstConnection && !networkBlocked ? draft() : undefined);
  const groups = base?.groups ?? [];
  const pickedGroup = groups.find(group => group.vlan === pickedVlan);
  const currentGroup = host.capabilities.portGroups?.find(group => group.vlan === pickedVlan);
  const groupChanged = networkOnly && Boolean(pickedGroup && pickedGroup.generation !== currentGroup?.generation);
  const networkChange = base && (pickedVlan === 0 || pickedGroup) &&
    (pickedVlan !== base.networkVlan || Boolean(base.networkGeneration && pickedGroup?.generation !== base.networkGeneration));
  const editing = base !== undefined;
  const obsolete = editing && revision !== base.revision;
  const originalProtection = base?.protection ?? noProtection;
  const protectionChange = host.capabilities.vmProtection &&
    (protection.delete !== originalProtection.delete || protection.shutdown !== originalProtection.shutdown) ? protection : undefined;

  useEffect(() => {
    if (!editing || networkOnly || !poolGUID) return;
    const request = new AbortController();
    void api<VMStoragePolicy[]>("/storage-policies", "GET", undefined, undefined, { signal: request.signal })
      .then(items => {
        if (request.signal.aborted) return;
        setPolicies(items);
        setPolicyError(null);
      }, error => { if (!request.signal.aborted) setPolicyError(error); });
    return () => request.abort();
  }, [editing, networkOnly, poolGUID, policyReload]);

  function draft(): Draft | undefined {
    if (!vm.configurationRevision || !vm.cpuCapacity || !vm.totalMemory) return undefined;
    return {
      revision: vm.configurationRevision, name: vm.name, vcpus: vm.cpuCapacity,
      memoryMiB: vm.totalMemory / 2 ** 20, networkVlan: vm.networkVlan ?? 0,
      networkGeneration: vm.networkGeneration, groups: host.capabilities.portGroups ?? [],
      guestAgentEnabled: vm.guestAgentEnabled,
      nestedVirtualization: vm.nestedVirtualization,
      memoryBalloonMinimumMiB: vm.memoryBalloon?.minimumMiB,
      bootOrder: vm.bootOrder,
      protection: vm.protection,
      cpuTopology: vm.cpuTopology,
      cpuPolicy: vm.cpuPolicy,
      startPolicy: vm.startPolicy,
      nicModel: vm.nicModel,
    };
  }

  function open(vlan?: number) {
    setFailure(null);
    setProtection(vm.protection ?? noProtection);
    setManualTopology(!!vm.cpuTopology);
    setStartDependencies(vm.startPolicy?.dependencies ?? []);
    setDependencyToAdd("");
    const config = draft();
    const attached = config?.groups.find(group => group.vlan === config.networkVlan);
    setPickedVlan(vlan ?? (config?.networkVlan && (!attached || (config.networkGeneration && attached.generation !== config.networkGeneration))
      ? unavailableNetwork : vm.networkVlan ?? 0));
    setEditBase(config);
  }

  function close() {
    if (cancelPlan) { cancelPlan(); return; }
    setEditBase(undefined);
    setRepeat(undefined);
    setFailure(null);
    setPickedVlan(vm.networkVlan ?? 0);
    if (networkOnly) requestAnimationFrame(() => (networkPicker.current ?? networkOpener.current)?.focus());
  }

  async function send(request: Submission) {
    if (busy || !csrf) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>("/hosts/" + host.id + "/vms/" + vm.externalId + "/configuration", "PATCH", request, csrf);
      setRepeat(undefined);
      setEditBase(undefined);
      setPickedVlan(vm.networkVlan ?? 0);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      if (error instanceof RequestError && ["vm_storage_policy_changed", "vm_storage_policy_missing"].includes(error.code)) {
        setPolicyReload(previous => previous + 1);
      }
      if (!(error instanceof RequestError) || error.status >= 500) setRepeat(request);
      else setRepeat(undefined);
    } finally {
      setBusy(false);
    }
  }

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!base || obsolete || vm.stale || repeat || (networkOnly && networkBlocked)) return;
    if (!stopped) {
      if (protectionChange) {
        const { revision, name, vcpus, memoryMiB, networkVlan, networkGeneration } = base;
        void send({ id: crypto.randomUUID(), revision, name, vcpus, memoryMiB, networkVlan, networkGeneration, protection: protectionChange });
      }
      return;
    }
    const data = new FormData(event.currentTarget);
    const option = data.get("networkVlan");
    if (option === null) {
      setFailure(new RequestError(409,"vm_network_missing"));
      return;
    }
    const networkVlan = Number(option);
    const generation = groups.find(group => group.vlan === networkVlan)?.generation;
    if (networkOnly) {
      if (!networkChange || groupChanged || pickedVlan !== networkVlan) return;
      const { revision, name, vcpus, memoryMiB } = base;
      void send({ id: crypto.randomUUID(), revision, name, vcpus, memoryMiB, networkVlan, networkGeneration: generation });
      return;
    }
    const vcpus = Number(data.get("vcpus"));
    if (vm.cpuHotplugCapacity && vcpus > vm.cpuHotplugCapacity) {
      setFailure(new RequestError(400, "vm_cpu_hotplug_capacity"));
      return;
    }
    const memoryMiB = Number(data.get("memoryMiB"));
    const minimum = Number(data.get("memoryBalloonMinimumMiB"));
    if (minimum > memoryMiB) {
      setFailure(new RequestError(400, "vm_memory_balloon_range"));
      return;
    }
    let cpuTopology: VMCPUTopology | undefined;
    if (host.capabilities.vmCpuTopology) {
      const original = base.cpuTopology ?? automaticTopology;
      const topology = manualTopology ? {
        sockets: Number(data.get("sockets")), cores: Number(data.get("cores")), threads: Number(data.get("threads")),
      } : automaticTopology;
      if (manualTopology && topology.sockets * topology.cores * topology.threads !== (vm.cpuHotplugCapacity || vcpus)) {
        setFailure(new RequestError(400, "invalid_vm_cpu_topology"));
        return;
      }
      if (topology.sockets !== original.sockets || topology.cores !== original.cores || topology.threads !== original.threads) {
        cpuTopology = topology;
      }
    }
    let cpuPolicy: VMCPUPolicy | undefined;
    const originalCPUPolicy = base.cpuPolicy ?? defaultCPUPolicy;
    const policy = host.capabilities.vmCpuPolicy ?
      { weight: Number(data.get("cpuWeight")), quotaPercent: Number(data.get("cpuQuotaPercent")) } : originalCPUPolicy;
    if (policy.quotaPercent > vcpus * 100) {
      setFailure(new RequestError(400, "invalid_vm_cpu_policy"));
      return;
    }
    if (policy.weight !== originalCPUPolicy.weight || policy.quotaPercent !== originalCPUPolicy.quotaPercent) {
      cpuPolicy = policy;
    }
    const bootOrder = data.get("bootOrder") as VMBootOrder | null;
    const bootDelay = data.get("startDelay");
    const changedDependencies = host.capabilities.vmStartDependencies &&
      startDependencies.join() !== (base.startPolicy?.dependencies ?? []).join();
    const startPolicy = host.capabilities.vmStartPolicy && bootDelay !== null ? {
      autostart: data.has("autoStart"), delaySeconds: Number(bootDelay),
      dependencies: changedDependencies ? startDependencies : undefined,
    } : undefined;
    const changedStartPolicy = startPolicy &&
      (startPolicy.autostart !== (base.startPolicy?.autostart ?? false) ||
       startPolicy.delaySeconds !== (base.startPolicy?.delaySeconds ?? 0) ||
       changedDependencies);
    const nicModel = data.get("nicModel") as VMNICModel | null;
    const nestedVirtualization = data.has("nestedVirtualization");
    const policyChoice = String(data.get("storagePolicy") ?? "");
    let storagePolicy: Submission["storagePolicy"];
    if (policyChoice === "remove") {
      storagePolicy = { id: "" };
    } else if (policyChoice) {
      const policy = policies?.find(item => item.id === policyChoice);
      if (!policy) {
        setFailure(new RequestError(404, "vm_storage_policy_missing"));
        return;
      }
      storagePolicy = { id: policy.id, revision: policy.revision };
    }
    void send({ id: crypto.randomUUID(), revision: base.revision, name: String(data.get("name")),
      vcpus, cpuTopology, cpuPolicy, memoryMiB, networkVlan,
      expectedCpuHotplugCapacity: cpuTopology ? vm.cpuHotplugCapacity : undefined,
      memoryBalloonMinimumMiB: host.capabilities.vmMemoryBalloon && minimum !== (base.memoryBalloonMinimumMiB ?? 0)
        ? minimum : undefined,
      networkGeneration: networkVlan === base.networkVlan ? base.networkGeneration ?? generation : generation,
      guestAgentEnabled: host.capabilities.vmGuestAgent && Boolean(base.guestAgentEnabled) !== data.has("guestAgentEnabled")
        ? data.has("guestAgentEnabled") : undefined,
      nestedVirtualization: host.capabilities.vmNestedVirtualization && nestedVirtualization !== Boolean(base.nestedVirtualization)
        ? nestedVirtualization : undefined,
      bootOrder: bootOrder !== null && bootOrder !== (base.bootOrder ?? "") ? bootOrder : undefined,
      startPolicy: changedStartPolicy ? startPolicy : undefined,
      nicModel: nicModel !== null && nicModel !== (base.nicModel ?? defaultNICModel) ? nicModel : undefined,
      protection: protectionChange,
      storagePolicy,
    });
  }

  const cancel = <button type="button" className="secondary" disabled={busy} onClick={close}>
    {networkOnly ? t("Annullér", "Cancel") : t("Luk redigering", "Close editor")}
  </button>;

  return <section className={networkOnly ? "vm-edit-controls vm-network-attachment" : "vm-edit-controls"}
    aria-label={networkOnly ? t("Netværkstilslutning", "Network attachment") : t("VM-konfiguration", "VM configuration")}>
    {networkOnly && !plannedVlan && <GuestInternetChoice host={host} vlan={base ? pickedVlan : vm.networkVlan ?? 0}
      generation={base ? pickedGroup?.generation : vm.networkGeneration} disabled={Boolean(networkBlocked || busy || repeat)}
      choose={group => {
        open(group.vlan);
        requestAnimationFrame(() => networkPicker.current?.focus());
      }} t={t} />}
    {base ? <form className={firstConnection ? "vm-edit-form vm-network-attachment-inline" : "vm-edit-form"} onSubmit={save}>
      <fieldset className="vm-edit-fields" disabled={busy || Boolean(repeat) || !stopped || (networkOnly && !!networkBlocked)}>
        {!networkOnly && <>
          <label>{t("Navn", "Name")}<input name="name" defaultValue={base.name} required maxLength={160} /></label>
          <label>vCPU<input name="vcpus" type="number" defaultValue={base.vcpus} min={1} max={vm.cpuHotplugCapacity} required /></label>
          <label>RAM (MiB)<input name="memoryMiB" type="number" defaultValue={base.memoryMiB} min={1} required /></label>
          {host.capabilities.vmMemoryBalloon && <label>
            <span id={memoryLabelID}>{t("Minimum for dynamisk RAM (MiB)", "Dynamic RAM minimum (MiB)")}</span>
            <input name="memoryBalloonMinimumMiB" type="number" min={0} defaultValue={base.memoryBalloonMinimumMiB ?? 0}
              aria-labelledby={memoryLabelID} aria-describedby={memoryLabelID + "-help"} required />
            <small className="field-note" id={memoryLabelID + "-help"}>{t("Brug 0 for fast RAM.", "Use 0 for fixed RAM.")}</small>
          </label>}
          {host.capabilities.vmCpuTopology && <div className="full vm-edit-topology">
            <label className="vm-start"><input type="checkbox" checked={manualTopology}
              onChange={event => setManualTopology(event.target.checked)} />{t("Angiv CPU-topologi", "Set CPU topology")}</label>
            {manualTopology && <div className="vm-edit-topology-values">
              <label>{t("Sokler", "Sockets")}<input type="number" name="sockets" min={1} max={65535} defaultValue={base.cpuTopology?.sockets ?? 1} required /></label>
              <label>{t("Kerner pr. sokkel", "Cores per socket")}<input type="number" name="cores" min={1} max={65535} defaultValue={base.cpuTopology?.cores ?? vm.cpuHotplugCapacity ?? base.vcpus} required /></label>
              <label>{t("Tråde pr. kerne", "Threads per core")}<input type="number" name="threads" min={1} max={65535} defaultValue={base.cpuTopology?.threads ?? 1} required /></label>
            </div>}
          </div>}
          {host.capabilities.vmCpuPolicy && <>
            <label>{t("CPU-vægt", "CPU weight")}
              <input type="number" name="cpuWeight" aria-describedby="cpu-policy-note" min={1} max={10000} defaultValue={base.cpuPolicy?.weight ?? defaultCPUPolicy.weight} required />
            </label>
            <label>{t("CPU-loft (%)", "CPU cap (%)")}
              <input type="number" name="cpuQuotaPercent" min={0} max={4294967295}
                defaultValue={base.cpuPolicy?.quotaPercent ?? defaultCPUPolicy.quotaPercent} required aria-describedby="cpu-policy-note" />
            </label>
            <small id="cpu-policy-note" className="full field-note">{t(
              "Vægten fordeler CPU-tid ved travlhed. Vægt 200 får typisk dobbelt så meget som 100. Loftet på 100 % svarer til én kerne i alt. 0 fjerner loftet.",
              "Weight shares CPU time under contention. Weight 200 typically gets twice as much as 100. A 100% cap is one core in total. 0 removes the cap.")}</small>
            <button type="button" className="secondary full" onClick={()=>window.dispatchEvent(new CustomEvent("bbhyper:guide",{detail:"011"}))}>
              {t("Prøv CPU-vægt og loft","Explore CPU weight and cap (Danish)")}</button>
          </>}
          {host.capabilities.vmBootOrder && <VMBootOrderSelect value={base.bootOrder} t={t} />}
          {host.capabilities.vmStartPolicy && <fieldset className="full vm-edit-fields vm-start-settings">
            <legend>{t("Opstart og nedlukning", "Startup and shutdown")}</legend>
            <label className="vm-start"><input type="checkbox" name="autoStart" defaultChecked={base.startPolicy?.autostart} />
              {t("Start automatisk ved værtsopstart", "Start automatically at host boot")}
            </label>
            <label>{t("Startforsinkelse (sekunder)", "Start delay (seconds)")}
              <input name="startDelay" type="number" min={0} max={3600} defaultValue={base.startPolicy?.delaySeconds ?? 0} required />
            </label>
            {host.capabilities.vmStartDependencies && <div className="full vm-start-dependencies">
              {availableDependencies.length === 0 && startDependencies.length > 0 &&
                <span className="vm-start-dependencies-label">{t("Start efter", "Start after")}</span>}
              {availableDependencies.length > 0 && <div className="form-actions">
                <label>{t("Start efter", "Start after")}
                  <select value={dependencyToAdd} onChange={event => setDependencyToAdd(event.target.value)}>
                    <option value="">{t("Vælg en VM på værten", "Choose a VM on this host")}</option>
                    {availableDependencies.map(candidate => <option key={candidate.externalId} value={candidate.externalId}>
                      {candidate.name}
                    </option>)}
                  </select>
                </label>
                <button className="secondary" type="button" disabled={!availableDependencies.some(candidate => candidate.externalId === dependencyToAdd)}
                  onClick={() => {
                    setStartDependencies(values => [...values, dependencyToAdd].sort());
                    setDependencyToAdd("");
                  }}>
                  {t("Tilføj VM", "Add VM")}
                </button>
              </div>}
              {!availableDependencies.length && !startDependencies.length && <small className="field-note">
                {t("Der er ingen andre tilgængelige VM’er på denne vært.",
                  "There are no other available VMs on this host.")}
              </small>}
              {startDependencies.length > 0 && <ul>
                {startDependencies.map(id => {
                  const name = hostVMs.find(candidate => candidate.externalId === id && !candidate.stale)?.name;
                  return <li key={id}><span>{name ?? `${t("Utilgængelig VM", "Unavailable VM")} · ${id}`}</span>
                    <button className="secondary" type="button" aria-label={t("Fjern ", "Remove ") + (name ?? id)}
                      onClick={() => setStartDependencies(values => values.filter(candidate => candidate !== id))}>
                      {t("Fjern", "Remove")}
                    </button>
                  </li>;
                })}
              </ul>}
              {(availableDependencies.length > 0 || startDependencies.length > 0) && <small className="field-note">{t(
                "Ved automatisk opstart venter denne VM på de valgte VM’er. Ved nedlukning stopper den før dem.",
                "On automatic startup, this VM waits for the selected VMs. On shutdown, it stops before them.")}</small>}
            </div>}
          </fieldset>}
        </>}
        {plannedVlan ? <input type="hidden" name="networkVlan" value={plannedVlan}/> : <label><span id={networkLabelID}>{networkOnly ? (multipleAdapters ? t("Primært netværk", "Primary network") :
          t("Netværk", "Network")) : t("Portgruppe", "Port group")}</span>
          <select ref={networkOnly ? networkPicker : undefined} aria-labelledby={networkLabelID} name="networkVlan"
            defaultValue={networkOnly ? undefined : base.networkVlan} value={networkOnly ? pickedVlan : undefined}
            autoFocus={networkOnly && !firstConnection} onChange={networkOnly ? event => {
              if (!editBase) setEditBase(base);
              setPickedVlan(Number(event.target.value));
            } : undefined} required>
            <option value={0}>{firstConnection ? t("Vælg netværk", "Choose network") : t("Frakoblet", "Disconnected")}</option>
            {networkOnly && pickedVlan === unavailableNetwork &&
              <option value={unavailableNetwork} disabled>VLAN {base.networkVlan} · {t("Tidligere portgruppe utilgængelig", "Previous port group unavailable")}</option>}
            {!networkOnly && base.networkVlan !== 0 && !groups.some(group => group.vlan === base.networkVlan) &&
              <option value={base.networkVlan} disabled>VLAN {base.networkVlan} · {t("Utilgængelig", "Unavailable")}</option>}
            {groups.map(group => <option key={group.vlan} value={group.vlan}>{portGroupLabel(group, t)}</option>)}
          </select>
        </label>}
        {!networkOnly && <>
          {(host.capabilities.vmNestedVirtualization || base.nestedVirtualization) && <NestedVirtualizationControl
            status={host.capabilities.vmNestedVirtualization} enabled={base.nestedVirtualization} t={t} />}
          {!!host.capabilities.vmNicModels?.length && <label>{t("Netkorttype", "NIC model")}
            <select name="nicModel" defaultValue={base.nicModel ?? defaultNICModel}>
              {!host.capabilities.vmNicModels.includes(base.nicModel ?? defaultNICModel) &&
                <option value={base.nicModel ?? defaultNICModel} disabled>{nicModelLabel(base.nicModel)} · {t("Utilgængelig", "Unavailable")}</option>}
              {host.capabilities.vmNicModels.map(model => <option key={model} value={model}>{nicModelLabel(model)}</option>)}
            </select>
          </label>}
          {host.capabilities.vmGuestAgent && <label className="vm-start">
            <input type="checkbox" name="guestAgentEnabled" defaultChecked={base.guestAgentEnabled} />
            {t("Tilslut QEMU Guest Agent", "Connect QEMU Guest Agent")}
          </label>}
          {poolGUID && <label>{t("Lagerpolitik", "Storage policy")}
            <select name="storagePolicy" defaultValue="">
              <option value="">{vm.storagePolicy ?
                t("Behold ", "Keep ") + vm.storagePolicy.name + " · " + t("revision", "revision") + " " + vm.storagePolicy.revision :
                t("Ingen tilknytning", "No assignment")}</option>
              {vm.storagePolicy && <option value="remove">{t("Fjern tilknytning", "Remove assignment")}</option>}
              {policies?.map(policy => <option key={policy.id} value={policy.id}
                disabled={!pool || pool.health !== "ONLINE" || !policyAllowsPool(policy, pool) ||
                  (pool.vmVolumeAvailableBytes ?? -1) < policy.requirements.minimumFreeGiB * 2 ** 30}>
                {policy.name} · {t("revision", "revision")} {policy.revision}
              </option>)}
            </select>
          </label>}
        </>}
      </fieldset>
      {!networkOnly && host.capabilities.vmProtection && <fieldset className="vm-edit-fields vm-protection-fields" disabled={busy || Boolean(repeat) || vm.stale}>
        <legend>{t("Driftsbeskyttelse", "Operation protection")}</legend>
        <label className="vm-start">
          <input type="checkbox" checked={protection.delete} onChange={event => setProtection({ ...protection, delete: event.target.checked })} />
          {t("Beskyt mod sletning", "Protect from deletion")}
        </label>
        <label className="vm-start">
          <input type="checkbox" checked={protection.shutdown} onChange={event => setProtection({ ...protection, shutdown: event.target.checked })} />
          {t("Beskyt mod nedlukning og hård genstart", "Protect from shutdown and reset")}
        </label>
      </fieldset>}
      {!networkOnly && editing && poolGUID && <p className="field-note">
        {t("Systemdiskens pulje", "System disk pool")} {pool?.name ?? poolGUID}
      </p>}
      {!networkOnly && editing && poolGUID && policyError != null && <p className="error" role="alert">
        {t("Lagerpolitikkerne kunne ikke hentes.", "Storage policies could not be loaded.")}
        <button type="button" className="secondary" onClick={() => setPolicyReload(previous => previous + 1)}>
          {t("Hent igen", "Reload")}
        </button>
      </p>}
      {obsolete && !repeat && <p className="error" role="alert">
        {firstConnection ? t("VM-konfigurationen er ændret. Annullér og vælg netværket igen.",
          "The VM configuration changed. Cancel and select the network again.") :
          t("Konfigurationen på værten er ændret. Åbn redigeringen igen.", "The host configuration changed. Open the editor again.")}
      </p>}
      {!networkOnly && !stopped && !repeat && <p className={host.capabilities.vmProtection ? "field-note" : "error"}>
        {host.capabilities.vmProtection ? t("VM’en skal stoppes for at ændre hardware og portgruppe.", "Stop the VM to change hardware and the port group.") :
          t("Stop VM’en før du gemmer ændringerne.", "Stop the VM before saving changes.")}
      </p>}
      {networkOnly && networkBlocked && !repeat && <p className="field-note">{networkBlocked}</p>}
      {groupChanged && !repeat && <p className="error" role="alert">{t(
        "Portgruppen er ændret. Annullér, og åbn netværksvalget igen.",
        "The port group changed. Cancel and reopen the network selector.")}</p>}
      {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
      <div className="vm-power-actions">
        {!firstConnection && cancel}
        {repeat ? <button type="button" className="primary" disabled={!csrf || busy || (networkOnly && Boolean(networkBlocked || groupChanged || obsolete))} onClick={() => void send(repeat)}>
          {t("Prøv samme redigering igen", "Retry the same edit")}
        </button> : <button type="submit" className="primary" disabled={!csrf || busy || obsolete || vm.stale ||
          (networkOnly ? !!networkBlocked || !networkChange || groupChanged : !stopped && !protectionChange)}>
          {networkOnly ? (hasNetwork && pickedVlan === 0 ? t("Frakobl netværk", "Disconnect network") :
            hasNetwork ? t("Gem netværk", "Save network") : networkAction) :
            stopped ? t("Gem VM-konfiguration", "Save VM configuration") : t("Gem driftsbeskyttelse", "Save operation protection")}
        </button>}
        {firstConnection && (!!pickedVlan || obsolete || repeat) && cancel}
      </div>
      {networkOnly && networkChange && !networkBlocked && !obsolete && !groupChanged && <small className="field-note">{t(
        "Ændringen træder i kraft ved næste VM-start.", "The change takes effect the next time the VM starts.")}</small>}
    </form> : networkOnly ? <div className="vm-network-attachment-action">
      {networkBlocked && <p id={networkLabelID + "-blocked"} className="field-note">{networkBlocked}
        {needsPortGroup && !openPortGroups &&
          (" " + t("Bed en netværksadministrator om at gøre et netværk tilgængeligt.", "Ask a network administrator to make a network available."))}
        {needsPortGroup && !stopped &&
          (" " + t("Stop VM’en, før du tilslutter netværket.", "Stop the VM before attaching the network."))}
      </p>}
      {needsPortGroup && openPortGroups ? <button type="button" className="primary" onClick={openPortGroups}>
        {t("Klargør netværk", "Set up network")}
      </button> : !networkBlocked && <button ref={networkOpener} type="button" className={hasNetwork ? "secondary" : "primary"}
        onClick={() => open()}>{networkAction}</button>}
    </div> : <button type="button" className="secondary" disabled={!csrf || vm.stale || (!stopped && !host.capabilities.vmProtection) || !revision || !vm.cpuCapacity || !vm.totalMemory}
      onClick={() => open()} title={!stopped && !host.capabilities.vmProtection ? t("VM’en skal være stoppet", "The VM must be stopped") : undefined}>
      {t("Redigér VM", "Edit VM")}
    </button>}
  </section>;
}
