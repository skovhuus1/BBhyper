import { StudioExplorer } from "./studio-explorer";
import { PageSections, PageSummary } from "./page-summary";
import { lazy, Suspense, useId, useState } from "react";
import type { Host, Resource } from "./api";
import type { Language, Translate } from "./i18n";
import ZFSDatasets from "./zfs-datasets";
import ZFSScrub from "./zfs-scrub";
import ZFSPoolCreate from "./zfs-pool-create";
import StoragePolicies from "./storage-policies";
import Multipath from "./multipath";
import RecoveryDisks from "./recovery-disks";
import { DatastoreVMDisks, type DatastoreVMDisk } from "./datastore-vm-disks";
import { vmDiskLocations, type VMStoreKey } from "./vm-disk-locations";
import { storageRows } from "./storage-rows";

const MetricHistory = lazy(() => import("./metric-history"));

type StorageHistory = { resourceId: string } | { hostId: string; poolGUID: string };
type DiskSelection = { hostId: string; storeKey: VMStoreKey };

const poolHealth: Record<string, [string, string]> = {
  ONLINE: ["Online", "Online"],
  DEGRADED: ["Forringet", "Degraded"],
  FAULTED: ["Fejl", "Faulted"],
  OFFLINE: ["Offline", "Offline"],
  REMOVED: ["Fjernet", "Removed"],
  SPLIT: ["Opdelt", "Split"],
  SUSPENDED: ["Suspenderet", "Suspended"],
  UNAVAIL: ["Utilgængelig", "Unavailable"],
};

function PoolStatus({ health, t }: { health?: string; t: Translate }) {
  const label = health ? poolHealth[health] : undefined;
  return <span className="status" data-state={health === "ONLINE" ? "available" : label ? "unavailable" : "unknown"}>
    {label ? t(...label) : t("Ukendt", "Unknown")}
  </span>;
}

export default function Storage({ hosts, resources, loaded, language, t, csrf, policyCSRF, multipathCSRF, canReadMetrics, canReadRecoveryDisks, recoveryCSRF, recoveryAnalysisCSRF, onQueued, onOpenVM }: {
  hosts: Host[]; resources: Resource[]; loaded: boolean; language: Language; t: Translate;
  csrf?: string; policyCSRF?: string; multipathCSRF?: string; canReadMetrics: boolean; canReadRecoveryDisks: boolean;
  recoveryCSRF?: string; recoveryAnalysisCSRF?: string; onQueued: (id: string) => void;
  onOpenVM: (id: string, diskId: string) => void;
}) {
  const [hostId, setHostId] = useState("");
  const [creationHost, setCreationHost] = useState<string>();
  const [history, setHistory] = useState<StorageHistory>();
  const [disks, setDisks] = useState<DiskSelection>();
  const diskDetailsID = useId();
  const [detail, setDetail] = useState<{ hostId: string; poolGUID: string; view: "datasets" | "scrub" }>();
  const selected = hosts.some(host => host.id === hostId) ? hostId : "";
  const shown = hosts.filter(host => !selected || host.id === selected);
  const storageByHost = new Map<string, Resource[]>();
  const disksByHost = new Map<string, Map<VMStoreKey, DatastoreVMDisk[]>>();
  const displayedHosts = new Map(shown.map(host => [host.id, host]));
  for (const resource of resources) {
    const host = displayedHosts.get(resource.hostId);
    if (!host) continue;
    if (resource.kind === "storage") {
      const local = storageByHost.get(resource.hostId) ?? [];
      local.push(resource);
      storageByHost.set(resource.hostId, local);
    }
    if (resource.kind === "vm") {
      const stores = disksByHost.get(resource.hostId) ?? new Map<VMStoreKey, DatastoreVMDisk[]>();
      for (const disk of vmDiskLocations(resource, host, t)) {
        const rows = stores.get(disk.storeKey) ?? [];
        rows.push({ vm: resource, disk });
        stores.set(disk.storeKey, rows);
      }
      disksByHost.set(resource.hostId, stores);
    }
  }
  const historyStore = canReadMetrics && history && "resourceId" in history ? resources.find(resource => resource.id === history.resourceId && resource.storageFilesystem &&
    shown.some(host => host.id === resource.hostId)) : undefined;
  const poolHistory = canReadMetrics && history && "poolGUID" in history ? history : undefined;
  const historyPoolHost = shown.find(host => host.id === poolHistory?.hostId);
  const historyPool = historyPoolHost?.capabilities.zfs?.pools?.find(pool => pool.guid === poolHistory?.poolGUID);
  const locale = language === "da" ? "da-DK" : "en-GB";
  const amount = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 });
  const percentage = new Intl.NumberFormat(locale, { style: "percent", maximumFractionDigits: 1 });
  const capacity = (bytes?: number) => bytes != null ? amount.format(bytes / 2 ** 30) + " GiB" : "—";
  const observed = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" });
  const rows = shown.map(host => ({
    host,
    ...storageRows(host.capabilities, storageByHost.get(host.id) ?? [], disksByHost.get(host.id)?.keys() ?? []),
  }));
  const now = Date.now();

  return <>
    <header className="page-heading"><div><h1>{t("Lager", "Storage")}</h1>
      <p>{t("Lokale lagerområder, ZFS-puljer og SAN-stier.", "Local storage, ZFS pools and SAN paths.")}</p></div></header>
    {shown.length > 0 && policyCSRF && <PageSections label={t("Lagerafsnit", "Storage sections")} items={[
      { id: "storage-inventory", label: t("Lagerområder og ZFS", "Storage and ZFS") },
      { id: "storage-policies", label: t("Lagerpolitikker", "Storage policies") },
    ]} />}
    {loaded && shown.length > 0 && <PageSummary label={t("Lageroverblik", "Storage overview")} items={[
      {label:t("Lagerområder", "Storage locations"), value:rows.reduce((sum, row) => sum + row.count, 0), icon:"storage"},
      {label:t("ZFS-puljer", "ZFS pools"), value:shown.reduce((count, host) => count + (host.capabilities.zfs?.pools?.length ?? 0), 0), icon:"cluster"},
      {label:t("Forbundne værter", "Connected hosts"), value:shown.filter(host => host.status === "reachable").length + " / " + shown.length, icon:"host"},
    ]} />}
    {!loaded && <p className="empty" role="status">{t("Henter lagerinventar…", "Loading storage inventory…")}</p>}
    {loaded && hosts.length === 0 && <p className="empty">{t("Ingen værter tilsluttet.", "No hosts connected.")}</p>}
    {hosts.length > 1 && <div className="filters">
      <label>{t("Vært", "Host")} <select value={selected} onChange={event => setHostId(event.target.value)}>
        <option value="">{t("Alle værter", "All hosts")}</option>
        {hosts.map(host => <option key={host.id} value={host.id}>{host.datacenter} / {host.name}</option>)}
      </select></label>
    </div>}
    <div className="page-section-target workspace-panel-stack" id="storage-inventory" tabIndex={-1}>{rows.map(({ host, local, pools, storeNames, mountOptions, extraKeys }) => {
      const zfs = host.capabilities.zfs;
      const lastContact = host.lastContact ? Date.parse(host.lastContact) : NaN;
      const current = host.status === "reachable" && Number.isFinite(lastContact) && now - lastContact < 120_000;
      const canCreate = current && zfs?.poolCreation && csrf;
      const disksByStore = disksByHost.get(host.id);
      const activeStore = disks?.hostId === host.id ? disks.storeKey : undefined;
      const hostSpace = host.capabilities.vmHostStorage;
      const extraStores = extraKeys.map(key => {
        const mountOption = key.startsWith("mounted:") ? mountOptions.get(key.slice("mounted:".length)) : undefined;
        const onZFS = key.startsWith("zfs:");
        const name = key === "host" ? t("Lokalt værtslager", "Local host storage") : mountOption?.name ??
          (onZFS ? t("OpenZFS-pulje", "OpenZFS pool") : t("Monteret lager", "Mounted datastore")) + " · " + key.slice(-8);
        storeNames.set(key, name);
        const backing = [...new Set(disksByStore?.get(key)?.flatMap(({ disk }) => disk.disks) ?? [])].sort().join(", ");
        const status = !current || onZFS && zfs?.state !== "available" ? "unknown" :
          key === "host" ? hostSpace ? "available" : "unknown" : mountOption ? "available" : "unavailable";
        return { key, name, onZFS, mountOption, status, backing };
      });
      const activeName = activeStore && storeNames.get(activeStore);
      const activeLocal = local.find(resource => resource.storageVMStoreId && `mounted:${resource.storageVMStoreId}` === activeStore);
      const activePool = pools.find(pool => pool.guid && `zfs:${pool.guid}` === activeStore);
      const activeExtra = extraStores.find(store => store.key === activeStore);
      const activeUnavailable = activeLocal?.status === "unavailable" ||
        Boolean(activePool && activePool.health !== "ONLINE" && activePool.health !== "DEGRADED") ||
        activeExtra?.status === "unavailable";
      const provisionableBytes = activeStore === "host" ? hostSpace?.capacityBytes :
        activePool ? activePool.vmVolumeCapacityBytes : activeLocal?.totalDisk ?? activeExtra?.mountOption?.capacityBytes;
      const freeBytes = activeStore === "host" ? hostSpace?.freeBytes :
        activePool ? activePool.vmVolumeAvailableBytes : activeLocal?.storageFreeBytes ?? activeExtra?.mountOption?.freeBytes;
      const activeDisks = activeStore ? [...(disksByStore?.get(activeStore) ?? [])].sort((a, b) =>
        a.vm.name.localeCompare(b.vm.name, locale, { numeric: true })) : [];
      const diskCount = (key?: VMStoreKey) => key ? disksByStore?.get(key)?.length ?? 0 : "—";
      const localStatus = (state?: string) => state ? <span className="status" data-state={state}>
        {state === "available" ? t("Tilgængelig", "Available") :
          state === "unavailable" ? t("Utilgængelig", "Unavailable") : t("Ukendt", "Unknown")}
      </span> : "—";
      const storeLink = (name: string, key: VMStoreKey) => <button type="button" className="workspace-link"
        aria-expanded={key === activeStore} aria-controls={key === activeStore ? diskDetailsID : undefined}
        onClick={() => {
          setDetail(undefined);
          setDisks(key === activeStore ? undefined : { hostId: host.id, storeKey: key });
        }}>{name}</button>;
      const expandedPool = current && detail?.hostId === host.id && zfs?.[detail.view] ?
        pools.find(pool => pool.guid === detail.poolGUID) : undefined;
      return <section key={host.id} className="surface">
        <header className="section-heading">
          <h2>{host.datacenter} / {host.name}</h2>
          {host.lastContact && Number.isFinite(lastContact) &&
            <span>{t("Seneste kontakt", "Last contact")} <time dateTime={host.lastContact}>{observed.format(lastContact)}</time></span>}
          {canCreate && <button className="secondary" type="button" aria-expanded={creationHost === host.id}
            aria-controls={creationHost === host.id ? "zfs-pool-create" : undefined}
            onClick={() => setCreationHost(creationHost === host.id ? undefined : host.id)}>
            {t("Opret ZFS-pulje", "Create ZFS pool")}
          </button>}
        </header>
        <StudioExplorer t={t} label={t("Lagerkort","Storage map")} entries={[...storeNames].map(([key,title])=>{
          const rows=disksByStore?.get(key)??[];
          const devices=[...new Set(rows.flatMap(r=>r.disk.disks))];
          return {id:key,title,icon:"storage",note:rows.length+t(" VM-diske"," VM disks"),
            path:[{label:t("Kendte bagvedliggende diske","Known backing disks"),value:devices.join(", ")},
              {label:t("Lager","Storage"),value:title},{label:t("VM-diske","VM disks"),value:rows.map(r=>r.vm.name+" · "+r.disk.name).join(", ")}],
            action:t("Vis lagerdetaljer","View storage details"),open:()=>{
              setDetail(undefined);setDisks({hostId:host.id,storeKey:key});
              requestAnimationFrame(()=>document.getElementById(diskDetailsID)?.scrollIntoView({block:"nearest"}));
            }};
        })}/>
        {!current && <p className="empty">{t("Viser senest kendte lagerinventar. Den aktuelle sundhed er ukendt.",
          "Showing the last known storage inventory. Current health is unknown.")}</p>}
        {canReadRecoveryDisks && host.capabilities.recoveryDiskInventory &&
          <RecoveryDisks key={host.id} hostId={host.id} current={current} capacity={capacity} t={t}
            analysisCSRF={host.capabilities.recoveryDiskAnalysis ? recoveryAnalysisCSRF : undefined}
            fileCSRF={host.capabilities.recoveryDiskFileBrowse ? recoveryAnalysisCSRF : undefined}
            canDownloadFiles={host.capabilities.recoveryDiskFileDownload}
            csrf={host.capabilities.recoveryDiskImport ? recoveryCSRF : undefined}
            uefi={host.capabilities.guestFirmware?.uefi === true} onQueued={onQueued} />}
        {!!host.capabilities.storageLinks?.length && <section>
          <h3>{t("Eksterne lagre","External storage")}</h3>
          <dl className="properties">
            {host.capabilities.storageLinks.map(link=><div key={link.name}>
              <dt>{link.name} · {({nfs:"NFS",smb:"SMB",iscsi:"iSCSI",fc:"Fibre Channel",rbd:"Ceph RBD"})[link.protocol]}</dt>
              <dd>{!current ? t("Status er forældet","Status is stale") : link.state==="online"
                ? <>{capacity(link.freeBytes)+" "+t("ledig af","free of")+" "+capacity(link.capacityBytes)}
                  {link.health && <strong> · Ceph {({ok:"OK",warning:t("advarsel","warning"),error:t("fejl","error"),unknown:t("ukendt tilstand","health unknown")})[link.health]}</strong>}</>
                : link.state==="changed" ? t("Kilden er ændret. Kontrollér forbindelsen.","Source changed. Check the connection.")
                : t("Forbindelsen kan ikke bekræftes","Connection unconfirmed")}</dd>
            </div>)}
          </dl>
        </section>}
        {host.capabilities.multipath && <Multipath inventory={host.capabilities.multipath} hostId={host.id}
          current={current} csrf={multipathCSRF} capacity={capacity} t={t} onQueued={onQueued} />}
        {canCreate && creationHost === host.id && <ZFSPoolCreate key={host.id} hostId={host.id} hostName={host.name}
          csrf={canCreate} capacity={capacity} t={t} onQueued={onQueued} onClose={() => setCreationHost(undefined)} />}
        {(local.length > 0 || pools.length > 0 || extraStores.length > 0) && <div className="table-wrap">
          <table className="resource-table" aria-label={t("Lager på ", "Storage on ") + host.name}>
            <thead><tr>
              <th scope="col">{t("Navn", "Name")}</th><th scope="col">{t("Type", "Type")}</th><th scope="col">Status</th>
              <th scope="col">{t("Kapacitet", "Capacity")}</th><th scope="col">{t("I brug", "Used")}</th>
              <th scope="col">{t("Ledigt", "Free")}</th><th scope="col">{t("Bagvedliggende diske", "Backing disks")}</th>
              <th scope="col">{t("VM-diske", "VM disks")}</th>
              {canReadMetrics && <th scope="col">{t("Målinger", "Metrics")}</th>}
            </tr></thead>
            <tbody>
              {extraStores.map(store => {
                const space = store.key === "host" ? hostSpace : store.mountOption;
                return <tr key={store.key} data-selected={store.key === activeStore || undefined}>
                  <th scope="row">{storeLink(store.name, store.key)}</th>
                  <td>{store.onZFS ? t("ZFS-pulje", "ZFS pool") : store.key === "host" ? t("Værtslager", "Host storage") :
                    t("Monteret filsystem", "Mounted filesystem")}</td>
                  <td>{localStatus(store.status)}</td>
                  <td>{capacity(space?.capacityBytes)}</td><td>{capacity(store.key === "host" ? hostSpace?.usedBytes : undefined)}</td>
                  <td>{capacity(space?.freeBytes)}</td>
                  <td>{store.backing || "—"}</td><td>{diskCount(store.key)}</td>
                  {canReadMetrics && <td>—</td>}
                </tr>;
              })}
              {local.map(resource => {
                const state = !current || resource.stale ? "unknown" : resource.status;
                const free = resource.storageFreeBytes ?? (resource.totalDisk != null && resource.diskBytes != null ?
                  resource.totalDisk - resource.diskBytes : undefined);
                const storeKey = resource.storageVMStoreId ? `mounted:${resource.storageVMStoreId}` as const : undefined;
                const label = !resource.storageFilesystem && resource.name === "ISO storage" ? t("ISO-lager", "ISO storage") : resource.name;
                return <tr key={resource.id} data-selected={Boolean(storeKey && storeKey === activeStore) || undefined}>
                  <th scope="row">{storeKey ? storeLink(label, storeKey) : label}</th>
                  <td>{resource.storageFilesystem ?? t("Lokal mappe", "Local directory")}</td>
                  <td>{localStatus(state)}</td>
                  <td>{capacity(resource.totalDisk)}</td><td>{capacity(resource.diskBytes)}</td><td>{capacity(free)}</td>
                  <td>{resource.storageBacking?.disks?.length ? resource.storageBacking.disks.join(", ") : "—"}</td>
                  <td>{diskCount(storeKey)}</td>
                  {canReadMetrics && <td>{resource.storageFilesystem ? <button className="secondary" type="button"
                    aria-label={t("Ydeevne for ", "Performance for ") + resource.name} onClick={() => setHistory({ resourceId: resource.id })}>
                    {t("Ydeevne", "Performance")}
                  </button> : "—"}</td>}
                </tr>;
              })}
              {pools.map(pool => {
                const guid = pool.guid;
                const storeKey = guid ? `zfs:${guid}` as const : undefined;
                const datasetsOpen = expandedPool === pool && detail?.view === "datasets";
                const scrubOpen = expandedPool === pool && detail?.view === "scrub";
                return <tr key={guid ?? pool.name} data-selected={Boolean(storeKey && storeKey === activeStore) || undefined}>
                <th scope="row">{storeKey ? storeLink(pool.name, storeKey) : <code>{pool.name}</code>}{guid && <small>{guid}</small>}
                  {current && zfs?.datasets && guid && <button className="secondary" type="button"
                    aria-label={t("Datasæt i ", "Datasets in ") + pool.name} aria-expanded={datasetsOpen}
                    aria-controls={datasetsOpen ? "zfs-datasets" : undefined}
                    onClick={() => {
                      setDisks(undefined);
                      setDetail(datasetsOpen ? undefined : { hostId: host.id, poolGUID: guid, view: "datasets" });
                    }}>
                    {t("Datasæt", "Datasets")}
                  </button>}
                  {current && zfs?.scrub && guid && <button className="secondary" type="button"
                    aria-label={t("Scrub af ", "Scrub for ") + pool.name} aria-expanded={scrubOpen}
                    aria-controls={scrubOpen ? "zfs-scrub" : undefined}
                    onClick={() => {
                      setDisks(undefined);
                      setDetail(scrubOpen ? undefined : { hostId: host.id, poolGUID: guid, view: "scrub" });
                    }}>
                    Scrub
                  </button>}
                </th><td>{t("ZFS-pulje", "ZFS pool")}</td>
                <td><PoolStatus health={current ? pool.health : undefined} t={t} /></td>
                <td>{capacity(pool.sizeBytes)}</td><td>{capacity(pool.allocatedBytes)}</td><td>{capacity(pool.freeBytes)}</td>
                <td>{pool.backingDisks?.length ? pool.backingDisks.join(", ") : "—"}</td>
                <td>{diskCount(storeKey)}</td>
                {canReadMetrics && <td>{guid ? <button className="secondary" type="button"
                  aria-label={t("Ydeevne for ", "Performance for ") + pool.name} onClick={() => setHistory({ hostId: host.id, poolGUID: guid })}>
                  {t("Ydeevne", "Performance")}
                </button> : "—"}</td>}
              </tr>;
              })}
            </tbody>
          </table>
        </div>}
        {activeName && <DatastoreVMDisks id={diskDetailsID} name={activeName} rows={activeDisks}
          current={current && !activeLocal?.stale} unavailable={activeUnavailable} provisionableBytes={provisionableBytes}
          freeBytes={freeBytes} capacity={capacity} percentage={value => percentage.format(value)} t={t} onOpenVM={onOpenVM} />}
        {expandedPool?.guid && detail?.view === "datasets" && <ZFSDatasets key={host.id + "/" + expandedPool.guid} hostId={host.id}
          poolGUID={expandedPool.guid} poolName={expandedPool.name} capacity={capacity} t={t}
          csrf={zfs?.datasetChanges ? csrf : undefined} onQueued={onQueued} />}
        {expandedPool?.guid && detail?.view === "scrub" && <ZFSScrub key={host.id + "/" + expandedPool.guid} hostId={host.id}
          poolGUID={expandedPool.guid} poolName={expandedPool.name} language={language} t={t} csrf={csrf} onQueued={onQueued} />}
        {current && (zfs?.state === "unsupported" ?
          <p className="empty">{t("OpenZFS er ikke tilgængelig på værten.", "OpenZFS is unavailable on this host.")}</p> :
          zfs?.state === "unavailable" ?
            <p className="empty">{t("OpenZFS-puljerne kunne ikke aflæses.", "OpenZFS pools could not be read.")}</p> :
            !zfs ?
              <p className="empty">{t("Værtsagenten har endnu ikke leveret ZFS-inventar.", "The host agent has not reported its ZFS inventory yet.")}</p> :
              pools.length === 0 ?
                <p className="empty">{t("Ingen ZFS-puljer indlæst på værten.", "No ZFS pools are loaded on the host.")}</p> : null)}
      </section>;
    })}</div>
    {(historyStore || historyPool?.guid) && <Suspense fallback={<p className="empty" role="status">{t("Henter målinger…", "Loading measurements…")}</p>}>
      {historyStore && <MetricHistory key={historyStore.id} resource={historyStore} language={language} t={t} onClose={() => setHistory(undefined)} />}
      {historyPoolHost && historyPool?.guid && <MetricHistory key={historyPoolHost.id + "/" + historyPool.guid}
        pool={{ hostId: historyPoolHost.id, guid: historyPool.guid, name: historyPool.name }} language={language} t={t} onClose={() => setHistory(undefined)} />}
    </Suspense>}
    {policyCSRF && <div className="page-section-target" id="storage-policies" tabIndex={-1}>
      <StoragePolicies hosts={hosts} csrf={policyCSRF} t={t} />
    </div>}
  </>;
}
