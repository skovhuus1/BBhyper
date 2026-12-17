import { StudioExplorer } from "./studio-explorer";
import { PageSections, PageSummary } from "./page-summary";
import { useEffect, useId, useRef, useState } from "react";
import { api, type Host, type QuorumRecovery, type QuorumRecoveryVM, type Resource } from "./api";
import { errorText, type Language, type Translate } from "./i18n";
import RecoveryDisks from "./recovery-disks";
import { ReplicaExercises } from "./replica-exercises";
import { RecoveryPlans } from "./recovery-plans";

const states: Record<QuorumRecoveryVM["state"], [string, string, string]> = {
  "awaiting-recovery": ["Afventer genregistrering", "Awaiting registration", "unknown"],
  "awaiting-verification": ["Afventer kontrol", "Awaiting verification", "unknown"],
  "restart-held": ["Spærret ved genstart", "Held for restart", "unavailable"],
  "verified": ["Verificeret", "Verified", "available"],
};
const messages: Record<"inactive" | "unconfigured" | "importing" | "administrator-required", [string, string]> = {
  inactive: ["Ingen aktiv klyngegendannelse.", "No active quorum recovery."],
  unconfigured: ["Vælg en vært, der er tilmeldt klyngens quorum.", "Select a host enrolled in the cluster quorum."],
  importing: ["Quorum indlæser ejerskabsdata. Opdatér status, når importen er færdig.", "Quorum is importing ownership records. Refresh the status when the import completes."],
  "administrator-required": ["Vælg en vært med quorumadministration for at se VM’ernes status.", "Select a quorum administration host to see the VMs' status."],
};
const pageSize = 25;

export default function RecoveryCenter({ hosts, resources, loaded, canReadQuorum, canReadDisks, language, t, csrf, recoveryCSRF,
  canExerciseReplicas, canScheduleReplication, showExerciseJob, onQueued }: {
  hosts: Host[]; resources: Resource[]; loaded: boolean; canReadQuorum: boolean; canReadDisks: boolean; language: Language; t: Translate; csrf?: string;
  recoveryCSRF?: string; canExerciseReplicas: boolean; canScheduleReplication: boolean; showExerciseJob?: (jobId: string) => void; onQueued: (jobId: string) => void;
}) {
  const hostPicker = useId();
  const [selected, setSelected] = useState("");
  const showHostTools = canReadQuorum || canReadDisks;
  const host = showHostTools ? hosts.find(item => item.id === selected) ?? hosts.find(item => item.status === "reachable") ?? hosts[0] : undefined;
  const format = new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB", { maximumFractionDigits: 1 });
  return <>
    <header className="page-heading recovery-heading">
      <div><h1>{t("Gendannelsescenter", "Recovery Center")}</h1>
        <p>{canExerciseReplicas ? t("Afprøv gendannelse fra bekræftede replikapunkter.",
          "Exercise recovery from confirmed replica points.") : t("Kontrollér ejerskab og find bevarede VM-diske efter et driftsudfald.",
          "Verify ownership and locate retained VM disks after an outage.")}</p></div>
      {host && <div className="recovery-host-picker">
        <label htmlFor={hostPicker}>{t("Aflæs fra vært", "Observe from host")}</label>
        <select id={hostPicker} value={host.id} onChange={event => setSelected(event.currentTarget.value)}>
          {hosts.map(item => <option key={item.id} value={item.id}>{item.name} · {item.datacenter}</option>)}
        </select>
      </div>}
    </header>
    {(host || canExerciseReplicas) && <PageSections label={t("Gendannelsesafsnit", "Recovery sections")} items={[
      ...(canExerciseReplicas ? [{ id: "recovery-plans", label: t("Gendannelsesplaner", "Recovery plans") }] : []),
      ...(canExerciseReplicas ? [{ id: "recovery-replica-exercises", label: t("Isolerede replikaøvelser", "Isolated replica exercises") }] : []),
      ...(host && canReadQuorum ? [{ id: "recovery-quorum", label: t("Ejerskab og quorum", "Ownership and quorum") }] : []),
      ...(canReadDisks && host?.capabilities.recoveryDiskInventory ? [{ id: "recovery-retained-disks", label: t("Bevarede diske", "Retained disks") }] : []),
    ]} />}
    {canExerciseReplicas && <>
      <RecoveryPlans csrf={csrf} showJob={showExerciseJob} hosts={hosts} resources={resources} canScheduleReplication={canScheduleReplication} t={t} />
      <ReplicaExercises csrf={csrf} showJob={showExerciseJob} t={t} />
    </>}
    {host && <PageSummary label={t("Gendannelsesoverblik", "Recovery overview")} items={[
      {label:t("Aktiv vært", "Selected host"), value:host.name, icon:"host"},
      {label:t("Værtsforbindelse", "Host connection"), value:host.status === "reachable" ? t("Forbundet", "Reachable") : t("Utilgængelig", "Unreachable"), icon:"pulse"},
      {label:t("Diskgenfinding", "Disk discovery"), value:host.capabilities.recoveryDiskInventory ? t("Understøttet", "Supported") : t("Utilgængelig", "Unavailable"), icon:"storage"},
    ]} />}
    {showHostTools && !host && <p className="empty" role="status">{loaded ?
      t("Tilslut en vært for at læse gendannelsesstatus.", "Connect a host to read recovery status.") :
      t("Henter værter…", "Loading hosts…")}</p>}
    {host && canReadQuorum && <div className="page-section-target" tabIndex={-1} id="recovery-quorum">
      <RecoveryQuorumStatus key={host.id + "/" + host.status} host={host} language={language} t={t} csrf={csrf} />
    </div>}
    {host && canReadDisks && host.capabilities.recoveryDiskInventory && <section className="surface page-section-target" tabIndex={-1} id="recovery-retained-disks">
      <RecoveryDisks key={host.id} hostId={host.id} current={host.status === "reachable"}
        capacity={bytes => bytes === undefined ? "—" : format.format(bytes / 2 ** 30) + " GiB"} t={t}
        analysisCSRF={host.capabilities.recoveryDiskAnalysis ? csrf : undefined}
        fileCSRF={host.capabilities.recoveryDiskFileBrowse ? csrf : undefined}
        canDownloadFiles={host.capabilities.recoveryDiskFileDownload}
        csrf={host.capabilities.recoveryDiskImport ? recoveryCSRF : undefined}
        uefi={host.capabilities.guestFirmware?.uefi === true} onQueued={onQueued} />
    </section>}
    {host && canReadDisks && !canReadQuorum && !host.capabilities.recoveryDiskInventory &&
      <p className="empty" role="status">{t("Vælg en virtualiseringsvært med diskgenfinding.", "Select a virtualization host that supports disk discovery.")}</p>}
  </>;
}

type Read = { status: "loading" } | { status: "ready"; report: QuorumRecovery } | { status: "failed"; error: unknown };

function RecoveryQuorumStatus({ host, language, t, csrf }: { host: Host; language: Language; t: Translate; csrf?: string }) {
  const heading = useId();
  const [version, setVersion] = useState(0);
  const [read, setRead] = useState<Read>({ status: "loading" });
  const [page, setPage] = useState(0);
  const [checking, setChecking] = useState("");
  const [notice, setNotice] = useState<{ ok: true; name: string } | { ok: false; error: unknown }>();
  const verification = useRef<AbortController>(null);
  const reachable = host.status === "reachable";
  useEffect(() => {
    if (!reachable) return;
    const controller = new AbortController();
    void api<QuorumRecovery>(`/hosts/${encodeURIComponent(host.id)}/quorum-recovery`, "GET", undefined, undefined, { signal: controller.signal }).then(
      report => { if (!controller.signal.aborted) setRead({ status: "ready", report }); },
      error => { if (!controller.signal.aborted) setRead({ status: "failed", error }); },
    );
    return () => controller.abort();
  }, [host.id, reachable, version]);
  useEffect(() => () => verification.current?.abort(), []);
  const report = reachable && read.status === "ready" ? read.report : undefined;
  const refresh = () => { setRead({ status: "loading" }); setVersion(value => value + 1); };

  async function verify(vm: QuorumRecoveryVM) {
    if (!csrf || !vm.canVerify || !vm.ownerHostId || !report?.clusterId || verification.current) return;
    const request = new AbortController();
    verification.current = request;
    setChecking(vm.vmId);
    setNotice(undefined);
    try {
      await api(`/hosts/${encodeURIComponent(vm.ownerHostId)}/quorum-recovery/verify`, "POST",
        { clusterId: report.clusterId, vmId: vm.vmId }, csrf, { signal: request.signal });
      if (!request.signal.aborted) {
        setNotice({ ok: true, name: vm.name || vm.vmId });
        refresh();
      }
    } catch (error) {
      if (!request.signal.aborted) setNotice({ ok: false, error });
    } finally {
      if (verification.current === request) {
        verification.current = null;
        if (!request.signal.aborted) setChecking("");
      }
    }
  }

  return <section className="surface" aria-labelledby={heading}>
    <header className="section-heading quorum-status-heading">
      <h2 id={heading}>{t("Klyngegendannelse", "Quorum recovery")}</h2>
      <button type="button" className="secondary" disabled={!reachable || read.status === "loading" || !!checking} onClick={() => {
        setNotice(undefined);
        refresh();
      }}>{t("Opdatér status", "Refresh status")}</button>
    </header>
    {!reachable && <p className="empty" role="status">{t("Værten er utilgængelig. Vælg en anden vært.", "This host is unreachable. Select another host.")}</p>}
    {reachable && read.status === "loading" && <p className="empty" role="status">{t("Henter gendannelsesstatus…", "Reading recovery status…")}</p>}
    {reachable && read.status === "failed" && <p className="error" role="alert">{errorText(read.error, t)}</p>}
    {notice && (notice.ok ? <p className="empty" role="status">{t("Kontrol gemt for", "Verification saved for")} {notice.name}</p> :
      <p className="error" role="alert">{errorText(notice.error, t)}</p>)}
    {report && report.state in messages && <p className="empty" role="status">{t(...messages[report.state as keyof typeof messages])}</p>}
    {report && (report.state === "recovering" || report.state === "finalizing") &&
      <RecoveryReport report={report} page={page} onPage={setPage} verifying={checking} canVerify={!!csrf}
        verify={verify} language={language} t={t} />}
  </section>;
}

function RecoveryReport({ report, page, onPage, verifying, canVerify, verify, language, t }: {
  report: QuorumRecovery; page: number; onPage: (value: number) => void; verifying: string; canVerify: boolean;
  verify: (item: QuorumRecoveryVM) => Promise<void>; language: Language; t: Translate;
}) {
  const first = Math.min(page * pageSize, Math.max(0, Math.ceil(report.vms.length / pageSize) - 1) * pageSize);
  const date = new Intl.DateTimeFormat(language === "da" ? "da-DK" : "en-GB", { dateStyle: "short", timeStyle: "short" });
  const localTime = (value: string) => {
    const time = new Date(value);
    return Number.isNaN(time.getTime()) ? null : <time dateTime={value}>{date.format(time)}</time>;
  };
  return <>
    <div className="quorum-summary" aria-live="polite">
      <p><strong>{report.verified} / {report.total} {t("VM’er verificeret", "VMs verified")}</strong></p>
      {report.state === "finalizing" ? <p>{report.staged} / {report.total} {t("ejerskabsregistre klargjort", "ownership records staged")}</p> :
        report.verified === report.total ? <p>{t("Alle kontroller er registreret. Afslut gendannelsen på quorumværten med en frisk isoleringskvittering.",
          "All verifications are recorded. Finalize recovery on the quorum host with a fresh isolation receipt.")}</p> : null}
      {report.unlisted > 0 && <p className="muted">{report.unlisted} {t("VM’er uden registrering i organisationens inventar vises kun i optællingen.", "VMs absent from the organization’s inventory are included in totals only.")}</p>}
    </div>
    <StudioExplorer label={t("Gendannelseskort","Recovery map")} t={t} entries={report.vms.slice(first,first+pageSize).map(vm=>{
      const [da,en]=states[vm.state];
      return {id:vm.vmId,title:vm.name||vm.vmId,note:t(da,en),icon:"vm",
        path:[{label:t("Ejer","Owner"),value:vm.ownerName},{label:"Status",value:t(da,en)},
          {label:t("Kontrolleret","Verified"),value:vm.verifiedAt?localTime(vm.verifiedAt):"—"}]};
    })}/>
    {report.vms.length > 0 && <div className="table-wrap">
      <table className="resource-table quorum-recovery-table" aria-label={t("Status for gendannede VM’er", "Recovered VM status")}>
        <thead><tr><th scope="col">VM</th><th scope="col">{t("Ejer", "Owner")}</th>
          <th scope="col">{t("Status", "Status")}</th>{canVerify && <th scope="col">{t("Kontrol", "Verification")}</th>}</tr></thead>
        <tbody>{report.vms.slice(first, first + pageSize).map(vm => {
          const [da, en, tone] = states[vm.state];
          const name = vm.name || vm.vmId;
          const ready = canVerify && report.state === "recovering" && vm.canVerify;
          return <tr key={vm.vmId}>
            <th scope="row" className="digest">{name}</th>
            <td>{vm.ownerName || "—"}</td>
            <td><span className="status" data-state={tone}>{t(da, en)}</span>
              {vm.verifiedAt && <small>{localTime(vm.verifiedAt)}</small>}</td>
            {canVerify && <td>{ready ? <button className="secondary" type="button" disabled={!!verifying}
              aria-label={t("Kontrollér ", "Verify ") + name} onClick={() => void verify(vm)}>
              {verifying === vm.vmId ? t("Kontrollerer…", "Verifying…") :
                vm.state === "verified" ? t("Kontrollér igen", "Verify again") : t("Kontrollér VM", "Verify VM")}
            </button> : vm.state === "awaiting-verification" && report.state === "recovering" ?
              t("Afventer værten", "Waiting for host") : "—"}</td>}
          </tr>;
        })}</tbody>
      </table>
    </div>}
    {report.vms.length > pageSize && <div className="filters">
      <button className="secondary" disabled={first === 0} onClick={() => onPage(first / pageSize - 1)}>{t("Forrige side", "Previous page")}</button>
      <button className="secondary" disabled={first + pageSize >= report.vms.length} onClick={() => onPage(first / pageSize + 1)}>{t("Næste side", "Next page")}</button>
    </div>}
  </>;
}
