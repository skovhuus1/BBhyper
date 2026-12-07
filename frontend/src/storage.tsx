import { PageSections, PageSummary } from "./page-summary";
import { useState } from "react";
import type { Host, Resource } from "./api";
import type { Language, Translate } from "./i18n";
import ZFSDatasets from "./zfs-datasets";
import ZFSScrub from "./zfs-scrub";
import ZFSPoolCreate from "./zfs-pool-create";
import StoragePolicies from "./storage-policies";
import Multipath from "./multipath";
import RecoveryDisks from "./recovery-disks";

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

export default function Storage({ hosts, resources, loaded, language, t, csrf, policyCSRF, multipathCSRF, canReadRecoveryDisks, recoveryCSRF, recoveryAnalysisCSRF, onQueued }: {
  hosts: Host[]; resources: Resource[]; loaded: boolean; language: Language; t: Translate;
  csrf?: string; policyCSRF?: string; multipathCSRF?: string; canReadRecoveryDisks: boolean; recoveryCSRF?: string; recoveryAnalysisCSRF?: string; onQueued: (id: string) => void;
}) {
  const [hostId, setHostId] = useState("");
  const [creationHost, setCreationHost] = useState<string>();
  const [detail, setDetail] = useState<{ hostId: string; poolGUID: string; view: "datasets" | "scrub" }>();
  const selected = hosts.some(host => host.id === hostId) ? hostId : "";
  const shown = hosts.filter(host => !selected || host.id === selected);
  const storageByHost = new Map<string, Resource[]>();
  for (const resource of resources) {
    if (resource.kind !== "storage") continue;
    const local = storageByHost.get(resource.hostId) ?? [];
    local.push(resource);
    storageByHost.set(resource.hostId, local);
  }
  const amount = new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB", { maximumFractionDigits: 2 });
  const capacity = (bytes?: number) => bytes != null ? amount.format(bytes / 2 ** 30) + " GiB" : "—";
  const observed = new Intl.DateTimeFormat(language === "da" ? "da-DK" : "en-GB", { dateStyle: "medium", timeStyle: "short" });
  const now = Date.now();

  return <>
    <header className="page-heading"><div><h1>{t("Lager", "Storage")}</h1>
      <p>{t("Lokale lagerområder, ZFS-puljer og SAN-stier.", "Local storage, ZFS pools and SAN paths.")}</p></div></header>
    {shown.length > 0 && policyCSRF && <PageSections label={t("Lagerafsnit", "Storage sections")} items={[
      { id: "storage-inventory", label: t("Lagerområder og ZFS", "Storage and ZFS") },
      { id: "storage-policies", label: t("Lagerpolitikker", "Storage policies") },
    ]} />}
    {loaded && shown.length > 0 && <PageSummary label={t("Lageroverblik", "Storage overview")} items={[
      {label:t("Lagerområder", "Storage locations"), value:shown.reduce((count, host) => count + (storageByHost.get(host.id)?.length ?? 0), 0), icon:"storage"},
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
    <div className="page-section-target workspace-panel-stack" id="storage-inventory" tabIndex={-1}>{shown.map(host => {
      const local = storageByHost.get(host.id) ?? [];
      const zfs = host.capabilities.zfs;
      const lastContact = host.lastContact ? Date.parse(host.lastContact) : NaN;
      const current = host.status === "reachable" && Number.isFinite(lastContact) && now - lastContact < 120_000;
      const canCreate = current && zfs?.poolCreation && csrf;
      const pools = zfs?.pools ?? [];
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
        {!current && <p className="empty">{t("Viser senest kendte lagerinventar. Den aktuelle sundhed er ukendt.",
          "Showing the last known storage inventory. Current health is unknown.")}</p>}
        {canReadRecoveryDisks && host.capabilities.recoveryDiskInventory &&
          <RecoveryDisks key={host.id} hostId={host.id} current={current} capacity={capacity} t={t}
            analysisCSRF={host.capabilities.recoveryDiskAnalysis ? recoveryAnalysisCSRF : undefined}
            fileCSRF={host.capabilities.recoveryDiskFileBrowse ? recoveryAnalysisCSRF : undefined}
            canDownloadFiles={host.capabilities.recoveryDiskFileDownload}
            csrf={host.capabilities.recoveryDiskImport ? recoveryCSRF : undefined}
            uefi={host.capabilities.guestFirmware?.uefi === true} onQueued={onQueued} />}
        {host.capabilities.multipath && <Multipath inventory={host.capabilities.multipath} hostId={host.id}
          current={current} csrf={multipathCSRF} capacity={capacity} t={t} onQueued={onQueued} />}
        {canCreate && creationHost === host.id && <ZFSPoolCreate key={host.id} hostId={host.id} hostName={host.name}
          csrf={canCreate} capacity={capacity} t={t} onQueued={onQueued} onClose={() => setCreationHost(undefined)} />}
        {(local.length > 0 || pools.length > 0) && <div className="table-wrap">
          <table className="resource-table" aria-label={t("Lager på ", "Storage on ") + host.name}>
            <thead><tr>
              <th scope="col">{t("Navn", "Name")}</th><th scope="col">{t("Type", "Type")}</th><th scope="col">Status</th>
              <th scope="col">{t("Kapacitet", "Capacity")}</th><th scope="col">{t("Allokeret", "Allocated")}</th>
              <th scope="col">{t("Ledigt", "Free")}</th>
            </tr></thead>
            <tbody>
              {local.map(resource => {
                const state = !current || resource.stale ? "unknown" : resource.status;
                const free = resource.totalDisk != null && resource.diskBytes != null ? resource.totalDisk - resource.diskBytes : undefined;
                return <tr key={resource.id}>
                  <th scope="row">{resource.name}</th><td>{t("Lokal mappe", "Local directory")}</td>
                  <td><span className="status" data-state={state}>{state === "available" ? t("Tilgængelig", "Available") :
                    state === "unavailable" ? t("Utilgængelig", "Unavailable") : t("Ukendt", "Unknown")}</span></td>
                  <td>{capacity(resource.totalDisk)}</td><td>{capacity(resource.diskBytes)}</td><td>{capacity(free)}</td>
                </tr>;
              })}
              {pools.map(pool => {
                const guid = pool.guid;
                const datasetsOpen = expandedPool === pool && detail?.view === "datasets";
                const scrubOpen = expandedPool === pool && detail?.view === "scrub";
                return <tr key={guid ?? pool.name}>
                <th scope="row"><code>{pool.name}</code>{pool.guid && <small>{pool.guid}</small>}
                  {current && zfs?.datasets && guid && <button className="secondary" type="button"
                    aria-label={t("Datasæt i ", "Datasets in ") + pool.name} aria-expanded={datasetsOpen}
                    aria-controls={datasetsOpen ? "zfs-datasets" : undefined}
                    onClick={() => setDetail(datasetsOpen ? undefined : { hostId: host.id, poolGUID: guid, view: "datasets" })}>
                    {t("Datasæt", "Datasets")}
                  </button>}
                  {current && zfs?.scrub && guid && <button className="secondary" type="button"
                    aria-label={t("Scrub af ", "Scrub for ") + pool.name} aria-expanded={scrubOpen}
                    aria-controls={scrubOpen ? "zfs-scrub" : undefined}
                    onClick={() => setDetail(scrubOpen ? undefined : { hostId: host.id, poolGUID: guid, view: "scrub" })}>
                    Scrub
                  </button>}
                </th><td>{t("ZFS-pulje", "ZFS pool")}</td>
                <td><PoolStatus health={current ? pool.health : undefined} t={t} /></td>
                <td>{capacity(pool.sizeBytes)}</td><td>{capacity(pool.allocatedBytes)}</td><td>{capacity(pool.freeBytes)}</td>
              </tr>;
              })}
            </tbody>
          </table>
        </div>}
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
    {policyCSRF && <div className="page-section-target" id="storage-policies" tabIndex={-1}>
      <StoragePolicies hosts={hosts} csrf={policyCSRF} t={t} />
    </div>}
  </>;
}
