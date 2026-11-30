import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type ISOJob, type Job, type JobDetail, type VMJob, type VMRequest } from "./api";
import { errorText, type Language, type Translate } from "./i18n";

export function CreateVM({ hosts, csrf, t, onClose, onCreated, onImport }: {
  hosts: Host[];
  csrf?: string;
  t: Translate;
  onClose: () => void;
  onCreated: (id: string) => void;
  onImport?: (id: string) => void;
}) {
  const [hostID, setHostID] = useState(hosts[0]?.id ?? "");
  const [iso, setISO] = useState("");
  const [error, setError] = useState<unknown>(null);
  const busy = useRef(false);
  const [saving, setSaving] = useState(false);
  const pending = useRef<{ id: string; hostId: string; request: VMRequest } | null>(null);
  const host = hosts.find(item => item.id === hostID);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if ((!host && !pending.current) || busy.current) return;
    const form = new FormData(event.currentTarget);
    const request = pending.current ?? {
      id: crypto.randomUUID(),
      hostId: hostID,
      request: {
        name: String(form.get("name") ?? "").trim(),
        vcpus: Number(form.get("vcpus")),
        memoryMiB: Number(form.get("memory")),
        diskGiB: Number(form.get("disk")),
        start: form.has("start"),
        iso: iso || undefined,
      },
    };
    pending.current = request;
    busy.current = true;
    setSaving(true);
    setError(null);
    try {
      const job = await api<VMJob>("/hosts/" + request.hostId + "/vms", "POST", { id: request.id, ...request.request }, csrf);
      onCreated(job.id);
    } catch (failure) {
      if (failure instanceof RequestError && failure.status < 500) pending.current = null;
      setError(failure);
    } finally {
      busy.current = false;
      setSaving(false);
    }
  }

  return <section className="surface" aria-labelledby="create-vm-heading">
    <header className="section-heading"><h2 id="create-vm-heading">{t("Opret virtuel maskine", "Create virtual machine")}</h2></header>
    {!hosts.length && <p className="empty">{t("Der er ingen tilgængelig BBHyper-vært til VM-oprettelse i dette område.", "There is no available BBHyper host for VM creation in this scope.")}</p>}
    {error !== null && <p className="error" role="alert">{errorText(error,t)}</p>}
    <form onSubmit={submit}>
      <fieldset className="fields vm-fields" disabled={saving || pending.current !== null}>
        <label>{t("Vært", "Host")}<select name="host" required value={hostID} onChange={event => {
          setHostID(event.target.value);
          setISO("");
        }}>
          <option value="" disabled>{t("Vælg en vært", "Choose a host")}</option>
          {hosts.map(item => <option key={item.id} value={item.id}>{[item.datacenter,item.cluster,item.name].filter(Boolean).join(" / ")}</option>)}
        </select></label>
        <label>{t("VM-navn", "VM name")}<input name="name" required maxLength={160} /></label>
        <label>vCPU<input name="vcpus" type="number" min={1} required defaultValue={2} /></label>
        <label>RAM (MiB)<input name="memory" type="number" min={1} required defaultValue={2048} /></label>
        <label>{t("Lokal QCOW2-disk (GiB)", "Local QCOW2 disk (GiB)")}<input name="disk" type="number" min={1} required defaultValue={20} /></label>
        <label>{t("Installationsmedie", "Installation media")}<select name="iso" value={iso} onChange={event => setISO(event.target.value)}>
          <option value="">{t("Intet ISO", "No ISO")}</option>
          {host?.capabilities.isoMedia?.map(file => <option key={file} value={file}>{file}</option>)}
        </select></label>
        <label className="vm-start full"><input name="start" type="checkbox" disabled={!host?.capabilities.kvmDevice} />
          {t("Start VM’en efter oprettelse", "Start the VM after creation")}</label>
      </fieldset>
      {!host?.capabilities.kvmDevice && host && <p className="empty">{t("KVM er utilgængelig på denne vært. VM’en kan oprettes til senere opstart.", "KVM is unavailable on this host. You can create the VM and start it later.")}</p>}
      <div className="vm-form-actions">
        <button type="button" className="secondary" disabled={saving} onClick={onClose}>{t("Luk", "Close")}</button>
        {host?.capabilities.isoImport && onImport && <button type="button" className="secondary" disabled={saving} onClick={() => onImport(host.id)}>{t("Hent ISO’er", "Download ISOs")}</button>}
        <button type="submit" className="primary" disabled={saving || (!host && pending.current === null)}>
          {saving ? t("Gemmer…", "Submitting…") : pending.current ? t("Gentag anmodning", "Retry request") : t("Opret VM", "Create VM")}
        </button>
      </div>
    </form>
  </section>;
}

const states: Record<string, [string, string]> = {
  queued: ["I kø", "Queued"], running: ["Kører", "Running"], retrying: ["Prøver igen", "Retrying"],
  completed: ["Fuldført", "Completed"], failed: ["Fejlet", "Failed"], recovery_required: ["Kræver kontrol", "Needs review"],
  stopped: ["Stoppet", "Stopped"], suspended: ["Sat på pause", "Paused"], stopping: ["Lukker ned", "Shutting down"],
  crashed: ["Styrtet", "Crashed"], unknown: ["Ukendt", "Unknown"],
};

function stateText(state: string, t: Translate) {
  return states[state] ? t(...states[state]) : state;
}

export function Jobs({ hosts, initialID, language, t }: {
  hosts: Host[];
  initialID: string;
  language: Language;
  t: Translate;
}) {
  const [rows, setRows] = useState<Job[] | null>(null);
  const [id, setID] = useState(initialID);
  const [detail, setDetail] = useState<JobDetail | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  useEffect(() => {
    let active = true;
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const [items, selected] = await Promise.all([
          api<Job[]>("/jobs"),
          id ? api<JobDetail>("/jobs/" + id) : Promise.resolve(null),
        ]);
        if (active) {
          setRows(items);
          setDetail(selected);
          setFailure(null);
        }
      } catch (error) {
        if (active) setFailure(error);
      } finally {
        if (active) next = setTimeout(read, 2000);
      }
    }
    void read();
    return () => { active = false; clearTimeout(next); };
  }, [id]);

  const byID = new Map(hosts.map(host => [host.id, host.name]));
  const format = (value: string) => new Date(value).toLocaleString(language === "da" ? "da-DK" : "en-GB");
  return <>
    <header className="page-heading"><h1>{t("Opgaver", "Jobs")}</h1></header>
    {failure !== null && <p role="alert" className="error">{errorText(failure,t)}</p>}
    <div className="inventory-layout">
      <section className="surface">
        <div className="table-wrap">
          <table>
            <thead><tr><th scope="col">{t("Opgave", "Job")}</th><th scope="col">{t("Vært", "Host")}</th><th scope="col">Status</th></tr></thead>
            <tbody>{rows?.map(job => <tr key={job.id} data-selected={id === job.id}>
              <td><button className="resource-link" type="button" aria-pressed={id === job.id} onClick={() => setID(job.id)}>
                <span><strong>{job.request.name}</strong><small>{job.kind === "iso.download" ? t("ISO-download", "ISO download") : t("VM-oprettelse", "VM creation")} · {format(job.createdAt)}</small></span>
              </button></td>
              <td>{byID.get(job.hostId) ?? "—"}</td>
              <td><span className="status" data-state={job.status}><i aria-hidden="true" />{job.kind === "iso.download" && job.status === "running" ? t("Henter", "Downloading") : stateText(job.status,t)}</span></td>
            </tr>)}</tbody>
          </table>
        </div>
        {!rows?.length && <p className="empty">{rows ? t("Ingen opgaver endnu.", "No jobs yet.") : t("Indlæser opgaver…", "Loading jobs…")}</p>}
      </section>
      {detail?.id === id && <aside className="surface detail" aria-label={t("Opgavens forløb", "Job history")}>
        <header className="section-heading"><h2>{detail.request.name}</h2></header>
        {detail.kind === "vm.create" && detail.result && <dl className="properties">
          <dt>VM UUID</dt><dd className="mono">{detail.result.id}</dd>
          <dt>{t("VM-tilstand", "VM state")}</dt><dd>{stateText(detail.result.state,t)}</dd>
        </dl>}
        {detail.kind === "iso.download" && <ISOProgress job={detail} t={t} language={language} />}
        <ol className="job-events">{detail.events.map((item, index) => <li key={index}>
          <strong>{stateText(item.status,t)}</strong> <time dateTime={item.at}>{format(item.at)}</time>
          {item.detail && <small>{errorText(new RequestError(0,item.detail),t)}</small>}
        </li>)}</ol>
      </aside>}
    </div>
  </>;
}

function ISOProgress({ job, t, language }: { job: ISOJob; t: Translate; language: Language }) {
  const format = new Intl.NumberFormat(language === "da" ? "da-DK" : "en-GB", { maximumFractionDigits: 1 });
  const units = (amount: number) => format.format(amount / 2 ** 20) + " MiB";
  const progress = job.progress;
  const rate = progress?.bytesPerSecond;
  return <dl className="properties">
    <dt>{t("Kilde", "Source")}</dt><dd>{job.request.source}</dd>
    {job.request.catalog && <>
      <dt>{t("Udgave", "Release")}</dt><dd>{job.request.catalog.product} {job.request.catalog.version}</dd>
      <dt>{t("Kontrol af katalog", "Catalog verification")}</dt><dd>{t("Signeret af udgiveren", "Publisher signature verified")}</dd>
    </>}
    {progress && !job.result && <>
      <dt>{t("Hentet", "Downloaded")}</dt><dd>
        {units(progress.bytes)}{progress.total ? " / " + units(progress.total) : ""}
        {progress.total ? <progress aria-label={t("ISO-download", "ISO download")} value={progress.bytes} max={progress.total} /> : null}
      </dd>
      {job.status === "running" && rate ? <>
        <dt>{t("Hastighed", "Speed")}</dt><dd>{units(rate)}/s</dd>
        {progress.total ? <><dt>{t("Tid tilbage", "Time remaining")}</dt><dd>{format.format(Math.ceil((progress.total - progress.bytes) / rate))} s</dd></> : null}
      </> : null}
    </>}
    {job.result && <>
      <dt>{t("Størrelse", "Size")}</dt><dd>{units(job.result.bytes)}</dd>
      <dt>SHA256</dt><dd className="mono digest">{job.result.sha256}</dd>
      <dt>{t("Kontrol", "Verification")}</dt><dd>{job.result.verified ? t("Matcher angivet SHA256", "Matches supplied SHA256") : t("SHA256 beregnet", "SHA256 calculated")}</dd>
      <dt>{t("Opbevaring", "Retention")}</dt><dd>{t("Permanent", "Permanent")}{job.result.reused ? " · " + t("genbrugt", "reused") : ""}</dd>
    </>}
  </dl>;
}
