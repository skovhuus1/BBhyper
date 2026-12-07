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
        if (active) timer = setTimeout(read, 15000);
      }
    }
    void read();
    return () => { active = false; clearTimeout(timer); };
  }, []);

  const selected = hosts?.some(host => host.hostId === hostId) ? hostId : "";
  const shown = hosts?.filter(host => !selected || host.hostId === selected);
  const locale = language === "da" ? "da-DK" : "en-GB";
  const date = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" });
  const amount = new Intl.NumberFormat(locale, { maximumFractionDigits: 1 });
  const unknown = t("Ukendt", "Unknown");
  const observedDevices = shown?.flatMap(host => host.devices);
  const knownHealth = failure === null ? shown?.filter(host => !host.stale).flatMap(host => host.devices) : undefined;

  return <>
    <header className="page-heading"><div><h1>{t("Fysiske diske", "Physical disks")}</h1>
      <p>{t("Diskpladser, RAID og senest rapporterede SMART-status.", "Drive bays, RAID and the latest reported SMART status.")}</p></div></header>
    {observedDevices && <PageSummary label={t("Diskoverblik", "Disk overview")} items={[
      {label:t("Registrerede diske", "Discovered disks"), value:observedDevices.length, icon:"storage"},
      {label:t("SMART bestået", "SMART passed"), value:knownHealth?.filter(disk => disk.smartPassed === true).length ?? "—", icon:"pulse"},
      {label:t("SMART-fejl", "SMART failures"), value:knownHealth?.filter(disk => disk.smartPassed === false).length ?? "—", icon:"alert"},
    ]} />}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!hosts && failure === null && <p className="empty" role="status">{t("Henter diskinventar…", "Loading disk inventory…")}</p>}
    {hosts?.length === 0 && <p className="empty">{t("Ingen værter tilsluttet.", "No hosts connected.")}</p>}
    {hosts && hosts.length > 1 && <div className="filters">
      <label>{t("Vært", "Host")} <select value={selected} onChange={event => setHostId(event.target.value)}>
        <option value="">{t("Alle værter", "All hosts")}</option>
        {hosts.map(host => <option key={host.hostId} value={host.hostId}>{host.datacenter} / {host.host}</option>)}
      </select></label>
    </div>}
    {shown?.map(host => <section key={host.hostId} className="surface">
      <header className="section-heading"><h2>{host.datacenter} / {host.host}</h2>
        {host.observedAt && <span>{t("Observeret", "Observed")} <time dateTime={host.observedAt}>{date.format(new Date(host.observedAt))}</time></span>}
      </header>
      {host.observedAt ? <>
        {(host.stale || failure !== null) && <p className="empty">{t("Viser sidste kendte inventar. Aktuel SMART-status er ukendt.", "Showing the last known inventory. Current SMART status is unknown.")}</p>}
        {host.devices.length > 0 ? <div className="table-wrap">
          <table className="resource-table" aria-label={t("Diske på ", "Disks on ") + host.host}>
            <thead><tr>
              <th scope="col">{t("Enhed", "Device")}</th><th scope="col">{t("Model", "Model")}</th>
              <th scope="col">{t("Serienummer / WWN", "Serial number / WWN")}</th><th scope="col">{t("Fysisk slot", "Physical slot")}</th>
              <th scope="col">{t("Sti / controller", "Path / controller")}</th><th scope="col">{t("Kapacitet", "Capacity")}</th>
              <th scope="col">{t("RAID-array", "RAID array")}</th><th scope="col">SMART</th>
            </tr></thead>
            <tbody>{host.devices.map(disk => {
              const health = host.stale || failure !== null ? null : disk.smartPassed;
              return <tr key={disk.id}>
                <th scope="row"><code>{disk.device}</code>{disk.transport && <div>{disk.transport}</div>}
                  {disk.namespaces?.map(path => <div key={path}><code>{path}</code></div>)}
                </th>
                <td>{disk.model || unknown}</td>
                <td>{disk.serial || unknown}{disk.wwn && <div><code>{disk.wwn}</code></div>}</td>
                <td>{disk.slot || unknown}</td><td>{disk.path || disk.controller || unknown}</td>
                <td>{disk.sizeBytes ? amount.format(disk.sizeBytes / 2 ** 30) + " GiB" : unknown}</td>
                <td>{disk.arrays?.join(", ") || unknown}</td>
                <td><span className="status" data-state={health === true ? "available" : health === false ? "unavailable" : "unknown"}>
                  {health === true ? t("Bestået", "Passed") : health === false ? t("Fejl", "Failed") : unknown}
                </span></td>
              </tr>;
            })}</tbody>
          </table>
        </div> : <p className="empty">{t("Ingen diske fundet ved seneste aflæsning.", "No disks found in the last scan.")}</p>}
      </> : <p className="empty">{t("Værten har endnu ikke leveret diskinventar.", "The host has not reported its disk inventory yet.")}</p>}
    </section>)}
  </>;
}
