import { useEffect, useRef, useState } from "react";
import { api, RequestError, type Host } from "./api";
import { errorText, type Translate } from "./i18n";
import { HostEvacuation } from "./host-evacuation";

type Placement = { paused: boolean; revision: string };
type Change = Placement & { id: string };

export function HostPlacementDialog({ host, csrf, t, onClose, openJob }: {
  host: Pick<Host, "id" | "name">; csrf?: string; t: Translate; onClose: () => void; openJob?: (id: string) => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [placement, setPlacement] = useState<Placement>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [retry, setRetry] = useState<Change>();
  const [refresh, setRefresh] = useState(0);
  const [showEvacuation, setShowEvacuation] = useState(false);
  const path = "/hosts/" + encodeURIComponent(host.id) + "/placement";

  useEffect(() => {
    const element = dialog.current;
    element?.showModal();
    return () => element?.close();
  }, []);

  useEffect(() => {
    const request = new AbortController();
    void api<Placement>(path, "GET", undefined, undefined, { signal: request.signal })
      .then(result => { if (!request.signal.aborted) setPlacement(result); },
        error => { if (!request.signal.aborted) setFailure(error); });
    return () => request.abort();
  }, [path, refresh]);

  async function change(input: Change) {
    if (!csrf || busy) return;
    setBusy(true);
    setFailure(null);
    try {
      setPlacement(await api<Placement>(path, "PUT", input, csrf));
      setRetry(undefined);
    } catch (error) {
      setFailure(error);
      setRetry(!(error instanceof RequestError) || error.status >= 500 ? input : undefined);
      if (error instanceof RequestError && error.code === "host_placement_changed") setPlacement(undefined);
    } finally {
      setBusy(false);
    }
  }

  function close() {
    dialog.current?.close();
    onClose();
  }

  return <dialog ref={dialog} className="metrics-dialog surface host-placement-dialog" aria-labelledby="host-placement-title"
    onCancel={event => { event.preventDefault(); if (!busy) close(); }}>
    <header className="section-heading">
      <h2 id="host-placement-title">{t("Klyngeplacering", "Cluster placement")} · {host.name}</h2>
    </header>
    <div className="host-placement-body">
      {placement && <p role="status">{placement.paused ?
        t("Nye klyngeplaceringer er sat på pause.", "New cluster placements are paused.") :
        t("Værten modtager nye klynge-VM’er.", "The host accepts new cluster VMs.")}</p>}
      {placement && <small className="muted">{t("Du kan stadig flytte VM’er væk fra værten.", "You can still migrate VMs away from this host.")}</small>}
      {!placement && failure == null && <p role="status">{t("Henter klyngestatus…", "Loading cluster status…")}</p>}
      {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
      {showEvacuation && placement && <HostEvacuation hostID={host.id} placementRevision={placement.revision} csrf={csrf} t={t}
        refreshPlacement={() => { setFailure(null); setRefresh(previous => previous + 1); }}
        openJob={openJob && (id => { close(); openJob(id); })} />}
      <div className="form-actions">
        <button type="button" className="secondary" disabled={busy} onClick={close}>{t("Luk", "Close")}</button>
        {placement && <button type="button" className="secondary" aria-expanded={showEvacuation} disabled={busy}
          onClick={() => setShowEvacuation(previous => !previous)}>{showEvacuation ? t("Skjul planen", "Hide plan") : t("Planlæg evakuering", "Plan evacuation")}</button>}
        {failure != null && !placement ?
          <button type="button" className="primary" onClick={() => { setFailure(null); setRefresh(previous => previous + 1); }}>
            {t("Hent status igen", "Reload status")}
          </button> : placement && <button type="button" className="primary" disabled={!csrf || busy}
            onClick={() => void change(retry ?? { id: crypto.randomUUID(), revision: placement.revision, paused: !placement.paused })}>
            {retry ? t("Prøv samme ændring igen", "Retry the same change") : placement.paused ?
              t("Genoptag placering", "Resume placement") : t("Sæt placering på pause", "Pause placement")}
          </button>}
      </div>
    </div>
  </dialog>;
}
