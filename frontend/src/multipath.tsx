import { useState, type FormEvent } from "react";
import {
  api, RequestError, type MultipathInventory, type MultipathLUN, type MultipathPath, type MultipathPathChange, type MultipathPathJob,
} from "./api";
import { errorText, type Translate } from "./i18n";

type Submission = MultipathPathChange & { id: string; confirmation?: string };

function usable(path: MultipathPath) {
  return path.dmState === "active" && path.deviceState === "running" && path.checker === "ready";
}

function pathAction(lun: MultipathLUN, path: MultipathPath) {
  if (!lun.managed || lun.suspended || !path.revision) return;
  if (path.dmState === "failed" && path.deviceState === "running") return "reinstate";
  if (path.dmState === "active" && lun.paths.some(other => other.name !== path.name && other.revision && usable(other))) return "fail";
}

function actionLabel(action: MultipathPathChange["action"], t: Translate) {
  return action === "fail" ? t("Tag ud af drift", "Take out of service") : t("Genaktivér sti", "Reinstate path");
}

function pathStatus(path: MultipathPath, t: Translate) {
  if (path.deviceState === "offline") return t("Forbindelse afbrudt", "Transport offline");
  if (path.dmState === "failed") return t("Ude af drift", "Out of service");
  if (usable(path)) return t("Klar", "Ready");
  switch (path.checker) {
  case "standby": return t("Standby", "Standby");
  case "checking": return t("Kontrollerer", "Checking");
  case "timeout": return t("Tidsfrist udløbet", "Timed out");
  case "unstable": return t("Ustabil", "Unstable");
  case "delayed": return t("Afventer kontrol", "Waiting for check");
  case "faulty": return t("Fejl", "Faulty");
  default: return t("Ukendt", "Unknown");
  }
}

export default function Multipath({ inventory, hostId, current, csrf, capacity, t, onQueued }: {
  inventory: MultipathInventory;
  hostId: string;
  current: boolean;
  csrf?: string;
  capacity: (bytes?: number) => string;
  t: Translate;
  onQueued: (jobId: string) => void;
}) {
  const [expanded, setExpanded] = useState<string>();
  const [selection, setSelection] = useState<MultipathPathChange>();
  const [input, setInput] = useState("");
  const [repeat, setRepeat] = useState<Submission>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const selected = inventory.maps?.find(lun => lun.wwid === selection?.wwid);
  const path = selected?.paths.find(path => path.name === selection?.path && path.revision === selection?.revision);
  const allowed = current && inventory.state === "available" && selected && path && pathAction(selected, path) === selection?.action;

  async function send(request: Submission) {
    if (!csrf || busy) return;
    setBusy(true);
    setError(null);
    try {
      const job = await api<MultipathPathJob>("/hosts/" + hostId + "/multipath/paths", "POST", request, csrf);
      setSelection(undefined);
      setRepeat(undefined);
      onQueued(job.id);
    } catch (error) {
      setError(error);
      setRepeat(!(error instanceof RequestError) || error.status >= 500 ? request : undefined);
    } finally {
      setBusy(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!selection || !allowed || repeat || (selection.action === "fail" && input !== selection.path)) return;
    void send({ ...selection, id: crypto.randomUUID(), confirmation: selection.action === "fail" ? input : undefined });
  }

  if (inventory.state === "unsupported") return null;
  return <section aria-label={t("SAN-multipath", "SAN multipath")}>
    <header className="section-heading"><h3>{t("SAN-multipath", "SAN multipath")}</h3></header>
    {inventory.state === "unavailable" &&
      <p className="empty">{t("Værten kunne ikke aflæse multipath.", "The host could not read multipath status.")}</p>}
    {inventory.state === "kernel_only" &&
      <p className="empty">{t("Linux viser LUN’erne. Multipathd kan ikke bekræfte stiernes tilstand.",
        "Linux reports the LUNs. Multipathd cannot confirm path status.")}</p>}
    {inventory.state === "available" && !inventory.maps?.length &&
      <p className="empty">{t("Ingen SAN-LUN’er registreret på værten.", "No SAN LUNs discovered on the host.")}</p>}
    {inventory.maps?.map(lun => {
      const activePaths = lun.paths.filter(usable).length;
      return <section key={lun.wwid} className="iso-browser">
      <div className="iso-browser-head">
        <div><strong>{lun.name}</strong> <span className="mono">{lun.wwid}</span></div>
        <span className="mono">/dev/{lun.device}</span>
        <span>{capacity(lun.sizeBytes)}</span>
        <span className="status" data-state={!current || !lun.managed ? "unknown" : lun.suspended || activePaths < 2 ? "unavailable" : "available"}>
          {!current || !lun.managed ? t("Ukendt sundhed", "Unknown health") : lun.suspended ?
            t("Suspenderet", "Suspended") : t("Brugbare stier", "Usable paths") + " " + activePaths + "/" + lun.paths.length}
        </span>
        <button type="button" className="secondary" aria-expanded={expanded === lun.wwid}
          aria-label={t("Stier for ", "Paths for ") + lun.name}
          onClick={() => {
            setExpanded(expanded === lun.wwid ? undefined : lun.wwid);
            setSelection(undefined);
            setError(null);
            setRepeat(undefined);
          }}>{t("Stier", "Paths")}</button>
      </div>
      {expanded === lun.wwid && (lun.paths.length > 0 ? <div className="table-wrap">
        <table className="resource-table" aria-label={t("Stier for ", "Paths for ") + lun.name}>
          <thead><tr><th scope="col">{t("Enhed", "Device")}</th><th scope="col">{t("Gruppe", "Group")}</th>
            <th scope="col">Status</th>{csrf && <th scope="col">{t("Handling", "Action")}</th>}</tr></thead>
          <tbody>{lun.paths.map(path => {
            const action = pathAction(lun, path);
            return <tr key={path.name}>
              <th scope="row"><code>/dev/{path.name}</code> <small>{path.number}</small></th>
              <td>{path.group || "—"}</td><td>{current ? pathStatus(path,t) : t("Ukendt", "Unknown")}</td>
              {csrf && <td>{current && action && path.revision && <button className="secondary" type="button" disabled={busy}
                aria-label={actionLabel(action,t) + " /dev/" + path.name} onClick={() => {
                  if (path.revision) setSelection({wwid: lun.wwid, path: path.name, revision: path.revision, action});
                  setInput("");
                  setError(null);
                  setRepeat(undefined);
                }}>{actionLabel(action,t)}</button>}</td>}
            </tr>;
          })}</tbody>
        </table>
      </div> : <p className="empty">{t("LUN’en har ingen registrerede stier.", "The LUN has no observed paths.")}</p>)}
      {selection?.wwid === lun.wwid && <form className="installation-confirmation" onSubmit={submit}>
        <p>{actionLabel(selection.action,t)} <code>/dev/{selection.path}</code></p>
        {selection.action === "fail" && <label>{t("Skriv stiens navn for at bekræfte", "Enter the path name to confirm")}
          <input value={input} onChange={event => setInput(event.target.value)} placeholder={selection.path} disabled={busy || Boolean(repeat)} />
        </label>}
        {!allowed && !repeat && <p className="error" role="alert">{t("Den aktuelle sti kan ikke ændres.", "The current path cannot be changed.")}</p>}
        {error != null && <p className="error" role="alert">{errorText(error,t)}</p>}
        <div className="vm-power-actions">
          <button type="button" className="secondary" disabled={busy} onClick={() => {setSelection(undefined); setRepeat(undefined);}}>{t("Luk", "Close")}</button>
          {repeat ? <button type="button" className="primary" disabled={busy || !csrf} onClick={() => void send(repeat)}>
            {t("Send samme opgave igen", "Resend the same job")}
          </button> : <button type="submit" className="primary"
            disabled={busy || !csrf || !allowed || (selection.action === "fail" && input !== selection.path)}>
            {actionLabel(selection.action,t)}
          </button>}
        </div>
      </form>}
      </section>;
    })}
  </section>;
}
