import { useState, type FormEvent } from "react";
import { api, RequestError, type ContainerAction, type ContainerJob, type ContainerRequest, type Host, type Resource } from "./api";
import { errorText, type Translate } from "./i18n";

const labels: Record<ContainerAction, [string, string]> = {
  create: ["Opret container", "Create container"],
  clone: ["Klon container", "Clone container"],
  start: ["Start container", "Start container"],
  stop: ["Stop container", "Stop container"],
  freeze: ["Frys container", "Freeze container"],
  thaw: ["Fortsæt container", "Resume container"],
  delete: ["Slet container", "Delete container"],
};

const allowed: Record<string, ContainerAction[]> = {
  stopped: ["start", "clone", "delete"],
  running: ["stop", "freeze"],
  suspended: ["stop", "thaw"],
};

type Submission = { path: string; body: ContainerRequest & { id: string } };
type Common = { csrf?: string; t: Translate; onQueued: (jobId: string) => void };

export function containerActionName(action: ContainerAction, t: Translate) {
  return t(...labels[action]);
}

function useContainerSubmission(csrf: string | undefined, onQueued: Common["onQueued"]) {
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [retry, setRetry] = useState<Submission>();

  async function send(submission: Submission) {
    if (!csrf || busy) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<ContainerJob>(submission.path, "POST", submission.body, csrf);
      setRetry(undefined);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      setRetry(!(error instanceof RequestError) || error.status >= 500 ? submission : undefined);
    } finally {
      setBusy(false);
    }
  }

  function reset() {
    setRetry(undefined);
    setFailure(null);
  }
  return { busy, failure, retry, send, reset };
}

function PrivilegeConfirmation({ confirmed, onConfirm, t }: {
  confirmed: boolean; onConfirm: (value: boolean) => void; t: Translate;
}) {
  return <label className="vm-start">
    <input type="checkbox" checked={confirmed} onChange={event => onConfirm(event.target.checked)} />
    {t("Jeg bekræfter, at gæstens root får samme bruger-id som root på værten.",
      "I confirm that guest root will have the same user ID as root on the host.")}
  </label>;
}

export function ContainerCreation({ hosts, canPrivileged, csrf, t, onClose, onQueued }: Common & {
  hosts: Host[]; canPrivileged: boolean; onClose: () => void;
}) {
  const [hostID, setHostID] = useState("");
  const [name, setName] = useState("");
  const [template, setTemplate] = useState("");
  const [privileged, setPrivileged] = useState(false);
  const [confirmed, setConfirmed] = useState(false);
  const submission = useContainerSubmission(csrf, onQueued);
  const host = hosts.find(item => item.id === hostID) ?? hosts[0];
  const templates = host?.capabilities.containerTemplates ?? [];
  const ready = Boolean(csrf && host && name.trim() && templates.includes(template) &&
    (!privileged || (canPrivileged && confirmed)));

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!ready || !host || submission.retry) return;
    void submission.send({ path: "/hosts/" + host.id + "/containers",
      body: { id: crypto.randomUUID(), action: "create", name: name.trim(), template, privileged, confirmed } });
  }

  return <form className="surface" onSubmit={submit} aria-label={containerActionName("create",t)}>
    <header className="section-heading"><h2>{containerActionName("create",t)}</h2></header>
    {!hosts.length && <p className="empty" role="status">{t("Ingen tilgængelige værter understøtter containeropgaver.", "No reachable hosts support container jobs.")}</p>}
    {host && <fieldset className="fields vm-fields" disabled={submission.busy || Boolean(submission.retry)}>
      <label>{t("Navn", "Name")}<input value={name} onChange={event => setName(event.target.value)} maxLength={160} required /></label>
      <label>{t("Vært", "Host")}<select value={host.id} onChange={event => { setHostID(event.target.value); setTemplate(""); }}>
        {hosts.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
      </select></label>
      <label>{t("Rootfs-skabelon", "Rootfs template")}
        <select value={templates.includes(template) ? template : ""} onChange={event => setTemplate(event.target.value)} required>
          <option value="">{t("Vælg en lokal skabelon", "Select a local template")}</option>
          {templates.map(item => <option key={item} value={item}>{item}</option>)}
        </select>
      </label>
      {!templates.length && <p className="field-note">{t("Værten har ingen lokale rootfs-skabeloner.", "The host has no local rootfs templates.")}</p>}
      {canPrivileged && <label className="vm-start full">
        <input type="checkbox" checked={privileged} onChange={event => { setPrivileged(event.target.checked); setConfirmed(false); }} />
        {t("Opret som privilegeret container", "Create as a privileged container")}
      </label>}
      {privileged && <div className="full"><PrivilegeConfirmation confirmed={confirmed} onConfirm={setConfirmed} t={t} /></div>}
    </fieldset>}
    {submission.failure != null && <p className="error" role="alert">{errorText(submission.failure,t)}</p>}
    <div className="vm-form-actions">
      {submission.retry ?
        <button type="button" className="primary" disabled={!csrf || submission.busy}
          onClick={() => { if (submission.retry) void submission.send(submission.retry); }}>{t("Prøv samme anmodning igen", "Retry the same request")}</button> :
        <button type="submit" className="primary" disabled={!ready || submission.busy}>{containerActionName("create",t)}</button>}
      <button type="button" className="secondary" disabled={submission.busy} onClick={onClose}>{t("Luk", "Close")}</button>
    </div>
  </form>;
}

export function ContainerControls({ resource, csrf, t, onQueued }: Common & { resource: Resource }) {
  const [dialog, setDialog] = useState<"clone" | "delete">();
  const [name, setName] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const submission = useContainerSubmission(csrf, onQueued);
  const containerID = resource.externalId.slice("bbhyper/".length);
  const actions = resource.stale ? [] : allowed[resource.status] ?? [];
  const locked = !csrf || submission.busy || Boolean(submission.retry);

  function perform(action: ContainerAction) {
    if (locked || !actions.includes(action)) return;
    const root = "/hosts/" + resource.hostId + "/containers";
    const body: Submission["body"] = { id: crypto.randomUUID(), action };
    if (action === "clone") {
      body.source = containerID;
      body.name = name.trim();
      body.privileged = Boolean(resource.containerPrivileged);
      body.confirmed = confirmed;
    } else if (action === "delete") {
      body.name = name;
      body.confirmed = true;
    }
    const path = action === "clone" ? root : root + "/" + containerID + "/operations";
    void submission.send({ path, body });
  }

  const ready = dialog === "clone" ? name.trim() && (!resource.containerPrivileged || confirmed) : name === resource.name;
  return <section className="vm-power-controls" aria-label={t("Containerhandlinger", "Container actions")}>
    {submission.failure != null && <p className="error" role="alert">{errorText(submission.failure,t)}</p>}
    {submission.retry ? <div className="vm-power-actions">
      <button type="button" className="secondary" disabled={!csrf || submission.busy}
        onClick={() => { if (submission.retry) void submission.send(submission.retry); }}>{t("Prøv samme anmodning igen", "Retry the same request")}</button>
    </div> : dialog ? <form className="installation-confirmation" onSubmit={event => { event.preventDefault(); if (ready) perform(dialog); }}>
      {dialog === "delete" && <p className="error">{t("Containerens lokale filer slettes permanent.", "The container’s local files will be permanently deleted.")}</p>}
      <label className="container-name">
        {dialog === "clone" ? t("Navn til klonen", "Clone name") : t("Skriv containerens navn", "Enter the container name")}
        <input value={name} onChange={event => setName(event.target.value)} maxLength={160} required disabled={locked} />
      </label>
      {dialog === "clone" && resource.containerPrivileged && <PrivilegeConfirmation confirmed={confirmed} onConfirm={setConfirmed} t={t} />}
      <div className="vm-power-actions">
        <button type="submit" className="primary" disabled={!ready || locked || !actions.includes(dialog)}>
          {dialog === "delete" ? t("Bekræft sletning", "Confirm deletion") : containerActionName(dialog,t)}
        </button>
        <button type="button" className="secondary" disabled={submission.busy} onClick={() => { setDialog(undefined); submission.reset(); }}>
          {t("Annuller", "Cancel")}
        </button>
      </div>
    </form> : <div className="vm-power-actions">
      {actions.map(action => <button key={action} type="button" className="secondary" disabled={locked}
        onClick={() => {
          if (action === "clone" || action === "delete") {
            setDialog(action);
            setName("");
            setConfirmed(false);
            submission.reset();
          } else {
            perform(action);
          }
        }}>{containerActionName(action,t)}</button>)}
    </div>}
  </section>;
}
