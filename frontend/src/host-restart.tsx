import { useState } from "react";
import { api, RequestError, type Host, type HostRestartJob } from "./api";
import { errorText, type Translate } from "./i18n";

type Approval = HostRestartJob["request"];

export function HostRestartAction({ host, csrf, t, openJob, openUpdate }: {
  host: Host; csrf?: string; t: Translate; openJob?: (id: string) => void; openUpdate?: (hostId: string) => void;
}) {
  const [approval, setApproval] = useState<Approval>();
  const [busy, setBusy] = useState(false);
  const [queued, setQueued] = useState<string>();
  const [failure, setFailure] = useState<unknown>(null);
  const updatePending = failure instanceof RequestError && failure.code === "host_restart_update_pending";
  const bootId = host.capabilities.hostRestartBootId;
  const available = Boolean(csrf && bootId && host.status === "reachable");
  if (!bootId) return null;

  async function submit(request: Approval) {
    if (busy || !csrf) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<HostRestartJob>("/hosts/" + host.id + "/restart", "POST", { ...request, confirmed: true }, csrf);
      setApproval(undefined);
      setQueued(job.id);
      openJob?.(job.id);
    } catch (error) {
      setFailure(error);
      // Transport failures leave the approval intact for an idempotent retry.
      if (error instanceof RequestError && error.status < 500) setApproval(undefined);
    } finally {
      setBusy(false);
    }
  }

  return <div className="host-restart-control">
    {approval ? <div className="installation-confirmation">
      <p>{t("Genstart", "Restart")} <strong>{host.name}</strong>?</p>
      <p>{t("Værten bliver kortvarigt utilgængelig. Aktive gæster blokerer genstarten.",
        "The host becomes temporarily unavailable. Active guests prevent the restart.")}</p>
      <div className="form-actions">
        <button type="button" className="secondary" disabled={busy} onClick={() => { setApproval(undefined); setFailure(null); }}>
          {t("Annuller", "Cancel")}
        </button>
        <button type="button" className="primary" disabled={!csrf || busy || (!failure && !available)}
          onClick={() => void submit(approval)}>
          {failure ? t("Prøv samme anmodning igen", "Retry the same request") : t("Bekræft genstart", "Confirm restart")}
        </button>
      </div>
    </div> : <button type="button" className="secondary" disabled={!available || busy} onClick={() => {
      setQueued(undefined);
      setFailure(null);
      setApproval({ operationId: crypto.randomUUID(), bootId });
    }}>{t("Genstart vært", "Restart host")}</button>}
    {failure != null && <div>
      <p className="error" role="alert">{errorText(failure, t)}</p>
      {updatePending && openUpdate && <button type="button" className="secondary" onClick={() => openUpdate(host.id)}>
        {t("Åbn opdateringen", "Open the update")}
      </button>}
    </div>}
    {queued && <div role="status">{t("Genstart sendt til opgaver.", "Restart queued.")}
      {openJob && <button type="button" className="secondary" onClick={() => openJob(queued)}>{t("Se opgave", "View task")}</button>}
    </div>}
  </div>;
}
