import { useEffect, useRef, useState } from "react";
import { api, type LiveMigrationDestination } from "./api";
import { errorText, type Translate } from "./i18n";
import { migrationReason, VMMigrationDestinations } from "./vm-migration-destinations";

type EvacuationWorkload = {
  id: string;
  name: string;
  kind: "vm" | "container";
  status: string;
  destinations?: LiveMigrationDestination[];
};
type EvacuationPreview = { workloads: EvacuationWorkload[]; idle: number; unverified?: ("vm" | "container")[] };

function workloadStatus(workload: EvacuationWorkload, t: Translate) {
  switch (workload.status) {
    case "evacuation_container_active":
      return t("Stop containeren før genstart.", "Stop the container before rebooting.");
    case "evacuation_vm_paused":
      return t("Fortsæt VM’en, før den kan flyttes.", "Resume the VM before moving it.");
    case "evacuation_vm_state_unconfirmed":
      return t("Kontrollér VM’ens driftstilstand.", "Check the VM’s power state.");
    case "evacuation_observation_changed":
      return t("VM’en er ændret. Hent nyt overblik.", "The VM changed. Reload the preview.");
    case "evacuation_no_destination":
      return t("Ingen klyngeværter er klar til kontrol.", "No cluster hosts are ready for inspection.");
    default:
      return migrationReason(workload.status, t);
  }
}

export function HostEvacuation({ hostID, csrf, t, openJob }: {
  hostID: string; csrf?: string; t: Translate; openJob?: (id: string) => void;
}) {
  const [preview, setPreview] = useState<EvacuationPreview>();
  const [failure, setFailure] = useState<unknown>(null);
  const [refresh, setRefresh] = useState(0);
  const [selected, setSelected] = useState<EvacuationWorkload>();
  const heading = useRef<HTMLHeadingElement>(null);
  const returnTo = useRef<string>("");
  const buttons = useRef(new Map<string, HTMLButtonElement>());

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
                workloadStatus(workload, t)}</small>
            </div>
            {!!workload.destinations?.length && <button className="secondary" type="button" ref={button => {
              if (button) buttons.current.set(workload.id, button);
              else buttons.current.delete(workload.id);
            }} onClick={() => {
              returnTo.current = workload.id;
              setSelected(workload);
            }}>{candidates.length > 0 ? t("Kontrollér flyttemål", "Inspect destinations") : t("Se flyttemål", "View destinations")}</button>}
          </li>;
        })}
      </ul>}
      {(preview || failure != null) && <div>
        <button className="secondary" type="button" onClick={() => {
          setPreview(undefined);
          setFailure(null);
          setRefresh(previous => previous + 1);
        }}>{t("Hent gæster igen", "Refresh workloads")}</button>
      </div>}
    </>}
  </section>;
}
