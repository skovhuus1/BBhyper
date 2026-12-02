import { useEffect, useState } from "react";
import { api } from "./api";
import { errorText, type Language, type Translate } from "./i18n";

type BackupHost = { id: string; name: string; datacenter: string };
type Repository = { id: string; name: string; available: boolean; formatVersion?: number; capacityBytes?: number; freeBytes?: number };
type Point = { id: string; vmId?: string; vmName?: string; createdAt?: string; virtualBytes?: number; readable: boolean };
type Report = {
  id: string;
  startedAt: string;
  backupCompleted: boolean;
  integrityVerified: boolean;
  bootVerified: boolean;
  guestAgentVerified: boolean;
  restoreTested: boolean;
  applicationHealthStatus: "not-run" | "passed" | "failed";
  cleanupCompleted: boolean;
};
type Catalog = { repositories?: Repository[]; points?: Point[]; reports?: Report[]; nextOffset?: number };
type Reading<T> = { path: string; revision: number; data?: T; failure?: unknown };
const pageSize = 25;

function useBackupRead<T>(path: string, revision: number) {
  const [reading, setReading] = useState<Reading<T>>();
  useEffect(() => {
    if (!path) return;
    let active = true;
    void api<T>(path).then(data => {
      if (active) setReading({ path, revision, data });
    }, failure => {
      if (active) setReading({ path, revision, failure });
    });
    return () => { active = false; };
  }, [path, revision]);
  return reading?.path === path && reading.revision === revision ? reading : undefined;
}

function Pagination({ offset, next, onOffset, t }: {
  offset: number; next?: number; onOffset: (offset: number) => void; t: Translate;
}) {
  if (offset === 0 && next === undefined) return null;
  return <div className="filters">
    <button className="secondary" disabled={offset === 0} onClick={() => onOffset(Math.max(0, offset - pageSize))}>{t("Forrige side", "Previous page")}</button>
    <button className="secondary" disabled={next === undefined} onClick={() => next !== undefined && onOffset(next)}>{t("Næste side", "Next page")}</button>
  </div>;
}

export default function Backups({ t, language }: { t: Translate; language: Language }) {
  const [revision, setRevision] = useState(0);
  const [hostId, setHostId] = useState("");
  const [repositoryId, setRepositoryId] = useState("");
  const [pointId, setPointId] = useState("");
  const [pointOffset, setPointOffset] = useState(0);
  const [reportOffset, setReportOffset] = useState(0);
  const hosts = useBackupRead<BackupHost[]>("/backup-hosts", revision);
  const host = hosts?.data?.find(row => row.id === hostId) ?? hosts?.data?.[0];
  const repoURL = host ? "/hosts/" + host.id + "/backup-repositories" : "";
  const repositories = useBackupRead<Catalog>(repoURL, revision);
  const repo = repositories?.data?.repositories?.find(item => item.id === repositoryId && item.available);
  const pointURL = repo ? repoURL + "/" + repo.id + "/points" : "";
  const points = useBackupRead<Catalog>(pointURL ? pointURL + "?offset=" + pointOffset : "", revision);
  const point = points?.data?.points?.find(item => item.id === pointId && item.readable);
  const reportURL = point ? pointURL + "/" + point.id + "/test-results?offset=" + reportOffset : "";
  const reports = useBackupRead<Catalog>(reportURL, revision);
  const locale = language === "da" ? "da-DK" : "en-GB";
  const date = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" });
  const units = new Intl.NumberFormat(locale, { maximumFractionDigits: 1 });
  const time = (value: string) => <time dateTime={value}>{date.format(new Date(value))}</time>;
  const size = (value: number | undefined) => value === undefined ? "—" : units.format(value / 2 ** 30) + " GiB";
  const status = (confirmed: boolean) => <span className="status" data-state={confirmed ? "available" : "unknown"}>
    {confirmed ? t("Bekræftet", "Confirmed") : t("Ubekræftet", "Unconfirmed")}
  </span>;
  const error = (failure: unknown) => failure !== undefined && <p className="error" role="alert">{errorText(failure, t)}</p>;
  const resetPoint = () => { setPointId(""); setPointOffset(0); setReportOffset(0); };

  return <>
    <header className="page-heading"><h1>{t("Backup og gendannelse", "Backup and recovery")}</h1>
      <button className="secondary" onClick={() => setRevision(value => value + 1)}>{t("Opdatér visning", "Refresh view")}</button>
    </header>
    {error(hosts?.failure)}
    {!hosts && <p className="empty" role="status">{t("Henter værter…", "Loading hosts…")}</p>}
    {hosts?.data?.length === 0 && <p className="empty">{t("Ingen registrerede værter.", "No registered hosts.")}</p>}
    {host && <>
      <div className="filters"><label>{t("Vært", "Host")}
        <select aria-label={t("Vært", "Host")} value={host.id} onChange={event => { setHostId(event.target.value); setRepositoryId(""); resetPoint(); }}>
          {hosts?.data?.map(row => <option key={row.id} value={row.id}>{row.datacenter} / {row.name}</option>)}
        </select>
      </label></div>
      <section className="surface" aria-label={t("Backupmål", "Backup repositories")}>
        <header className="section-heading"><h2>{t("Backupmål", "Backup repositories")}</h2></header>
        {error(repositories?.failure)}
        {!repositories && <p className="empty" role="status">{t("Henter backupmål…", "Loading backup repositories…")}</p>}
        {repositories?.data?.repositories?.length === 0 && <p className="empty">{t("Ingen backupmål er registreret på værten.", "No backup repositories are registered on this host.")}</p>}
        {!!repositories?.data?.repositories?.length && <div className="table-wrap">
          <table className="resource-table">
            <thead><tr><th scope="col">{t("Navn", "Name")}</th><th scope="col">Status</th>
              <th scope="col">{t("Fri plads", "Free space")}</th><th scope="col">{t("Kapacitet", "Capacity")}</th></tr></thead>
            <tbody>{repositories.data.repositories.map(item => <tr key={item.id}>
              <th scope="row">{item.available ?
                <button className="secondary" aria-pressed={repo?.id === item.id} onClick={() => { setRepositoryId(item.id); resetPoint(); }}>{item.name}</button> :
                item.name}</th>
              <td><span className="status" data-state={item.available ? "available" : "unavailable"}>
                {item.available ? t("Tilgængeligt", "Available") : t("Utilgængeligt", "Unavailable")}</span></td>
              <td>{size(item.capacityBytes !== undefined ? item.freeBytes ?? 0 : undefined)}</td><td>{size(item.capacityBytes)}</td>
            </tr>)}</tbody>
          </table>
        </div>}
      </section>
    </>}
    {repo && <section className="surface" aria-label={t("Gendannelsespunkter", "Recovery points")}>
      <header className="section-heading"><h2>{t("Gendannelsespunkter", "Recovery points")}</h2><span>{repo.name}</span></header>
      {error(points?.failure)}
      {!points && <p className="empty" role="status">{t("Henter gendannelsespunkter…", "Loading recovery points…")}</p>}
      {points?.data?.points?.length === 0 && <p className="empty">{t("Ingen gendannelsespunkter på denne side.", "No recovery points on this page.")}</p>}
      {!!points?.data?.points?.length && <div className="table-wrap">
        <table className="resource-table">
          <thead><tr><th scope="col">VM</th><th scope="col">{t("Oprettet", "Created")}</th><th scope="col">{t("Disk", "Disk")}</th>
            <th scope="col">{t("Testresultater", "Test results")}</th></tr></thead>
          <tbody>{points.data.points.map(item => <tr key={item.id}>
            <th scope="row">{item.vmName || item.vmId || item.id}</th>
            <td>{item.createdAt ? time(item.createdAt) : "—"}</td><td>{size(item.virtualBytes)}</td>
            <td>{item.readable ?
              <button className="secondary" aria-pressed={point?.id === item.id} onClick={() => { setPointId(item.id); setReportOffset(0); }}>{t("Se rapporter", "View reports")}</button> :
              <span className="status" data-state="unavailable">{t("Manifest ulæseligt", "Unreadable manifest")}</span>}</td>
          </tr>)}</tbody>
        </table>
      </div>}
      {points?.data && <Pagination offset={pointOffset} next={points.data.nextOffset}
        onOffset={value => { setPointOffset(value); setPointId(""); setReportOffset(0); }} t={t} />}
    </section>}
    {point && <section className="surface" aria-label={t("Gendannelsestest", "Recovery checks")}>
      <header className="section-heading"><h2>{t("Gendannelsestest", "Recovery checks")}</h2><span>{point.vmName || point.vmId || point.id}</span></header>
      {error(reports?.failure)}
      {!reports && <p className="empty" role="status">{t("Henter rapporter…", "Loading test reports…")}</p>}
      {reports?.data?.reports?.length === 0 && <p className="empty">{t("Ingen rapporter på denne side.", "No reports on this page.")}</p>}
      {!!reports?.data?.reports?.length && <div className="table-wrap">
        <table className="resource-table">
          <thead><tr><th scope="col">{t("Startet", "Started")}</th><th scope="col">Backup</th><th scope="col">{t("Integritet", "Integrity")}</th>
            <th scope="col">{t("Opstart", "Boot")}</th><th scope="col">{t("Gæsteagent", "Guest agent")}</th><th scope="col">{t("Gendannelse", "Restore")}</th>
            <th scope="col">{t("Applikation", "Application")}</th><th scope="col">{t("Oprydning", "Cleanup")}</th></tr></thead>
          <tbody>{reports.data.reports.map(item => <tr key={item.id}>
            <th scope="row">{time(item.startedAt)}</th><td>{status(item.backupCompleted)}</td><td>{status(item.integrityVerified)}</td>
            <td>{status(item.bootVerified)}</td><td>{status(item.guestAgentVerified)}</td><td>{status(item.restoreTested)}</td>
            <td><span className="status" data-state={item.applicationHealthStatus === "passed" ? "available" : item.applicationHealthStatus === "failed" ? "unavailable" : "unknown"}>
              {item.applicationHealthStatus === "passed" ? t("Bestået", "Passed") : item.applicationHealthStatus === "failed" ? t("Fejlet", "Failed") : t("Udeladt", "Not run")}
            </span></td><td>{status(item.cleanupCompleted)}</td>
          </tr>)}</tbody>
        </table>
      </div>}
      {reports?.data && <Pagination offset={reportOffset} next={reports.data.nextOffset} onOffset={setReportOffset} t={t} />}
    </section>}
  </>;
}
