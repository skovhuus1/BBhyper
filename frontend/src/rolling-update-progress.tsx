import { RequestError, type RollingUpdateJob } from "./api";
import { bootHealthReason } from "./boot-update-health";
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

export function rollingUpdateActive(job: RollingUpdateJob) {
  return ["queued", "running", "retrying"].includes(job.status);
}

export function RollingUpdateProgress({ job, t, openJob, checkReason }: {
  job: RollingUpdateJob; t: Translate; openJob?: (id: string) => void; checkReason?: (code: string) => string | undefined;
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
        return <li key={host.id} className="rolling-update-host-progress">
          <div className="rolling-update-progress-header">
            <div><strong>{host.name}</strong> <span className="muted">{host.targetVersion}</span></div>
            <span className="status" data-state={step?.phase === "completed" ? "online" : paused ? "stopped" : undefined}>
              {paused ? step ? t("Kræver kontrol", "Needs attention") : t("Afventer", "Waiting") :
                phase ? t(...phase) : t("Afventer", "Waiting")}
            </span>
          </div>
          {reasonRows.length > 0 && <ul className="rolling-update-problems">{reasonRows.map(row => {
            const code = row.code!;
            return <li key={row.id}>{checkReason?.(code) ?? bootHealthReason(code, t) ?? errorText(new RequestError(409, code), t)}
              {!!row.affected?.length && <small className="muted">{row.affected.join(", ")}</small>}
            </li>;
          })}</ul>}
        </li>;
      })}
    </ol>
  </section>;
}
