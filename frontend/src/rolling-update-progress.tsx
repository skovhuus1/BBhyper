import { RequestError, type RollingUpdateJob } from "./api";
import { bootHealthCheckLabel, bootHealthReason } from "./boot-update-health";
import { errorText, type Translate } from "./i18n";

const phases: Record<string, [string, string]> = {
  preflight: ["Kontrollerer værten", "Checking the host"],
  maintenance: ["Aktiverer vedligeholdelse", "Entering maintenance"],
  evacuation: ["Flytter gæster", "Moving workloads"],
  schedule: ["Klargør næste opstart", "Preparing the next boot"],
  reboot: ["Godkender genstart", "Authorizing the reboot"],
  health: ["Afventer opstart og efterkontrol", "Waiting for reboot and health checks"],
  completed: ["Opdateret og klar", "Updated and ready"],
};

const checks: Record<string, [string, string]> = {
  host: ["Vært og opstart", "Host and boot"],
  quorum: ["Quorum efter genstart", "Quorum during reboot"],
  hardware: ["Diskhardware", "Disk hardware"],
  storage: ["Lagerredundans", "Storage redundancy"],
  version: ["Signeret versionsplan", "Signed update plan"],
  reserve: ["HA-reserve", "HA reserve"],
  backup: ["Afprøvet backup", "Tested backup"],
  guests: ["Flytning af gæster", "Guest migration"],
};

const reasons: Record<string, [string, string]> = {
  host_unreachable: ["Værtsagenten kunne ikke læses.", "The host agent could not be contacted."],
  boot_unconfirmed: ["Quorum har ikke bekræftet denne værts aktuelle opstart.", "Quorum has not confirmed this host’s current boot."],
  placement_paused: ["Værten tager allerede ikke imod nye placeringer.", "The host is already paused for new placements."],
  rolling_update_placement_changed: ["Værtens vedligeholdelsestilstand er ændret. Kontrollér placeringen, før du starter igen.", "The host’s maintenance state changed. Check its placement before starting again."],
  quorum_unconfirmed: ["Klyngens aktuelle medlemskab og leder kunne ikke verificeres.", "Current cluster membership and leader could not be verified."],
  quorum_voters_unidentified: ["Mindst én quorumstemme kan ikke knyttes til en værtsidentitet.", "At least one vote could not be tied to a host identity."],
  quorum_votes_insufficient: ["Genstarten vil efterlade for få bekræftede stemmer.", "Rebooting would leave too few confirmed votes."],
  smart_unconfirmed: ["Der mangler aktuel SMART-status.", "Current SMART status is unavailable."],
  smart_failed: ["En fysisk disk rapporterer SMART-fejl.", "A physical disk reports a SMART failure."],
  storage_unconfirmed: ["OpenZFS-lagerstatus kunne ikke bekræftes.", "OpenZFS storage status could not be verified."],
  storage_redundancy_unconfirmed: ["Redundans eller en sund pulje kunne ikke bekræftes.", "Redundancy or a healthy pool could not be verified."],
  boot_update_unavailable: ["Værten understøtter ikke den krævede opstartopdatering.", "The host does not support the required boot update."],
  boot_update_busy: ["En tidligere opstartopdatering kræver handling.", "A previous boot update needs attention."],
  package_not_prepared: ["Klargør denne pakke til værtens nuværende version.", "Prepare this package for the host’s current version."],
  package_plan_changed: ["Den signerede opdateringsplan skal kontrolleres og klargøres igen.", "Check and prepare the signed update plan again."],
  package_config_review: ["En konfigurationsændring kræver gennemgang og særskilt godkendelse.", "A configuration change requires review and separate approval."],
  ha_reserve_unconfirmed: ["Værtens HA-kapacitet kunne ikke verificeres.", "The host’s HA capacity could not be verified."],
  ha_reserve_insufficient: ["Den konfigurerede HA-reserve dækker ikke de krævede udfald.", "The configured HA reserve does not cover the required failures."],
  ha_reserve_hosts_unavailable: ["En vært i HA-reserven er utilgængelig eller sat på pause.", "A host in the HA reserve is unavailable or paused."],
  backup_catalog_unconfirmed: ["Backupkataloget kunne ikke læses.", "The backup catalog could not be read."],
  backup_restore_unconfirmed: ["Der mangler en bestået gendannelsesprøve for en tilgængelig backup.", "An available backup is missing a successful restore test."],
  evacuation_inventory_unavailable: ["De aktive gæster kunne ikke verificeres.", "Active workloads could not be verified."],
  evacuation_guest_blocked: ["En aktiv gæst har intet bekræftet flyttemål.", "An active workload has no verified destination."],
};

export function rollingUpdateCheckLabel(id: string, t: Translate, afterBoot = false) {
  const label = checks[id];
  return (afterBoot ? bootHealthCheckLabel(id, t) : undefined) ?? (label ? t(...label) : id);
}

export function rollingUpdateCheckReason(code: string, t: Translate) {
  const reason = reasons[code];
  return reason ? t(...reason) : bootHealthReason(code, t);
}

export function rollingUpdateActive(job: RollingUpdateJob) {
  return ["queued", "running", "retrying"].includes(job.status);
}

export function RollingUpdateProgress({ job, t, openJob, openChildJob = openJob }: {
  job: RollingUpdateJob; t: Translate; openJob?: (id: string) => void; openChildJob?: (id: string) => void;
}) {
  const active = rollingUpdateActive(job);
  const hosts = job.request.plan.hosts;
  const current = job.result?.hosts ?? [];
  const byID = new Map(current.map(row => [row.id, row]));
  const completed = current.filter(host => host.phase === "completed").length;
  const status = job.status === "completed" ? t("Klyngeopdateringen er fuldført.", "Cluster update completed.") :
    active ? t("Klyngeopdateringen er i gang.", "Cluster update is in progress.") :
      t("Klyngeopdateringen er stoppet.", "Cluster update stopped.");

  return <section className="rolling-update-progress" aria-label={t("Opdateringsforløb", "Update progress")}>
    <div className="rolling-update-progress-header">
      <div role="status"><strong>{status}</strong>
        <p>{completed} / {hosts.length} {t("værter klar", "hosts ready")}</p>
        {!active && job.errorCode && <p className="error">{errorText(new RequestError(409, job.errorCode), t)}</p>}
      </div>
      {openJob && <button className="secondary" type="button" onClick={() => openJob(job.id)}>{t("Se opgave", "View task")}</button>}
    </div>
    <ol className="rolling-update-hosts">
      {hosts.map(host => {
        const step = byID.get(host.id);
        const phase = step && phases[step.phase];
        const paused = step?.phase !== "completed" && !active;
        const reasonRows = step?.checks?.filter(row => row.code) ?? [];
        const child = step?.rebootJobId ? { id: step.rebootJobId, label: t("Se genstart", "View reboot") } :
          step?.scheduleJobId ? { id: step.scheduleJobId, label: t("Se opstartsplan", "View boot plan") } :
            step?.evacuationJobId ? { id: step.evacuationJobId, label: t("Se evakuering", "View evacuation") } : undefined;
        return <li key={host.id} className="rolling-update-host-progress">
          <div className="rolling-update-progress-header">
            <div><strong>{host.name}</strong> <span className="muted">{host.targetVersion}</span></div>
            <span className="status" data-state={step?.phase === "completed" ? "online" : paused && step ? "offline" : undefined}>
              {paused ? step ? t("Kræver kontrol", "Needs attention") : t("Afventer", "Waiting") :
                phase ? t(...phase) : t("Afventer", "Waiting")}
            </span>
          </div>
          {reasonRows.length > 0 && <ul className="rolling-update-problems">{reasonRows.map(row => {
            const code = row.code!;
            const reason = rollingUpdateCheckReason(code, t);
            return <li key={row.id}><strong>{rollingUpdateCheckLabel(row.id, t, step?.phase === "health")}</strong>
              <span>{reason ?? t("Kontrollen kunne ikke bekræftes.", "The check could not be verified.")}</span>
              {!!row.affected?.length && <small className="muted">{row.affected.join(", ")}</small>}
              {!reason && <small className="muted">{code}</small>}
            </li>;
          })}</ul>}
          {child && openChildJob && step?.phase !== "completed" && <button className="secondary rolling-update-child" type="button"
            onClick={() => openChildJob(child.id)}>{child.label}</button>}
        </li>;
      })}
    </ol>
  </section>;
}
