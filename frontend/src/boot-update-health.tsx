import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { errorText, type Translate } from "./i18n";

type Report = {
  operationId: string;
  state: "waiting" | "ready" | "needs_attention";
  version?: string;
  kernel?: string;
  previousKernel?: string;
  checks: { id: string; code?: string; affected?: string[] }[];
};

const checks: Record<string, [string, string]> = {
  reboot: ["Installation og genstart", "Installation and reboot"],
  health: ["Værtsagent", "Host agent"],
  kernel: ["Kernel", "Kernel"],
  services: ["Systemtjenester", "System services"],
  network: ["Netværk", "Network"],
  storage: ["Lager og virtualisering", "Storage and virtualization"],
  quorum: ["Klyngemedlemskab", "Cluster membership"],
  inventory: ["Værtsinventar", "Host inventory"],
};

const reasons: Record<string, [string, string]> = {
  update_reboot_not_accepted: ["Genstartsopgaven sluttede uden godkendt genstart.", "The job ended without an approved reboot."],
  update_health_host_unavailable: ["Afventer kontakt med værtsagenten.", "Waiting for the host agent."],
  update_health_baseline_missing: ["Opgaven har ingen gemt værtsstatus fra før genstart.", "The job has no saved host baseline from before reboot."],
  update_health_plan_missing: ["Den klargjorte plan kunne ikke findes.", "The prepared update plan could not be found."],
  update_health_waiting_for_installation: ["Afventer installationens kvittering.", "Waiting for the installation receipt."],
  update_health_waiting_for_boot: ["Afventer bevis for den nye opstart.", "Waiting for evidence of the new boot."],
  update_health_inventory_unconfirmed: ["Afventer, at management registrerer værtens nye opstart.", "Waiting for management to record the host’s new boot."],
  update_health_wrong_operation: ["Værten rapporterer en anden opdateringsopgave.", "The host reports a different update operation."],
  update_health_install_failed: ["Værten rapporterer en fejl under genstart eller installation.", "The host reports a reboot or installation failure."],
  update_health_install_not_verified: ["Installationskvitteringen kunne ikke matches med pakken.", "The installation receipt could not be matched to the package."],
  update_health_wrong_boot: ["Den aktuelle opstart matcher en anden genstart.", "The current boot matches a different reboot."],
  update_health_role_changed: ["Værtens rolle har ændret sig siden genstarten blev godkendt.", "The host role changed after reboot approval."],
  update_health_unavailable: ["Agenten kunne ikke levere en helbredsrapport for denne opstart.", "The agent could not return a health report for this boot."],
  update_health_kernel_unconfirmed: ["Den kørende kernel og dens bootfiler kunne ikke bekræftes.", "The running kernel and its boot files could not be verified."],
  update_health_services_unready: ["En påkrævet systemtjeneste er utilgængelig.", "A required system service is unavailable."],
  update_health_network_unready: ["Ingen aktive netkort med anvendelig IP-adresse blev fundet.", "No active interface with a usable IP address was found."],
  update_health_migration_network_unready: ["Det valgte migrationsnet kunne ikke bekræftes.", "The configured migration network could not be verified."],
  update_health_storage_unconfirmed: ["Lager før og efter genstart kunne ikke sammenlignes.", "Storage before and after the reboot could not be compared."],
  update_health_pools_unready: ["Mindst én pulje er forsvundet eller har mistet redundans.", "A pool is missing or has lost redundancy."],
  update_health_guest_runtime_unready: ["Gæstedrift eller værtens lager kunne ikke verificeres.", "Guest runtimes or host storage could not be verified."],
  update_health_quorum_unconfirmed: ["Quorum eller værtens nye opstart i klyngen kunne ikke bekræftes.", "Quorum or the host’s new cluster boot could not be verified."],
};

export function bootHealthReason(code: string, t: Translate) {
  const reason = reasons[code];
  return reason && t(...reason);
}

export function BootUpdateHealth({ operationId, host, t, onClose }: {
  operationId: string; host: string; t: Translate; onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [report, setReport] = useState<Report>();
  const [failure, setFailure] = useState<unknown>(null);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const element = dialog.current;
    element?.showModal();
    return () => element?.close();
  }, []);
  useEffect(() => {
    const request = new AbortController();
    void api<Report>("/updates/boot-jobs/" + encodeURIComponent(operationId) + "/health", "GET", undefined, undefined, { signal: request.signal })
      .then(result => { if (!request.signal.aborted) setReport(result); },
        error => { if (!request.signal.aborted) setFailure(error); });
    return () => request.abort();
  }, [operationId, attempt]);
  return <dialog ref={dialog} className="metrics-dialog surface boot-update-health" aria-labelledby="boot-update-health-heading"
    onCancel={event => { event.preventDefault(); onClose(); }}>
    <header className="section-heading"><h2 id="boot-update-health-heading">{t("Efterkontrol", "Post-update health")} · {host}</h2></header>
    <div className="update-panel">
      {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
      {!report && failure == null && <p role="status">{t("Kontrollerer opstart og helbred…", "Checking boot and health…")}</p>}
      {report && <>
        <p role="status" className="status" data-state={report.state === "ready" ? "online" : report.state === "waiting" ? "unknown" : "offline"}>
          <i aria-hidden="true" />{report.state === "ready" ? t("Efterkontrollen er bestået.", "Post-update checks passed.") :
            report.state === "waiting" ? t("Afventer værten.", "Waiting for the host.") : t("Værten kræver kontrol.", "The host needs attention.")}
        </p>
        {(report.version || report.kernel) && <dl className="properties">
          {report.version && <><dt>{t("Kørende version", "Running version")}</dt><dd>{report.version}</dd></>}
          {report.kernel && <><dt>{t("Kørende kernel", "Running kernel")}</dt><dd>
            {report.previousKernel && report.previousKernel !== report.kernel ? report.previousKernel + " → " : ""}{report.kernel}</dd></>}
        </dl>}
        <dl className="rolling-update-hosts">
          {report.checks.map(check => <div className="rolling-update-check" key={check.id}>
            <dt>{checks[check.id] ? t(...checks[check.id]) : check.id}</dt>
            <dd>{check.code ? reasons[check.code] ? t(...reasons[check.code]) : t("Kontrollen kunne ikke bekræftes.", "The check could not be verified.") :
              t("Bestået", "Passed")}
              {!!check.affected?.length && <small>{check.affected.join(", ")}</small>}
            </dd>
          </div>)}
        </dl>
      </>}
      <div className="form-actions">
        <button type="button" className="secondary" onClick={onClose}>{t("Luk", "Close")}</button>
        {(report || failure != null) && <button type="button" className="primary" onClick={() => {
          setReport(undefined); setFailure(null); setAttempt(previous => previous + 1);
        }}>{t("Kontrollér igen", "Check again")}</button>}
      </div>
    </div>
  </dialog>;
}
