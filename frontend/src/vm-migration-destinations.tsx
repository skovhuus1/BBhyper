import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type LiveMigrationDestination, type LiveMigrationDestinationView, type VMLiveMigrationJob } from "./api";
import { errorText, type Translate } from "./i18n";
import { VMOwnershipRegistration } from "./vm-ownership-registration";

const reasons: Record<string, [string, string]> = {
  source_unreachable: ["Kildeværtens VM-status er utilgængelig.", "The source host’s VM status is unavailable."],
  vm_not_running: ["VM’en skal køre for at se flyttemål.", "The VM must be running to view migration destinations."],
  vm_definition_unavailable: ["VM-konfigurationen kunne ikke læses.", "The VM configuration could not be read."],
  quorum_unconfigured: ["Klyngen mangler quorumadgang til liveflytning.", "The cluster needs quorum access for live migration."],
  quorum_unavailable: ["Klyngen kunne ikke bekræfte værterne. Opdatér status.", "The cluster could not confirm the hosts. Refresh the status."],
  vm_ownership_unregistered: ["Klyngen har endnu ingen registreret ejer for VM’en.", "The cluster has no registered owner for this VM yet."],
  vm_owner_changed: ["Klyngen har registreret en anden kildevært. Opdatér status.", "The cluster has registered a different source host. Refresh the status."],
  vm_handoff_pending: ["Der er allerede reserveret en flytning af VM’en.", "A move is already reserved for this VM."],
  source_boot_unconfirmed: ["Klyngen har endnu ikke bekræftet kildeværtens opstart.", "The cluster has yet to confirm the source host’s boot."],
  host_unreachable: ["Værten kan ikke kontaktes", "Host unreachable"],
  compute_unavailable: ["KVM eller QEMU er utilgængelig", "KVM or QEMU unavailable"],
  host_boot_unconfirmed: ["Afventer bekræftelse fra klyngen", "Waiting for cluster confirmation"],
  host_placement_paused: ["Værten tager ikke imod nye klynge-VM’er.", "The host is not accepting new cluster VMs."],
  cluster_confirmed: ["Klar til kontrol", "Ready to check"],
  storage_network_confirmed: ["Systemdisken og VM’ens portgrupper er bekræftet.", "The system disk and the VM’s port groups are confirmed."],
  cpu_storage_network_confirmed: ["CPU, systemdisk og netværk er bekræftet.", "CPU, system disk and network are confirmed."],
  migration_checks_confirmed: ["Klar til flytning", "Ready to migrate"],
  inspection_migration_network_incompatible: ["Værterne skal have samme VLAN, MTU og adressefamilie på migrationsnettet.", "The hosts need the same VLAN, MTU and address family on the migration network."],
  inspection_migration_network_unverified: ["Migrationsforbindelsen kunne ikke kontrolleres.", "The migration connection could not be checked."],
  source_inspection_unavailable: ["Kildeværten kunne ikke kontrollere den kørende VM.", "The source host could not inspect the running VM."],
  destination_inspection_unavailable: ["Destinationsværten kunne ikke udføre kontrollen.", "The destination host could not complete the check."],
  inspection_disk_unavailable: ["Den oprindelige OpenZFS-systemdisk kunne ikke verificeres.", "The original OpenZFS system disk could not be verified."],
  inspection_guest_network_unavailable: ["En af VM’ens portgrupper mangler eller er ændret.", "One of the VM’s port groups is missing or has changed."],
  inspection_unsupported_vm: ["Installationsmediet eller firmwareindstillingerne forhindrer liveflytning.", "The installation media or firmware settings prevent live migration."],
  inspection_definition_conflict: ["Destinationsværten har en anden konfiguration for samme VM.", "The destination host has a different configuration for this VM."],
  inspection_destination_busy: ["Destinationsværten har allerede lokal tilstand for denne VM.", "The destination host already has local state for this VM."],
  inspection_ownership_changed: ["VM’ens ejerskab eller en værts opstart er ændret. Opdatér status.", "The VM ownership or a host boot changed. Refresh the status."],
  inspection_source_not_ready: ["Kildeværten kunne ikke bekræfte den kørende VM.", "The source host could not confirm the running VM."],
};

type Inspection = LiveMigrationDestination | { error: unknown };
type Move = { id: string; target: string; reviewRevision: string } & (
  { state: "confirm" | "submitting" | "queued" } | { state: "failed"; error: unknown }
);

export function migrationReason(status: string, t: Translate) {
  return reasons[status] ? t(...reasons[status]) : errorText(new RequestError(409, status), t);
}

export function VMMigrationDestinations({ host, vm, t, csrf, canRegister, openJob }: {
  host: string; vm: string; t: Translate; csrf?: string; canRegister?: boolean; openJob?: (id: string) => void;
}) {
  const [revision, setRevision] = useState(0);
  const [report, setReport] = useState<LiveMigrationDestinationView>();
  const [failure, setFailure] = useState<unknown>(null);
  const [checking, setChecking] = useState<string>();
  const [inspections, setInspections] = useState(() => new Map<string, Inspection>());
  const [move, setMove] = useState<Move>();
  const moveOpener = useRef<HTMLButtonElement>(null);
  const path = "/hosts/" + encodeURIComponent(host) + "/vms/" + encodeURIComponent(vm) + "/live-migration-destinations";

  useEffect(() => {
    const request = new AbortController();
    api<LiveMigrationDestinationView>(path, "GET", undefined, undefined, { signal: request.signal })
      .then(result => { if (!request.signal.aborted) setReport(result); })
      .catch(error => { if (!request.signal.aborted) setFailure(error); });
    return () => request.abort();
  }, [path, revision]);

  useEffect(() => {
    if (!checking) return;
    const id = checking;
    const request = new AbortController();
    function finish(inspection: Inspection) {
      if (request.signal.aborted) return;
      setInspections(previous => new Map(previous).set(id, inspection));
      setChecking(undefined);
    }
    api<LiveMigrationDestination>(path + "/" + encodeURIComponent(id), "GET", undefined, undefined, { signal: request.signal })
      .then(result => {
        if (result.id === id) finish(result);
        else finish({ error: new RequestError(502, "live_migration_unavailable") });
      }, error => finish({ error }));
    return () => request.abort();
  }, [path, checking]);

  function refresh() {
    setReport(undefined);
    setFailure(null);
    setChecking(undefined);
    setInspections(new Map());
    setMove(undefined);
    setRevision(value => value + 1);
  }

  const reason = (status: string) => migrationReason(status, t);
  const submissionError = (error: unknown) => error instanceof RequestError && reasons[error.code] ? reason(error.code) : errorText(error, t);
  const submitting = move?.state === "submitting";
  const queued = move?.state === "queued";
  const mustRecheck = move?.state === "failed" && move.error instanceof RequestError && [400, 404, 409].includes(move.error.status);

  function checkTarget(id: string) {
    setMove(undefined);
    setInspections(previous => {
      const current = new Map(previous);
      current.delete(id);
      return current;
    });
    setChecking(id);
  }

  function closeConfirmation() {
    setMove(undefined);
    requestAnimationFrame(() => moveOpener.current?.focus());
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!csrf || !move || submitting || queued || mustRecheck) return;
    setMove({ ...move, state: "submitting" });
    try {
      const job = await api<VMLiveMigrationJob>("/vms/" + encodeURIComponent(vm) + "/migrate", "POST", {
        id: move.id, sourceHostId: host, destinationHostId: move.target, reviewRevision: move.reviewRevision,
      }, csrf);
      if (job.id !== move.id || job.kind !== "vm.host.live_migrate") throw new RequestError(502, "live_migration_unavailable");
      setMove({ ...move, state: "queued" });
      openJob?.(job.id);
    } catch (error) {
      setMove({ ...move, state: "failed", error });
    }
  }

  const loading = !report && failure === null;
  const showRegistration = canRegister && (report?.sourceIssue === "vm_not_running" || report?.sourceIssue === "vm_ownership_unregistered");
  return <>
    <div className="vm-migration-toolbar">
      {report && !report.sourceIssue && report.destinations.length > 0 && <p className="field-note">
        {t("Kontrollér en vært for at se, om VM’en kan flyttes dertil.", "Check a host to see if the VM can move there.")}
      </p>}
      <button type="button" className="secondary" disabled={loading || submitting || queued} onClick={refresh}>{t("Opdatér status", "Refresh status")}</button>
    </div>
    {loading && <p role="status" className="muted">{t("Henter værterne i klyngen…", "Loading the cluster hosts…")}</p>}
    {failure !== null && <p role="alert" className="error">{errorText(failure, t)}</p>}
    {showRegistration ? <VMOwnershipRegistration key={revision} host={host} vm={vm} t={t} csrf={csrf} openJob={openJob} /> :
      report?.sourceIssue && <p role="status">{reason(report.sourceIssue)}</p>}
    {report && !report.sourceIssue && (report.destinations.length ? <ul className="vm-migration-hosts">
      {report.destinations.map(host => {
        const inspection = inspections.get(host.id);
        const busy = checking === host.id;
        const status = inspection && "status" in inspection ? inspection.status : undefined;
        const reviewRevision = inspection && "reviewRevision" in inspection ? inspection.reviewRevision : undefined;
        const diskPool = inspection && "diskPool" in inspection ? inspection.diskPool : undefined;
        const cpuConfirmed = status === "cpu_storage_network_confirmed";
        const checksPassed = status === "migration_checks_confirmed";
        const success = cpuConfirmed || status === "storage_network_confirmed" || checksPassed;
        const selected = move?.target === host.id;
        const requestFailed = inspection && "error" in inspection;
        return <li key={host.id} className="vm-migration-host">
          <strong>{host.name}</strong>
          <div className="vm-migration-result" role={requestFailed && !busy ? "alert" : "status"}>
            <span className="status" data-state={busy ? "unknown" : success ? "online" : inspection ? "offline" : "unknown"}>
              <i aria-hidden="true" />{busy ? t("Kontrollerer VM’en på de to værter…", "Checking the VM on both hosts…") :
                inspection ? "error" in inspection ? errorText(inspection.error, t) : reason(inspection.status) : reason(host.status)}
            </span>
            {checksPassed && diskPool && <small className="muted">
              {t(`Systemdisken kopieres til ${diskPool}.`, `The system disk will be copied to ${diskPool}.`)}
            </small>}
            {success && !busy && status !== "migration_checks_confirmed" && <small className="muted">{cpuConfirmed ?
              t("Vælg en forbindelse for begge værter under Netværk → Migrationsnet.", "Select an interface for each host under Networks → Migration network.") :
              t("CPU og migrationsforbindelse afventer kontrol.", "CPU and the migration connection still need to be checked.")}</small>}
          </div>
          {host.status === "cluster_confirmed" && (checksPassed && reviewRevision && csrf && !(selected && mustRecheck) ?
            <button type="button" className="primary" disabled={Boolean(checking) || submitting || queued || selected}
              data-confirming={selected || undefined}
              aria-label={t("Flyt hertil", "Move here") + " · " + host.name}
              onClick={event => {
                moveOpener.current = event.currentTarget;
                setMove({ id: crypto.randomUUID(), target: host.id, reviewRevision, state: "confirm" });
              }}>
              {t("Flyt hertil", "Move here")}
            </button> : <button className="secondary" type="button"
              aria-label={t("Kontrollér", "Check") + " " + host.name} aria-disabled={Boolean(checking) || submitting || queued}
              onClick={() => { if (!checking && !submitting && !queued) checkTarget(host.id); }}>{t("Kontrollér", "Check")}</button>)}
          {selected && (queued ? <div className="vm-migration-confirm">
            <p role="status">{t("Flytningen er sat i kø.", "The migration is queued.")}</p>
            {openJob && <button className="secondary" type="button" onClick={() => openJob(move.id)}>{t("Se opgave", "View job")}</button>}
          </div> : <form className="vm-migration-confirm" onSubmit={submit}
            aria-label={t("Bekræft flytning", "Confirm migration")}>
            <p>{t(`Flyt den kørende VM til ${host.name}?`, `Move the running VM to ${host.name}?`)}</p>
            {move.state === "failed" && <p className="error" role="alert">{submissionError(move.error)}</p>}
            <div className="vm-migration-confirm-actions">
              <button type="button" className="secondary" disabled={submitting} onClick={closeConfirmation}>{t("Tilbage", "Back")}</button>
              {mustRecheck ? <button className="primary" type="button" onClick={() => checkTarget(host.id)}>{t("Kontrollér igen", "Check again")}</button> :
                <button className="primary" type="submit" disabled={submitting} autoFocus>
                  {submitting ? t("Opretter flytteopgaven…", "Queuing the migration…") :
                    move.state === "failed" ? t("Prøv igen", "Try again") : t("Flyt VM", "Move VM")}
                </button>}
            </div>
          </form>)}
        </li>;
      })}
    </ul> : <p>{t("Der er ingen andre registrerede værter.", "There are no other registered hosts.")}</p>)}
  </>;
}
