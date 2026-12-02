import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type BackupCheckJob, type BackupCreationJob, type BackupRestoreJob, type BackupVerificationJob } from "./api";
import { errorText, type Language, type Translate } from "./i18n";
import { stateText } from "./vms";

type BackupHost = { id: string; name: string; datacenter: string; restoreCheckAvailable: boolean };
type Repository = { id: string; name: string; available: boolean; formatVersion?: number; capacityBytes?: number; freeBytes?: number };
type Point = { id: string; vmId?: string; vmName?: string; createdAt?: string; virtualBytes?: number; manifestSha256?: string; readable: boolean };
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

export default function Backups({ t, language, csrf, canVerify, canCreate, canRestore, canCheck }: {
  t: Translate; language: Language; csrf?: string; canVerify: boolean; canCreate: boolean; canRestore: boolean; canCheck: boolean;
}) {
  const [revision, setRevision] = useState(0);
  const [hostId, setHostId] = useState("");
  const [repositoryId, setRepositoryId] = useState("");
  const [pointId, setPointId] = useState("");
  const [pointOffset, setPointOffset] = useState(0);
  const [reportOffset, setReportOffset] = useState(0);
  const [reportRevision, setReportRevision] = useState(0);
  const refreshReports = useCallback(() => setReportRevision(value => value + 1), []);
  const [pointsRevision, setPointsRevision] = useState(0);
  const hosts = useBackupRead<BackupHost[]>("/backup-hosts", revision);
  const host = hosts?.data?.find(row => row.id === hostId) ?? hosts?.data?.[0];
  const repoURL = host ? "/hosts/" + host.id + "/backup-repositories" : "";
  const repositories = useBackupRead<Catalog>(repoURL, revision);
  const repo = repositories?.data?.repositories?.find(item => item.id === repositoryId && item.available);
  const pointURL = repo ? repoURL + "/" + repo.id + "/points" : "";
  const points = useBackupRead<Catalog>(pointURL ? pointURL + "?offset=" + pointOffset : "", revision + pointsRevision);
  const point = points?.data?.points?.find(item => item.id === pointId && item.readable);
  const reportURL = point ? pointURL + "/" + point.id + "/test-results?offset=" + reportOffset : "";
  const reports = useBackupRead<Catalog>(reportURL, revision + reportRevision);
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
    {repo && host && <BackupCreation key={repoURL + "/" + repo.id} path={repoURL + "/" + repo.id + "/creations"}
      sourcePath={"/hosts/" + host.id + "/backup-source-vms"} revision={revision} canCreate={canCreate} csrf={csrf}
      onPoint={id => { setPointOffset(0); setPointId(id); setReportOffset(0); setPointsRevision(value => value + 1); }}
      date={date} size={size} t={t} />}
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
                <button className="secondary" aria-pressed={point?.id === item.id} onClick={() => { setPointId(item.id); setReportOffset(0); }}>{t("Åbn punkt", "Open recovery point")}</button> :
              <span className="status" data-state="unavailable">{t("Manifest ulæseligt", "Unreadable manifest")}</span>}</td>
          </tr>)}</tbody>
        </table>
      </div>}
      {points?.data && <Pagination offset={pointOffset} next={points.data.nextOffset}
        onOffset={value => { setPointOffset(value); setPointId(""); setReportOffset(0); }} t={t} />}
    </section>}
    {host && point?.manifestSha256 && <BackupRestore key={"restore:" + pointURL + "/" + point.id + "/" + point.manifestSha256}
      path={pointURL + "/" + point.id + "/restores"} digest={point.manifestSha256} host={host}
      originalName={point.vmName} revision={revision} date={date} csrf={csrf} canRestore={canRestore} t={t} />}
    {point?.manifestSha256 && <BackupVerification key={pointURL + "/" + point.id + "/" + point.manifestSha256}
      path={pointURL + "/" + point.id + "/verifications"} digest={point.manifestSha256} date={date} csrf={csrf} canVerify={canVerify} t={t} />}
    {point && <section className="surface" aria-label={t("Gendannelsestest", "Recovery checks")}>
      <header className="section-heading"><h2>{t("Gendannelsestest", "Recovery checks")}</h2><span>{point.vmName || point.vmId || point.id}</span></header>
      {point.manifestSha256 && host && <BackupCheck
        key={pointURL + "/" + point.id + "/" + point.manifestSha256}
        path={pointURL + "/" + point.id + "/checks"} digest={point.manifestSha256} available={host.restoreCheckAvailable}
        canCheck={canCheck} csrf={csrf} onReport={refreshReports} date={date} t={t} />}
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

function BackupVerification({ path, digest, date, csrf, canVerify, t }: {
  path: string; digest: string; date: Intl.DateTimeFormat; csrf?: string; canVerify: boolean; t: Translate;
}) {
  const { jobs, setJobs, failure } = useBackupHistory<BackupVerificationJob>(path);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const jobID = useRef<string | null>(null);

  async function submit() {
    if (busy) return;
    setBusy(true);
    setSubmitError(null);
    const id = jobID.current ?? crypto.randomUUID();
    jobID.current = id;
    try {
      const created = await api<BackupVerificationJob>(path, "POST", { id, manifestSha256: digest }, csrf);
      jobID.current = null;
      setJobs(previous => [created, ...(previous ?? []).filter(job => job.id !== created.id)].slice(0, 20));
    } catch (error) {
      if (error instanceof RequestError && error.status < 500) jobID.current = null;
      setSubmitError(error);
    } finally { setBusy(false); }
  }

  const running = jobs?.some(job => job.request.manifestSha256 === digest && ["queued", "running", "retrying"].includes(job.status));
  return <section className="surface" aria-label={t("Integritetskontrol", "Integrity verification")}>
    <header className="section-heading"><h2>{t("Integritetskontrol", "Integrity verification")}</h2>
      {canVerify && <button className="secondary" type="button" disabled={busy || running || !jobs || failure !== null} onClick={submit}>
        {t("Kontrollér backup", "Verify backup")}
      </button>}
    </header>
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {submitError !== null && <p className="error" role="alert">{errorText(submitError, t)}</p>}
    {!jobs && failure === null && <p className="empty" role="status">{t("Henter kontroller…", "Loading verifications…")}</p>}
    {jobs?.length === 0 && <p className="empty">{t("Ingen integritetskontroller registreret.", "No verifications recorded.")}</p>}
    {!!jobs?.length && <div className="table-wrap"><table className="resource-table">
      <thead><tr><th scope="col">{t("Tidspunkt", "Time")}</th><th scope="col">Status</th><th scope="col">{t("Resultat", "Result")}</th></tr></thead>
      <tbody>{jobs.map(job => <tr key={job.id}>
        <th scope="row"><time dateTime={job.createdAt}>{date.format(new Date(job.createdAt))}</time></th>
        <td><span className="status" data-state={job.status}>{stateText(job.status === "queued" && job.phase ? job.phase : job.status, t)}</span></td>
        <td>{job.request.manifestSha256 !== digest ? t("Tidligere manifest", "Previous manifest") :
          job.result ? `${job.result.files} ${t("filer verificeret", "files verified")}` :
          job.errorCode ? errorText(new RequestError(409, job.errorCode), t) : "—"}</td>
      </tr>)}</tbody>
    </table></div>}
  </section>;
}

function useBackupHistory<T>(path: string) {
  const [jobs, setJobs] = useState<T[]>();
  const [failure, setFailure] = useState<unknown>(null);
  useEffect(() => {
    let active = true;
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const result = await api<T[]>(path);
        if (active) { setJobs(result); setFailure(null); }
      } catch (error) {
        if (active) setFailure(error);
      } finally {
        if (active) next = setTimeout(read, 3000);
      }
    }
    void read();
    return () => { active = false; clearTimeout(next); };
  }, [path]);
  return { jobs, setJobs, failure };
}

type CheckSubmission = { id: string; manifestSha256: string; timeoutSeconds: number; application?: string; arguments?: string[] };

function BackupCheck({ path, digest, available, canCheck, csrf, onReport, date, t }: {
  path: string; digest: string; available: boolean; canCheck: boolean; csrf?: string;
  onReport: () => void; date: Intl.DateTimeFormat; t: Translate;
}) {
  const { jobs, setJobs, failure } = useBackupHistory<BackupCheckJob>(path);
  const [timeout, setTimeoutValue] = useState("300");
  const [application, setApplication] = useState("");
  const [argumentsText, setArgumentsText] = useState("");
  const [busy, setBusy] = useState(false);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const request = useRef<CheckSubmission | null>(null);
  const running = jobs?.some(job => ["queued", "running", "retrying"].includes(job.status));
  const newestReport = jobs?.find(job => job.result && job.request.manifestSha256 === digest)?.result?.id;
  useEffect(() => {
    if (newestReport) onReport();
  }, [newestReport, onReport]);
  useEffect(() => {
    const pendingID = request.current?.id;
    if (pendingID && jobs?.some(job => job.id === pendingID)) {
      request.current = null;
      setSubmitError(null);
    }
  }, [jobs]);

  const seconds = Number(timeout);
  const command = application.trim();
  const args = argumentsText ? argumentsText.split(/\r?\n/) : [];
  const encoder = new TextEncoder();
  const valid = Number.isInteger(seconds) && seconds >= 1 && seconds <= 1800 && encoder.encode(command).length <= 512 &&
    args.length <= 64 && args.reduce((size, arg) => size + encoder.encode(arg).length, 0) <= 4096 &&
    (command !== "" || args.length === 0);

  function change() {
    request.current = null;
    setSubmitError(null);
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy || !available || !valid || running) return;
    const input = request.current ?? {
      id: crypto.randomUUID(), manifestSha256: digest, timeoutSeconds: seconds,
      application: command || undefined, arguments: args.length ? args : undefined,
    };
    request.current = input;
    setBusy(true);
    setSubmitError(null);
    try {
      const created = await api<BackupCheckJob>(path, "POST", input, csrf);
      request.current = null;
      setJobs(previous => [created, ...(previous ?? []).filter(job => job.id !== created.id)].slice(0, 20));
    } catch (error) {
      if (error instanceof RequestError && error.status < 500) request.current = null;
      setSubmitError(error);
    } finally { setBusy(false); }
  }

  return <>
    {canCheck && available && <form className="filters" onSubmit={submit}>
      <label>{t("Tidsgrænse i sekunder", "Timeout in seconds")}
        <input type="number" min={1} max={1800} step={1} value={timeout} disabled={busy}
          onChange={event => { setTimeoutValue(event.target.value); change(); }} />
      </label>
      <label>{t("Valgfri kommando i testgæsten", "Optional command in the test guest")}
        <input value={application} maxLength={512} disabled={busy}
          onChange={event => { setApplication(event.target.value); change(); }} />
      </label>
      {command && <label>{t("Argumenter, ét pr. linje", "Arguments, one per line")}
        <textarea value={argumentsText} maxLength={4096} rows={2} disabled={busy}
          onChange={event => { setArgumentsText(event.target.value); change(); }} />
      </label>}
      <button className="primary" type="submit" disabled={!valid || busy || running || !jobs || failure !== null}>
        {t("Start gendannelsestest", "Start recovery check")}
      </button>
    </form>}
    {canCheck && !available && <p className="empty">{t("Værten er ikke klar til isolerede opstartstest.", "The host is not ready for isolated boot checks.")}</p>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {submitError !== null && <p className="error" role="alert">{errorText(submitError, t)}</p>}
    {!!jobs?.length && <div className="table-wrap"><table className="resource-table" aria-label={t("Opgaver for gendannelsestest", "Recovery check jobs")}>
      <thead><tr><th scope="col">{t("Bestilt", "Requested")}</th><th scope="col">Status</th><th scope="col">{t("Resultat", "Result")}</th></tr></thead>
      <tbody>{jobs.map(job => <tr key={job.id}>
        <th scope="row"><time dateTime={job.createdAt}>{date.format(new Date(job.createdAt))}</time></th>
        <td><span className="status" data-state={job.status}>{stateText(job.status === "queued" && job.phase ? job.phase : job.status, t)}</span></td>
        <td>{job.request.manifestSha256 !== digest ? t("Tidligere manifest", "Previous manifest") :
          job.errorCode ? errorText(new RequestError(409, job.errorCode), t) :
          job.result ? t("Opstart og gæsteagent bekræftet", "Boot and guest agent confirmed") : "—"}</td>
      </tr>)}</tbody>
    </table></div>}
  </>;
}

type RestoreTarget = { available: boolean; portGroups: { vlan: number; name: string; generation: string }[] };
type RestoreSubmission = { id: string; manifestSha256: string; name: string; networkVlan?: number; networkGeneration?: string };

function BackupRestore({ path, digest, host, originalName, revision, date, csrf, canRestore, t }: {
  path: string; digest: string; host: BackupHost; originalName?: string; revision: number;
  date: Intl.DateTimeFormat; csrf?: string; canRestore: boolean; t: Translate;
}) {
  const target = useBackupRead<RestoreTarget>(canRestore ? "/hosts/" + host.id + "/backup-restore-target" : "", revision);
  const { jobs, setJobs, failure } = useBackupHistory<BackupRestoreJob>(path);
  const [name, setName] = useState("");
  const [vlan, setVlan] = useState(0);
  const [busy, setBusy] = useState(false);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const request = useRef<RestoreSubmission | null>(null);
  const network = target?.data?.portGroups?.find(group => group.vlan === vlan);
  const valid = target?.data?.available && (vlan === 0 || network !== undefined) && new TextEncoder().encode(name.trim()).length <= 160;
  const running = jobs?.some(job => job.request.manifestSha256 === digest && ["queued", "running", "retrying"].includes(job.status));

  function change() {
    request.current = null;
    setSubmitError(null);
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy || !valid) return;
    const input = request.current ?? {id: crypto.randomUUID(), manifestSha256: digest, name: name.trim(),
      networkVlan: network?.vlan, networkGeneration: network?.generation};
    request.current = input;
    setBusy(true);
    setSubmitError(null);
    try {
      const restored = await api<BackupRestoreJob>(path, "POST", input, csrf);
      request.current = null;
      setJobs(previous => [restored, ...(previous ?? []).filter(job => job.id !== restored.id)].slice(0, 20));
    } catch (error) {
      if (error instanceof RequestError && error.status < 500) request.current = null;
      setSubmitError(error);
    } finally { setBusy(false); }
  }

  return <section className="surface" aria-label={t("Gendan som ny VM", "Restore as new VM")}>
    <header className="section-heading"><h2>{t("Gendan som ny VM", "Restore as new VM")}</h2><span>{host.name}</span></header>
    {canRestore && target?.data?.available && <form className="filters" onSubmit={submit}>
      <label>{t("VM-navn", "VM name")}
        <input aria-label={t("VM-navn", "VM name")} value={name} placeholder={originalName} maxLength={160} disabled={busy}
          onChange={event => { setName(event.target.value); change(); }} />
      </label>
      <label>{t("Destinationsnetværk", "Destination network")}
        <select aria-label={t("Destinationsnetværk", "Destination network")} value={vlan} disabled={busy}
          onChange={event => { setVlan(Number(event.target.value)); change(); }}>
          <option value={0}>{t("Frakoblet", "Disconnected")}</option>
          {target.data.portGroups?.map(group => <option key={group.vlan} value={group.vlan}>{group.name} · VLAN {group.vlan}</option>)}
        </select>
      </label>
      <button type="submit" className="primary" disabled={!valid || busy || running || !jobs || failure !== null}>{t("Gendan VM", "Restore VM")}</button>
    </form>}
    {canRestore && !target && <p className="empty" role="status">{t("Henter destinationsnetværk…", "Loading destination networks…")}</p>}
    {target?.data?.available === false && <p className="empty">{t("Værten er ikke klar til gendannelse.", "The host is not ready to restore backups.")}</p>}
    {target?.failure !== undefined && <p className="error" role="alert">{errorText(target.failure, t)}</p>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {submitError !== null && <p className="error" role="alert">{errorText(submitError, t)}</p>}
    {!jobs && failure === null && <p className="empty" role="status">{t("Henter gendannelser…", "Loading restore jobs…")}</p>}
    {jobs?.length === 0 && <p className="empty">{t("Ingen gendannelser registreret.", "No restores recorded.")}</p>}
    {!!jobs?.length && <div className="table-wrap"><table className="resource-table">
      <thead><tr><th scope="col">{t("Tidspunkt", "Time")}</th><th scope="col">Status</th><th scope="col">{t("Resultat", "Result")}</th></tr></thead>
      <tbody>{jobs.map(job => <tr key={job.id}>
        <th scope="row"><time dateTime={job.createdAt}>{date.format(new Date(job.createdAt))}</time></th>
        <td><span className="status" data-state={job.status}>{stateText(job.status === "queued" && job.phase ? job.phase : job.status, t)}</span></td>
        <td>{job.request.manifestSha256 !== digest ? t("Tidligere manifest", "Previous manifest") :
          job.result ? <>{job.result.vmName} · <code>{job.result.vmId}</code></> :
          job.errorCode ? errorText(new RequestError(409, job.errorCode), t) : "—"}</td>
      </tr>)}</tbody>
    </table></div>}
  </section>;
}

function BackupCreation({ path, sourcePath, revision, date, csrf, canCreate, onPoint, size, t }: {
  path: string; sourcePath: string; revision: number; date: Intl.DateTimeFormat; csrf?: string; canCreate: boolean;
  onPoint: (id: string) => void; size: (bytes: number | undefined) => string; t: Translate;
}) {
  type Source = { id: string; name: string; revision: string };
  const sources = useBackupRead<Source[]>(canCreate ? sourcePath : "", revision);
  const { jobs, setJobs, failure } = useBackupHistory<BackupCreationJob>(path);
  const [sourceId, setSourceId] = useState("");
  const [busy, setBusy] = useState(false);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const request = useRef<{ id: string; vmId: string; revision: string } | null>(null);
  const source = sources?.data?.find(candidate => candidate.id === sourceId);
  const running = jobs?.some(job => job.request.vmId === source?.id && ["queued", "running", "retrying"].includes(job.status));

  async function submit() {
    if (busy || !source) return;
    const input = request.current ?? { id: crypto.randomUUID(), vmId: source.id, revision: source.revision };
    request.current = input;
    setBusy(true);
    setSubmitError(null);
    try {
      const created = await api<BackupCreationJob>(path, "POST", input, csrf);
      request.current = null;
      setJobs(previous => [created, ...(previous ?? []).filter(job => job.id !== created.id)].slice(0, 20));
    } catch (error) {
      if (error instanceof RequestError && error.status < 500) request.current = null;
      setSubmitError(error);
    } finally { setBusy(false); }
  }

  return <section className="surface" aria-label={t("Backupopgaver", "Backup jobs")}>
    <header className="section-heading"><h2>{t("Backupopgaver", "Backup jobs")}</h2></header>
    {canCreate && <div className="filters">
      <label>{t("Stoppet kilde-VM", "Stopped source VM")}
        <select aria-label={t("Stoppet kilde-VM", "Stopped source VM")} value={source?.id ?? ""} disabled={busy}
          onChange={event => { request.current = null; setSubmitError(null); setSourceId(event.target.value); }}>
          <option value="">{t("Vælg en VM", "Select a VM")}</option>
          {sources?.data?.map(vm => <option key={vm.id} value={vm.id}>{vm.name}</option>)}
        </select>
      </label>
      <button type="button" className="primary" disabled={!source || busy || running || !jobs || failure !== null} onClick={submit}>
        {t("Opret backup", "Create backup")}
      </button>
    </div>}
    {sources?.failure !== undefined && <p className="error" role="alert">{errorText(sources.failure, t)}</p>}
    {canCreate && sources?.data?.length === 0 && <p className="empty">{t("Ingen stoppede VM’er er klar på værten.", "No stopped VMs are ready on this host.")}</p>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {submitError !== null && <p className="error" role="alert">{errorText(submitError, t)}</p>}
    {!jobs && failure === null && <p className="empty" role="status">{t("Henter backupopgaver…", "Loading backup jobs…")}</p>}
    {jobs?.length === 0 && <p className="empty">{t("Ingen backupopgaver registreret.", "No backup jobs recorded.")}</p>}
    {!!jobs?.length && <div className="table-wrap"><table className="resource-table">
      <thead><tr><th scope="col">VM</th><th scope="col">{t("Tidspunkt", "Time")}</th><th scope="col">Status</th><th scope="col">{t("Resultat", "Result")}</th></tr></thead>
      <tbody>{jobs.map(job => <tr key={job.id}>
        <th scope="row">{sources?.data?.find(vm => vm.id === job.request.vmId)?.name ?? job.request.vmId}</th>
        <td><time dateTime={job.createdAt}>{date.format(new Date(job.createdAt))}</time></td>
        <td><span className="status" data-state={job.status}>{stateText(job.status === "queued" && job.phase ? job.phase : job.status, t)}</span></td>
        <td>{job.result ? <><button type="button" className="secondary" onClick={() => job.result && onPoint(job.result.pointId)}>
          {t("Vis gendannelsespunkt", "View recovery point")}</button> <span>{size(job.result.storedBytes)}</span></> :
          job.errorCode ? errorText(new RequestError(409, job.errorCode), t) : "—"}</td>
      </tr>)}</tbody>
    </table></div>}
  </section>;
}
