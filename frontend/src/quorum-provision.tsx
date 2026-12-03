import { useState, type FormEvent } from "react";
import { api, RequestError, type Host, type QuorumMembershipJob, type QuorumProvisionJob } from "./api";
import { errorText, type Translate } from "./i18n";

const maxBundleBytes = (1 << 20) - 1024;

export default function QuorumProvision({ source, hosts, csrf, t, onQueued }: {
  source: QuorumMembershipJob;
  hosts: Host[];
  csrf: string;
  t: Translate;
  onQueued: (jobID: string) => void;
}) {
  const [shown, setShown] = useState(false);
  const [target, setTarget] = useState("");
  const [file, setFile] = useState<File>();
  const [operation, setOperation] = useState("");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !file || !target) return;
    setBusy(true);
    setFailure(null);
    try {
      if (file.size === 0 || file.size > maxBundleBytes) throw new RequestError(400, "quorum_provision_invalid");
      let bundle: unknown;
      try {
        bundle = JSON.parse(await file.text());
      } catch {
        throw new RequestError(400, "quorum_provision_invalid");
      }
      if (!bundle || typeof bundle !== "object" || Array.isArray(bundle)) throw new RequestError(400, "quorum_provision_invalid");
      const id = operation || crypto.randomUUID();
      setOperation(id);
      const job = await api<QuorumProvisionJob>(`/jobs/${source.id}/provision-quorum-member`, "POST", { id, hostId: target, bundle }, csrf);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  return <div className="quorum-membership-form">
    <button type="button" className="secondary" aria-expanded={shown} disabled={busy} onClick={() => setShown(value => !value)}>
      {t("Klargør quorum-medlem", "Provision quorum member")}
    </button>
    {shown && <form className="quorum-provision-form" aria-label={t("Klargør quorum-medlem", "Provision quorum member")} onSubmit={submit}>
      <label>{t("Destinationsvært", "Destination host")}
        <select required disabled={busy} value={target} onChange={event => { setTarget(event.currentTarget.value); setOperation(""); }}>
          <option value="">{t("Vælg vært", "Select host")}</option>
          {hosts.map(host => <option key={host.id} value={host.id}>{host.name} · {host.datacenter}</option>)}
        </select>
      </label>
      <label>{t("Privat quorumfil (JSON)", "Private quorum file (JSON)")}
        <input type="file" accept=".json,application/json" required disabled={busy}
          onChange={event => { setFile(event.currentTarget.files?.[0]); setOperation(""); }} />
      </label>
      {failure ? <p className="error" role="alert">{errorText(failure, t)}</p> : null}
      <button type="submit" className="primary" disabled={busy || !file || !target}>
        {busy ? t("Opretter opgave…", "Queuing job…") : t("Opret klargøringsopgave", "Queue provisioning job")}
      </button>
    </form>}
  </div>;
}
