import { useState, type FormEvent } from "react";
import { api, RequestError, type Host, type QuorumCertificateRequests, type QuorumMembershipJob, type QuorumProvisionJob } from "./api";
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
  const [clientURL, setClientURL] = useState("");
  const [requestID, setRequestID] = useState("");
  const [requests, setRequests] = useState<QuorumCertificateRequests>();
  const [busy, setBusy] = useState<"generate" | "submit">();
  const [failure, setFailure] = useState<unknown>(null);

  async function generate() {
    if (busy || !target || !clientURL) return;
    setBusy("generate");
    setFailure(null);
    const id = requestID || crypto.randomUUID();
    setRequestID(id);
    try {
      setRequests(await api<QuorumCertificateRequests>(`/jobs/${source.id}/quorum-certificate-requests`, "POST",
        { id, hostId: target, clientUrl: clientURL.trim() }, csrf));
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(undefined);
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !file || !target) return;
    setBusy("submit");
    setFailure(null);
    try {
      if (file.size === 0 || file.size > maxBundleBytes) throw new RequestError(400, "quorum_provision_invalid");
      const raw = await file.text();
      let bundle: { keyRequestId?: unknown } | null;
      try {
        bundle = JSON.parse(raw, (key, value: unknown) => {
          if (["key", "clientkey"].includes(key.toLowerCase()) && value) throw new Error("File contains private key material");
          return value;
        });
      } catch {
        throw new RequestError(400, "quorum_provision_invalid");
      }
      if (!bundle || typeof bundle.keyRequestId !== "string" ||
          (requests && bundle.keyRequestId !== requests.request.id)) {
        throw new RequestError(400, "quorum_provision_invalid");
      }
      const id = operation || crypto.randomUUID();
      setOperation(id);
      // Keep the 64-bit etcd cluster identifier in the original JSON.
      const envelope = JSON.stringify({ id, hostId: target }).slice(0, -1) + ',"bundle":' + raw + "}";
      const job = await api<QuorumProvisionJob>(`/jobs/${source.id}/provision-quorum-member`, "POST", new Blob([envelope]), csrf,
        { headers: { "Content-Type": "application/json" } });
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(undefined);
    }
  }

  return <div className="quorum-membership-form">
    <button type="button" className="secondary" aria-expanded={shown} disabled={!!busy} onClick={() => setShown(value => !value)}>
      {t("Klargør quorum-medlem", "Provision quorum member")}
    </button>
    {shown && <form className="quorum-provision-form" aria-label={t("Klargør quorum-medlem", "Provision quorum member")} onSubmit={submit}>
      <label>{t("Destinationsvært", "Destination host")}
        <select required disabled={!!busy} value={target} onChange={event => {
          setTarget(event.currentTarget.value);
          setOperation("");
          setRequests(undefined);
          setRequestID("");
        }}>
          <option value="">{t("Vælg vært", "Select host")}</option>
          {hosts.map(host => <option key={host.id} value={host.id}>{host.name} · {host.datacenter}</option>)}
        </select>
      </label>
      <label>{t("Quorumets klientadresse", "Quorum client URL")}
        <input inputMode="url" disabled={!!busy} value={clientURL} placeholder="https://node.example:2379"
          onChange={event => { setClientURL(event.currentTarget.value); setRequests(undefined); setRequestID(""); }} />
      </label>
      <button type="button" className="secondary" disabled={!!busy || !target || !clientURL.trim()} onClick={generate}>
        {busy === "generate" ? t("Værten danner anmodninger…", "Host is generating requests…") :
          t("Dan certifikatanmodninger på værten", "Generate certificate requests on host")}
      </button>
      {requests && <a className="secondary"
        href={"data:application/json;charset=utf-8," + encodeURIComponent(JSON.stringify(requests, null, 2))}
        download={"bbhyper-quorum-csr-" + requests.request.id + ".json"}>
        {t("Hent certifikatanmodninger", "Download certificate requests")}
      </a>}
      <label>{t("Signerede quorumcertifikater (JSON)", "Signed quorum certificates (JSON)")}
        <input type="file" accept=".json,application/json" required disabled={!!busy}
          onChange={event => { setFile(event.currentTarget.files?.[0]); setOperation(""); }} />
      </label>
      {failure ? <p className="error" role="alert">{errorText(failure, t)}</p> : null}
      <button type="submit" className="primary" disabled={!!busy || !file || !target}>
        {busy === "submit" ? t("Opretter opgave…", "Queuing job…") : t("Opret klargøringsopgave", "Queue provisioning job")}
      </button>
    </form>}
  </div>;
}
