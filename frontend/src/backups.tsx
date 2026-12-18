import { TaskProgress } from "./task-progress";
import { StudioExplorer } from "./studio-explorer";
import { PageSections, PageSummary } from "./page-summary";
import { useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { api, RequestError, type BackupCheckJob, type BackupCopyJob, type BackupCreationJob, type BackupDiskRestoreJob, type BackupFilePreparationJob, type BackupMode, type BackupRestoreJob, type BackupRetentionJob, type BackupVerificationJob, type FilesystemSnapshotJob, type FilesystemSnapshotRestoreJob, type Resource, type RetentionPoint, type RetentionPolicy, type RetentionPolicyInput, type RetentionPreviewPage, type RetentionProtection, type RetentionSubmission, type ScheduledRetentionPolicy } from "./api";
import { errorText, type Language, type Translate } from "./i18n";
import { stateText } from "./vms";
import { RepositorySetup, type RemoteBackupKind } from "./backup-repository-setup";
import { NativeBackupNode } from "./native-backup-node";
import RecoveryFileBrowser from "./recovery-file-browser";
import { BackupMountDetails, useBackupMount } from "./backup-mount";

type BackupHost = {
  id: string; name: string; datacenter: string; restoreCheckAvailable: boolean; restoreCheckScheduleAvailable: boolean;
  remoteRestoreCheckAvailable: boolean; offsiteVerificationAvailable?: boolean; copyAvailable: boolean; snapshotsAvailable: boolean;
  retentionAvailable?: boolean;
  fileRecoveryAvailable?: boolean;
  offsiteFileRecoveryAvailable?: boolean;
  mountAvailable?: boolean;
  vmRestoreAvailable?: boolean;
  diskRestoreAvailable?: boolean;
  diskRestoreStorageAvailable?: boolean;
  diskRestoreOffsiteAvailable?: boolean;
};
type OffsiteKind = RemoteBackupKind;
type Repository = { id: string; name: string; available: boolean; kind?: OffsiteKind; formatVersion?: number; capacityBytes?: number; freeBytes?: number; externalDrive?: boolean };
type PointNetworkAdapter = { slot: number; vlan: number };
type PointDataDisk = { id: string; slot: number; sizeGiB: number };
type DiskRestoreStorage = { id: string; name: string; freeBytes: number; externalDrive?: boolean };
type Point = { id: string; vmId?: string; vmName?: string; createdAt?: string; virtualBytes?: number;
  manifestSha256?: string; mode?: BackupMode; readable: boolean; additionalNetworkAdapters?: PointNetworkAdapter[];
  dataDisks?: PointDataDisk[]; dataDiskMetadataInvalid?: boolean };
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

function backupModeLabel(mode: BackupMode, t: Translate) {
  return mode === "incremental" ? t("Inkrementel", "Incremental") : t("Fuld", "Full");
}

function backupProtocolLabel(kind: OffsiteKind) {
  if (kind === "bbhyper") return "BBHyper";
  if (kind === "rsync") return "Rsync";
  return kind === "webdav" ? "WebDAV" : kind.toUpperCase();
}

function BackupProtection({ until, date, t }: { until?: string; date: Intl.DateTimeFormat; t: Translate }) {
  if (!until) return null;
  const timestamp = new Date(until);
  if (!Number.isFinite(timestamp.getTime())) return null;
  const state = timestamp.getTime() > Date.now() ? t("Tidslåst til", "Locked until") : t("Tidslås udløb", "Lock expired");
  return <div>{state} <time dateTime={until}>{date.format(timestamp)}</time></div>;
}

function useBackupRead<T>(path: string, revision: number, keepDuringRefresh = false) {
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
  return reading?.path === path && (reading.revision === revision || keepDuringRefresh && reading.data !== undefined) ? reading : undefined;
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

export default function Backups({ manageScopes, t, language, csrf, canVerify, canCreate, canRestore, canCheck, canCopy, canRetain, canManageRepositories, openJob, openDiskImport }: {
  t: Translate; language: Language; csrf?: string; canVerify: boolean; canCreate: boolean; canRestore: boolean; canCheck: boolean; canCopy: boolean;
  manageScopes: boolean; canRetain: boolean;
  canManageRepositories: boolean;
  openJob?: (id: string) => void;
  openDiskImport?: (host: string, disk: string) => void;
}) {
  const [revision, setRevision] = useState(0);
  const [hostId, setHostId] = useState("");
  const [setupHost, setSetupHost] = useState("");
  const [repositoryId, setRepositoryId] = useState("");
  const [pointId, setPointId] = useState("");
  const [pointOffset, setPointOffset] = useState(0);
  const [reportOffset, setReportOffset] = useState(0);
  const [reportRevision, setReportRevision] = useState(0);
  const refreshReports = useCallback(() => setReportRevision(value => value + 1), []);
  const [pointsRevision, setPointsRevision] = useState(0);
  const refreshPoints = useCallback(() => setPointsRevision(value => value + 1), []);
  const hosts = useBackupRead<BackupHost[]>("/backup-hosts", revision, true);
  const host = hosts?.data?.find(row => row.id === hostId) ?? hosts?.data?.[0];
  const repoURL = host ? "/hosts/" + host.id + "/backup-repositories" : "";
  const repositories = useBackupRead<Catalog>(repoURL, revision, true);
  const repo = repositories?.data?.repositories?.find(item => item.id === repositoryId && item.available);
  const pointURL = repo && !repo.kind ? repoURL + "/" + repo.id + "/points" : "";
  const points = useBackupRead<Catalog>(pointURL ? pointURL + "?offset=" + pointOffset : "", revision + pointsRevision, true);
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
    <header className="page-heading"><div><h1>{t("Backup og gendannelse", "Backup and recovery")}</h1>
      <p>{t("Backupmål, planer og gendannelsespunkter.", "Backup repositories, schedules and recovery points.")}</p></div>
      <button className="secondary" onClick={() => setRevision(value => value + 1)}>{t("Opdatér visning", "Refresh view")}</button>
    </header>
    {host && <PageSections label={t("Backupafsnit", "Backup sections")} items={[
      { id: "backup-repositories", label: t("Backupmål", "Repositories") },
      ...(repo ? [{ id: "backup-point-catalog", label: t("Gendannelse", "Recovery") }] : []),
      { id: "backup-schedules", label: t("Backupplaner", "Backup schedules") },
      { id: "backup-snapshot-plans", label: t("Snapshotplaner", "Snapshot schedules") },
    ]} />}
    {host && repositories?.data && <PageSummary label={t("Backupoverblik", "Backup overview")} items={[
      {label:t("Backupvært", "Backup host"), value:host.name, icon:"host"},
      {label:t("Backupmål", "Backup repositories"), value:repositories.data.repositories?.length ?? 0, icon:"backup-datastore"},
      {label:t("Tilgængelige mål", "Available repositories"), value:repositories.data.repositories?.filter(item => item.available).length ?? 0, icon:"pulse"},
    ]} />}
    {error(hosts?.failure)}
    {!hosts && <p className="empty" role="status">{t("Henter værter…", "Loading hosts…")}</p>}
    {hosts?.data?.length === 0 && <p className="empty">{t("Ingen registrerede værter.", "No registered hosts.")}</p>}
    {host && <>
      <div className="filters"><label>{t("Vært", "Host")}
        <select aria-label={t("Vært", "Host")} value={host.id} onChange={event => { setHostId(event.target.value); setRepositoryId(""); setSetupHost(""); resetPoint(); }}>
          {hosts?.data?.map(row => <option key={row.id} value={row.id}>{row.datacenter} / {row.name}</option>)}
        </select>
      </label></div>
      {canManageRepositories && <NativeBackupNode key={host.id} path={"/hosts/" + host.id + "/backup-node"} csrf={csrf} t={t} size={size} />}
      <section className="surface page-section-target" tabIndex={-1} id="backup-repositories" aria-label={t("Backupmål", "Backup repositories")}>
        <header className="section-heading"><h2>{t("Backupmål", "Backup repositories")}</h2>
          {canManageRepositories && setupHost !== host.id && <button type="button" className="secondary" onClick={() => setSetupHost(host.id)}>
            {t("Tilføj backupmål", "Add backup repository")}
          </button>}
        </header>
        {canManageRepositories && setupHost === host.id && <RepositorySetup key={host.id} path={repoURL} csrf={csrf} t={t}
          close={() => setSetupHost("")} onRegistered={id => {
            setSetupHost(""); setRepositoryId(id); resetPoint(); setRevision(current => current + 1);
          }} />}
        {canManageRepositories && repo?.kind && <details>
          <summary>{t("Backupmålets id", "Backup repository ID")}</summary>
          <input aria-label={t("Backupmålets id", "Backup repository ID")} value={repo.id} readOnly
            onFocus={event => event.currentTarget.select()} />
        </details>}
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
                {item.externalDrive ? (item.available ? t("USB-drev monteret", "USB drive mounted") : t("USB-drev utilgængeligt", "USB drive unavailable")) :
                  !item.available ? t("Utilgængeligt", "Unavailable") : item.kind === "nfs" || item.kind === "smb" ?
                  t(`Monteret ${backupProtocolLabel(item.kind)}`, `Mounted ${backupProtocolLabel(item.kind)}`) :
                  item.kind ? t(`Registreret ${backupProtocolLabel(item.kind)}`, `Registered ${backupProtocolLabel(item.kind)}`) :
                    t("Tilgængeligt", "Available")}</span></td>
              <td>{size(!item.kind && item.capacityBytes !== undefined ? item.freeBytes ?? 0 : undefined)}</td>
              <td>{size(item.kind ? undefined : item.capacityBytes)}</td>
            </tr>)}</tbody>
          </table>
        </div>}
      </section>
    </>}
    {repo && host && !repo.kind && manageScopes && csrf && <NamespaceEditor key={host.id + repo.id} host={host.id} repo={repo.id} csrf={csrf} t={t} />}
    {repo && host && !repo.kind && <BackupCreation key={repoURL + "/" + repo.id} path={repoURL + "/" + repo.id + "/creations"}
      sourcePath={"/hosts/" + host.id + "/backup-source-vms"} revision={revision} canCreate={canCreate} csrf={csrf}
      onPoint={id => { setPointOffset(0); setPointId(id); setReportOffset(0); setPointsRevision(value => value + 1); }}
      date={date} size={size} t={t} />}
    {repo && host && !repo.kind && canRetain && <BackupRetention key={"retention:" + host.id + "/" + repo.id}
      path={repoURL + "/" + repo.id + "/retention"} available={!!host.retentionAvailable} vm={point?.vmId ? { id: point.vmId, name: point.vmName } : undefined}
      csrf={csrf} date={date} size={size} openJob={openJob} onCatalogChanged={refreshPoints} t={t} />}
    {host && <div className="page-section-target" tabIndex={-1} id="backup-schedules">
      <BackupPlans key={"plans:" + host.id} host={host} repositories={repositories?.data?.repositories ?? []}
        repository={repo?.kind ? undefined : repo} canManage={canCreate && canVerify} canCheck={canCheck} canCopy={canCopy}
        csrf={csrf} revision={revision} date={date} openJob={openJob} t={t} />
    </div>}
    {host && <div className="page-section-target" tabIndex={-1} id="backup-snapshot-plans">
      <SnapshotPlans key={"snapshots:" + host.id} host={host} canManage={canCreate} canRestore={canRestore}
        csrf={csrf} revision={revision} date={date} openJob={openJob} t={t} />
    </div>}
    {host && repo?.kind && <div className="page-section-target" tabIndex={-1} id="backup-point-catalog">
      <OffsiteRecoveryPoint key={repoURL + "/" + repo.id} path={repoURL + "/" + repo.id}
        kind={repo.kind} available={repo.available} canVerify={canVerify} canCopy={canCopy} canCheck={canCheck} canRestore={canRestore} host={host}
        sourceRepository={repo} hosts={hosts?.data ?? []} revision={revision} canManageRepositories={canManageRepositories}
        repositories={(repositories?.data?.repositories ?? []).filter(item => !item.kind)}
        csrf={csrf} date={date} size={size} t={t} openJob={openJob} openDiskImport={openDiskImport} />
    </div>}
    {repo && !repo.kind && <section className="surface page-section-target" tabIndex={-1} id="backup-point-catalog" aria-label={t("Gendannelsespunkter", "Recovery points")}>
      <header className="section-heading"><h2>{t("Gendannelsespunkter", "Recovery points")}</h2><span>{repo.name}</span></header>
      {error(points?.failure)}
      {!points && <p className="empty" role="status">{t("Henter gendannelsespunkter…", "Loading recovery points…")}</p>}
      {points?.data?.points?.length === 0 && <p className="empty">{t("Ingen gendannelsespunkter på denne side.", "No recovery points on this page.")}</p>}
      {!!points?.data?.points?.length&&<StudioExplorer t={t} timeline label={t("Tidslinje for gendannelsespunkter","Recovery point timeline")}
        entries={[...points.data.points].sort((a,b)=>(a.createdAt??"").localeCompare(b.createdAt??"")).map(p=>({
          id:p.id,title:p.vmName||p.vmId||p.id,icon:"storage",note:p.createdAt?new Date(p.createdAt).toLocaleString(t("da-DK","en-GB")):"—",
          path:[{label:t("Oprettet","Created"),value:p.createdAt?time(p.createdAt):"—"},{label:t("Disk","Disk"),value:size(p.virtualBytes)},
            {label:t("Backuptype","Backup type"),value:p.mode?backupModeLabel(p.mode,t):"—"}],
          action:t("Vælg punkt","Select point"),open:p.readable?()=>{setPointId(p.id);setReportOffset(0)}:undefined
        }))}/>}
      {!!points?.data?.points?.length && <div className="table-wrap">
        <table className="resource-table">
          <thead><tr><th scope="col">VM</th><th scope="col">{t("Oprettet", "Created")}</th><th scope="col">{t("Disk", "Disk")}</th>
            <th scope="col">{t("Backuptype", "Backup type")}</th><th scope="col">{t("Testresultater", "Test results")}</th></tr></thead>
          <tbody>{points.data.points.map(item => <tr key={item.id}>
            <th scope="row">{item.vmName || item.vmId || item.id}</th>
            <td>{item.createdAt ? time(item.createdAt) : "—"}</td><td>{size(item.virtualBytes)}</td>
            <td>{item.mode ? backupModeLabel(item.mode, t) : "—"}</td>
            <td>{item.readable ?
                <button className="secondary" aria-pressed={point?.id === item.id} onClick={() => { setPointId(item.id); setReportOffset(0); }}>{t("Åbn punkt", "Open recovery point")}</button> :
              <span className="status" data-state="unavailable">{t("Manifest ulæseligt", "Unreadable manifest")}</span>}</td>
          </tr>)}</tbody>
        </table>
      </div>}
      {points?.data && <Pagination offset={pointOffset} next={points.data.nextOffset}
        onOffset={value => { setPointOffset(value); setPointId(""); setReportOffset(0); }} t={t} />}
      {canRestore && csrf && point?.manifestSha256 && host && <BackupPointFiles
        key={pointURL + "/" + point.id + "/" + point.manifestSha256}
        pointPath={pointURL + "/" + point.id} name={point.vmName || point.vmId || point.id} manifestSha256={point.manifestSha256}
        systemBytes={point.virtualBytes} dataDisks={point.dataDisks} dataDiskMetadataInvalid={point.dataDiskMetadataInvalid} size={size}
        available={!!host.fileRecoveryAvailable} mountAvailable={!!host.mountAvailable} csrf={csrf} t={t} />}
      {canRestore && csrf && point?.manifestSha256 && host && <BackupDiskRestore
        key={"disk:" + pointURL + "/" + point.id + "/" + point.manifestSha256}
        path={pointURL + "/" + point.id + "/disk-restores"} point={point} digest={point.manifestSha256}
        host={host} size={size} csrf={csrf} t={t} openJob={openJob} openDiskImport={openDiskImport} />}
    </section>}
    {host && <BackupCheckSchedules key={host.id} host={host} repositories={repositories?.data?.repositories ?? []}
      points={points?.data?.points ?? []} selectedPoint={point} repositoryId={repo?.id}
      canCheck={canCheck} csrf={csrf} date={date} t={t} />}
    {host && repo && point?.manifestSha256 && <BackupRestore key={"restore:" + pointURL + "/" + point.id + "/" + point.manifestSha256}
      pointId={point.id} repository={repo} digest={point.manifestSha256} host={host} hosts={hosts?.data ?? []}
      originalName={point.vmName} sourceAdapters={point.additionalNetworkAdapters}
      hasDataDisks={!point.dataDiskMetadataInvalid && !!point.dataDisks?.length}
      revision={revision} date={date} size={size} csrf={csrf} canRestore={canRestore} t={t} />}
    {point?.manifestSha256 && <BackupVerification key={pointURL + "/" + point.id + "/" + point.manifestSha256}
      path={pointURL + "/" + point.id + "/verifications"} digest={point.manifestSha256} date={date} csrf={csrf} canVerify={canVerify} t={t} />}
    {host && repo && point?.manifestSha256 && <BackupCopy key={"copy:" + pointURL + "/" + point.id + "/" + point.manifestSha256}
      path={pointURL + "/" + point.id + "/copies"} digest={point.manifestSha256} csrf={csrf}
      available={host.copyAvailable && canCopy} repositories={(repositories?.data?.repositories ?? []).filter(item => item.id !== repo.id)}
      date={date} size={size} t={t} />}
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

type BackupPointFileSelectionProps = {
  pointPath: string; name: string; manifestSha256: string; csrf: string; t: Translate; offsiteStageId?: string;
  systemBytes?: number; dataDisks?: PointDataDisk[]; dataDiskMetadataInvalid?: boolean; size: (bytes?: number) => string;
};

function BackupPointFiles({ available, mountAvailable, ...selection }: BackupPointFileSelectionProps & { available: boolean; mountAvailable: boolean }) {
  const { t } = selection;
  const [open, setOpen] = useState(false);
  const [diskId, setDiskId] = useState("");
  const action = useRef<HTMLButtonElement>(null);
  const mount = useBackupMount(selection.pointPath, selection.csrf, open && available && mountAvailable);
  if (!available) {
    return <p className="field-note">
      {t("Filgendannelse er ikke tilgængelig på værten. Kontrollér at den er online og opdateret.",
        "File recovery is unavailable on the host. Check that it is online and up to date.")}
    </p>;
  }
  return <>
    <button ref={action} type="button" className="secondary" aria-expanded={open} onClick={() => setOpen(value => !value)}>
      {t("Gennemse filer", "Browse files")}
    </button>
    {open && <>
      {mountAvailable && <BackupMountDetails control={mount} dataDisks={selection.dataDisks} t={t} />}
      <BackupPointFileSelection {...selection} diskId={diskId} onDiskChange={setDiskId} mount={mountAvailable ? mount : undefined}
        onClose={() => {
          setOpen(false);
          action.current?.focus();
        }} />
    </>}
  </>;
}

function BackupPointFileSelection({ pointPath, name, manifestSha256, systemBytes, dataDisks, dataDiskMetadataInvalid, size,
  offsiteStageId, csrf, t, diskId, onDiskChange, onClose, onStageExpired, mount }: BackupPointFileSelectionProps & {
  diskId: string; onDiskChange: (id: string) => void; onClose: () => void; onStageExpired?: () => void;
  mount?: ReturnType<typeof useBackupMount>;
}) {
  return <>
    {!!dataDisks?.length && <div className="filters">
      <label>{t("Disk i backup", "Disk in backup")}
        <select value={diskId} onChange={event => onDiskChange(event.target.value)}>
          <BackupDiskOptions systemBytes={systemBytes} dataDisks={dataDisks} size={size} t={t} />
        </select>
      </label>
    </div>}
    {dataDiskMetadataInvalid && <p className="field-note">
      {t("Datadiskene kunne ikke bekræftes i backuppunktet.", "The data disks could not be verified in this recovery point.")}
    </p>}
    <RecoveryFileBrowser key={diskId} source={{pointPath, name, manifestSha256, diskId: diskId || undefined, offsiteStageId}}
      csrf={csrf} canDownload t={t} onClose={onClose} onStageExpired={onStageExpired} mountAction={mount && {
        disabled: !mount.canStart,
        start: device => void mount.start({ device, manifestSha256, diskId: diskId || undefined, offsiteStageId }),
      }} />
  </>;
}

function BackupDiskOptions({ systemBytes, dataDisks, size, t }: {
  systemBytes?: number; dataDisks?: PointDataDisk[]; size: (bytes?: number) => string; t: Translate;
}) {
  return <>
    <option value="">{t("Systemdisk", "System disk")}{systemBytes ? " · " + size(systemBytes) : ""}</option>
    {dataDisks?.map(disk => <option key={disk.id} value={disk.id}>
      {t("Datadisk", "Data disk")} {disk.slot} · {size(disk.sizeGiB * 2 ** 30)}
    </option>)}
  </>;
}

function BackupDiskRestore({ path, point, digest, host, size, csrf, t, openJob, openDiskImport, verificationPath }: {
  path: string; point: Point; digest: string; host: BackupHost; size: (bytes?: number) => string;
  csrf: string; t: Translate; openJob?: (id: string) => void; openDiskImport?: (host: string, disk: string) => void;
  verificationPath?: string;
}) {
  const [open, setOpen] = useState(false);
  return <>
    <button type="button" className="secondary" aria-expanded={open} onClick={() => setOpen(value => !value)}>
      {t("Gendan disk", "Restore disk")}
    </button>
    {open && <BackupDiskRestoreForm path={path} point={point} digest={digest} host={host} size={size}
      csrf={csrf} t={t} openJob={openJob} openDiskImport={openDiskImport} verificationPath={verificationPath} />}
  </>;
}

function BackupDiskRestoreForm({ path, point, digest, host, size, csrf, t, openJob, openDiskImport, verificationPath }: {
  path: string; point: Point; digest: string; host: BackupHost; size: (bytes?: number) => string;
  csrf: string; t: Translate; openJob?: (id: string) => void; openDiskImport?: (host: string, disk: string) => void;
  verificationPath?: string;
}) {
  const offsite = verificationPath !== undefined;
  const { jobs, setJobs, failure } = useBackupHistory<BackupDiskRestoreJob>(offsite ? path + "?offsite=true" : path);
  const verification = useBackupHistory<BackupVerificationJob>(verificationPath ? verificationPath + "?offsite=true" : "");
  const verifiedDisks = verification.jobs?.find(job => job.request.manifestSha256 === digest &&
    job.status === "completed" && job.result?.disks)?.result?.disks;
  const dataDisks = offsite ? verifiedDisks?.dataDisks : point.dataDisks;
  const diskBytes = offsite ? verifiedDisks?.systemBytes : point.virtualBytes;
  const [diskId, setDiskId] = useState("");
  const [storageId, setStorageId] = useState("");
  const [storageRefresh, setStorageRefresh] = useState(0);
  const storage = useBackupRead<DiskRestoreStorage[]>(host.diskRestoreStorageAvailable ? "/hosts/" + host.id + "/backup-disk-restore-targets" : "", storageRefresh);
  const destinations = storage?.data ?? [];
  const missingStorage = !!storageId && !destinations.some(item => item.id === storageId);
  const [busy, setBusy] = useState(false);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const pending = useRef<{ id: string; manifestSha256: string; diskId?: string; storageId?: string; offsite?: boolean } | null>(null);
  const currentJobs = jobs?.filter(job => job.request.manifestSha256 === digest);
  const running = currentJobs?.some(job => (job.request.diskId ?? "") === diskId && (job.request.storageId ?? "") === storageId &&
    ["queued", "running", "retrying"].includes(job.status));
  const canSubmit = host.diskRestoreAvailable && jobs !== undefined && failure === null && !running && !busy && !missingStorage;

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!canSubmit || busy) return;
    const input = pending.current ?? {id: crypto.randomUUID(), manifestSha256: digest, diskId: diskId || undefined,
      storageId: storageId || undefined, offsite: offsite || undefined};
    pending.current = input;
    setBusy(true);
    setSubmitError(null);
    try {
      const job = await api<BackupDiskRestoreJob>(path, "POST", input, csrf);
      setJobs(previous => [job, ...(previous ?? []).filter(item => item.id !== job.id)].slice(0, 20));
      pending.current = null;
    } catch (error) {
      if (error instanceof RequestError && error.status < 500) pending.current = null;
      setSubmitError(error);
    } finally { setBusy(false); }
  }

  return <section aria-label={t("Diskgendannelse", "Disk recovery")}>
    {host.diskRestoreAvailable ? <form className="filters" onSubmit={submit}>
      <label>{t("Disk, der skal gendannes", "Disk to restore")}
        <select value={diskId} disabled={busy} onChange={event => {
          setDiskId(event.target.value); setSubmitError(null); pending.current = null;
        }}>
          <BackupDiskOptions systemBytes={diskBytes} dataDisks={dataDisks} size={size} t={t} />
        </select>
      </label>
      {(host.diskRestoreStorageAvailable || storageId) ? <label>{t("Destination", "Destination")}
        <select value={storageId} disabled={busy} onChange={event => {
          setStorageId(event.target.value); setSubmitError(null); pending.current = null;
        }}>
          <option value="">{t("Diskimport på", "Disk import on")} {host.name}</option>
          {destinations.map(item => <option key={item.id} value={item.id}>
            {item.name} · {item.externalDrive ? "USB · " : ""}{size(item.freeBytes)} {t("ledig", "free")}
          </option>)}
          {missingStorage && <option value={storageId} disabled>{t("Valgt lager utilgængeligt", "Selected storage unavailable")}</option>}
        </select>
      </label> : <p className="field-note">{t("Destination", "Destination")} · {host.name} · {t("Diskimport", "Disk import")}</p>}
      <button type="submit" className="primary" disabled={!canSubmit}>{t("Klargør QCOW2", "Prepare QCOW2")}</button>
      {host.diskRestoreStorageAvailable && (!storage || storage.failure !== undefined || missingStorage) && <>
        <p className="field-note" role="status">{!storage ? t("Henter lagre…", "Loading storage…") :
          missingStorage ? t("Vælg en tilgængelig destination eller hent lagerlisten igen.", "Choose an available destination or refresh storage.") :
            errorText(storage.failure, t)}</p>
        {storage && <button className="secondary" type="button" onClick={() => setStorageRefresh(value => value + 1)}>
          {t("Hent lagerliste igen", "Refresh storage list")}
        </button>}
      </>}
    </form> : <p className="field-note">{errorText(new RequestError(409, "backup_disk_restore_unavailable"), t)}</p>}
    {offsite && !verifiedDisks && <p className="field-note">
      {t("Brug Kontrollér backup for at se gendannelsespunktets datadiske.", "Use Verify backup to see the recovery point’s data disks.")}
    </p>}
    {(offsite ? verifiedDisks?.dataDiskMetadataInvalid : point.dataDiskMetadataInvalid) && <p className="field-note">
      {t("Datadiskene kunne ikke bekræftes i backuppunktet.", "The data disks could not be verified in this recovery point.")}
    </p>}
    {failure !== null && <p role="alert" className="error">{errorText(failure, t)}</p>}
    {submitError !== null && <p role="alert" className="error">{errorText(submitError, t)}</p>}
    {!jobs && failure === null && <p className="empty" role="status">{t("Henter diskopgaver…", "Loading disk jobs…")}</p>}
    {!!currentJobs?.length && <ul className="backup-disk-results" aria-live="polite">
      {currentJobs.map(job => {
        const disk = dataDisks?.find(item => item.id === job.request.diskId);
        const name = disk ? t("Datadisk", "Data disk") + " " + disk.slot : job.request.diskId || t("Systemdisk", "System disk");
        const restored = job.result;
        return <li key={job.id} className="filters">
          <strong>{name}</strong>
          <span className="status" data-state={job.status}>{stateText(job.status === "queued" && job.phase ? job.phase : job.status, t)}</span>
          {restored?.storageName && <span>{restored.storageName}</span>}
          {restored && <><code>{restored.directory ? restored.directory + "/" + restored.diskName : restored.diskName}</code><span>{size(restored.virtualBytes)}</span></>}
          {job.errorCode && <span>{errorText(new RequestError(409, job.errorCode), t)}</span>}
          {restored && !job.request.storageId && openDiskImport && host.diskRestoreAvailable && <button type="button" className="secondary"
            onClick={() => openDiskImport(host.id, restored.diskName)}>{t("Åbn diskimport", "Open disk import")}</button>}
          {openJob && <button type="button" className="secondary" onClick={() => openJob(job.id)}>{t("Se opgave", "View job")}</button>}
        </li>;
      })}
    </ul>}
  </section>;
}

function BackupVerification({ path, digest, date, csrf, canVerify, available = true, offsite = false, t }: {
  path: string; digest: string; date: Intl.DateTimeFormat; csrf?: string; canVerify: boolean;
  available?: boolean; offsite?: boolean; t: Translate;
}) {
  const { jobs, setJobs, failure } = useBackupHistory<BackupVerificationJob>(offsite ? path + "?offsite=true" : path);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const jobID = useRef<string | null>(null);
  useEffect(() => {
    if (jobID.current && jobs?.some(job => job.id === jobID.current)) {
      jobID.current = null;
      setSubmitError(null);
    }
  }, [jobs]);

  async function submit() {
    if (busy || !available) return;
    setBusy(true);
    setSubmitError(null);
    const id = jobID.current ?? crypto.randomUUID();
    jobID.current = id;
    try {
      const created = await api<BackupVerificationJob>(path, "POST", { id, manifestSha256: digest, offsite: offsite || undefined }, csrf);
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
      {canVerify && <button className="secondary" type="button" disabled={!available || busy || running || !jobs || failure !== null} onClick={submit}>
        {t("Kontrollér backup", "Verify backup")}
      </button>}
    </header>
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {submitError !== null && <p className="error" role="alert">{errorText(submitError, t)}</p>}
    {canVerify && !available && <p className="empty">{t("Værten kan ikke kontrollere eksterne backupmål.", "The host cannot verify off-site backups.")}</p>}
    {!jobs && failure === null && <p className="empty" role="status">{t("Henter kontroller…", "Loading verifications…")}</p>}
    {jobs?.length === 0 && <p className="empty">{t("Ingen integritetskontroller registreret.", "No verifications recorded.")}</p>}
    {!!jobs?.length && <div className="table-wrap"><table className="resource-table">
      <thead><tr><th scope="col">{t("Tidspunkt", "Time")}</th><th scope="col">Status</th><th scope="col">{t("Resultat", "Result")}</th></tr></thead>
      <tbody>{jobs.map(job => <tr key={job.id}>
        <th scope="row"><time dateTime={job.createdAt}>{date.format(new Date(job.createdAt))}</time></th>
        <td><span className="status" data-state={job.status}>{stateText(job.status === "queued" && job.phase ? job.phase : job.status, t)}</span></td>
        <td>{job.request.manifestSha256 !== digest ? t("Tidligere manifest", "Previous manifest") :
          job.result ? <>{job.result.files} {t("filer verificeret", "files verified")}
            <BackupProtection until={job.result.protectedUntil} date={date} t={t} /></> :
          job.errorCode ? errorText(new RequestError(409, job.errorCode), t) : "—"}</td>
      </tr>)}</tbody>
    </table></div>}
  </section>;
}

function useBackupHistory<T>(path: string, revision = 0) {
  const [jobs, setJobs] = useState<T[]>();
  const [failure, setFailure] = useState<unknown>(null);
  const [loadedPath,setLoadedPath]=useState("");
  useEffect(() => {
    setJobs(undefined);
    setFailure(null);
    setLoadedPath(path);
  },[path]);
  useEffect(() => {
    if (!path) return;
    let active = true;
    const controller=new AbortController();
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const result = await api<T[]>(path,"GET",undefined,undefined,{signal:controller.signal});
        if (active) { setJobs(result); setFailure(null); }
      } catch (error) {
        if (active) setFailure(error);
      } finally {
        if (active) next = setTimeout(read, 3000);
      }
    }
    void read();
    return () => { active = false; controller.abort(); clearTimeout(next); };
  }, [path, revision]);
  return { jobs:loadedPath===path?jobs:undefined, setJobs, failure:loadedPath===path?failure:null };
}

const retentionLimits = [
  ["keepLast", "Seneste", "Latest"], ["keepHourly", "Timer", "Hours"], ["keepDaily", "Dage", "Days"],
  ["keepWeekly", "Uger", "Weeks"], ["keepMonthly", "Måneder", "Months"], ["keepYearly", "År", "Years"],
] as const;

function RetentionLimits({ policy, disabled, onChange, t }: {
  policy: RetentionPolicy; disabled: boolean; onChange: (policy: RetentionPolicy) => void; t: Translate;
}) {
  return <div className="retention-limits">
    {retentionLimits.map(([limit, da, en]) => <label key={limit}>{t(da, en)}
      <input type="number" min="0" max="65535" step="1" value={policy[limit] ?? 0} disabled={disabled}
        onChange={event => onChange({ ...policy, [limit]: Number(event.target.value) || 0 })} />
    </label>)}
  </div>;
}

function RetentionScope({ selection, currentVM, disabled, onChange, t }: {
  selection?: string; currentVM?: { id: string; name?: string }; disabled: boolean;
  onChange: (scope?: string) => void; t: Translate;
}) {
  return <label>{t("Omfang", "Scope")}
    <select value={selection ?? ""} disabled={disabled} onChange={event => onChange(event.target.value || undefined)}>
      <option value="">{t("Alle VM’er på backupmålet", "All VMs in the repository")}</option>
      {currentVM && <option value={currentVM.id}>{currentVM.name || currentVM.id}</option>}
      {selection && selection !== currentVM?.id && <option value={selection}>{selection}</option>}
    </select>
  </label>;
}

function hasRetentionLimits(policy: RetentionPolicy) {
  return retentionLimits.some(([key]) => (policy[key] ?? 0) > 0);
}

function BackupRetention({ path, available, vm, csrf, date, size, openJob, onCatalogChanged, t }: {
  path: string; available: boolean; vm?: { id: string; name?: string }; csrf?: string; date: Intl.DateTimeFormat;
  size: (bytes: number | undefined) => string; openJob?: (id: string) => void; onCatalogChanged: () => void; t: Translate;
}) {
  const { jobs, setJobs, failure } = useBackupHistory<BackupRetentionJob>(path + "/jobs");
  const [policy, setPolicy] = useState<RetentionPolicy>({ keepLast: 3 });
  const [preview, setPreview] = useState<{ page: RetentionPreviewPage; offset: number; revision?: string }>();
  const [approved, setApproved] = useState(false);
  const [working, setWorking] = useState(false);
  const [error, setError] = useState<unknown>();
  const submissions = useRef(new Map<string, string>());
  const completed = jobs?.find(job => job.status === "completed" && job.request.operation !== "collect")?.id;
  const priorCompletion = useRef<string | null>(null);
  const review = preview?.revision === completed ? preview : undefined;
  const active = jobs?.some(job => job.status === "queued" || job.status === "running" || job.status === "retrying");
  const blocked = working || active || !available;

  useEffect(() => {
    if (!jobs) return;
    if (priorCompletion.current !== null && completed && completed !== priorCompletion.current) onCatalogChanged();
    priorCompletion.current = completed ?? "";
  }, [jobs, completed, onCatalogChanged]);

  function changePolicy(next: RetentionPolicy) {
    setPolicy(next);
    setApproved(false);
    setPreview(undefined);
    setError(undefined);
  }

  async function loadPreview(offset: number, anchor?: RetentionPreviewPage) {
    setWorking(true);
    setError(undefined);
    setApproved(false);
    if (!anchor) setPreview(undefined);
    try {
      const page = await api<RetentionPreviewPage>(path + "/preview", "POST", {
        policy, offset, asOf: anchor?.asOf, expectedPlanId: anchor?.planId,
      }, csrf);
      setPreview({ page, offset, revision: completed });
    } catch (issue) {
      if (issue instanceof RequestError && issue.code === "backup_retention_changed") setPreview(undefined);
      setError(issue);
    } finally { setWorking(false); }
  }

  async function submit(request: RetentionSubmission) {
    const key = JSON.stringify(request);
    const id = submissions.current.get(key) ?? crypto.randomUUID();
    submissions.current.set(key, id);
    setWorking(true);
    setError(undefined);
    try {
      const job = await api<BackupRetentionJob>(path + "/jobs", "POST", { id, ...request }, csrf);
      submissions.current.delete(key);
      setJobs(previous => [job, ...(previous ?? []).filter(saved => saved.id !== job.id)]);
      if (request.operation !== "collect") {
        setApproved(false);
        setPreview(undefined);
      }
    } catch (issue) { setError(issue); }
    finally { setWorking(false); }
  }

  function protect(point: RetentionPoint, flag: keyof RetentionProtection) {
    const previous = { manualHold: point.manualHold, protected: point.protected };
    void submit({ operation: "protect", change: { pointId: point.id, manifestSha256: point.manifestSha256,
      previous, protection: { ...previous, [flag]: !previous[flag] } } });
  }

  async function resume(job: BackupRetentionJob) {
    setWorking(true);
    setError(undefined);
    try {
      await api<void>("/jobs/" + job.id + "/resume-backup-retention", "POST", {}, csrf);
      setJobs(previous => previous?.map(item => item.id === job.id ? { ...item, status: "queued", errorCode: undefined } : item));
    } catch (issue) { setError(issue); }
    finally { setWorking(false); }
  }

  const actions = {
    apply: t("Udløb af gendannelsespunkter", "Expire recovery points"),
    protect: t("Ændring af beskyttelse", "Change protection"),
    collect: t("Frigivelse af ubrugte blokke", "Reclaim unused blocks"),
  };

  return <section className="surface" aria-label={t("Backupbevaring", "Backup retention")}>
    <header className="section-heading"><h2>{t("Backupbevaring", "Backup retention")}</h2></header>
    {!available ? <p className="empty">{t("Værten understøtter endnu ikke backupbevaring fra panelet.", "The host does not currently support retention from the panel.")}</p> : <>
      <form className="retention-form" onSubmit={event => { event.preventDefault(); void loadPreview(0); }}>
        <RetentionScope selection={policy.vmId} currentVM={vm} disabled={blocked}
          onChange={vmId => changePolicy({ ...policy, vmId })} t={t} />
        <RetentionLimits policy={policy} disabled={blocked} onChange={changePolicy} t={t} />
        <div className="filters">
          <button type="submit" disabled={blocked || !hasRetentionLimits(policy)}>{t("Forhåndsvis", "Preview")}</button>
          <button className="secondary" type="button" disabled={blocked} onClick={() => void submit({ operation: "collect" })}>
            {t("Frigiv ubrugte blokke", "Reclaim unused blocks")}
          </button>
        </div>
      </form>
      {review && <>
        <p className="retention-summary" role="status">{t(`${review.page.expireCount} af ${review.page.pointCount} punkter kan udløbe.`, `${review.page.expireCount} of ${review.page.pointCount} points can expire.`)}</p>
        {review.page.points.length > 0 && <div className="table-wrap"><table className="resource-table">
          <thead><tr><th scope="col">VM</th><th scope="col">{t("Gendannelsespunkt", "Recovery point")}</th><th scope="col">{t("Beslutning", "Decision")}</th><th scope="col">{t("Beskyttelse", "Protection")}</th></tr></thead>
          <tbody>{review.page.points.map(item => <tr key={item.id}>
            <th scope="row">{vm?.id === item.vmId ? vm.name || item.vmId : item.vmId}</th>
            <td><time dateTime={item.createdAt}>{date.format(new Date(item.createdAt))}</time></td>
            <td>{item.keep ? t("Bevar", "Keep") : t("Udløb", "Expire")}</td>
            <td><div className="retention-point-actions">
              <button type="button" className="secondary" aria-pressed={item.manualHold} disabled={blocked} onClick={() => protect(item, "manualHold")}>
                {item.manualHold ? t("Fjern tilbageholdelse", "Remove manual hold") : t("Tilbagehold", "Set manual hold")}
              </button>
              <button type="button" className="secondary" aria-pressed={item.protected} disabled={blocked} onClick={() => protect(item, "protected")}>
                {item.protected ? t("Fjern beskyttelse", "Remove protection") : t("Beskyt", "Protect")}
              </button>
            </div></td>
          </tr>)}</tbody>
        </table></div>}
        {!working && <Pagination offset={review.offset} next={review.page.nextOffset}
          onOffset={value => void loadPreview(value, review.page)} t={t} />}
        {review.page.expireCount > 0 && <div className="filters retention-approval">
          <label><input type="checkbox" checked={approved} disabled={blocked} onChange={event => setApproved(event.target.checked)} />
            {t("Godkend udløb af de viste kandidater", "Approve expiration of the previewed candidates")}</label>
          <button type="button" disabled={blocked || !approved} onClick={() => void submit({ operation: "apply",
            run: { planId: review.page.planId, asOf: review.page.asOf, policy } })}>
            {review.page.expireCount === 1 ? t("Udløb 1 punkt", "Expire 1 point") :
              t(`Udløb ${review.page.expireCount} punkter`, `Expire ${review.page.expireCount} points`)}
          </button>
        </div>}
      </>}
    </>}
    {!!error && <p className="error" role="alert">{errorText(error, t)}</p>}
    {!!failure && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!!jobs?.length && <div className="table-wrap"><table className="resource-table">
      <thead><tr><th scope="col">{t("Oprettet", "Created")}</th><th scope="col">{t("Opgave", "Job")}</th><th scope="col">Status</th><th scope="col">{t("Resultat", "Result")}</th></tr></thead>
      <tbody>{jobs.map(job => <tr key={job.id}>
        <td><time dateTime={job.createdAt}>{date.format(new Date(job.createdAt))}</time></td>
        <th scope="row"><div className="retention-point-actions">
          {openJob ? <button className="secondary" onClick={() => openJob(job.id)}>{actions[job.request.operation]}</button> : actions[job.request.operation]}
          {job.status === "recovery_required" && <button className="secondary" disabled={blocked} onClick={() => void resume(job)}>
            {t("Genoptag", "Resume")}
          </button>}
        </div></th>
        <td><span className="status" data-state={job.status}>{stateText(job.status, t)}</span></td>
        <td>{job.errorCode ? errorText(new RequestError(409, job.errorCode), t) : job.result?.collection ?
          <>{job.result.collection.removedChunks === 1 ? t("1 blok", "1 block") : t(`${job.result.collection.removedChunks} blokke`, `${job.result.collection.removedChunks} blocks`)}
            {" · "}{size(job.result.collection.removedStoredBytes)}</> :
          job.result?.operation === "apply" ? t(`${job.result.expiredCount} udløbet · ${job.result.keptCount} bevaret efter ændringer`, `${job.result.expiredCount} expired · ${job.result.keptCount} kept after changes`) : "—"}</td>
      </tr>)}</tbody>
    </table></div>}
    <BackupRetentionSchedules path={path + "/policies"} currentVM={vm} defaultPolicy={policy} csrf={csrf} date={date} openJob={openJob} t={t} />
  </section>;
}

function BackupRetentionSchedules({ path, currentVM, defaultPolicy, csrf, date, openJob, t }: {
  path: string; currentVM?: { id: string; name?: string }; defaultPolicy: RetentionPolicy; csrf?: string;
  date: Intl.DateTimeFormat; openJob?: (id: string) => void; t: Translate;
}) {
  const { jobs: policies, setJobs: setPolicies, failure } = useBackupHistory<ScheduledRetentionPolicy>(path);
  const [editor, setEditor] = useState<RetentionPolicyInput>();
  const [working, setWorking] = useState(false);
  const [error, setError] = useState<unknown>();

  function edit(input: RetentionPolicyInput) {
    setEditor(input);
    setError(undefined);
  }

  async function save(event: FormEvent) {
    event.preventDefault();
    if (!editor) return;
    setWorking(true);
    setError(undefined);
    try {
      const { revision, enabled, cron, policy, reclaimBlocks } = editor;
      const saved = await api<ScheduledRetentionPolicy>(path, "PUT", { revision, enabled, cron, policy, reclaimBlocks }, csrf);
      setPolicies(previous => [...(previous ?? []).filter(item => item.id !== saved.id), saved]);
      setEditor(undefined);
    } catch (issue) { setError(issue); }
    finally { setWorking(false); }
  }

  function outcome(item: ScheduledRetentionPolicy) {
    if (item.lastOutcome === "nothing_to_expire") return t("Ingen punkter til udløb", "No points to expire");
    if (item.lastOutcome === "already_run") return t("Tidspunkt allerede kørt", "Time slot already processed");
    if (item.lastRunStatus === "running" || item.lastRunStatus === "recovery_required") return stateText(item.lastRunStatus, t);
    if (item.lastOutcome && item.lastOutcome !== "queued") return errorText(new RequestError(409, item.lastOutcome), t);
    if (item.lastError) return errorText(new RequestError(409, item.lastError), t);
    return item.lastRunStatus ? stateText(item.lastRunStatus, t) : "—";
  }

  return <section className="retention-schedules" aria-label={t("Planlagt backupbevaring", "Scheduled retention")}>
    <header className="section-heading">
      <h3>{t("Planlagt backupbevaring", "Scheduled retention")}</h3>
      <button type="button" className="secondary trailing" disabled={!policies || working} onClick={() => edit({
        enabled: false, reclaimBlocks: true, cron: "0 3 * * *", policy: defaultPolicy,
      })}>{t("Ny opbevaringspolitik", "New retention policy")}</button>
    </header>
    {!!failure && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {policies?.length === 0 && <p className="empty">{t("Ingen gemte opbevaringspolitikker.", "No saved retention policies.")}</p>}
    {!!policies?.length && <div className="table-wrap"><table className="resource-table retention-policy-list">
      <thead><tr><th scope="col">{t("Omfang", "Scope")}</th><th scope="col">{t("Tidsplan i UTC", "Schedule in UTC")}</th>
        <th scope="col">{t("Næste kørsel", "Next run")}</th><th scope="col">{t("Seneste kørsel", "Last run")}</th><th scope="col">{t("Handlinger", "Actions")}</th></tr></thead>
      <tbody>{policies.map(item => <tr key={item.id}>
        <th scope="row">{item.policy.vmId ? ((currentVM?.id === item.policy.vmId && currentVM.name) || item.policy.vmId) :
          t("Hele backupmålet", "Entire repository")}</th>
        <td><code>{item.cron}</code></td>
        <td>{item.enabled ? <time dateTime={item.nextRunAt}>{date.format(new Date(item.nextRunAt))}</time> : t("Pauset", "Paused")}</td>
        <td>{outcome(item)}</td>
        <td><div className="retention-point-actions">
          <button type="button" className="secondary" disabled={working} onClick={() => edit(item)}>{t("Redigér politik", "Edit policy")}</button>
          {openJob && item.lastExpiryJobId && <button type="button" className="secondary"
            onClick={() => openJob(item.lastReclaimJobId || item.lastExpiryJobId!)}>{t("Se seneste opgave", "View latest job")}</button>}
        </div></td>
      </tr>)}</tbody>
    </table></div>}
    {editor && <form className="retention-form" aria-label={t("Redigér opbevaringspolitik", "Edit retention policy")} onSubmit={save}>
      <RetentionScope selection={editor.policy.vmId} currentVM={currentVM} disabled={working || !!editor.revision}
        onChange={vmId => setEditor({ ...editor, policy: { ...editor.policy, vmId } })} t={t} />
      <RetentionLimits policy={editor.policy} disabled={working} onChange={policy => setEditor({ ...editor, policy })} t={t} />
      <label>{t("Cron i UTC", "Cron in UTC")}
        <input value={editor.cron} maxLength={128} required disabled={working} onChange={event => setEditor({ ...editor, cron: event.target.value })} />
      </label>
      <div className="retention-schedule-options">
        <label><input type="checkbox" checked={editor.enabled} disabled={working}
          onChange={event => setEditor({ ...editor, enabled: event.target.checked })} />{t("Aktivér planlagt udløb", "Enable scheduled expiration")}</label>
        <label><input type="checkbox" checked={editor.reclaimBlocks} disabled={working}
          onChange={event => setEditor({ ...editor, reclaimBlocks: event.target.checked })} />{t("Frigiv ubrugte blokke efter udløb", "Reclaim unused blocks after expiry")}</label>
      </div>
      {!!error && <p className="error" role="alert">{errorText(error, t)}</p>}
      <div className="filters">
        <button type="submit" disabled={working || !hasRetentionLimits(editor.policy)}>{t("Gem opbevaringspolitik", "Save retention policy")}</button>
        <button type="button" className="secondary" disabled={working} onClick={() => setEditor(undefined)}>{t("Annullér", "Cancel")}</button>
      </div>
    </form>}
  </section>;
}

type CheckSubmission = { id: string; manifestSha256: string; timeoutSeconds: number; application?: string; arguments?: string[] };

function OffsiteRecoveryPoint({ path, kind, available, canVerify, canCopy, canCheck, canRestore, canManageRepositories, host, sourceRepository, hosts, repositories,
  revision, csrf, date, size, t, openJob, openDiskImport }: {
  kind: OffsiteKind; available: boolean;
  path: string; canVerify: boolean; canCopy: boolean; canCheck: boolean; canRestore: boolean; canManageRepositories: boolean;
  host: BackupHost; sourceRepository: Repository; hosts: BackupHost[]; repositories: Repository[]; revision: number;
  csrf?: string; date: Intl.DateTimeFormat;
  size: (bytes: number | undefined) => string; t: Translate;
  openJob?: (id: string) => void; openDiskImport?: (host: string, disk: string) => void;
}) {
  const [point, setPoint] = useState("");
  const [digest, setDigest] = useState("");
  const pointID = point.trim().toLowerCase();
  const sha256 = digest.trim().toLowerCase();
  const valid = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(pointID) && /^[0-9a-f]{64}$/.test(sha256);
  const url = path + "/points/" + pointID;
  const { jobs: verificationJobs } = useBackupHistory<BackupVerificationJob>(valid && canRestore ? url + "/verifications?offsite=true" : "");
  const verifiedPoint = verificationJobs?.find(job => job.status === "completed" &&
    job.request.pointId === pointID && job.request.manifestSha256 === sha256)?.result;
  const verifiedVM = verifiedPoint?.vm;
  const disks = verifiedPoint?.disks;
  const pointKey = pointID + "/" + sha256;
  const protocol = backupProtocolLabel(kind);
  const pointHeading = t(`${protocol}-gendannelsespunkt`, `${protocol} recovery point`);
  const checkHeading = t(`Gendannelsestest fra ${protocol}`, `Recovery check from ${protocol}`);
  return <>
    <section className="surface" aria-label={pointHeading}>
      <header className="section-heading"><h2>{pointHeading}</h2></header>
      <div className="filters">
        <label>{t("Gendannelsespunktets id", "Recovery point ID")}
          <input value={point} maxLength={36} onChange={event => setPoint(event.target.value)} />
        </label>
        <label>{t("Manifestets SHA-256", "Manifest SHA-256")}
          <input value={digest} maxLength={64} onChange={event => setDigest(event.target.value)} />
        </label>
      </div>
      {valid && canRestore && csrf && <OffsiteBackupFiles key={"files:" + pointKey} pointPath={url} manifestSha256={sha256}
        name={protocol + " · " + pointID} available={available && host.offsiteFileRecoveryAvailable === true} mountAvailable={!!host.mountAvailable}
        date={date} size={size} csrf={csrf} t={t} openJob={openJob} />}
      {valid && canRestore && csrf && <BackupDiskRestore key={"disk:" + pointKey} path={url + "/disk-restores"}
        point={{id: pointID, readable: true}} digest={sha256} verificationPath={url + "/verifications"}
        host={{...host, diskRestoreAvailable: available && host.diskRestoreOffsiteAvailable === true}} size={size}
        csrf={csrf} t={t} openJob={openJob} openDiskImport={openDiskImport} />}
    </section>
    {valid && <BackupRestore key={"restore:" + pointKey} pointId={pointID} repository={sourceRepository} digest={sha256}
      host={host} hosts={hosts} originalName={verifiedVM?.name} sourceAdapters={verifiedVM?.additionalNetworkAdapters}
      hasDataDisks={disks && !disks.dataDiskMetadataInvalid ? !!disks.dataDisks?.length : undefined}
      showVerificationNote={!verifiedVM} revision={revision} date={date} size={size} csrf={csrf} canRestore={canRestore}
      canManageRepositories={canManageRepositories} t={t} />}
    {valid && <BackupVerification key={"verify:" + pointKey} path={url + "/verifications"} digest={sha256}
      available={available && host.offsiteVerificationAvailable === true} canVerify={canVerify} offsite csrf={csrf} date={date} t={t} />}
    {valid && canCopy && <BackupCopy key={"copy:" + pointKey} path={url + "/copies"} digest={sha256}
      available={available && host.copyAvailable} repositories={repositories} csrf={csrf} date={date} size={size} t={t} />}
    {valid && <section className="surface" aria-label={checkHeading}>
      <header className="section-heading"><h2>{checkHeading}</h2></header>
      <BackupCheck key={"check:" + pointKey} path={url + "/checks"} digest={sha256}
        available={available && host.remoteRestoreCheckAvailable} canCheck={canCheck} csrf={csrf} date={date} showReport t={t} />
    </section>}
  </>;
}

function OffsiteBackupFiles({ pointPath, manifestSha256, name, available, mountAvailable, csrf, size, date, t, openJob }: {
  pointPath: string; manifestSha256: string; name: string; available: boolean; mountAvailable: boolean; csrf: string;
  size: (bytes?: number) => string; date: Intl.DateTimeFormat; t: Translate; openJob?: (id: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const [expiredStage, setExpiredStage] = useState("");
  const [selectedDisk, setSelectedDisk] = useState<{ stage: string; id: string }>();
  const button = useRef<HTMLButtonElement>(null);
  const pending = useRef<string>(null);
  const path = pointPath + "/file-preparations";
  const { jobs, setJobs, failure } = useBackupHistory<BackupFilePreparationJob>(open && available ? path : "");
  const mount = useBackupMount(pointPath, csrf, open && available && mountAvailable);
  const matching = jobs?.filter(job => job.request.manifestSha256 === manifestSha256);
  const running = matching?.find(job => ["queued", "running", "retrying"].includes(job.status));
  const latest = matching?.[0];
  const prepared = matching?.find(job => job.status === "completed")?.result;
  const ready = prepared && prepared.id !== expiredStage && Date.parse(prepared.expiresAt) > Date.now() ? prepared : undefined;
  const activeStage = ready?.id;
  const markExpired = useCallback(() => {
    if (activeStage) setExpiredStage(activeStage);
  }, [activeStage]);

  useEffect(() => {
    if (pending.current && jobs?.some(job => job.id === pending.current)) {
      pending.current = null;
      setSubmitError(null);
    }
  }, [jobs]);

  async function prepare() {
    if (!jobs || busy || running || ready || failure !== null) return;
    const id = pending.current ?? crypto.randomUUID();
    pending.current = id;
    setBusy(true);
    setSubmitError(null);
    try {
      const job = await api<BackupFilePreparationJob>(path, "POST", { id, manifestSha256 }, csrf);
      pending.current = null;
      setJobs(previous => [job, ...(previous ?? []).filter(item => item.id !== job.id)].slice(0, 20));
    } catch (issue) {
      if (issue instanceof RequestError && issue.status < 500) pending.current = null;
      setSubmitError(issue);
    } finally { setBusy(false); }
  }

  return <>
    <button ref={button} className="secondary" type="button" aria-expanded={open} onClick={() => setOpen(value => !value)}>
      {t("Gennemse filer", "Browse files")}
    </button>
    {open && <section aria-label={t("Filer fra offsite-backup", "Files from off-site backup")}>
      {mountAvailable && <BackupMountDetails control={mount} dataDisks={ready?.disks.dataDisks} t={t} />}
      {!available && <p className="field-note">{errorText(new RequestError(409, "backup_file_preparation_unavailable"), t)}</p>}
      {available && <>
        {failure !== null && <p role="alert" className="error">{errorText(failure, t)}</p>}
        {submitError !== null && <p role="alert" className="error">{errorText(submitError, t)}</p>}
        {!jobs && failure === null && <p role="status">{t("Henter status…", "Loading status…")}</p>}
        {!ready && !running && jobs && <>
          {latest?.status === "completed" && <p className="field-note">
            {errorText(new RequestError(410, "backup_file_preparation_expired"), t)}
          </p>}
          {latest?.errorCode && <p role="alert" className="error">{errorText(new RequestError(409, latest.errorCode), t)}</p>}
          <button type="button" className="primary" disabled={busy || failure !== null} onClick={() => void prepare()}>
            {t("Klargør filbrowser", "Prepare file browser")}
          </button>
        </>}
        {running && <div className="filters">
          <span role="status">{stateText(running.status === "retrying" ? running.status : running.phase ?? running.status, t)}</span>
          {running.errorCode && <span>{errorText(new RequestError(409, running.errorCode), t)}</span>}
          {openJob && <button className="secondary" type="button" onClick={() => openJob(running.id)}>{t("Se opgave", "View job")}</button>}
        </div>}
        {ready && <>
          <p className="field-note">{t("Klargjort indtil", "Prepared until")} <time dateTime={ready.expiresAt}>{date.format(new Date(ready.expiresAt))}</time></p>
          <BackupPointFileSelection key={ready.id} pointPath={pointPath} manifestSha256={manifestSha256} name={name}
            systemBytes={ready.disks.systemBytes} dataDisks={ready.disks.dataDisks} dataDiskMetadataInvalid={ready.disks.dataDiskMetadataInvalid}
            diskId={selectedDisk?.stage === ready.id ? selectedDisk.id : ""} onDiskChange={id => setSelectedDisk({stage: ready.id, id})}
            offsiteStageId={ready.id} size={size} csrf={csrf} t={t} onStageExpired={markExpired} mount={mountAvailable ? mount : undefined} onClose={() => {
              setOpen(false);
              button.current?.focus();
            }} />
        </>}
      </>}
    </section>}
  </>;
}

function BackupCopy({ path, digest, csrf, available, repositories, date, size, t }: {
  path: string; digest: string; csrf?: string; available: boolean; repositories: Repository[];
  date: Intl.DateTimeFormat; size: (bytes: number | undefined) => string; t: Translate;
}) {
  const { jobs, setJobs, failure } = useBackupHistory<BackupCopyJob>(path);
  const [target, setTarget] = useState("");
  const [busy, setBusy] = useState(false);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const request = useRef<{ id: string; manifestSha256: string; destinationRepositoryId: string } | null>(null);
  const destinations = repositories.filter(item => item.available);
  const valid = destinations.some(item => item.id === target);
  const running = jobs?.some(job => job.request.manifestSha256 === digest && job.request.destinationRepositoryId === target &&
    ["queued", "running", "retrying"].includes(job.status));
  useEffect(() => {
    const pendingID = request.current?.id;
    if (pendingID && jobs?.some(job => job.id === pendingID)) {
      request.current = null;
      setSubmitError(null);
    }
  }, [jobs]);

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!available || !valid || busy || running) return;
    const body = request.current ?? {id: crypto.randomUUID(), manifestSha256: digest, destinationRepositoryId: target};
    request.current = body;
    setBusy(true);
    setSubmitError(null);
    try {
      const created = await api<BackupCopyJob>(path, "POST", body, csrf);
      request.current = null;
      setJobs(previous => [created, ...(previous ?? []).filter(job => job.id !== created.id)].slice(0, 20));
    } catch (error) {
      if (error instanceof RequestError && error.status < 500) request.current = null;
      setSubmitError(error);
    } finally { setBusy(false); }
  }

  return <section className="surface" aria-label={t("Kopiér gendannelsespunkt", "Copy recovery point")}>
    <header className="section-heading"><h2>{t("Kopiér gendannelsespunkt", "Copy recovery point")}</h2></header>
    {available && <form className="filters" onSubmit={submit}>
      <label>{t("Backupmål for kopi", "Backup copy destination")}
        <select value={valid ? target : ""} disabled={busy} onChange={event => {
          setTarget(event.target.value); request.current = null; setSubmitError(null);
        }}>
          <option value="">{t("Vælg et andet backupmål", "Choose another backup repository")}</option>
          {destinations.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
        </select>
      </label>
      <button className="primary" type="submit" disabled={!valid || busy || running || !jobs || failure !== null}>
        {t("Kopiér backup", "Copy backup")}
      </button>
    </form>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {submitError !== null && <p className="error" role="alert">{errorText(submitError, t)}</p>}
    {jobs?.length === 0 && <p className="empty">{t("Ingen registrerede kopier.", "No backup copies recorded.")}</p>}
    {!!jobs?.length && <div className="table-wrap"><table className="resource-table">
      <thead><tr><th scope="col">{t("Tidspunkt", "Time")}</th><th scope="col">{t("Backupmål", "Repository")}</th>
        <th scope="col">Status</th><th scope="col">{t("Resultat", "Result")}</th></tr></thead>
      <tbody>{jobs.map(job => <tr key={job.id}>
        <th scope="row"><time dateTime={job.createdAt}>{date.format(new Date(job.createdAt))}</time></th>
        <td>{repositories.find(item => item.id === job.request.destinationRepositoryId)?.name || job.request.destinationRepositoryId}</td>
        <td>{stateText(job.status === "queued" && job.phase ? job.phase : job.status, t)}</td>
        <td>{job.request.manifestSha256 !== digest ? t("Tidligere manifest", "Previous manifest") :
          job.result ? <>{size(job.result.storedBytes)} · {job.result.reused ? t("Eksisterende kopi verificeret", "Existing copy verified") : t("Kopi verificeret", "Copy verified")}
            <BackupProtection until={job.result.protectedUntil} date={date} t={t} /></> :
          job.errorCode ? errorText(new RequestError(409, job.errorCode), t) : "—"}</td>
      </tr>)}</tbody>
    </table></div>}
  </section>;
}

function checkSettings(timeout: string, application: string, argumentsText: string) {
  const timeoutSeconds = Number(timeout);
  const command = application.trim();
  const args = command && argumentsText ? argumentsText.split(/\r?\n/) : [];
  const encoder = new TextEncoder();
  if (!Number.isInteger(timeoutSeconds) || timeoutSeconds < 1 || timeoutSeconds > 1800 || encoder.encode(command).length > 512 ||
    args.length > 64 || args.reduce((size, arg) => size + encoder.encode(arg).length, 0) > 4096) return null;
  return { timeoutSeconds, application: command || undefined, arguments: args.length ? args : undefined };
}

function CheckSettingsFields({ timeout, application, argumentsText, onTimeout, onApplication, onArguments, busy, t }: {
  timeout: string; application: string; argumentsText: string; busy: boolean; t: Translate;
  onTimeout: (value: string) => void; onApplication: (value: string) => void; onArguments: (value: string) => void;
}) {
  return <>
    <label>{t("Tidsgrænse i sekunder", "Timeout in seconds")}
      <input type="number" min={1} max={1800} step={1} value={timeout} disabled={busy}
        onChange={event => onTimeout(event.target.value)} />
    </label>
    <label>{t("Valgfri kommando i testgæsten", "Optional command in the test guest")}
      <input value={application} maxLength={512} disabled={busy} onChange={event => onApplication(event.target.value)} />
    </label>
    {application.trim() && <label>{t("Argumenter, ét pr. linje", "Arguments, one per line")}
      <textarea value={argumentsText} maxLength={4096} rows={2} disabled={busy}
        onChange={event => onArguments(event.target.value)} />
    </label>}
  </>;
}

function BackupCheck({ path, digest, available, canCheck, csrf, onReport, date, showReport, t }: {
  path: string; digest: string; available: boolean; canCheck: boolean; csrf?: string;
  onReport?: () => void; date: Intl.DateTimeFormat; showReport?: boolean; t: Translate;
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
    if (newestReport) onReport?.();
  }, [newestReport, onReport]);
  useEffect(() => {
    const pendingID = request.current?.id;
    if (pendingID && jobs?.some(job => job.id === pendingID)) {
      request.current = null;
      setSubmitError(null);
    }
  }, [jobs]);

  const settings = checkSettings(timeout, application, argumentsText);

  function change() {
    request.current = null;
    setSubmitError(null);
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy || !available || !settings || running) return;
    const input = request.current ?? { id: crypto.randomUUID(), manifestSha256: digest, ...settings };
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
      <CheckSettingsFields timeout={timeout} application={application} argumentsText={argumentsText} busy={busy} t={t}
        onTimeout={value => { setTimeoutValue(value); change(); }} onApplication={value => { setApplication(value); change(); }}
        onArguments={value => { setArgumentsText(value); change(); }} />
      <button className="primary" type="submit" disabled={!settings || busy || running || !jobs || failure !== null}>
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
        <td>{job.request.manifestSha256 !== digest ? t("Tidligere manifest", "Previous manifest") : <>
          {job.result && showReport && <BackupCheckResult report={job.result} t={t} />}
          {job.errorCode ? errorText(new RequestError(409, job.errorCode), t) :
            job.result ? !showReport && t("Opstart og gæsteagent bekræftet", "Boot and guest agent confirmed") : "—"}
        </>}</td>
      </tr>)}</tbody>
    </table></div>}
  </>;
}

function BackupCheckResult({ report, t }: { report: NonNullable<BackupCheckJob["result"]>; t: Translate }) {
  const outcome = (valid: boolean) => valid ? t("Bekræftet", "Confirmed") : t("Ubekræftet", "Unconfirmed");
  return <dl className="properties">
    <dt>Backup</dt><dd>{outcome(report.backupCompleted)}</dd>
    <dt>{t("Integritet", "Integrity")}</dt><dd>{outcome(report.integrityVerified)}</dd>
    <dt>{t("Opstart", "Boot")}</dt><dd>{outcome(report.bootVerified)}</dd>
    <dt>{t("Gæsteagent", "Guest agent")}</dt><dd>{outcome(report.guestAgentVerified)}</dd>
    <dt>{t("Gendannelse", "Restore")}</dt><dd>{outcome(report.restoreTested)}</dd>
    <dt>{t("Applikation", "Application")}</dt><dd>{report.applicationHealthStatus === "passed" ? t("Bestået", "Passed") :
      report.applicationHealthStatus === "failed" ? t("Fejlet", "Failed") : t("Udeladt", "Not run")}</dd>
    <dt>{t("Oprydning", "Cleanup")}</dt><dd>{outcome(report.cleanupCompleted)}</dd>
  </dl>;
}

type CheckSchedule = {
  id: string; repositoryId: string; vmId: string; revision: string; enabled: boolean; intervalHours: number; nextRunAt: string;
  timeoutSeconds: number; application?: string; arguments?: string[];
  lastOutcome?: string; lastJobStatus?: string; lastJobError?: string;
};

type PlanVM = { id: string; name: string };
type SnapshotPlan = {
  id: string; vmId: string; vmName?: string; revision: string; enabled: boolean; cron: string; keep: number;
  nextRunAt: string; lastOutcome?: string; lastJobId?: string; lastRunStatus?: string; lastRunError?: string; lastSnapshotAt?: string;
};
type SnapshotPlanTarget = { vmId: string; name: string; existing?: SnapshotPlan };

function SnapshotPlans({ host, canManage, canRestore, csrf, revision, date, openJob, t }: {
  host: BackupHost; canManage: boolean; canRestore: boolean; csrf?: string; revision: number; date: Intl.DateTimeFormat;
  openJob?: (id: string) => void; t: Translate;
}) {
  const [updates, setUpdates] = useState(0);
  const path = "/hosts/" + host.id + "/snapshot-plans";
  const { jobs: plans, setJobs: setPlans, failure } = useBackupHistory<SnapshotPlan>(path, revision + updates);
  const sources = useBackupRead<PlanVM[]>(canManage && host.snapshotsAvailable ? "/hosts/" + host.id + "/snapshot-sources" : "", revision);
  const [selectedID, setSelectedID] = useState("");
  const [editor, setEditor] = useState<SnapshotPlanTarget>();
  const [restoring, setRestoring] = useState<SnapshotPlan>();
  const [resuming, setResuming] = useState<string>();
  const [resumeError, setResumeError] = useState<unknown>(null);
  const available = sources?.data?.filter(vm => !plans?.some(plan => plan.vmId === vm.id));
  const selected = available?.find(vm => vm.id === selectedID);
  const time = (value: string) => <time dateTime={value}>{date.format(new Date(value))}</time>;

  async function resume(id: string) {
    if (!csrf || resuming) return;
    setResuming(id);
    setResumeError(null);
    try {
      await api("/jobs/" + id + "/filesystem-snapshot/resume", "POST", {}, csrf);
      setUpdates(value => value + 1);
    } catch (error) {
      setResumeError(error);
    } finally { setResuming(undefined); }
  }

  return <section className="surface" aria-label={t("Snapshotplaner", "Snapshot schedules")}>
    <header className="section-heading"><h2>{t("Snapshotplaner", "Snapshot schedules")}</h2></header>
    {!host.snapshotsAvailable && <p className="empty">{t("Værten er utilgængelig eller mangler understøttelse af snapshotplaner.", "The host is unavailable or does not support snapshot schedules.")}</p>}
    {canManage && host.snapshotsAvailable && <div className="filters">
      <label>{t("VM til snapshotplan", "VM for snapshot schedule")}
        <select value={selected?.id ?? ""} onChange={event => setSelectedID(event.target.value)}>
          <option value="">{t("Vælg en VM", "Select a VM")}</option>
          {available?.map(vm => <option key={vm.id} value={vm.id}>{vm.name}</option>)}
        </select>
      </label>
      <button className="secondary" type="button" disabled={!csrf || !selected || !plans || !!editor || !!restoring || failure !== null}
        onClick={() => selected && setEditor({ vmId: selected.id, name: selected.name })}>
        {t("Opret snapshotplan", "Create snapshot schedule")}
      </button>
    </div>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {sources?.failure !== undefined && <p className="error" role="alert">{errorText(sources.failure, t)}</p>}
    {canManage && host.snapshotsAvailable && sources?.data?.length === 0 && <p className="empty">
      {t("Ingen VM’er kan planlægges. Kontroller, at VM’en har QEMU Guest Agent og én lokal QCOW2-disk.",
        "No eligible VMs. Check that the VM has QEMU Guest Agent and one local QCOW2 disk.")}
    </p>}
    {resumeError !== null && <p className="error" role="alert">{errorText(resumeError, t)}</p>}
    {!plans && failure === null && <p className="empty" role="status">{t("Henter snapshotplaner…", "Loading snapshot schedules…")}</p>}
    {plans?.length === 0 && <p className="empty">{t("Ingen registrerede snapshotplaner.", "No snapshot schedules registered.")}</p>}
    {!!plans?.length && <div className="table-wrap"><table className="resource-table snapshot-plan-table">
      <thead><tr><th scope="col">VM</th><th scope="col">{t("Tidsplan og opbevaring", "Schedule and retention")}</th>
        <th scope="col">{t("Næste kørsel", "Next run")}</th><th scope="col">{t("Seneste snapshot", "Last snapshot")}</th>
        <th scope="col">{t("Seneste kørsel", "Last run")}</th>
        {(canManage || canRestore || openJob) && <th scope="col">{t("Handlinger", "Actions")}</th>}</tr></thead>
      <tbody>{plans.map(plan => {
        const jobID = plan.lastJobId;
        return <tr key={plan.id}>
          <th scope="row">{plan.vmName || plan.vmId}</th>
          <td><code>{plan.cron}</code> UTC<br />{plan.keep} {t("gemmes", "kept")}</td>
          <td>{plan.enabled ? time(plan.nextRunAt) : t("Pauseret", "Paused")}</td>
          <td>{plan.lastSnapshotAt ? time(plan.lastSnapshotAt) : "—"}</td>
          <td>{plan.lastRunStatus ? <span className="status" data-state={plan.lastRunStatus}>{stateText(plan.lastRunStatus, t)}</span> : "—"}
            {plan.lastRunError && <small>{errorText(new RequestError(409, plan.lastRunError), t)}</small>}
            {plan.lastOutcome && plan.lastOutcome !== "queued" && plan.lastOutcome !== plan.lastRunError &&
              <small>{errorText(new RequestError(409, plan.lastOutcome), t)}</small>}</td>
          {(canManage || canRestore || openJob) && <td><div className="snapshot-actions">
            {canManage && <button className="secondary" type="button" disabled={!csrf || !!editor || !!restoring} onClick={() =>
              setEditor({ vmId: plan.vmId, name: plan.vmName || plan.vmId, existing: plan })}>{t("Rediger", "Edit")}</button>}
            {canRestore && plan.lastSnapshotAt && <button className="secondary" type="button" disabled={!csrf || !!editor || !!restoring}
              onClick={() => setRestoring(plan)}>{t("Gendan VM", "Restore VM")}</button>}
            {openJob && jobID && <button className="secondary" type="button" onClick={() => openJob(jobID)}>
              {t("Se opgave", "View job")}</button>}
            {canManage && plan.lastRunStatus === "recovery_required" && jobID &&
              <button className="secondary" type="button" disabled={!csrf || !!resuming} onClick={() => void resume(jobID)}>
                {t("Genoptag", "Resume")}
              </button>}
          </div></td>}
        </tr>;
      })}</tbody>
    </table></div>}
    {editor && <SnapshotPlanForm key={editor.vmId + "/" + (editor.existing?.revision ?? "new")} target={editor}
      path={path + "/" + editor.vmId} csrf={csrf} t={t} onCancel={() => setEditor(undefined)}
      onSave={plan => {
        setPlans(previous => previous?.some(item => item.id === plan.id) ?
          previous.map(item => item.id === plan.id ? plan : item) : [...(previous ?? []), plan]);
        setEditor(undefined);
        setSelectedID("");
        setUpdates(value => value + 1);
      }} />}
    {restoring && <SnapshotRestoreForm key={restoring.id} hostID={host.id} vmId={restoring.vmId} vmName={restoring.vmName} csrf={csrf}
      date={date} t={t} openJob={openJob} onClose={() => setRestoring(undefined)} />}
  </section>;
}

export function VMSnapshotWorkspace({ vm, language, t, scheduleCSRF, restoreCSRF, openJob }: {
  vm: Resource; language: Language; t: Translate; scheduleCSRF?: string; restoreCSRF?: string;
  openJob?: (id: string) => void;
}) {
  const [updates, setUpdates] = useState(0);
  const [editor, setEditor] = useState<SnapshotPlanTarget>();
  const [snapshotRevision, setSnapshotRevision] = useState(0);
  const path = "/hosts/" + vm.hostId + "/snapshot-plans";
  const { jobs: plans, setJobs: setPlans, failure } = useBackupHistory<SnapshotPlan>(path, updates);
  const plan = plans?.find(item => item.vmId === vm.externalId);
  const lastJobId = plan?.lastJobId;
  const sources = useBackupRead<PlanVM[]>(scheduleCSRF ? "/hosts/" + vm.hostId + "/snapshot-sources" : "", updates);
  const eligible = sources?.data?.some(item => item.id === vm.externalId) ?? false;
  const date = new Intl.DateTimeFormat(language === "da" ? "da-DK" : "en-GB", { dateStyle: "medium", timeStyle: "short" });

  return <div className="vm-snapshot-workspace">
    <section className="surface" aria-label={t("Snapshotplan", "Snapshot schedule")}>
      <header className="section-heading">
        <h3>{t("Snapshotplan", "Snapshot schedule")}</h3>
        {scheduleCSRF && !editor && (plan || eligible) &&
          <button type="button" className="secondary" disabled={failure !== null}
            onClick={() => setEditor({ vmId: vm.externalId, name: vm.name, existing: plan })}>
            {plan ? t("Redigér plan", "Edit schedule") : t("Opret snapshotplan", "Create snapshot schedule")}
          </button>}
      </header>
      {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
      {sources?.failure !== undefined && <p className="error" role="alert">{errorText(sources.failure, t)}</p>}
      {!plans && failure === null && <p className="empty" role="status">{t("Henter snapshotplan…", "Loading snapshot schedule…")}</p>}
      {plans && !plan && !editor && <p className="empty">{t("Denne VM har ingen snapshotplan.", "This VM has no snapshot schedule.")}</p>}
      {scheduleCSRF && sources?.data && !eligible && <p className="empty">
        {!vm.guestAgentEnabled ? t("Aktivér QEMU Guest Agent under Indstillinger, og start agenten i gæsten.",
          "Enable QEMU Guest Agent under Settings and start it inside the guest.") :
          vm.systemDiskZfsPoolGuid || vm.dataDisks?.length ? t("Snapshotplaner kræver én lokal QCOW2-disk.",
            "Snapshot schedules require one local QCOW2 disk.") :
            t("Værten rapporterer endnu ingen snapshotunderstøttelse for denne VM.",
              "The host has not reported snapshot support for this VM yet.")}
      </p>}
      {plan && !editor && <dl className="properties snapshot-plan-facts">
        <dt>{t("Tidsplan", "Schedule")}</dt><dd><code>{plan.cron}</code> UTC</dd>
        <dt>{t("Bevares", "Retained")}</dt><dd>{plan.keep}</dd>
        <dt>{t("Næste kørsel", "Next run")}</dt><dd>{plan.enabled ?
          <time dateTime={plan.nextRunAt}>{date.format(new Date(plan.nextRunAt))}</time> : t("Pauseret", "Paused")}</dd>
        {openJob && lastJobId && <><dt>{t("Seneste kørsel", "Last run")}</dt><dd>
          <button type="button" className="workspace-link" onClick={() => openJob(lastJobId)}>{t("Se opgave", "View job")}</button>
        </dd></>}
      </dl>}
      {editor && <SnapshotPlanForm key={editor.existing?.revision ?? "new"} target={editor}
        path={path + "/" + vm.externalId} csrf={scheduleCSRF} t={t} onCancel={() => setEditor(undefined)}
        onSave={saved => {
          setPlans(previous => [...(previous ?? []).filter(item => item.id !== saved.id), saved]);
          setUpdates(value => value + 1);
          setEditor(undefined);
        }} />}
    </section>
    <SnapshotRestoreForm key={vm.externalId} hostID={vm.hostId} vmId={vm.externalId} vmName={vm.name} csrf={restoreCSRF} hasDataDisks={!!vm.dataDisks?.length}
      date={date} t={t} openJob={openJob} workspace snapshotRevision={snapshotRevision}
      captureAction={scheduleCSRF && <ManualSnapshot vm={vm} t={t} csrf={scheduleCSRF} eligible={eligible}
        onCompleted={() => setSnapshotRevision(value => value + 1)} openJob={openJob} />} />
    <VMSnapshotBackupLocations key={vm.hostId + "/" + vm.externalId} vm={vm} date={date} t={t} />
  </div>;
}

function VMSnapshotBackupLocations({ vm, date, t }: {vm: Resource; date: Intl.DateTimeFormat; t: Translate}) {
  const [open, setOpen] = useState(false);
  const [repositoryID, setRepositoryID] = useState("");
  const [offset, setOffset] = useState(0);
  const base = "/hosts/" + encodeURIComponent(vm.hostId) + "/backup-repositories";
  const result = useBackupRead<Catalog>(open ? base : "", 0);
  const repositories = result?.data?.repositories ?? [];
  const selected = repositories.find(repository => repository.id === repositoryID);
  const points = useBackupRead<Catalog>(open && selected?.available ? base + "/" +
    encodeURIComponent(selected.id) + "/points?offset=" + offset : "", 0);
  const matches = points?.data?.points?.filter(point => point.vmId === vm.externalId) ?? [];
  const location = (repository: Repository) => repository.kind ? t("Eksternt backupmål", "Remote backup repository") :
    repository.externalDrive ? t("Ekstern disk", "External disk") : t("Lokalt backupmål", "Local backup repository");

  return <details className="surface" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary className="section-heading">{t("Backupplaceringer", "Backup locations")}</summary>
    {open && <div className="vm-workspace-panel-body">
      {!result && <p role="status">{t("Henter backupmål…", "Loading backup repositories…")}</p>}
      {result?.failure != null && <p className="error" role="alert">{errorText(result.failure, t)}</p>}
      {repositories.length > 0 && <label>{t("Backupmål", "Backup repository")}
        <select value={selected?.id ?? ""} onChange={event => { setRepositoryID(event.target.value); setOffset(0); }}>
          <option value="">{t("Vælg backupmål", "Choose a backup repository")}</option>
          {repositories.map(repository => <option key={repository.id} value={repository.id}>
            {repository.name} · {location(repository)}
          </option>)}
        </select>
      </label>}
      {result?.data && repositories.length === 0 && <p>{t("Værten har ingen registrerede backupmål.", "The host has no registered backup repositories.")}</p>}
      {selected && !selected.available && <p>{t("Backupmålet er utilgængeligt.", "The backup repository is unavailable.")}</p>}
      {selected?.available && !points && <p role="status">{t("Henter backuppunkter…", "Loading backup points…")}</p>}
      {points?.failure != null && <p className="error" role="alert">{errorText(points.failure, t)}</p>}
      {points?.data && selected && <>
        {matches.length > 0 ? <ul>
          {matches.map(point => <li key={point.id}>
            {point.createdAt ? date.format(new Date(point.createdAt)) : point.id} · {location(selected)}
          </li>)}
        </ul> : <p>{t("Ingen backuppunkter for denne VM på siden.", "No backup points for this VM on this page.")}</p>}
        <Pagination offset={offset} next={points.data.nextOffset} onOffset={setOffset} t={t} />
      </>}
    </div>}
  </details>;
}

function ManualSnapshot({ vm, csrf, eligible, t, openJob, onCompleted }: {
  vm: Resource; csrf: string; eligible: boolean; t: Translate;
  openJob?: (id: string) => void; onCompleted: () => void;
}) {
  const attempt = useRef<string>(undefined);
  const [job, setJob] = useState<FilesystemSnapshotJob>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const active = job?.status === "queued" || job?.status === "running" || job?.status === "retrying";
  const complete = useRef(onCompleted);
  complete.current = onCompleted;
  const canPoll = !!openJob;

  useEffect(() => {
    if (!active || !job?.id || !canPoll) return;
    const id = job.id;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const current = await api<FilesystemSnapshotJob>("/jobs/" + encodeURIComponent(id), "GET", undefined, undefined, { signal: controller.signal });
        if (controller.signal.aborted) return;
        setJob(current);
        if (current.status === "completed") complete.current();
        if (current.status === "queued" || current.status === "running" || current.status === "retrying") timer = setTimeout(read, 3200);
      } catch {
        if (!controller.signal.aborted) timer = setTimeout(read, 6000);
      }
    }
    timer = setTimeout(read, 1300);
    return () => { controller.abort(); clearTimeout(timer); };
  }, [active, job?.id, canPoll]);

  async function create() {
    if (busy || (active && canPoll) || !eligible || vm.status !== "running" || vm.paused) return;
    const id = attempt.current ?? crypto.randomUUID();
    attempt.current = id;
    setBusy(true);
    setFailure(null);
    try {
      const current = await api<FilesystemSnapshotJob>("/hosts/" + encodeURIComponent(vm.hostId) +
        "/vms/" + encodeURIComponent(vm.externalId) + "/snapshots", "POST", { id }, csrf);
      attempt.current = undefined;
      setJob(current);
      if (current.status === "completed") complete.current();
    } catch (error) {
      setFailure(error);
    } finally { setBusy(false); }
  }

  return <div className="snapshot-capture">
    <button className="primary" type="button" disabled={busy || (active && canPoll) || !eligible || vm.status !== "running" || vm.paused}
      onClick={() => void create()}>{busy ? t("Bestiller…", "Submitting…") : t("Opret snapshot", "Create snapshot")}</button>
    {job && <span className="status" role="status" data-state={job.status}>{stateText(job.status, t)}</span>}
    {job && openJob && <button className="workspace-link" type="button" onClick={() => openJob(job.id)}>{t("Se opgave", "View job")}</button>}
    {failure != null && <span className="error" role="alert">{errorText(failure, t)}</span>}
    {job?.errorCode && <span className="error" role="alert">{errorText(new RequestError(409, job.errorCode), t)}</span>}
  </div>;
}

type SnapshotGenerations = {
  sourceRevision: string; sourceState: string; restoreCapable: boolean; replaceCapable?: boolean; hasDataDisks?: boolean;
  generations: { id: string; name: string; finishedAt: string; location?: "local"; manual?: boolean }[];
};

function SnapshotRestoreForm({ hostID, vmId, vmName, csrf, date, t, openJob, onClose, workspace, snapshotRevision = 0, captureAction, hasDataDisks }: {
  hasDataDisks?: boolean;
  hostID: string; vmId: string; vmName?: string; csrf?: string; date: Intl.DateTimeFormat; t: Translate;
  openJob?: (id: string) => void; onClose?: () => void; workspace?: boolean; snapshotRevision?: number; captureAction?: ReactNode;
}) {
  const base = "/hosts/" + hostID;
  const [revision, setRevision] = useState(0);
  const reading = useBackupRead<SnapshotGenerations>(base + (workspace ? "/vms/" + vmId + "/snapshots" :
    "/snapshot-plans/" + vmId + "/generations"), revision + snapshotRevision, true);
  const catalog = reading?.data;
  const [generationID, setGeneration] = useState("");
  const [name, setName] = useState("");
  const [replace, setReplace] = useState(false);
  const [confirm, setConfirm] = useState("");
  const original = vmName?.trim();
  const canReplace = !!original && !!catalog?.replaceCapable;
  const approvalKey = JSON.stringify([vmId, original, catalog?.sourceRevision, generationID]);
  const [bound, setBound] = useState("");
  const confirmation = bound === approvalKey ? confirm : "";
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [accepted, setAccepted] = useState<FilesystemSnapshotRestoreJob>();
  const submitted = useRef<{ key: string; id: string } | undefined>(undefined);
  const generation = catalog?.generations.find(item => item.id === generationID);
  const clearName = replace ? confirmation.trim() : name.trim();
  const historyPath = base + "/snapshot-generations/" + (accepted?.request.generationId ?? generationID) + "/restores";
  const extraDisks = hasDataDisks || catalog?.hasDataDisks;
  const diskWarning = t("VM’en har ekstra datadiske. Et snapshot af systemdisken alene kan derfor ikke gendannes.", "This VM has additional data disks. A system disk snapshot alone cannot be restored.");
  const canSubmit = !extraDisks && !!csrf && !!generation && !!clearName && (!replace || (canReplace && clearName === original)) && catalog?.restoreCapable && catalog.sourceState === "stopped";

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!csrf || !canSubmit || !catalog || !generation || busy || accepted) return;
    const key = JSON.stringify([generation.id, catalog.sourceRevision, clearName, replace]);
    const attempt = submitted.current?.key === key ? submitted.current : { key, id: crypto.randomUUID() };
    submitted.current = attempt;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<FilesystemSnapshotRestoreJob>(historyPath, "POST", {
        id: attempt.id, sourceRevision: catalog.sourceRevision, name: clearName,
        ...(replace ? { replaceVmId: vmId, confirmName: clearName } : {}),
      }, csrf);
      setAccepted(job);
      openJob?.(job.id);
    } catch (error) {
      setFailure(error);
    } finally { setBusy(false); }
  }

  function refresh() {
    setFailure(null);
    setRevision(value => value + 1);
  }

  const destination = <>
    <fieldset className="snapshot-destination" disabled={busy}>
      <legend>{t("Hvor skal snapshottet gendannes?", "Where should the snapshot be restored?")}</legend>
      <label data-selected={!replace}>
        <input type="radio" checked={!replace} onChange={()=>{setReplace(false);setConfirm("")}}/>
        <span><strong>{t("Ny VM","New VM")}</strong><small>{t("Opret en separat kopi. Kilden bevares.","Create a separate copy. Keep the source unchanged.")}</small></span>
      </label>
      <label data-selected={replace}>
        <input type="radio" disabled={!canReplace} checked={replace} onChange={()=>setReplace(true)}/>
        <span><strong>{t("Denne VM","This VM")} · {original ?? vmId}</strong><small>{canReplace ?
          t("Behold VM-id, netkort og indstillinger.","Keep VM ID, network adapters and settings.") :
          t("Kræver en opdateret vært, en ubeskyttet lokal VM uden ekstra diske og ret til at slette diske.", "Requires an updated host, an unprotected local VM without extra disks and disk deletion permission.")}</small></span>
      </label>
    </fieldset>
    {replace && <p className="snapshot-warning" role="alert">{t("Systemdisk og gemt firmware erstattes. Ændringer siden det valgte tidspunkt går tabt. VM’en forbliver stoppet.","System disk and saved firmware will be replaced. Changes since the selected point will be lost. The VM stays stopped.")} {generation && date.format(new Date(generation.finishedAt))}</p>}
  </>;
  const nameInput = replace ? <label>{t("Skriv VM-navnet for at bekræfte","Enter VM name to confirm")} · {original}
    <input required autoComplete="off" disabled={busy} value={confirmation} onChange={event=>{setConfirm(event.target.value);setBound(approvalKey)}}/>
  </label> : <label>{t("Navn på ny VM", "New VM name")}
    <input value={name} onChange={event => setName(event.target.value)} required disabled={busy} maxLength={160} />
  </label>;
  const submitButton = <button type="submit" className={replace ? "primary snapshot-overwrite" : "primary"} disabled={!canSubmit || busy}>
    {busy ? t("Bestiller…", "Submitting…") : replace ? t("Gendan denne VM","Restore this VM") : t("Gendan som ny VM", "Restore as new VM")}
  </button>;
  function resetWorkspaceRestore() {
    submitted.current=undefined;
    setReplace(false);
    setConfirm("");
    setAccepted(undefined);
    setGeneration("");
    setName("");
    setFailure(null);
  }

  const progress = (accepted || generation) && <SnapshotRestoreProgress key={historyPath} path={historyPath} accepted={accepted}
    csrf={csrf} t={t} openJob={openJob} onClose={workspace ? resetWorkspaceRestore : onClose} />;

  if (workspace) return <section className="surface" aria-label={t("Snapshotgenerationer", "Snapshot generations")}>
    <header className="section-heading">
      <h3>{t("Bevarede generationer", "Retained generations")}</h3>
      <button type="button" className="secondary" onClick={()=>window.dispatchEvent(new CustomEvent("bbhyper:guide",{detail:"061"}))}>
        {t("Om gendannelse","About restore (Danish)")}</button>
      <button className="secondary" type="button" disabled={busy || Boolean(accepted)} onClick={refresh}>
        {t("Opdatér generationer", "Refresh generations")}
      </button>
    </header>
    {captureAction}
    {reading?.failure !== undefined && <p className="error" role="alert">{errorText(reading.failure, t)}</p>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!reading && <p className="empty" role="status">{t("Henter generationer fra værten…", "Loading generations from the host…")}</p>}
    {catalog?.generations.length === 0 && <p className="empty">{t("Ingen bevarede generationer på kildedisken.", "No retained generations on the source disk.")}</p>}
    {catalog && catalog.generations.length > 0 && <div className="snapshot-workspace-grid">
      <ol className="snapshot-timeline" aria-label={t("Bevarede generationer", "Retained generations")}>
        {catalog.generations.map(item => <li key={item.id}>
          <button type="button" className="snapshot-generation" aria-pressed={generation?.id === item.id}
            disabled={busy || Boolean(accepted)} onClick={() => { setGeneration(item.id); setConfirm(""); setFailure(null); }}>
            <strong>{item.manual ? t("Manuelt snapshot", "Manual snapshot") : item.name}</strong>
            <time dateTime={item.finishedAt}>{date.format(new Date(item.finishedAt))}</time>
            {item.location === "local" && <span>{t("Lokalt på værten", "Local to the host")}</span>}
          </button>
        </li>)}
      </ol>
      <section className="snapshot-generation-detail" aria-label={t("Detaljer om generationen", "Generation details")}>
        {generation ? <>
          <h4>{generation.name}</h4>
          <dl className="properties">
            <dt>{t("Oprettet", "Created")}</dt><dd><time dateTime={generation.finishedAt}>{date.format(new Date(generation.finishedAt))}</time></dd>
            {generation.location === "local" && <><dt>{t("Placering", "Location")}</dt><dd>{t("På VM’ens systemdisk", "On the VM system disk")}</dd></>}
            <dt>{t("Generation", "Generation")}</dt><dd className="mono">{generation.id}</dd>
          </dl>
          {csrf && !accepted && <>
            {extraDisks ? <p className="empty" role="status">{diskWarning}</p> :
              !catalog.restoreCapable && <p className="empty">{errorText(new RequestError(409, "snapshot_restore_unavailable"), t)}</p>}
            {!extraDisks && catalog.restoreCapable && catalog.sourceState !== "stopped" &&
              <p className="empty">{errorText(new RequestError(409, "snapshot_restore_source_running"), t)}</p>}
            {!extraDisks && catalog.restoreCapable && catalog.sourceState === "stopped" &&
              <form className="snapshot-generation-form" onSubmit={submit}>{destination}{nameInput}{submitButton}</form>}
          </>}
          {progress}
        </> : <p className="empty">{t("Vælg en generation for at se dens oplysninger.", "Select a generation to view its details.")}</p>}
      </section>
    </div>}
  </section>;

  return <section className="snapshot-restore" aria-label={t("Gendan VM fra snapshot", "Restore VM from snapshot")}>
    <header className="section-heading"><h3>{t("Gendan VM fra snapshot", "Restore VM from snapshot")}</h3>
      <span>{vmName || vmId}</span>
    </header>
    {reading?.failure !== undefined && !accepted && <p className="error" role="alert">{errorText(reading.failure, t)}</p>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!accepted && !reading && <p className="empty" role="status">{t("Henter generationer fra værten…", "Loading generations from the host…")}</p>}
    {!accepted && catalog && (catalog.generations.length === 0 || !catalog.restoreCapable || catalog.sourceState !== "stopped") &&
      <p className="empty">{extraDisks ? diskWarning : !catalog.restoreCapable ? errorText(new RequestError(409, "snapshot_restore_unavailable"), t) :
        catalog.generations.length === 0 ? t("Ingen bevarede generationer på kildedisken.", "No retained generations on the source disk.") :
        errorText(new RequestError(409, "snapshot_restore_source_running"), t)}</p>}
    {!accepted && <form className="filters snapshot-restore-form" onSubmit={submit}>
      {catalog && <>
        <label>{t("Snapshotgeneration", "Snapshot generation")}
          <select value={generation?.id ?? ""} disabled={busy || !catalog.generations.length} onChange={event => {setGeneration(event.target.value);setConfirm("")}}>
            <option value="">{t("Vælg en generation", "Select a generation")}</option>
            {catalog.generations.map(item => <option key={item.id} value={item.id}>{date.format(new Date(item.finishedAt))} · {item.name}</option>)}
          </select>
        </label>
        {!extraDisks && <>{destination}{nameInput}{submitButton}</>}
      </>}
      <button className="secondary" type="button" disabled={busy} onClick={refresh}>{t("Opdatér generationer", "Refresh generations")}</button>
      <button className="secondary" type="button" disabled={busy} onClick={onClose}>{t("Luk", "Close")}</button>
    </form>}
    {progress}
  </section>;
}

function SnapshotRestoreProgress({ path, accepted, csrf, t, openJob, onClose }: {
  path: string; accepted?: FilesystemSnapshotRestoreJob; csrf?: string; t: Translate;
  openJob?: (id: string) => void; onClose?: () => void;
}) {
  const [revision, setRevision] = useState(0);
  const { jobs, failure: historyFailure } = useBackupHistory<FilesystemSnapshotRestoreJob>(
    accepted ? path+"?jobId="+encodeURIComponent(accepted.id) : path, revision);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const status = accepted ? jobs?.find(job => job.id === accepted.id) ?? accepted : jobs?.[0];

  async function resume() {
    if (!csrf || busy || status?.status !== "recovery_required") return;
    setBusy(true);
    setFailure(null);
    try {
      await api("/jobs/" + status.id + "/filesystem-snapshot-restore/resume", "POST", {}, csrf);
      setRevision(value => value + 1);
    } catch (error) {
      setFailure(error);
    } finally { setBusy(false); }
  }

  return <>
    {historyFailure !== null && <p className="error" role="alert">{errorText(historyFailure, t)}</p>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {status && <div className="filters" aria-live="polite">
      <strong>{status.request.name} · {status.request.replaceOperationId ? t("Denne VM","This VM") : t("Ny VM","New VM")}</strong>
      <span className="status" data-state={status.status}>{stateText(status.status === "queued" && status.phase ? status.phase : status.status, t)}</span>
      <TaskProgress job={status} t={t} />
      {status.errorCode && <small>{errorText(new RequestError(409, status.errorCode), t)}</small>}
      {openJob && <button className="secondary" type="button" onClick={() => openJob(status.id)}>{t("Se opgave", "View job")}</button>}
      {status.status === "recovery_required" && csrf && <button className="secondary" type="button" disabled={busy}
        onClick={() => void resume()}>{t("Genoptag gendannelse", "Resume restore")}</button>}
      {accepted && onClose && <button className="secondary" type="button" disabled={busy} onClick={onClose}>{t("Luk", "Close")}</button>}
    </div>}
  </>;
}

function SnapshotPlanForm({ target, path, csrf, t, onCancel, onSave }: {
  target: SnapshotPlanTarget; path: string; csrf?: string; t: Translate; onCancel: () => void; onSave: (plan: SnapshotPlan) => void;
}) {
  const [enabled, setEnabled] = useState(target.existing?.enabled ?? true);
  const [cron, setCron] = useState(target.existing?.cron ?? "0 2 * * *");
  const [keepText, setKeep] = useState(String(target.existing?.keep ?? 3));
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const keep = Number(keepText);
  const valid = cron.trim().split(/\s+/).length === 5 && Number.isSafeInteger(keep) && keep > 0;

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!csrf || !valid || busy) return;
    setBusy(true);
    setFailure(null);
    try {
      onSave(await api<SnapshotPlan>(path, "PUT", { revision: target.existing?.revision, enabled, cron, keep }, csrf));
    } catch (error) {
      setFailure(error);
    } finally { setBusy(false); }
  }

  return <form className="filters" aria-label={t("Rediger snapshotplan", "Edit snapshot schedule")} onSubmit={submit}>
    <strong>{target.name}</strong>
    <label className="checkbox"><input type="checkbox" checked={enabled} disabled={busy} onChange={event => setEnabled(event.target.checked)} />
      {t("Aktiv plan", "Enable schedule")}
    </label>
    <label>{t("Tidsplan", "Schedule")}
      <select value="" disabled={busy} onChange={event => event.target.value && setCron(event.target.value)}>
        <option value="">{t("Vælg et interval", "Choose an interval")}</option>
        <option value="0 * * * *">{t("Hver time", "Hourly")}</option>
        <option value="0 2 * * *">{t("Dagligt kl. 02 UTC", "Daily at 02:00 UTC")}</option>
        <option value="0 2 * * MON">{t("Mandag kl. 02 UTC", "Monday at 02:00 UTC")}</option>
        <option value="0 2 1 * *">{t("Første dag i måneden kl. 02 UTC", "First of the month at 02:00 UTC")}</option>
      </select>
    </label>
    <label>{t("Cron i UTC", "Cron in UTC")}
      <input value={cron} maxLength={128} required disabled={busy} onChange={event => setCron(event.target.value)} />
    </label>
    <label>{t("Bevar snapshots", "Snapshots to keep")}
      <input type="number" min={1} step={1} required value={keepText} disabled={busy} onChange={event => setKeep(event.target.value)} />
    </label>
    <button type="submit" disabled={!csrf || !valid || busy}>{busy ? t("Gemmer…", "Saving…") : t("Gem snapshotplan", "Save snapshot schedule")}</button>
    <button className="secondary" type="button" disabled={busy} onClick={onCancel}>{t("Annullér", "Cancel")}</button>
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
  </form>;
}

type BackupPlan = {
  selectionTag?: string;
  id: string; vmId: string; repositoryId: string; revision: string; enabled: boolean; cron: string; nextRunAt: string;
  lastOutcome?: string; lastRunStatus?: string; lastRunStep?: string; lastRunError?: string; lastBackupAt?: string;
  restoreCheck?: { timeoutSeconds: number; application?: string; arguments?: string[] };
  copyRepositoryId?: string;
  copyRepositoryIds?: string[];
  restoreCheckRepositoryId?: string;
  lastCopies?: { repositoryId: string; jobId?: string; status: string; errorCode?: string }[];
};
type PlanTarget = { vmId: string; name: string; repositoryId: string; existing?: BackupPlan };

function planCopies(plan?: BackupPlan) {
  return plan?.copyRepositoryIds ?? (plan?.copyRepositoryId ? [plan.copyRepositoryId] : []);
}

function BackupPlans({ host, repositories, repository, canManage, canCheck, canCopy, csrf, revision, date, openJob, t }: {
  host: BackupHost; repositories: Repository[]; repository?: Repository; canManage: boolean; canCheck: boolean; canCopy: boolean;
  csrf?: string; revision: number; date: Intl.DateTimeFormat; openJob?: (id: string) => void; t: Translate;
}) {
  const path = "/hosts/" + host.id;
  const [refresh, reload] = useState(0);
  const protection = useBackupRead<Array<{ vm_id: string; name?: string; tags: string[]; revision: string; rpo_minutes: number;
    backup_rpo: string; replication_rpo: string; backup_at?: string; verified_at?: string; tested_at?: string;
    peer_at?: string; local_at?: string; last_backup_status?: string; last_replication_status?: string }>>(path + "/protection", revision + refresh, true);
  const [savingVM, saveVM] = useState("");
  const [saveError, setSaveError] = useState<unknown>();
  const rpoLabel = (state: string) => state === "current" ? t("Inden for RPO", "Within RPO") :
    state === "expired" ? t("RPO overskredet", "RPO exceeded") : t("Ingen kopi", "No copy");
  const { jobs: plans, setJobs: setPlans, failure } = useBackupHistory<BackupPlan>(path + "/backup-plans");
  const sources = useBackupRead<PlanVM[]>(canManage && repository ? path + "/backup-source-vms?forPlan=1" : "", revision);
  const [vmId, setVM] = useState("");
  const [editor, setEditor] = useState<PlanTarget>();
  const available = sources?.data?.filter(vm => !plans?.some(plan => plan.vmId === vm.id && plan.repositoryId === repository?.id));
  const selected = available?.find(vm => vm.id === vmId);
  const vmName = (id: string) => sources?.data?.find(vm => vm.id === id)?.name || id;
  const repositoryName = (id: string) => repositories.find(repo => repo.id === id)?.name || id;
  const time = (value: string) => <time dateTime={value}>{date.format(new Date(value))}</time>;
  const stage = (value?: string) => ({
    backup: t("Backup", "Backup"), verify: t("Integritetskontrol", "Integrity verification"),
    copy: t("Kopiering", "Copy"), check: t("Gendannelsestest", "Recovery check"),
  })[value ?? ""] ?? "";
  return <section className="surface" aria-label={t("Planlagte VM-backups", "Scheduled VM backups")}>
    <header className="section-heading"><h2>{t("Planlagte VM-backups", "Scheduled VM backups")}</h2></header>
    <details>
      <summary>{t("Beskyttelse og tags pr. VM", "Protection and tags per VM")}</summary>
      <p>{t("Jobhistorik for denne vært. RPO måles fra jobbets start. Kontroller gælder seneste backup.", "Job history for this host. RPO starts at job submission. Checks refer to the latest backup.")}</p>
      <button type="button" className="secondary" onClick={() => reload(n => n + 1)}>{t("Opdater status", "Refresh status")}</button>
      {!!(saveError || protection?.failure) && <p role="alert">{errorText(saveError || protection?.failure, t)}</p>}
      {protection?.data?.map(row => <details key={row.vm_id + row.revision}>
        <summary>{row.name || row.vm_id} · {row.tags.map(tag => "#" + tag).join(" ")} · Backup {rpoLabel(row.backup_rpo)} · {t("Replika", "Replica")} {rpoLabel(row.replication_rpo)}</summary>
        <p>Backup {row.backup_at ? time(row.backup_at) : "—"} ({row.last_backup_status || "—"}) · {t("Checksumkontrol", "Checksum")} {row.verified_at ? time(row.verified_at) : "—"} · {t("Gendannelsestest", "Recovery check")} {row.tested_at ? time(row.tested_at) : "—"}</p>
        <p>{t("Lokal replika", "Local replica")} {row.local_at ? time(row.local_at) : "—"} · {t("Ekstern replika", "Peer replica")} {row.peer_at ? time(row.peer_at) : "—"} ({row.last_replication_status || "—"})</p>
        <form className="filters" onSubmit={async event => {
          event.preventDefault();
          const fields = new FormData(event.currentTarget);
          saveVM(row.vm_id); setSaveError(undefined);
          try {
            await api(path + "/protection/" + row.vm_id, "PUT", { revision: row.revision,
              minutes: Number(fields.get("minutes")), tags: String(fields.get("tags")).split(/[, ]+/).filter(Boolean) }, csrf);
            reload(n => n + 1);
          } catch (error) { setSaveError(error); } finally { saveVM(""); }
        }}>
          <label>RPO (min)<input type="number" min={1} max={525600} required name="minutes" readOnly={!canManage} defaultValue={row.rpo_minutes} /></label>
          <label>Tags<input name="tags" readOnly={!canManage} defaultValue={row.tags.join(", ")} /></label>
          {canManage && <button type="submit" disabled={!!savingVM}>{t("Gem beskyttelse", "Save protection")}</button>}
        </form>
      </details>)}
    </details>
    {canManage && repository && <div className="filters">
      <label>{t("Kilde-VM til backupplan", "Source VM for backup plan")}
        <select value={selected?.id ?? ""} onChange={event => setVM(event.target.value)}>
          <option value="">{t("Vælg en VM", "Select a VM")}</option>
          {available?.map(vm => <option key={vm.id} value={vm.id}>{vm.name}</option>)}
        </select>
      </label>
      <button className="secondary" type="button" disabled={!selected || !plans || failure !== null}
        onClick={() => selected && setEditor({ vmId: selected.id, name: selected.name, repositoryId: repository.id })}>
        {t("Opret backupplan", "Create backup plan")}
      </button>
    </div>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {sources?.failure !== undefined && <p className="error" role="alert">{errorText(sources.failure, t)}</p>}
    {plans?.length === 0 && <p className="empty">{t("Ingen registrerede backupplaner.", "No backup plans registered.")}</p>}
    {!!plans?.length && <div className="table-wrap"><table className="resource-table">
      <thead><tr><th scope="col">VM</th><th scope="col">{t("Backupmål", "Repository")}</th>
        <th scope="col">{t("Kopimål", "Copy destinations")}</th><th scope="col">Status</th>
        <th scope="col">{t("Næste kørsel", "Next run")}</th><th scope="col">{t("Seneste backup", "Last backup")}</th>
        <th scope="col">{t("Seneste kørsel", "Last run")}</th>{canManage && <th scope="col">{t("Handling", "Action")}</th>}</tr></thead>
      <tbody>{plans.map(plan => <tr key={plan.id}>
        <th scope="row">{plan.selectionTag ? "#" + plan.selectionTag : vmName(plan.vmId)}</th><td>{repositoryName(plan.repositoryId)}</td>
        <td>{planCopies(plan).map(repositoryName).join(", ") || "—"}</td>
        <td>{plan.enabled ? t("Aktiv", "Active") : t("Pauseret", "Paused")}
          {plan.lastOutcome && plan.lastOutcome !== "queued" && <><br />{plan.lastOutcome === "empty_selection" ? t("Ingen VM’er med dette tag", "No VMs match this tag") : errorText(new RequestError(409, plan.lastOutcome), t)}</>}</td>
        <td>{plan.enabled ? time(plan.nextRunAt) : "—"}</td><td>{plan.lastBackupAt ? time(plan.lastBackupAt) : "—"}</td>
        <td>{plan.lastRunStatus ? <>{stage(plan.lastRunStep)} · {stateText(plan.lastRunStatus, t)}</> : "—"}
          {plan.lastRunError && !plan.lastCopies?.some(copy => copy.errorCode === plan.lastRunError) &&
            <><br />{errorText(new RequestError(409, plan.lastRunError), t)}</>}
          {!!plan.lastCopies?.length && <ul className="backup-plan-copy-results" aria-label={t("Seneste kopier", "Latest copies")}>
            {plan.lastCopies.map(({ repositoryId, jobId, status, errorCode }) => <li key={repositoryId}>
              <span>{repositoryName(repositoryId)}</span>
              <span className="status" data-state={status}>{status === "waiting" ? t("Afventer", "Waiting") :
                status === "skipped" ? t("Udeladt", "Skipped") : stateText(status, t)}</span>
              {jobId && openJob && <button className="secondary" type="button" onClick={() => openJob(jobId)}
                aria-label={t("Se opgave for", "View job for") + " " + repositoryName(repositoryId)}>
                {t("Se opgave", "View job")}</button>}
              {errorCode && <small>{errorText(new RequestError(409, errorCode), t)}</small>}
            </li>)}
          </ul>}</td>
        {canManage && <td><button className="secondary" type="button"
          onClick={() => setEditor({ vmId: plan.vmId, repositoryId: plan.repositoryId, existing: plan, name: vmName(plan.vmId) })}>
          {t("Rediger backupplan", "Edit backup plan")}
        </button></td>}
      </tr>)}</tbody>
    </table></div>}
    {editor && <BackupPlanForm key={editor.repositoryId + "/" + editor.vmId + "/" + (editor.existing?.revision ?? "new")}
      target={editor} path={path + "/backup-repositories/" + editor.repositoryId + "/backup-plans/" + editor.vmId}
      csrf={csrf} canCheck={canCheck} canCopy={canCopy} copyAvailable={host.copyAvailable}
      remoteCheckAvailable={host.remoteRestoreCheckAvailable}
      destinations={repositories.filter(item => item.id !== editor.repositoryId)}
      t={t} onCancel={() => setEditor(undefined)} onSave={plan => {
        setPlans(previous => [...(previous ?? []).filter(item => item.id !== plan.id), plan]);
        setEditor(undefined);
      }} />}
  </section>;
}

function BackupPlanForm({ target, path, csrf, canCheck, canCopy, copyAvailable, remoteCheckAvailable, destinations, t, onCancel, onSave }: {
  target: PlanTarget; path: string; csrf?: string; canCheck: boolean; canCopy: boolean; copyAvailable: boolean; remoteCheckAvailable: boolean;
  destinations: Repository[]; t: Translate;
  onCancel: () => void; onSave: (plan: BackupPlan) => void;
}) {
  const current = target.existing;
  const [selectionTag, setSelectionTag] = useState(current?.selectionTag ?? "");
  const [enabled, setEnabled] = useState(current?.enabled ?? true);
  const [cron, setCron] = useState(current?.cron ?? "0 2 * * *");
  const [restore, setRestore] = useState(!!current?.restoreCheck);
  const [copyRepositories, setCopyRepositories] = useState(() => planCopies(current));
  const [checkRepository, setCheckRepository] = useState(current?.restoreCheckRepositoryId ?? "");
  const [timeout, setTimeoutValue] = useState(String(current?.restoreCheck?.timeoutSeconds ?? 300));
  const [application, setApplication] = useState(current?.restoreCheck?.application ?? "");
  const [argumentsText, setArgumentsText] = useState(current?.restoreCheck?.arguments?.join("\n") ?? "");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const check = checkSettings(timeout, application, argumentsText);
  const testSource = checkRepository || copyRepositories.at(-1) || target.repositoryId;
  const remote = destinations.some(item => item.id === testSource && item.kind);
  const checkAvailable = canCheck && (!remote || remoteCheckAvailable);
  const valid = cron.trim().split(/\s+/).length === 5 && (!restore || (check && (!enabled || checkAvailable))) &&
    (copyRepositories.length === 0 || canCopy || !enabled);
  const repositoryName = (id: string) => destinations.find(item => item.id === id)?.name || id;
  const remaining = destinations.filter(item => item.available && !copyRepositories.includes(item.id));
  const canChooseCopy = canCopy && copyAvailable;
  const slots = canChooseCopy && remaining.length ? [...copyRepositories, ""] : copyRepositories;

  function setDestination(position: number, id: string) {
    const next = [...copyRepositories];
    if (id) next[position] = id;
    else next.splice(position, 1);
    setCopyRepositories(next);
    if (checkRepository && checkRepository !== target.repositoryId && !next.includes(checkRepository)) {
      setCheckRepository("");
    }
  }

  function moveDestination(position: number, offset: number) {
    const next = [...copyRepositories];
    const other = position + offset;
    [next[position], next[other]] = [next[other], next[position]];
    setCopyRepositories(next);
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!valid || busy) return;
    setBusy(true);
    setFailure(null);
    try {
      onSave(await api<BackupPlan>(path, "PUT", {
        revision: current?.revision, enabled, cron, selectionTag: selectionTag || undefined, copyRepositoryIds: copyRepositories,
        restoreCheck: restore ? check : undefined,
        restoreCheckRepositoryId: restore ? checkRepository || undefined : undefined,
      }, csrf));
    } catch (error) {
      setFailure(error);
    } finally { setBusy(false); }
  }

  return <form className="filters" aria-label={t("Rediger planlagt backup", "Edit scheduled backup")} onSubmit={submit}>
    <strong>{target.name}</strong>
    <label>{t("VM-tag på værten (tomt felt vælger kun denne VM)", "Host VM tag (leave blank for this VM only)")}
      <input value={selectionTag} maxLength={63} pattern="[a-z0-9][a-z0-9_.\x2d]{0,62}" disabled={busy} onChange={event => setSelectionTag(event.target.value)} />
    </label>
    {selectionTag && <p>{t("Tagplanen omfatter matchende VM’er på værten. Livebackup kræver kompatible QCOW2-diske og et separat destinationsfilsystem. Gæsten stoppes aldrig automatisk.", "The tag selects matching VMs on this host. Live backup requires compatible QCOW2 disks and a separate destination filesystem. Guests are never stopped automatically.")}</p>}
    <label>{t("Aktiv backupplan", "Enable backup plan")}
      <input type="checkbox" checked={enabled} disabled={busy} onChange={event => setEnabled(event.target.checked)} />
    </label>
    <label>{t("Indsæt tidsplan", "Insert schedule preset")}
      <select value="" disabled={busy} onChange={event => event.target.value && setCron(event.target.value)}>
        <option value="">{t("Vælg en standard", "Choose a preset")}</option>
        <option value="0 * * * *">{t("Hver time", "Hourly")}</option>
        <option value="0 2 * * *">{t("Dagligt kl. 02 UTC", "Daily at 02:00 UTC")}</option>
        <option value="0 2 * * MON">{t("Mandag kl. 02 UTC", "Monday at 02:00 UTC")}</option>
        <option value="0 2 1 * *">{t("Første dag i måneden kl. 02 UTC", "First of the month at 02:00 UTC")}</option>
      </select>
    </label>
    <label>{t("Cron i UTC", "Cron in UTC")}
      <input value={cron} maxLength={128} disabled={busy} onChange={event => setCron(event.target.value)} />
    </label>
    {slots.length > 0 && <fieldset className="backup-plan-targets">
      <legend>{t("Kopimål i kørselsrækkefølge", "Copy destinations in run order")}</legend>
      {slots.map((id, position) => <div className="backup-plan-target" key={position}>
        <label>{position === 0 ? t("Kopimål efter verifikation", "Copy destination after verification") :
          `${t("Kopimål", "Copy destination")} ${position + 1}`}
          <select value={id} disabled={busy || !canChooseCopy} onChange={event => setDestination(position, event.target.value)}>
            <option value="">{t("Vælg kopimål", "Select copy destination")}</option>
            {id && <option value={id}>{repositoryName(id)}</option>}
            {remaining.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
          </select>
        </label>
        {id && <div className="backup-plan-target-actions">
          <button className="secondary" type="button" disabled={busy || !canCopy || position === 0}
            aria-label={t("Flyt op", "Move up") + " · " + repositoryName(id)}
            onClick={() => moveDestination(position, -1)}>{t("Op", "Up")}</button>
          <button className="secondary" type="button" disabled={busy || !canCopy || position + 1 === copyRepositories.length}
            aria-label={t("Flyt ned", "Move down") + " · " + repositoryName(id)}
            onClick={() => moveDestination(position, 1)}>{t("Ned", "Down")}</button>
          <button className="secondary" type="button" disabled={busy}
            aria-label={t("Fjern", "Remove") + " · " + repositoryName(id)}
            onClick={() => setDestination(position, "")}>{t("Fjern", "Remove")}</button>
        </div>}
      </div>)}
    </fieldset>}
    {(canCheck || restore) && <label>{t("Gendannelsestest efter verifikation", "Recovery check after verification")}
      <input type="checkbox" checked={restore} disabled={busy || (!canCheck && !restore)} onChange={event => setRestore(event.target.checked)} />
    </label>}
    {restore && copyRepositories.length > 0 && <label>{t("Test gendannelse fra", "Test recovery from")}
      <select value={checkRepository} disabled={busy} onChange={event => setCheckRepository(event.target.value)}>
        <option value="">{t("Sidste kopi", "Last copy")}</option>
        <option value={target.repositoryId}>{t("Oprindelig backup", "Original backup")}</option>
        {copyRepositories.map(id => <option key={id} value={id}>{repositoryName(id)}</option>)}
      </select>
    </label>}
    {restore && remote && !remoteCheckAvailable && <p>{t("Værten er ikke klar til automatisk gendannelsestest fra et eksternt backupmål.",
      "The host is not ready for automated recovery checks from an off-site repository.")}</p>}
    {restore && <CheckSettingsFields timeout={timeout} application={application} argumentsText={argumentsText} busy={busy} t={t}
      onTimeout={setTimeoutValue} onApplication={setApplication} onArguments={setArgumentsText} />}
    <button className="primary" type="submit" disabled={!valid || busy}>{t("Gem backupplan", "Save backup plan")}</button>
    <button className="secondary" type="button" disabled={busy} onClick={onCancel}>{t("Annuller", "Cancel")}</button>
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
  </form>;
}

function scheduleOutcome(outcome: string | undefined, t: Translate) {
  switch (outcome) {
    case "queued": return t("Test sat i kø", "Check queued");
    case "no_backup": return t("Intet læsbart gendannelsespunkt", "No readable recovery point");
    case "already_checked": return t("Seneste punkt har en testopgave", "Latest point already has a check job");
    case "host_unavailable": return t("Afventer værten", "Waiting for host");
    case "repository_unavailable": return t("Afventer backupmålet", "Waiting for repository");
    case "host_busy": return t("Afventer en anden test på værten", "Waiting for another check on the host");
    case "authorization_revoked": return t("Planens ejer har mistet testrettigheden", "The schedule owner lost permission to run checks");
    case "lookup_failed": return t("Gendannelsespunktet kunne ikke læses", "Could not read the recovery point");
    default: return "—";
  }
}

type ScheduleTarget = { vmId: string; repositoryId: string; name: string; existing?: CheckSchedule };

function BackupCheckSchedules({ host, repositories, selectedPoint, points, repositoryId, canCheck, csrf, date, t }: {
  host: BackupHost; repositories: Repository[]; selectedPoint?: Point; points: Point[]; repositoryId?: string;
  canCheck: boolean; csrf?: string; date: Intl.DateTimeFormat; t: Translate;
}) {
  const path = "/hosts/" + host.id;
  const { jobs: schedules, setJobs: setSchedules, failure } = useBackupHistory<CheckSchedule>(path + "/backup-check-schedules");
  const [editor, setEditor] = useState<ScheduleTarget>();
  const vmName = (id: string) => points.find(item => item.vmId === id)?.vmName || id;
  const selectedVM = selectedPoint?.vmId;
  const existing = schedules?.find(item => item.vmId === selectedVM && item.repositoryId === repositoryId);
  return <section className="surface" aria-label={t("Planlagte gendannelsestests", "Scheduled recovery checks")}>
    <header className="section-heading">
      <h2>{t("Planlagte gendannelsestests", "Scheduled recovery checks")}</h2>
      {canCheck && schedules && failure === null && selectedVM && repositoryId && !existing && host.restoreCheckScheduleAvailable &&
        <button type="button" className="secondary"
          onClick={() => setEditor({ vmId: selectedVM, repositoryId, name: selectedPoint.vmName || selectedVM })}>
          {t("Planlæg test for valgt VM", "Schedule check for selected VM")}
        </button>}
    </header>
    {canCheck && selectedVM && !host.restoreCheckScheduleAvailable &&
      <p className="empty">{t("Værten er ikke klar til at oprette en testplan.", "The host is not ready to create a check schedule.")}</p>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!schedules && failure === null && <p className="empty" role="status">{t("Henter testplaner…", "Loading check schedules…")}</p>}
    {schedules?.length === 0 && <p className="empty">
      {canCheck && host.restoreCheckScheduleAvailable && !selectedVM ?
        t("Åbn et gendannelsespunkt for at planlægge test af den VM.", "Open a recovery point to schedule checks for its VM.") :
        t("Ingen registrerede testplaner.", "No check schedules registered.")}
    </p>}
    {!!schedules?.length && <div className="table-wrap"><table className="resource-table">
      <thead><tr><th scope="col">VM</th><th scope="col">{t("Backupmål", "Repository")}</th><th scope="col">Status</th>
        <th scope="col">{t("Næste kørsel", "Next run")}</th><th scope="col">{t("Seneste test", "Last check")}</th>{canCheck && <th scope="col">{t("Handling", "Action")}</th>}</tr></thead>
      <tbody>{schedules.map(schedule => <tr key={schedule.id}>
        <th scope="row">{vmName(schedule.vmId)}</th>
        <td>{repositories.find(item => item.id === schedule.repositoryId)?.name || schedule.repositoryId}</td>
        <td><span className="status" data-state={schedule.enabled ? "available" : "unknown"}>
          {schedule.enabled ? t("Aktiv", "Active") : t("Pauseret", "Paused")}
        </span><br />{scheduleOutcome(schedule.lastOutcome, t)}</td>
        <td>{schedule.enabled ? <time dateTime={schedule.nextRunAt}>{date.format(new Date(schedule.nextRunAt))}</time> : "—"}</td>
        <td>{schedule.lastJobStatus ? stateText(schedule.lastJobStatus, t) : "—"}
          {schedule.lastJobError && <><br />{errorText(new RequestError(409, schedule.lastJobError), t)}</>}</td>
        {canCheck && <td><button className="secondary" type="button"
          onClick={() => setEditor({ vmId: schedule.vmId, repositoryId: schedule.repositoryId, name: vmName(schedule.vmId), existing: schedule })}>
          {t("Rediger testplan", "Edit check schedule")}
        </button></td>}
      </tr>)}</tbody>
    </table></div>}
    {editor && <BackupCheckScheduleForm key={editor.repositoryId + "/" + editor.vmId + "/" + (editor.existing?.revision ?? "new")}
      target={editor} path={path + "/backup-repositories/" + editor.repositoryId + "/check-schedules/" + editor.vmId}
      csrf={csrf} t={t} onCancel={() => setEditor(undefined)} onSave={schedule => {
        setSchedules(previous => [...(previous ?? []).filter(item => item.id !== schedule.id), schedule]);
        setEditor(undefined);
      }} />}
  </section>;
}

function BackupCheckScheduleForm({ target, path, csrf, t, onCancel, onSave }: {
  target: ScheduleTarget; path: string; csrf?: string; t: Translate; onCancel: () => void; onSave: (schedule: CheckSchedule) => void;
}) {
  const current = target.existing;
  const [enabled, setEnabled] = useState(current?.enabled ?? true);
  const [interval, setIntervalValue] = useState(String(current?.intervalHours ?? 24));
  const [nextRun, setNextRun] = useState("");
  const [timeout, setTimeoutValue] = useState(String(current?.timeoutSeconds ?? 300));
  const [application, setApplication] = useState(current?.application ?? "");
  const [argumentsText, setArgumentsText] = useState(current?.arguments?.join("\n") ?? "");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const intervalHours = Number(interval);
  const requestedTime = nextRun ? new Date(nextRun) : undefined;
  const settings = checkSettings(timeout, application, argumentsText);
  const valid = settings && Number.isInteger(intervalHours) && intervalHours >= 1 && intervalHours <= 744 &&
    (!requestedTime || Number.isFinite(requestedTime.getTime()));

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy || !valid) return;
    setBusy(true);
    setFailure(null);
    try {
      const saved = await api<CheckSchedule>(path, "PUT", {
        revision: current?.revision, enabled, intervalHours, nextRunAt: requestedTime?.toISOString(), ...settings,
      }, csrf);
      onSave(saved);
    } catch (error) {
      setFailure(error);
    } finally { setBusy(false); }
  }

  return <form className="filters" aria-label={t("Rediger gendannelsestestplan", "Edit recovery check schedule")} onSubmit={submit}>
    <strong>{target.name}</strong>
    <label>{t("Aktiv testplan", "Enable check schedule")}
      <input type="checkbox" checked={enabled} disabled={busy} onChange={event => setEnabled(event.target.checked)} />
    </label>
    <label>{t("Interval i timer", "Interval in hours")}
      <input type="number" min={1} max={744} step={1} value={interval} disabled={busy}
        onChange={event => setIntervalValue(event.target.value)} />
    </label>
    <label>{current ? t("Ny næste kørsel", "Reschedule next run") : t("Første kørsel (tom betyder nu)", "First run (leave blank for now)")}
      <input type="datetime-local" value={nextRun} disabled={busy} onChange={event => setNextRun(event.target.value)} />
    </label>
    <CheckSettingsFields timeout={timeout} application={application} argumentsText={argumentsText} busy={busy} t={t}
      onTimeout={setTimeoutValue} onApplication={setApplication} onArguments={setArgumentsText} />
    <button className="primary" type="submit" disabled={!valid || busy}>{t("Gem testplan", "Save check schedule")}</button>
    <button className="secondary" type="button" disabled={busy} onClick={onCancel}>{t("Annuller", "Cancel")}</button>
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
  </form>;
}

type ReplacementVM = { id: string; name: string; revision: string; zfsPoolGuid?: string; mountedDataDisks?: boolean };
type RestoreTarget = { available: boolean; networkMapping?: boolean; offsite?: boolean; canReplace?: boolean; replacementVms?: ReplacementVM[]; portGroups: { vlan: number; name: string; generation: string }[];
  zfsPools?: { guid: string; name: string }[]; dataStores?: { id: string; name: string; freeBytes: number }[] };
type RestoreSelection = { vlan: number; generation: string };
type RestoreSubmission = { id: string; manifestSha256: string; name?: string; replaceVmId?: string; replaceRevision?: string; confirmName?: string; offsite?: boolean; networkVlan?: number; networkGeneration?: string;
  zfsPoolGuid?: string; dataStorageId?: string;
  additionalNetworks?: { slot: number; vlan: number; generation?: string }[] };

function restoreNetworkValue(selection?: RestoreSelection) {
  return selection ? selection.vlan + "/" + selection.generation : "";
}

function BackupRestore({ pointId, repository, digest, host, hosts, originalName, sourceAdapters, hasDataDisks, showVerificationNote,
  revision, date, size, csrf, canRestore, canManageRepositories, t }: {
  pointId: string; repository: Repository; digest: string; host: BackupHost; hosts: BackupHost[];
  originalName?: string; sourceAdapters?: PointNetworkAdapter[]; hasDataDisks?: boolean; showVerificationNote?: boolean; revision: number;
  date: Intl.DateTimeFormat; size: (bytes?: number) => string; csrf?: string; canRestore: boolean; canManageRepositories?: boolean; t: Translate;
}) {
  const [hostId, setHostId] = useState(host.id);
  const [repositoryId, setRepositoryId] = useState("");
  const [showRegistration, setShowRegistration] = useState(false);
  const [catalogRevision, setCatalogRevision] = useState(0);
  const [targetRevision, setTargetRevision] = useState(0);
  const refreshTarget = () => setTargetRevision(current => current + 1);
  const otherHost = hostId !== host.id;
  const destination = otherHost ? hosts.find(item => item.id === hostId && item.vmRestoreAvailable) : host;
  const destinationPath = destination ? "/hosts/" + destination.id + "/backup-repositories" : "";
  const eligible = hosts.filter(item => item.id !== host.id && item.vmRestoreAvailable);
  const catalog = useBackupRead<Catalog>(otherHost ? destinationPath : "", revision + catalogRevision);
  const target = useBackupRead<RestoreTarget>(canRestore && destination ? "/hosts/" + destination.id + "/backup-restore-target" : "", revision + targetRevision);
  const registered = catalog?.data?.repositories ?? [];
  const repositories = registered.filter(item => item.available);
  const sameRepository = registered.find(item => item.id === repository.id && item.kind === repository.kind);
  const selected = otherHost ? repositories.find(item => item.id === (repositoryId || sameRepository?.id)) : repository;
  const existing = repository.kind ? { id: repository.id, kind: repository.kind } : undefined;
  const needsRegistration = otherHost && !!catalog?.data && !!existing && !registered.some(item => item.id === existing.id);
  const canRegister = needsRegistration && target?.data?.available === true && target.data.offsite === true && canManageRepositories && !!csrf;
  const registering = showRegistration && canRegister;
  const path = destination && selected ? destinationPath + "/" + selected.id + "/points/" + pointId + "/restores" : "";
  const heading = target?.data?.canReplace ? t("Gendan virtuel maskine", "Restore virtual machine") : t("Gendan som ny VM", "Restore as new VM");
  return <section className="surface" aria-label={heading}>
    <header className="section-heading">
      <h2>{heading}</h2><span>{destination?.name ?? host.name}</span>
    </header>
    {canRestore && <div className="filters">
      {eligible.length > 0 || otherHost ? <label>{t("Destinationsvært", "Destination host")}
        <select aria-label={t("Destinationsvært", "Destination host")} value={hostId} disabled={registering} onChange={event => {
          setHostId(event.target.value); setRepositoryId(""); setShowRegistration(false);
        }}>
          <option value={host.id}>{host.datacenter} · {host.name}</option>
          {otherHost && !destination && <option value={hostId} disabled>{t("Værten er utilgængelig", "Host unavailable")}</option>}
          {eligible.map(item => <option key={item.id} value={item.id}>{item.datacenter} · {item.name}</option>)}
        </select>
      </label> : null}
      {otherHost && destination && <label>{t("Backup-lager på destinationsværten", "Backup repository on destination host")}
        <select value={selected?.id ?? ""} onChange={event => setRepositoryId(event.target.value)}
          disabled={!repositories.length || registering}>
          <option value="" disabled>{t("Vælg lager", "Select repository")}</option>
          {repositories.map(item => <option key={item.id} value={item.id}>{item.name}{item.kind ? " · " + backupProtocolLabel(item.kind) : ""}</option>)}
        </select>
      </label>}
    </div>}
    {otherHost && destination && !catalog && <p className="empty" role="status">{t("Henter backup-lagre…", "Loading backup repositories…")}</p>}
    {catalog?.failure !== undefined && <p className="error" role="alert">{errorText(catalog.failure, t)}</p>}
    {otherHost && catalog?.data && <p className="field-note">
      {repositories.length ? t("Vælg det lager, hvor destinationen kan læse en kopi af samme gendannelsespunkt.",
        "Choose the repository where the destination can read a copy of the same recovery point.") :
        t("Destinationsværten har ingen tilgængelige backup-lagre.", "The destination host has no available backup repositories.")}
    </p>}
    {canRestore && needsRegistration && !selected && target?.data && !target.data.offsite &&
      <p className="field-note">{t("Destinationsværten skal opdateres for at gendanne en krypteret kopi.",
        "Update the destination host to restore an encrypted copy.")}</p>}
    {canRegister && existing && (registering
      ? <RepositorySetup key={destinationPath} path={destinationPath} csrf={csrf} t={t} existing={existing}
        close={() => setShowRegistration(false)} onRegistered={id => {
          setRepositoryId(id); setShowRegistration(false); setCatalogRevision(current => current + 1);
        }} />
      : <button type="button" className="secondary" onClick={() => setShowRegistration(true)}>
        {t("Tilslut samme backupmål", "Connect the same backup repository")}
      </button>)}
    {canRestore && showVerificationNote && <p className="field-note">
      {t("Brug Kontrollér backup for at se ekstra netkort. Netkort uden et valg gendannes frakoblet.",
        "Use Verify backup to see additional network adapters. Adapters without a selection are restored disconnected.")}
    </p>}
    {destination && selected && !registering && <BackupRestoreForm key={path} path={path} digest={digest} offsite={!!selected.kind}
      originalName={originalName} sourceAdapters={sourceAdapters} hasDataDisks={hasDataDisks}
      target={target} date={date} size={size} csrf={csrf} canRestore={canRestore}
      refreshTarget={refreshTarget} t={t} />}
  </section>;
}

function BackupRestoreForm({ path, digest, target, offsite, originalName, sourceAdapters = [], hasDataDisks,
  date, size, csrf, canRestore, refreshTarget, t }: {
  path: string; digest: string; target?: Reading<RestoreTarget>; originalName?: string;
  offsite: boolean;
  sourceAdapters?: PointNetworkAdapter[];
  hasDataDisks?: boolean;
  date: Intl.DateTimeFormat; size: (bytes?: number) => string; csrf?: string; canRestore: boolean; refreshTarget: () => void; t: Translate;
}) {
  const { jobs, setJobs, failure } = useBackupHistory<BackupRestoreJob>(path);
  const [name, setName] = useState("");
  const [replace, setReplace] = useState(false);
  const [selection, setSelection] = useState<ReplacementVM>();
  const [confirmName, setConfirmName] = useState("");
  const [primaryNetwork, setPrimaryNetwork] = useState<RestoreSelection>();
  const [pool, setPool] = useState("");
  const [dataStorageId, setDataStorageId] = useState("");
  const [adapterSelections, setAdapterSelections] = useState<Record<number, RestoreSelection | undefined>>({});
  const [busy, setBusy] = useState(false);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const request = useRef<RestoreSubmission | null>(null);
  const portGroups = target?.data?.portGroups ?? [];
  const pools = target?.data?.zfsPools ?? [];
  const dataStores = target?.data?.dataStores ?? [];
  const candidates = target?.data?.replacementVms ?? [];
  const replacement = candidates.find(vm => vm.id === selection?.id && vm.revision === selection.revision);
  const staleVM = !!selection && !replacement;
  const stalePool = !replace && pool !== "" && !pools.some(candidate => candidate.guid === pool);
  const staleDataStore = !replace && dataStorageId !== "" && (hasDataDisks === false || !dataStores.some(candidate => candidate.id === dataStorageId));
  const canMapAdapters = target?.data?.networkMapping === true;
  const groupForValue = (value: string) => portGroups.find(group => restoreNetworkValue(group) === value);
  const isStale = (selection?: RestoreSelection) => !!selection && !groupForValue(restoreNetworkValue(selection));
  const staleSelection = isStale(primaryNetwork) || sourceAdapters.some(({ slot }) => isStale(adapterSelections[slot]));
  const available = target?.data?.available && (!offsite || target.data.offsite === true);
  const valid = available && (sourceAdapters.length === 0 || canMapAdapters) &&
    !staleSelection && !stalePool && !staleDataStore && (replace
      ? target?.data?.canReplace === true && !!replacement && confirmName.trim() === replacement.name
      : new TextEncoder().encode(name.trim()).length <= 160);
  const running = jobs?.some(job => {
    const active = ["queued", "running", "retrying"].includes(job.status);
    return replace
      ? job.request.replaceVmId === selection?.id && (active || job.status === "recovery_required")
      : !job.request.replaceVmId && job.request.manifestSha256 === digest && active;
  });

  function change() {
    request.current = null;
    setSubmitError(null);
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy || !valid) return;
    const input = request.current ?? {id: crypto.randomUUID(), manifestSha256: digest, offsite: offsite || undefined,
      ...(replace && replacement ? {replaceVmId: replacement.id, replaceRevision: replacement.revision, confirmName: confirmName.trim()}
        : {name: name.trim(), zfsPoolGuid: pool || undefined, dataStorageId: dataStorageId || undefined}),
      networkVlan: primaryNetwork?.vlan, networkGeneration: primaryNetwork?.generation,
      additionalNetworks: canMapAdapters && sourceAdapters.length ? sourceAdapters.map(({ slot }) => ({
        slot, vlan: adapterSelections[slot]?.vlan ?? 0, generation: adapterSelections[slot]?.generation,
      })) : undefined};
    request.current = input;
    setBusy(true);
    setSubmitError(null);
    try {
      const restored = await api<BackupRestoreJob>(path, "POST", input, csrf);
      request.current = null;
      setJobs(previous => [restored, ...(previous ?? []).filter(job => job.id !== restored.id)].slice(0, 20));
    } catch (error) {
      if (error instanceof RequestError && error.status < 500) {
        request.current = null;
        if (replace) { setConfirmName(""); refreshTarget(); }
        if (error.code === "backup_restore_data_storage_unavailable") refreshTarget();
      }
      setSubmitError(error);
    } finally { setBusy(false); }
  }

  async function resume(job: BackupRestoreJob) {
    if (busy) return;
    setBusy(true);
    setSubmitError(null);
    try {
      await api("/jobs/" + job.id + "/resume-backup-replacement", "POST", {}, csrf);
      setJobs(previous => previous?.map(item => item.id === job.id ? {...item, status: "queued", errorCode: undefined} : item));
    } catch (error) {
      setSubmitError(error);
    } finally {
      setBusy(false);
    }
  }

  const networkOptions = (selection?: RestoreSelection) => <>
    <option value="">{t("Frakoblet", "Disconnected")}</option>
    {isStale(selection) && <option value={restoreNetworkValue(selection)} disabled>{t("Portgruppen er ændret", "Port group changed")}</option>}
    {portGroups.map(group => <option key={group.vlan} value={restoreNetworkValue(group)}>{group.name} · VLAN {group.vlan}</option>)}
  </>;

  return <>
    {canRestore && available && <form className="filters" onSubmit={submit}>
      {(target?.data?.canReplace || replace) && <label>{t("Gendannelsestype", "Restore type")}
        <select value={replace ? "replace" : "new"} disabled={busy} onChange={event => {
          setReplace(event.target.value === "replace"); setSelection(undefined); setConfirmName(""); change();
        }}>
          <option value="new">{t("Gendan som ny VM", "Restore as new VM")}</option>
          <option value="replace" disabled={!target?.data?.canReplace}>{t("Overskriv eksisterende VM", "Replace existing VM")}</option>
        </select>
      </label>}
      {replace ? <>
        <label>{t("Destinations-VM", "Destination VM")}
          <select aria-label={t("Destinations-VM", "Destination VM")} value={selection ? selection.id + "/" + selection.revision : ""} disabled={busy} onChange={event => {
            setSelection(candidates.find(vm => vm.id + "/" + vm.revision === event.target.value));
            setConfirmName(""); change();
          }}>
            <option value="">{t("Vælg en stoppet VM", "Select a stopped VM")}</option>
            {staleVM && <option value={selection.id + "/" + selection.revision} disabled>{t("VM’en er ændret", "VM has changed")}</option>}
            {candidates.map(vm => <option key={vm.id} value={vm.id + "/" + vm.revision}>{vm.name} · {vm.id}</option>)}
          </select>
        </label>
        <button type="button" className="secondary" disabled={busy} onClick={() => {setConfirmName(""); change(); refreshTarget();}}>
          {t("Opdatér destination", "Refresh destination")}
        </button>
        {!candidates.length && <p className="field-note">
          {t("Stop en VM på destinationsværten, og opdatér listen.", "Stop a VM on the destination host, then refresh the list.")}
        </p>}
        {replacement?.zfsPoolGuid && <p className="field-note">
          {t("Systemdisken gendannes på den nuværende OpenZFS-pulje.", "The system disk is restored to its current OpenZFS pool.")}
        </p>}
        {replacement?.mountedDataDisks && <p className="field-note">
          {t("Datadiske beholder lagerplaceringen for deres SCSI-plads. Nye pladser bruger værtens lokale lager.",
            "Data disks keep the storage assigned to their SCSI slot. New slots use local host storage.")}
        </p>}
        {staleVM && <p className="error" role="alert">{t("Vælg destinations-VM’en igen.", "Select the destination VM again.")}</p>}
        {replacement && <label>{t("Bekræft VM-navn", "Confirm VM name")}
          <input aria-label={t("Bekræft VM-navn", "Confirm VM name")} value={confirmName} disabled={busy} maxLength={160} autoComplete="off"
            onChange={event => { setConfirmName(event.target.value); change(); }} />
          <small>{t("Skriv navnet på den valgte VM. Gendannelsen erstatter dens diske og konfiguration.",
            "Type the selected VM name. The restore replaces its disks and configuration.")}</small>
        </label>}
      </> : <label>{t("VM-navn", "VM name")}
        <input aria-label={t("VM-navn", "VM name")} value={name} placeholder={originalName} maxLength={160} disabled={busy}
          onChange={event => { setName(event.target.value); change(); }} />
      </label>}
      {!replace && (pools.length > 0 || pool) && <label>{t("Lager til systemdisk", "System disk storage")}
        <select value={pool} disabled={busy} onChange={event => { setPool(event.target.value); change(); }}>
          <option value="">{t("Lokal QCOW2", "Local QCOW2")}</option>
          {stalePool && <option value={pool} disabled>{t("Valgt OpenZFS-pulje er utilgængelig", "Selected OpenZFS pool is unavailable")}</option>}
          {pools.map(candidate => <option key={candidate.guid} value={candidate.guid}>OpenZFS · {candidate.name}</option>)}
        </select>
        {pool && <small>{t("Firmwaretilstand gemmes på værtens lokale lager.",
          "Firmware state is stored on the host’s local storage.")}</small>}
      </label>}
      {!replace && (dataStorageId || hasDataDisks !== false && dataStores.length > 0) && <label>{t("Lager til datadiske", "Data disk storage")}
        <select value={dataStorageId} disabled={busy} onChange={event => { setDataStorageId(event.target.value); change(); }}>
          <option value="">{t("Værtens lokale lager", "Local host storage")}</option>
          {staleDataStore && <option value={dataStorageId} disabled>{t("Valgt lager er utilgængeligt", "Selected storage is unavailable")}</option>}
          {hasDataDisks !== false && dataStores.map(store => <option key={store.id} value={store.id}>
            {store.name} · {size(store.freeBytes)} {t("ledig", "free")}
          </option>)}
        </select>
        {hasDataDisks === undefined && <small>{t("Kontrollér backup for at se, om gendannelsespunktet indeholder datadiske.",
          "Verify the backup to see whether this recovery point has data disks.")}</small>}
      </label>}
      <label>{sourceAdapters.length ? t("Destinationsnetværk · VIF #0", "Destination network · VIF #0") : t("Destinationsnetværk", "Destination network")}
        <select aria-label={t("Destinationsnetværk", "Destination network")} value={restoreNetworkValue(primaryNetwork)} disabled={busy}
          onChange={event => { setPrimaryNetwork(groupForValue(event.target.value)); change(); }}>
          {networkOptions(primaryNetwork)}
        </select>
      </label>
      {sourceAdapters.length > 0 && <fieldset className="restore-network-fields">
        <legend>{t("Ekstra netkort fra backup", "Additional adapters from backup")}</legend>
        {sourceAdapters.map(adapter => {
          const selection = adapterSelections[adapter.slot];
          return <label key={adapter.slot}>VIF #{adapter.slot} · {t("Kilde", "Source")} {adapter.vlan ? "VLAN " + adapter.vlan : t("Frakoblet", "Disconnected")}
            <select value={restoreNetworkValue(selection)} disabled={!canMapAdapters || busy} onChange={event => {
              const next = groupForValue(event.target.value);
              setAdapterSelections(previous => ({ ...previous, [adapter.slot]: next }));
              change();
            }}>
              {networkOptions(selection)}
            </select>
          </label>;
        })}
        {!canMapAdapters && <p className="field-note">{t("Opdatér værten for at gendanne en VM med ekstra netkort.",
          "Update the host to restore a VM with additional network adapters.")}</p>}
      </fieldset>}
      {staleSelection && <p className="error" role="alert">{t("Vælg destinationsnetværket igen.", "Select the destination network again.")}</p>}
      {stalePool && <p className="error" role="alert">{t("Vælg lager til systemdisken igen.", "Select the system disk storage again.")}</p>}
      {staleDataStore && <>
        <p className="error" role="alert">{t("Vælg lager til datadiskene igen.", "Select the data disk storage again.")}</p>
        <button type="button" className="secondary" disabled={busy} onClick={refreshTarget}>{t("Opdatér lagre", "Refresh storage")}</button>
      </>}
      <button type="submit" className="primary" disabled={!valid || busy || running || !jobs || failure !== null}>
        {replace ? t("Overskriv og gendan", "Replace and restore") : t("Gendan VM", "Restore VM")}
      </button>
    </form>}
    {canRestore && !target && <p className="empty" role="status">{t("Henter lager og netværk på destinationsværten…", "Loading storage and networks on the destination host…")}</p>}
    {target?.data && !available && <p className="empty">{offsite && target.data.available
      ? t("Opdatér destinationsværten for at gendanne en VM fra krypteret backup.", "Update the destination host to restore a VM from encrypted backup.")
      : t("Værten er ikke klar til gendannelse.", "The host is not ready to restore backups.")}</p>}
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
          job.result ? <>{job.result.vmName} · <code>{job.result.vmId}</code>
            {job.result.zfsPoolGuid && <> · OpenZFS · {pools.find(candidate => candidate.guid === job.result?.zfsPoolGuid)?.name ?? job.result.zfsPoolGuid}</>}
            {job.result.dataStorageId && <> · {t("Datadiske", "Data disks")} · {dataStores.find(store => store.id === job.result?.dataStorageId)?.name ?? job.result.dataStorageId}</>}</> :
          job.errorCode ? errorText(new RequestError(409, job.errorCode), t) : "—"}
          {job.request.replaceVmId && job.status === "recovery_required" && target?.data?.canReplace &&
            <button type="button" className="secondary" disabled={busy || !csrf} onClick={() => void resume(job)}>
              {t("Genoptag gendannelse", "Resume restore")}
            </button>}
        </td>
      </tr>)}</tbody>
    </table></div>}
  </>;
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
          {t("Vis gendannelsespunkt", "View recovery point")}</button> <span>
          {job.result.mode && <>{backupModeLabel(job.result.mode, t)} · </>}{size(job.result.storedBytes)}</span></> :
          job.errorCode ? errorText(new RequestError(409, job.errorCode), t) : "—"}</td>
      </tr>)}</tbody>
    </table></div>}
  </section>;
}


type Namespace = {hostId: string; repositoryId: string; userId: string; name: string; level: "reader" | "retention"};

function NamespaceEditor({host, repo, csrf, t}: {host: string; repo: string; csrf: string; t: Translate}) {
  const [revision, refresh] = useState(0);
  const [expanded, expand] = useState(false);
  const [query, search] = useState("");
  const [working, setWorking] = useState(false);
  const [failure, fail] = useState<unknown>();
  const members = useBackupRead<Namespace[]>(expanded ? "/backup-namespaces" : "", revision);
  const directory = useBackupRead<{accounts: {id:string; username?:string; email?:string; active:boolean}[]}>(
    expanded ? "/identity/users?search=" + encodeURIComponent(query.trim()) + "&offset=0" : "", revision);
  const grants = Array.isArray(members?.data) ? members.data.filter(m => m.hostId === host && m.repositoryId === repo) : [];
  async function save(userId:string, level:string) {
    setWorking(true); fail(undefined);
    try {
      await api("/backup-namespaces", "PUT", {hostId:host, repositoryId:repo, userId, level}, csrf);
      refresh(n=>n+1);
    } catch (e) { fail(e); }
    finally { setWorking(false); }
  }
  const problem = failure ?? members?.failure ?? directory?.failure;
  return <details className="panel" onToggle={e=>expand(e.currentTarget.open)}>
    <summary>{t("Adgang til dette backupmål", "Access to this repository")}</summary>
    <p>{t("Opbevaring giver ret til at slette udløbne punkter. Organisationsroller gælder fortsat.", "Retention can delete expired points. Organization roles still apply.")}</p>
    <label>{t("Søg efter konto", "Find account")}<input type="search" value={query} maxLength={160} onChange={e=>search(e.target.value)}/></label>
    {problem != null && <p role="alert">{errorText(problem,t)}</p>}
    {members?.data && directory?.data?.accounts?.map(a=>{
      const level = grants.find(g=>g.userId===a.id)?.level ?? "none";
      return <form className="filters" key={a.id+level} onSubmit={e=>{e.preventDefault(); void save(a.id,String(new FormData(e.currentTarget).get("level")));}}>
        <label>{a.username || a.email || a.id}
          <select name="level" defaultValue={level} disabled={working}>
            <option value="none">{t("Ingen direkte adgang","No direct access")}</option>
            <option value="reader" disabled={!a.active}>{t("Læs katalog","Read catalog")}</option>
            <option value="retention" disabled={!a.active}>{t("Læs og styr opbevaring","Read and manage retention")}</option>
          </select>
        </label>
        <button type="submit" className="secondary" disabled={working}>{t("Gem adgang","Save access")}</button>
      </form>;
    })}
  </details>;
}

export function NamespaceBackups({language,csrf,t}:{language:Language;csrf?:string;t:Translate}) {
  const [revision,refresh] = useState(0);
  const [selection,select] = useState("");
  const [offset,setOffset] = useState(0);
  const memberships = useBackupRead<Namespace[]>("/backup-namespaces",revision);
  const rows = Array.isArray(memberships?.data) ? memberships.data : [];
  const key = (n: Namespace)=>n.hostId+"/"+n.repositoryId;
  const item = rows.find(n=>key(n)===selection) ?? rows[0];
  const base = item ? "/hosts/"+item.hostId+"/backup-repositories/"+item.repositoryId : "";
  const points = useBackupRead<Catalog>(base ? base+"/points?offset="+offset : "",revision);
  const date = new Intl.DateTimeFormat(language==="da"?"da-DK":"en-GB",{dateStyle:"medium",timeStyle:"short"});
  const size = (n?:number)=>n===undefined?"—":(n/2**30).toFixed(1)+" GiB";
  const issue = memberships?.failure ?? points?.failure;
  const reload = ()=>{setOffset(0);refresh(n=>n+1);};
  return <>
    <section className="panel">
      <h2>{t("Mine backupområder","My backup namespaces")}</h2>
      <div className="filters">
        <label>{t("Backupmål","Repository")}
          <select value={item ? key(item) : ""} onChange={e=>{select(e.target.value);setOffset(0);}}>
            {rows.map(n=><option key={key(n)} value={key(n)}>{n.name} · {n.hostId.slice(0,8)} / {n.repositoryId.slice(0,8)}</option>)}
          </select>
        </label>
        <button type="button" className="secondary" onClick={reload}>{t("Opdatér","Refresh")}</button>
      </div>
      {issue != null && <p role="alert">{errorText(issue,t)}</p>}
      {points?.data && <div className="table-wrap"><table className="resource-table">
        <thead><tr><th>VM</th><th>{t("Oprettet","Created")}</th><th>{t("Størrelse","Size")}</th></tr></thead>
        <tbody>{points.data.points?.map(p=><tr key={p.id}><th scope="row">{p.vmName ?? p.vmId ?? p.id}</th>
          <td>{p.createdAt ? date.format(new Date(p.createdAt)) : "—"}</td><td>{size(p.virtualBytes)}</td></tr>)}</tbody>
      </table></div>}
      {points?.data?.points?.length===0 && <p>{t("Ingen gendannelsespunkter","No recovery points")}</p>}
      <Pagination offset={offset} next={points?.data?.nextOffset} onOffset={setOffset} t={t}/>
    </section>
    {item?.level==="retention" && points?.data && <BackupRetention key={base} path={base+"/retention"} available csrf={csrf}
      date={date} size={size} t={t} onCatalogChanged={reload}/>}
  </>;
}
