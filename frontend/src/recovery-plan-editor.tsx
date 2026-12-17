import { OrderBoard } from "./studio-board";
import { useEffect, useState, type FormEvent } from "react";
import { api, type Host, type RecoveryPlan, type RecoveryPlanConfig, type RecoveryPlanVM, type ReplicaExerciseNetwork,
  type ReplicaExercisePoint, type Resource } from "./api";
import { errorText, type Translate } from "./i18n";

type Candidates = { points: ReplicaExercisePoint[]; nextOffset?: number };
const emptyConfig: RecoveryPlanConfig = {
  name: "", primaryDatacenterId: "", secondaryDatacenterId: "", rpoSeconds: 300, rtoSeconds: 900, vms: [],
};
const maxObjectiveSeconds = 9_223_372_036;
const emptyNetwork: ReplicaExerciseNetwork = { segment: "test", ipv4: "" };

function mappingKey(mapping: RecoveryPlanVM) {
  return [mapping.vmId, mapping.sourceHostId, mapping.destinationHostId, mapping.destinationStoreId].join("/");
}

function member(point: ReplicaExercisePoint): RecoveryPlanVM {
  return { vmId: point.vmId, sourceHostId: point.sourceHostId, destinationHostId: point.destinationHostId,
    destinationStoreId: point.receipt.storeId, sourceStoreId: point.sourceStoreId, timeoutSeconds: 240 };
}

function replicationStores(host: Host | undefined, vm?: Resource) {
  return (host?.capabilities.vmDataStores ?? []).filter(store => store.freeBytes > 0 &&
    store.id !== vm?.systemDiskStorageId && !vm?.dataDisks?.some(disk => disk.storageId === store.id));
}

export function RecoveryPlanEditor({ plan, hosts, resources, canScheduleReplication, csrf, t, onSaved, onCancel }: {
  plan?: RecoveryPlan; hosts: Host[]; resources: Resource[]; canScheduleReplication: boolean; csrf: string; t: Translate;
  onSaved: (plan: RecoveryPlan) => void; onCancel: () => void;
}) {
  const [id] = useState(() => plan?.id ?? crypto.randomUUID());
  const [config, setConfig] = useState(plan?.config ?? emptyConfig);
  const [networked, setNetworked] = useState(Boolean(plan?.config.vms[0]?.exerciseNetwork));
  const [stage, setStage] = useState(0);
  const [points, setPoints] = useState<ReplicaExercisePoint[]>([]);
  const [nextOffset, setNextOffset] = useState<number>();
  const [fetching, setFetching] = useState(true);
  const [loaded, setLoaded] = useState(false);
  const [candidateError, setCandidateError] = useState<unknown>();
  const [failure, setFailure] = useState<unknown>();
  const [saving, setSaving] = useState(false);
  const [selected, setSelected] = useState("");
  const [unprotected, setUnprotected] = useState("");
  const [targetID, setTargetID] = useState("");
  const [targetStoreID, setTargetStoreID] = useState("");

  async function load(offset: number, signal?: AbortSignal) {
    setFetching(true);
    setCandidateError(undefined);
    try {
      const page = await api<Candidates>("/recovery/replica-points?offset=" + offset, "GET", undefined, undefined, { signal });
      if (signal?.aborted) return;
      setPoints(current => offset === 0 ? page.points : [...new Map([...current, ...page.points].map(point => [point.id, point])).values()]);
      setNextOffset(page.nextOffset);
      setLoaded(true);
    } catch (error) {
      if (!signal?.aborted) setCandidateError(error);
    } finally {
      if (!signal?.aborted) setFetching(false);
    }
  }

  useEffect(() => {
    const request = new AbortController();
    void load(0, request.signal);
    return () => request.abort();
  }, []);

  const sites = new Map(hosts.filter(host => host.datacenterId).map(host => [host.datacenterId, host.datacenter]));
  for (const point of points) {
    if (point.sourceDatacenterId && !sites.has(point.sourceDatacenterId)) sites.set(point.sourceDatacenterId, point.sourceDatacenterId);
    if (point.targetDatacenterId && !sites.has(point.targetDatacenterId)) sites.set(point.targetDatacenterId, point.targetDatacenterId);
  }
  const mappings = new Map<string, ReplicaExercisePoint>();
  const vms = config.vms;
  const scheduled = Boolean(config.replication?.enabled);
  const hostByID = new Map(hosts.map(host => [host.id, host]));
  const destinations = new Set(vms.map(vm => vm.destinationHostId));
  const supportsNetwork = (host: string, multiple: boolean) => {
    const capabilities = hostByID.get(host)?.capabilities;
    return capabilities?.vmReplicaNetworkExercise && (!multiple || capabilities.vmReplicaExerciseParticipant);
  };
  const blockedHosts = networked ? [...destinations].filter(host => !supportsNetwork(host, destinations.size > 1)) : [];
  function canAddTarget(host: string) {
    if (!networked) return true;
    const targets = new Set([...destinations, host]);
    return [...targets].every(id => supportsNetwork(id, targets.size > 1));
  }
  const sourceVMs = scheduled ? resources.filter(vm => {
    const host = hostByID.get(vm.hostId);
    return vm.kind === "vm" && !vm.systemDiskUnavailable && !vm.systemDiskZfsPoolGuid &&
      host?.datacenterId === config.primaryDatacenterId && host.capabilities.vmQcow2ReplicaPeer && host.capabilities.vmQcow2Replication &&
      replicationStores(host, vm).length > 0 && !vms.some(selected => selected.vmId === vm.externalId);
  }) : [];
  const targetHosts = scheduled ? hosts.filter(host => host.datacenterId === config.secondaryDatacenterId &&
    host.capabilities.vmQcow2ReplicaPeer && canAddTarget(host.id) && replicationStores(host).length > 0) : [];
  const newVM = sourceVMs.find(vm => vm.hostId + "/" + vm.externalId === unprotected);
  const newTarget = targetHosts.find(host => host.id === targetID);
  const targetStores = replicationStores(newTarget);
  for (const point of points) {
    if (point.sourceHostId && point.sourceDatacenterId === config.primaryDatacenterId &&
      canAddTarget(point.destinationHostId) &&
      point.targetDatacenterId === config.secondaryDatacenterId && !mappings.has(mappingKey(member(point)))) {
      mappings.set(mappingKey(member(point)), point);
    }
  }
  const name = (vm: RecoveryPlanVM) => mappings.get(mappingKey(vm))?.vmName ??
    resources.find(item => item.kind === "vm" && item.hostId === vm.sourceHostId && item.externalId === vm.vmId)?.name ?? vm.vmId;
  const siteName = (id: string) => sites.get(id) ?? id;
  function setSite(field: "primaryDatacenterId" | "secondaryDatacenterId", value: string) {
    setConfig({ ...config, [field]: value, vms: [] });
    setSelected("");
    setUnprotected("");
    setTargetID("");
    setTargetStoreID("");
  }
  function changeVM(position: number, change: Partial<RecoveryPlanVM>) {
    setConfig({ ...config, vms: vms.map((vm, index) => position === index ? { ...vm, ...change } : vm) });
  }
  function reordered(position: number, target: number) {
    if (target < 0 || target >= vms.length) return undefined;
    const items = [...vms];
    items.splice(target,0,...items.splice(position,1));
    const earlier = new Set<string>();
    for (const vm of items) {
      if (vm.dependsOn?.some(id => !earlier.has(id))) return undefined;
      earlier.add(vm.vmId);
    }
    return items;
  }
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (stage < 2) {
      setStage(current => current + 1);
      return;
    }
    if (saving || !vms.length || blockedHosts.length) return;
    setSaving(true);
    setFailure(undefined);
    try {
      const settings = { ...config, vms: vms.map(vm => {
        const application = vm.application?.trim();
        const exerciseNetwork = networked && vm.exerciseNetwork ? { ...vm.exerciseNetwork,
          segment: vm.exerciseNetwork.segment.trim(), ipv4: vm.exerciseNetwork.ipv4.trim(),
        } : undefined;
        return { ...vm, exerciseNetwork, application: application || undefined, arguments: application ? vm.arguments : undefined };
      }) };
      onSaved(await api<RecoveryPlan>("/recovery/plans/" + id, "PUT", { revision: plan?.revision, config: settings }, csrf));
    } catch (error) {
      setFailure(error);
    } finally {
      setSaving(false);
    }
  }

  return <form className="recovery-plan-editor" aria-label={t("Redigér gendannelsesplan", "Edit recovery plan")} onSubmit={event => void submit(event)}>
    <h3>{plan ? t("Redigér plan", "Edit plan") : t("Opret gendannelsesplan", "Create recovery plan")}</h3>
    <p className="field-note">{stage === 0 ? t("Lokationer og målsætninger", "Sites and objectives") : stage === 1 ?
      t("VM’er og opstartsrækkefølge", "VMs and startup order") : t("Gennemgang", "Review")}</p>
    {candidateError != null && <p className="error" role="alert">{errorText(candidateError, t)}</p>}
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {stage === 0 && <div className="recovery-plan-fields">
      <label>{t("Navn", "Name")}<input required maxLength={160} value={config.name}
        onChange={event => setConfig({ ...config, name: event.currentTarget.value })} /></label>
      <label>{t("Primær lokation", "Primary site")}
        <select required value={config.primaryDatacenterId} onChange={event => setSite("primaryDatacenterId", event.currentTarget.value)}>
          <option value="">{t("Vælg primær lokation", "Select primary site")}</option>
          {[...sites].map(([id, name]) => <option value={id} key={id} disabled={id === config.secondaryDatacenterId}>{name}</option>)}
        </select>
      </label>
      <label>{t("Sekundær lokation", "Secondary site")}
        <select required value={config.secondaryDatacenterId} onChange={event => setSite("secondaryDatacenterId", event.currentTarget.value)}>
          <option value="">{t("Vælg sekundær lokation", "Select secondary site")}</option>
          {[...sites].map(([id, name]) => <option value={id} key={id} disabled={id === config.primaryDatacenterId}>{name}</option>)}
        </select>
      </label>
      <label>{t("RPO-mål (sekunder)", "RPO target (seconds)")}
        <input type="number" min={1} max={maxObjectiveSeconds} required value={config.rpoSeconds || ""}
          onChange={event => setConfig({ ...config, rpoSeconds: Number(event.currentTarget.value) })} /></label>
      <label>{t("RTO-mål (sekunder)", "RTO target (seconds)")}
        <input type="number" min={1} max={maxObjectiveSeconds} required value={config.rtoSeconds || ""}
          onChange={event => setConfig({ ...config, rtoSeconds: Number(event.currentTarget.value) })} /></label>
      {canScheduleReplication && <label className="recovery-plan-dependency">
        <input type="checkbox" checked={scheduled} onChange={event => setConfig({ ...config, replication: {
          ...config.replication, intervalMinutes: config.replication?.intervalMinutes ?? 60, enabled: event.currentTarget.checked,
        } })} />
        {t("Planlæg replikering", "Schedule replication")}
      </label>}
      {scheduled && config.replication && <>
        <label>{t("Replikeringsinterval (minutter)", "Replication interval (minutes)")}
          <input required type="number" min={1} max={525600} value={config.replication.intervalMinutes || ""}
            disabled={!canScheduleReplication} onChange={event => setConfig({ ...config, replication: {
              enabled: true, allowLive: config.replication?.allowLive, intervalMinutes: Number(event.currentTarget.value),
            } })} /></label>
        <label className="recovery-plan-dependency">
          <input type="checkbox" checked={config.replication.allowLive ?? false} disabled={!canScheduleReplication}
            onChange={event => setConfig({ ...config, replication: {
              enabled: true, intervalMinutes: config.replication?.intervalMinutes ?? 60, allowLive: event.currentTarget.checked,
            } })} />
          {t("Tillad replikering under drift", "Allow replication while running")}
        </label>
      </>}
    </div>}
    {stage === 1 && <>
      <label className="recovery-plan-dependency">
        <input type="checkbox" checked={networked} onChange={event => {
          setNetworked(event.currentTarget.checked);
          setSelected("");
        }} />
        {t("Brug isoleret øvelsesnet", "Use an isolated exercise network")}
      </label>
      {networked && <p className="field-note">{t(
        "VM’er på samme segment kan nå hinanden, også på tværs af understøttede værter. Angiv en unik IPv4-adresse i samme subnet for hver VM.",
        "VMs on the same segment can reach each other across compatible hosts. Assign a unique IPv4 address in the same subnet to each VM.")}</p>}
      {blockedHosts.length > 0 && <p className="error" role="alert">{t(
        "Øvelsesnettet kræver understøttelse på disse målværter",
        "These destination hosts need exercise network support")} · {blockedHosts.map(id => hostByID.get(id)?.name ?? id).join(", ")}</p>}
      <div className="recovery-plan-fields">
        <label>{t("Replikeret VM og mållager", "Replicated VM and datastore")}
          <select value={selected} onChange={event => setSelected(event.currentTarget.value)}>
            <option value="">{t("Vælg VM og mållager", "Select VM and datastore")}</option>
            {[...mappings].map(([key, point]) => <option key={key} value={key} disabled={vms.some(vm => vm.vmId === point.vmId)}>
              {point.vmName} · {point.destinationHostName} · {point.storeName}
            </option>)}
          </select>
        </label>
        <div className="vm-power-actions">
          <button type="button" className="secondary" disabled={!selected || !mappings.has(selected)} onClick={() => {
            const point = mappings.get(selected);
            if (point && !vms.some(vm => vm.vmId === point.vmId)) setConfig({ ...config, vms: [...vms, member(point)] });
            setSelected("");
          }}>{t("Tilføj VM", "Add VM")}</button>
          {(!loaded || nextOffset !== undefined) && <button type="button" className="secondary" disabled={fetching}
            onClick={() => void load(nextOffset ?? 0)}>{loaded ? t("Hent flere punkter", "Load more points") : t("Hent punkter", "Load points")}</button>}
        </div>
      </div>
      {!mappings.size && loaded && <p className="field-note">{t("Der er ingen bekræftede replikapunkter mellem de viste lokationer.",
        "There are no confirmed replica points between these sites in the current selection.")}</p>}
      {scheduled && <details>
        <summary>{t("Tilføj VM uden replikapunkt", "Add VM without a replica point")}</summary>
        <div className="recovery-plan-fields">
          <label>{t("Kilde-VM", "Source VM")}<select value={unprotected} onChange={event => setUnprotected(event.currentTarget.value)}>
            <option value="">{t("Vælg VM", "Select VM")}</option>
            {sourceVMs.map(vm => <option key={vm.hostId + "/" + vm.externalId} value={vm.hostId + "/" + vm.externalId}>
              {vm.name} · {hostByID.get(vm.hostId)?.name ?? vm.hostId}
            </option>)}
          </select></label>
          <label>{t("Målvært", "Destination host")}<select value={newTarget?.id ?? ""} onChange={event => {
            setTargetID(event.currentTarget.value);
            setTargetStoreID("");
          }}>
            <option value="">{t("Vælg vært", "Select host")}</option>
            {targetHosts.map(host => <option key={host.id} value={host.id}>{host.name}</option>)}
          </select></label>
          <label>{t("Mållager", "Destination datastore")}<select value={targetStoreID}
            disabled={!newTarget} onChange={event => setTargetStoreID(event.currentTarget.value)}>
            <option value="">{t("Vælg mållager", "Select destination datastore")}</option>
            {targetStores.map(store => <option key={store.id} value={store.id}>{store.name}</option>)}
          </select></label>
          <div className="vm-power-actions"><button type="button" className="secondary"
            disabled={!newVM || !newTarget || !targetStores.some(store => store.id === targetStoreID)} onClick={() => {
              if (!newVM || !newTarget) return;
              const choices = replicationStores(hostByID.get(newVM.hostId), newVM);
              setConfig({ ...config, vms: [...vms, {
                vmId: newVM.externalId, sourceHostId: newVM.hostId, sourceStoreId: choices.length === 1 ? choices[0].id : undefined,
                destinationHostId: newTarget.id, destinationStoreId: targetStoreID, timeoutSeconds: 240,
              }] });
              setUnprotected("");
            }}>{t("Tilføj til replikeringsplan", "Add to replication schedule")}</button></div>
        </div>
      </details>}
      {vms.length>1&&<OrderBoard t={t} label={t("Startsekvens","Startup sequence")} disabled={saving}
        cards={vms.map(vm=>({id:vm.vmId,title:name(vm),note:hostByID.get(vm.destinationHostId)?.name}))}
        canMove={(a,b)=>!!reordered(a,b)} move={(a,b)=>{
          const ordered=reordered(a,b);
          if(ordered&&!saving)setConfig({...config,vms:ordered});
        }}/>}
      <ol className="recovery-plan-vms">{vms.map((vm, position) => {
        const up = reordered(position, position - 1);
        const down = reordered(position, position + 1);
        const exercise = vm.exerciseNetwork ?? emptyNetwork;
        const changeNetwork = (change: Partial<ReplicaExerciseNetwork>) => changeVM(position, { exerciseNetwork: { ...exercise, ...change } });
        const resource = resources.find(item => item.kind === "vm" && item.hostId === vm.sourceHostId && item.externalId === vm.vmId);
        const sourceStores = replicationStores(hostByID.get(vm.sourceHostId), resource);
        return <li key={vm.vmId}>
          <div className="vm-power-actions">
            <strong>{name(vm)}</strong>
            <span className="field-note">{hostByID.get(vm.destinationHostId)?.name ?? vm.destinationHostId}</span>
            <button type="button" className="secondary" disabled={!up} onClick={() => { if (up) setConfig({ ...config, vms: up }); }}>
              {t("Op", "Up")}</button>
            <button type="button" className="secondary" disabled={!down} onClick={() => { if (down) setConfig({ ...config, vms: down }); }}>
              {t("Ned", "Down")}</button>
            <button type="button" className="secondary" onClick={() => setConfig({ ...config, vms: vms.filter(item => item.vmId !== vm.vmId)
              .map(item => ({ ...item, dependsOn: item.dependsOn?.filter(id => id !== vm.vmId) })) })}>{t("Fjern VM", "Remove VM")}</button>
          </div>
          {scheduled && <div className="recovery-plan-fields">
            <label>{t("Kildelager for replikering", "Replication source datastore")}
              <select required value={vm.sourceStoreId ?? ""} onChange={event => changeVM(position, { sourceStoreId: event.currentTarget.value })}>
                <option value="">{t("Vælg kildelager", "Select source datastore")}</option>
                {sourceStores.map(store => <option key={store.id} value={store.id}>{store.name}</option>)}
                {vm.sourceStoreId && !sourceStores.some(store => store.id === vm.sourceStoreId) &&
                  <option value={vm.sourceStoreId}>{vm.sourceStoreId}</option>}
              </select>
            </label>
          </div>}
          {networked && <div className="recovery-plan-fields">
            <label>{t("Øvelsessegment", "Exercise segment")}<input required maxLength={120} value={exercise.segment}
              onChange={event => changeNetwork({ segment: event.currentTarget.value })} /></label>
            <label>{t("Øvelses-IP (IPv4/CIDR)", "Exercise IP (IPv4/CIDR)")}
              <input required maxLength={18} placeholder="192.0.2.21/24" value={exercise.ipv4}
                onChange={event => changeNetwork({ ipv4: event.currentTarget.value })} /></label>
            <label className="recovery-plan-dependency">
              <input type="checkbox" checked={exercise.configureIpv4 ?? false}
                onChange={event => changeNetwork({ configureIpv4: event.currentTarget.checked })} />
              {t("Indstil adressen i Linux-gæsten", "Set the address in the Linux guest")}
            </label>
          </div>}
          <details>
            <summary>{t("Afhængigheder og helbredstjek", "Dependencies and health check")}</summary>
            {vms.slice(0, position).map(earlier => <label className="recovery-plan-dependency" key={earlier.vmId}>
              <input type="checkbox" checked={vm.dependsOn?.includes(earlier.vmId) ?? false} onChange={event => changeVM(position, {
                dependsOn: event.currentTarget.checked ? [...(vm.dependsOn ?? []), earlier.vmId] : vm.dependsOn?.filter(id => id !== earlier.vmId),
              })} />
              {t("Kræver", "Requires")} {name(earlier)}
            </label>)}
            <div className="recovery-plan-fields">
              <label>{t("Tidsgrænse (sekunder)", "Timeout (seconds)")}
                <input type="number" min={1} max={1800} required value={vm.timeoutSeconds || ""}
                  onChange={event => changeVM(position, { timeoutSeconds: Number(event.currentTarget.value) })} /></label>
              <label>{t("Programsti", "Executable path")}<input maxLength={512} value={vm.application ?? ""}
                onChange={event => changeVM(position, { application: event.currentTarget.value })} /></label>
              <label>{t("Argumenter, ét pr. linje", "Arguments, one per line")}
                <textarea rows={2} maxLength={4096} value={vm.arguments?.join("\n") ?? ""} disabled={!vm.application?.trim()}
                  onChange={event => changeVM(position, { arguments: event.currentTarget.value.split(/\r?\n/) })} /></label>
            </div>
          </details>
        </li>;
      })}</ol>
    </>}
    {stage === 2 && <>
      <p>{config.name} · {siteName(config.primaryDatacenterId)} → {siteName(config.secondaryDatacenterId)}</p>
      <ol>{vms.map(vm => <li key={vm.vmId}>{name(vm)} · {hostByID.get(vm.destinationHostId)?.name ?? vm.destinationHostId}
        {networked && vm.exerciseNetwork && " · " + vm.exerciseNetwork.segment + " · " + vm.exerciseNetwork.ipv4}
        {Boolean(vm.dependsOn?.length) &&
        " · " + t("Kræver", "Requires") + " " + vms.filter(item => vm.dependsOn?.includes(item.vmId)).map(name).join(", ")}</li>)}</ol>
      {scheduled && <p className="field-note">{t(
        "Planen styrer replikeringen for de valgte VM’er og kan overtage en pauseret plan for samme VM og mållager.",
        "This plan controls replication for the selected VMs and can take over a paused schedule for the same VM and datastore.")}</p>}
      <p className="field-note">{networked ?
        t("Beståede gæster bliver kørende på øvelsesnettet, indtil forbindelser og helbredstjek er afprøvet.",
          "Guests that pass stay running on the exercise network while connection and health checks complete.") :
        t("Testgæster startes i rækkefølge, hver for sig og uden netkort.", "Test guests start in order, individually and without network adapters.")}</p>
    </>}
    <div className="vm-power-actions">
      {stage > 0 && <button type="button" className="secondary" disabled={saving} onClick={() => setStage(current => current - 1)}>
        {t("Forrige trin", "Previous step")}</button>}
      <button type="submit" className="primary" disabled={saving || (stage === 0 && !config.name.trim()) ||
        (stage > 0 && (!vms.length || blockedHosts.length > 0))}>
        {stage === 2 ? t("Gem gendannelsesplan", "Save recovery plan") : t("Fortsæt", "Continue")}</button>
      <button type="button" className="secondary" disabled={saving} onClick={onCancel}>{t("Annuller", "Cancel")}</button>
    </div>
  </form>;
}
