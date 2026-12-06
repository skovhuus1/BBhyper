import { useEffect, useRef, useState } from "react";
import { api, RequestError, type HostEvacuationJob, type LiveMigrationDestination } from "./api";
import { errorText, type Translate } from "./i18n";
import { migrationReason, VMMigrationDestinations } from "./vm-migration-destinations";

type EvacuationWorkload = {
  id: string;
  name: string;
  kind: "vm" | "container";
  status: string;
  destinations?: LiveMigrationDestination[];
};
type EvacuationPreview = { workloads: EvacuationWorkload[]; idle: number; revision: string; unverified?: ("vm" | "container")[] };
type EvacuationSubmission = { id: string; previewRevision: string; placementRevision: string };

export function HostEvacuation({ hostID, placementRevision, refreshPlacement, csrf, t, openJob }: {
  hostID: string; placementRevision: string; refreshPlacement: () => void; csrf?: string; t: Translate; openJob?: (id: string) => void;
}) {
  const [preview, setPreview] = useState<EvacuationPreview>();
  const [failure, setFailure] = useState<unknown>(null);
  const [refresh, setRefresh] = useState(0);
  const [selected, setSelected] = useState<EvacuationWorkload>();
  const [approval, setApproval] = useState<EvacuationSubmission>();
  const [submitting, setSubmitting] = useState(false);
  const [submissionError, setSubmissionError] = useState<unknown>(null);
  const [queued, setQueued] = useState(false);
  const heading = useRef<HTMLHeadingElement>(null);
  const returnTo = useRef<string>("");
  const buttons = useRef(new Map<string, HTMLButtonElement>());
  const startButton = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    heading.current?.focus();
  }, []);

  useEffect(() => {
    const request = new AbortController();
    void api<EvacuationPreview>("/hosts/" + encodeURIComponent(hostID) + "/evacuation", "GET", undefined, undefined, { signal: request.signal })
      .then(result => { if (!request.signal.aborted) setPreview(result); },
        error => { if (!request.signal.aborted) setFailure(error); });
    return () => request.abort();
  }, [hostID, refresh]);

  const count = preview?.workloads.filter(workload => workload.status === "evacuation_candidates").length ?? 0;
  const reviewed = approval?.previewRevision === preview?.revision && approval?.placementRevision === placementRevision;
  const retryable = !(submissionError instanceof RequestError && submissionError.status < 500);

  async function submit() {
    if (!csrf || !approval || !reviewed || submitting || queued || !retryable) return;
    setSubmitting(true);
    setSubmissionError(null);
    try {
      const job = await api<HostEvacuationJob>("/hosts/" + encodeURIComponent(hostID) + "/evacuation", "POST", approval, csrf);
      if (job.id !== approval.id || job.kind !== "host.evacuate") throw new RequestError(502, "evacuation_unavailable");
      setQueued(true);
      openJob?.(job.id);
    } catch (error) {
      setSubmissionError(error);
    } finally {
      setSubmitting(false);
    }
  }

  function reload() {
    setPreview(undefined);
    setFailure(null);
    setApproval(undefined);
    setSubmissionError(null);
    setRefresh(previous => previous + 1);
    refreshPlacement();
  }

  return <section className="host-evacuation" aria-labelledby="host-evacuation-title">
    <h3 id="host-evacuation-title" tabIndex={-1} ref={heading}>{t("Evakuering", "Evacuation")}</h3>
    {!preview && failure == null && <p role="status">{t("Henter kørende gæster…", "Checking host workloads…")}</p>}
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {selected ? <>
      <header className="host-evacuation-row">
        <h4>{selected.name}</h4>
        <button type="button" className="secondary" autoFocus onClick={() => {
          setSelected(undefined);
          requestAnimationFrame(() => buttons.current.get(returnTo.current)?.focus());
        }}>{t("Tilbage til gæster", "Back to workloads")}</button>
      </header>
      <VMMigrationDestinations host={hostID} vm={selected.id} csrf={csrf} t={t} openJob={openJob} />
    </> : <>
      {preview?.unverified?.includes("vm") && <p role="status">{t("Værtens VM-status er utilgængelig.", "The host’s VM status is unavailable.")}</p>}
      {preview?.unverified?.includes("container") && <p role="status">{t("Værtens containerstatus er utilgængelig.", "The host’s container status is unavailable.")}</p>}
      {preview && preview.workloads.length === 0 && !preview.unverified?.length &&
        <p>{t("Værten rapporterer ingen aktive gæster.", "The host reports zero active workloads.")}</p>}
      {preview && preview.idle > 0 && <small className="muted">{t("Stoppede gæster", "Stopped workloads")} · {preview.idle}</small>}
      {!!preview?.workloads.length && <ul className="host-evacuation-list">
        {preview.workloads.map(workload => {
          const candidates = workload.destinations?.filter(target => target.status === "cluster_confirmed") ?? [];
          return <li className="host-evacuation-row" key={workload.kind + "/" + workload.id}>
            <div>
              <strong>{workload.name}</strong>
              <small className="muted">{candidates.length ?
                t("Værter til kontrol", "Hosts to inspect") + " · " + candidates.map(candidate => candidate.name).join(", ") :
                migrationReason(workload.status, t)}</small>
            </div>
            {!!workload.destinations?.length && <button className="secondary" type="button" disabled={submitting || queued} ref={button => {
              if (button) buttons.current.set(workload.id, button);
              else buttons.current.delete(workload.id);
            }} onClick={() => {
              returnTo.current = workload.id;
              setSelected(workload);
            }}>{candidates.length > 0 ? t("Kontrollér flyttemål", "Inspect destinations") : t("Se flyttemål", "View destinations")}</button>}
          </li>;
        })}
      </ul>}
      {queued && <p role="status">{t("Evakueringen er sat i kø.", "The evacuation is queued.")}</p>}
      {approval && !queued && <form className="vm-migration-confirm" aria-label={t("Bekræft evakuering", "Confirm evacuation")}
        onSubmit={event => { event.preventDefault(); void submit(); }}>
        <p>{t(`Sæt værten på pause for nye klyngeplaceringer, og kontrollér flyttemål for ${count} VM’er én ad gangen?`,
          `Pause new cluster placements on the host and check destinations for ${count} VMs, one at a time?`)}</p>
        {!reviewed && <p role="alert" className="error">{t("Placeringen er ændret. Hent status igen.", "The placement setting changed. Reload its status.")}</p>}
        {submissionError != null && <p role="alert" className="error">{errorText(submissionError, t)}</p>}
        <div className="form-actions">
          <button type="button" className="secondary" disabled={submitting} onClick={() => {
            setApproval(undefined);
            setSubmissionError(null);
            requestAnimationFrame(() => startButton.current?.focus());
          }}>{t("Tilbage", "Back")}</button>
          <button type="submit" className="primary" autoFocus disabled={submitting || !reviewed || !retryable}>
            {submitting ? t("Opretter opgave…", "Queuing job…") :
              submissionError ? t("Prøv samme opgave igen", "Retry the same job") : t("Start evakuering", "Start evacuation")}
          </button>
        </div>
      </form>}
      {(preview || failure != null) && !queued && <div className="form-actions">
        <button className="secondary" type="button" disabled={submitting} onClick={reload}>{t("Hent gæster igen", "Refresh workloads")}</button>
        {Boolean(csrf && count && preview?.revision && !approval) && <button type="button" className="primary" ref={startButton}
          onClick={() => {
            if (preview) setApproval({ id: crypto.randomUUID(), previewRevision: preview.revision, placementRevision });
          }}>{t("Evakuér egnede VM’er", "Evacuate eligible VMs")}</button>}
      </div>}
    </>}
  </section>;
}
