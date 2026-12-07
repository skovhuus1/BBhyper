import { PageSummary } from "./page-summary";
import { useEffect, useState } from "react";
import { api } from "./api";
import { errorText, type Language, type Translate } from "./i18n";

type Disk = {
  id: string;
  device: string;
  model?: string;
  serial?: string;
  wwn?: string;
  transport?: string;
  path?: string;
  slot?: string;
  controller?: string;
  arrays?: string[];
  namespaces?: string[];
  sizeBytes?: number;
  smartPassed: boolean | null;
};

type HostDisks = {
  hostId: string;
  host: string;
  datacenter: string;
  observedAt: string | null;
  stale: boolean;
  devices: Disk[];
};

export default function PhysicalDisks({ initialHost = "", language, t }: { initialHost?: string; language: Language; t: Translate }) {
  const [hosts, setHosts] = useState<HostDisks[]>();
  const [hostId, setHostId] = useState(initialHost);
  const [scanRevision, setScanRevision] = useState(0);
  const [scanning, setScanning] = useState(false);
  const [query, setQuery] = useState("");
  const [selectedDisk, setSelectedDisk] = useState<{ hostId: string; id: string }>();
  const [failure, setFailure] = useState<unknown>(null);

  useEffect(() => {
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const result = await api<HostDisks[]>("/hardware/disks");
        if (active) {
          setHosts(result);
          setFailure(null);
        }
      } catch (error) {
        if (active) setFailure(error);
      } finally {
        if (active) {
          setScanning(false);
          timer = setTimeout(read, 15000);
        }
      }
    }
    void read();
    return () => { active = false; clearTimeout(timer); };
  }, [scanRevision]);

  const selected = hosts?.some(host => host.hostId === hostId) ? hostId : "";
  const shown = hosts?.filter(host => !selected || host.hostId === selected);
  const locale = language === "da" ? "da-DK" : "en-GB";
  const date = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" });
  const amount = new Intl.NumberFormat(locale, { maximumFractionDigits: 1 });
  const unknown = t("Ukendt", "Unknown");
  const observedDevices = shown?.flatMap(host => host.devices);
  const diskSearch = query.trim().toLocaleLowerCase(language);
  const visibleDisks = (host: HostDisks) => host.devices.filter(disk => [
    disk.device, disk.model, disk.serial, disk.wwn, disk.slot, disk.controller,
  ].some(value => value?.toLocaleLowerCase(language).includes(diskSearch)));
  const selectedHost = shown?.find(host => host.hostId === selectedDisk?.hostId);
  const disk = selectedHost && visibleDisks(selectedHost).find(disk => disk.id === selectedDisk?.id);
  const healthOf = (host: HostDisks, disk: Disk) => host.stale || failure !== null ? null : disk.smartPassed;
  const capacity = (bytes?: number) => bytes ? amount.format(bytes / 2 ** 30) + " GiB" : unknown;
  const smart = (health: boolean | null) => <span className="status" data-state={health === true ? "available" : health === false ? "unavailable" : "unknown"}>
    {health === true ? t("Bestået", "Passed") : health === false ? t("Fejl", "Failed") : unknown}
  </span>;
  const knownHealth = failure === null ? shown?.filter(host => !host.stale).flatMap(host => host.devices) : undefined;

  return <>
    <header className="page-heading"><div><h1>{t("Fysiske diske", "Physical disks")}</h1>
      <p>{t("Diskpladser, RAID og senest rapporterede SMART-status.", "Drive bays, RAID and the latest reported SMART status.")}</p></div>
      <button className="secondary" type="button" disabled={scanning}
        onClick={() => { setScanning(true); setScanRevision(value => value + 1); }}>
        {scanning ? t("Henter…", "Loading…") : t("Opdatér inventar", "Refresh inventory")}
      </button>
    </header>
    {observedDevices && <PageSummary label={t("Diskoverblik", "Disk overview")} items={[
      {label:t("Registrerede diske", "Discovered disks"), value:observedDevices.length, icon:"storage"},
      {label:t("SMART bestået", "SMART passed"), value:knownHealth?.filter(disk => disk.smartPassed === true).length ?? "—", icon:"pulse"},
      {label:t("SMART-fejl", "SMART failures"), value:knownHealth?.filter(disk => disk.smartPassed === false).length ?? "—", icon:"alert"},
    ]} />}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!hosts && failure === null && <p className="empty" role="status">{t("Henter diskinventar…", "Loading disk inventory…")}</p>}
    {hosts?.length === 0 && <p className="empty">{t("Ingen værter tilsluttet.", "No hosts connected.")}</p>}
    {hosts && hosts.length > 0 && <div className="filters fleet-filters">
      <label><span className="sr-only">{t("Søg i fysiske diske", "Search physical disks")}</span>
        <input type="search" placeholder={t("Søg efter disk, serienummer eller slot…", "Search by disk, serial number or bay…")}
          value={query} onChange={event => setQuery(event.currentTarget.value)} />
      </label>
      {hosts.length > 1 && <label>{t("Vært", "Host")} <select value={selected} onChange={event => setHostId(event.target.value)}>
        <option value="">{t("Alle værter", "All hosts")}</option>
        {hosts.map(host => <option key={host.hostId} value={host.hostId}>{host.datacenter} / {host.host}</option>)}
      </select></label>}
    </div>}
    <div className="physical-disks-workspace">
    <div className="physical-disk-hosts">
    {shown?.map(host => <section key={host.hostId} className="surface">
      <header className="section-heading"><h2>{host.datacenter} / {host.host}</h2>
        {host.observedAt && <span>{t("Observeret", "Observed")} <time dateTime={host.observedAt}>{date.format(new Date(host.observedAt))}</time></span>}
      </header>
      {host.observedAt ? <>
        {(host.stale || failure !== null) && <p className="empty">{t("Viser sidste kendte inventar. Aktuel SMART-status er ukendt.", "Showing the last known inventory. Current SMART status is unknown.")}</p>}
        {visibleDisks(host).some(disk => disk.slot) && <ul className="disk-bays" aria-label={t("Diskpladser", "Drive bays")}>
          {visibleDisks(host).filter(disk => disk.slot).map(disk => <li key={disk.id}>
            <button type="button" className="disk-bay" aria-pressed={selectedDisk?.hostId === host.hostId && selectedDisk.id === disk.id}
              onClick={() => setSelectedDisk({ hostId: host.hostId, id: disk.id })}>
              <span className="status" data-state={healthOf(host, disk) === false ? "unavailable" : healthOf(host, disk) === true ? "available" : "unknown"} aria-hidden="true"><i /></span>
              <strong>{disk.slot}</strong><small>{disk.device}</small>
            </button>
          </li>)}
        </ul>}
        {visibleDisks(host).length > 0 ? <div className="table-wrap">
          <table className="resource-table" aria-label={t("Diske på ", "Disks on ") + host.host}>
            <thead><tr>
              <th scope="col">{t("Enhed", "Device")}</th><th scope="col">{t("Model", "Model")}</th>
              <th scope="col">{t("Serienummer / WWN", "Serial number / WWN")}</th><th scope="col">{t("Fysisk slot", "Physical slot")}</th>
              <th scope="col">{t("Sti / controller", "Path / controller")}</th><th scope="col">{t("Kapacitet", "Capacity")}</th>
              <th scope="col">{t("RAID-array", "RAID array")}</th><th scope="col">SMART</th>
            </tr></thead>
            <tbody>{visibleDisks(host).map(disk => {
              const isSelected = selectedDisk?.hostId === host.hostId && selectedDisk.id === disk.id;
              return <tr key={disk.id} data-selected={isSelected}>
                <th scope="row"><button className="resource-link workspace-link" type="button" aria-pressed={isSelected}
                  onClick={() => setSelectedDisk({ hostId: host.hostId, id: disk.id })}><code>{disk.device}</code></button>
                  {disk.transport && <div>{disk.transport}</div>}
                  {disk.namespaces?.map(path => <div key={path}><code>{path}</code></div>)}
                </th>
                <td>{disk.model || unknown}</td>
                <td>{disk.serial || unknown}{disk.wwn && <div><code>{disk.wwn}</code></div>}</td>
                <td>{disk.slot || unknown}</td><td>{disk.path || disk.controller || unknown}</td>
                <td>{capacity(disk.sizeBytes)}</td>
                <td>{disk.arrays?.join(", ") || unknown}</td>
                <td>{smart(healthOf(host, disk))}</td>
              </tr>;
            })}</tbody>
          </table>
        </div> : <p className="empty">{diskSearch ? t("Ingen diske matcher søgningen.", "No disks match the search.") :
          t("Ingen diske fundet ved seneste aflæsning.", "No disks found in the last scan.")}</p>}
      </> : <p className="empty">{t("Værten har endnu ikke leveret diskinventar.", "The host has not reported its disk inventory yet.")}</p>}
    </section>)}
    </div>
    {!!shown?.length && <aside className="surface disk-inspector" aria-label={t("Diskdetaljer", "Disk details")}>
      <header className="section-heading"><h2>{disk ? disk.device : t("Diskdetaljer", "Disk details")}</h2></header>
      {disk && selectedHost ? <dl className="properties">
        <dt>{t("Vært", "Host")}</dt><dd>{selectedHost.host}</dd>
        <dt>{t("Model", "Model")}</dt><dd>{disk.model || unknown}</dd>
        <dt>{t("Fysisk slot", "Physical slot")}</dt><dd>{disk.slot || unknown}</dd>
        <dt>{t("Kapacitet", "Capacity")}</dt><dd>{capacity(disk.sizeBytes)}</dd>
        <dt>{t("Serienummer", "Serial number")}</dt><dd>{disk.serial || unknown}</dd>
        {disk.wwn && <><dt>WWN</dt><dd><code>{disk.wwn}</code></dd></>}
        <dt>{t("Controller", "Controller")}</dt><dd>{disk.controller || unknown}</dd>
        <dt>{t("RAID-array", "RAID array")}</dt><dd>{disk.arrays?.join(", ") || unknown}</dd>
        <dt>SMART</dt><dd>{smart(healthOf(selectedHost,disk))}</dd>
      </dl> : <p className="empty">{t("Vælg en disk eller en diskplads.", "Select a disk or a drive bay.")}</p>}
    </aside>}
    </div>
  </>;
}
