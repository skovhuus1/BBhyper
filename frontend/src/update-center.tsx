import { useEffect, useState } from "react";
import { api, RequestError, type Host, type UpdateChannel, type UpdateJob, type UpdateRelease, type UpdateState } from "./api";
import { errorText, type Language, type Translate } from "./i18n";
import { stateText } from "./vms";

const channels: Record<UpdateChannel, [string, string]> = {
  stable: ["Stabil", "Stable"],
  beta: ["Beta", "Beta"],
  development: ["Udvikling", "Development"],
};

function isPending(job: UpdateJob) {
  return job.status === "queued" || job.status === "retrying";
}

export default function UpdateCenter({ csrf, hosts, language, t, openJob }: {
  csrf?: string;
  hosts: Host[];
  language: Language;
  t: Translate;
  openJob?: (id: string) => void;
}) {
  const [snapshot, setSnapshot] = useState<UpdateState | null>(null);
  const [channel, setChannel] = useState<UpdateChannel>("stable");
  const [release, setRelease] = useState<UpdateRelease | null>();
  const [busy, setBusy] = useState("");
  const [readError, setReadError] = useState<unknown>(null);
  const [actionError, setActionError] = useState<unknown>(null);

  useEffect(() => {
    let active = true;
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const state = await api<UpdateState>("/updates");
        if (active) {
          setSnapshot(state);
          setReadError(null);
        }
      } catch (error) {
        if (active) setReadError(error);
      } finally {
        if (active) next = setTimeout(read, 3000);
      }
    }
    void read();
    return () => { active = false; clearTimeout(next); };
  }, []);

  async function check() {
    setRelease(undefined);
    setBusy("check");
    setActionError(null);
    try {
      setRelease((await api<{ release: UpdateRelease | null }>("/updates/check", "POST", { channel }, csrf)).release);
    } catch (error) {
      setActionError(error);
    } finally {
      setBusy("");
    }
  }

  async function change(path: string, data?: object) {
    setBusy(path);
    setActionError(null);
    try {
      const job = await api<UpdateJob>(path, "POST", data, csrf);
      setSnapshot(current => current && {
        ...current,
        downloads: [job, ...current.downloads.filter(item => item.id !== job.id)].slice(0, 30),
      });
    } catch (error) {
      setActionError(error);
    } finally {
      setBusy("");
    }
  }

  const locale = language === "da" ? "da-DK" : "en-GB";
  const currentJob = snapshot?.downloads.find(job => job.request.manifestId === release?.id);
  const pending = currentJob && (isPending(currentJob) || currentJob.status === "running");
  const packageSize = release?.manifest.artifacts.find(artifact => artifact.name === "bbhyper-update-amd64.tar.zst")?.size;
  return <>
    <header className="page-heading"><h1>{t("Opdateringscenter", "Update Center")}</h1></header>
    {readError !== null && <p role="alert" className="error">{errorText(readError, t)}</p>}
    {actionError !== null && <p role="alert" className="error">{errorText(actionError, t)}</p>}
    <div className="update-layout">
      <section className="surface" aria-label={t("Søg efter opdateringer", "Check for updates")}>
        <div className="update-panel">
          <dl className="update-summary">
            <div><dt>{t("Installeret version", "Installed version")}</dt><dd>{snapshot?.installedVersion || "—"}</dd></div>
            <div><dt>{t("Udgivelseskilde", "Release source")}</dt><dd>{snapshot?.repository || "—"}</dd></div>
          </dl>
          <form className="update-controls" onSubmit={event => { event.preventDefault(); void check(); }}>
            <label><span id="update-channel-label">{t("Kanal", "Channel")}</span>
              <select aria-labelledby="update-channel-label" value={channel} disabled={!!busy} onChange={event => {
                setChannel(event.currentTarget.value as UpdateChannel);
                setRelease(undefined);
                setActionError(null);
              }}>
                {Object.entries(channels).map(([value, name]) => <option key={value} value={value}>{t(...name)}</option>)}
              </select>
            </label>
            <button type="submit" className="primary" disabled={!snapshot?.ready || !!busy}>
              {busy === "check" ? t("Søger efter opdateringer…", "Checking for updates…") : t("Søg efter opdateringer", "Check for updates")}
            </button>
          </form>
          {snapshot?.issue && <p className="muted" role="status">{errorText(new RequestError(503, snapshot.issue), t)}</p>}
          {release === null && <p className="muted" role="status">{t("Der er ingen nyere godkendt udgivelse i denne kanal.", "There is no newer approved release in this channel.")}</p>}
        </div>
      </section>
      {release && <section className="surface">
        <header className="section-heading"><h2>{t("Tilgængelig version", "Available version")} {release.manifest.version}</h2></header>
        <div className="update-panel">
          {release.releaseNotes && <p className="update-notes">{release.releaseNotes}</p>}
          {packageSize !== undefined && <p className="muted">{new Intl.NumberFormat(locale, { maximumFractionDigits: 1 }).format(packageSize / 1024 ** 2)} MiB</p>}
          <div className="update-controls">
            <button type="button" className="primary" disabled={!snapshot?.ready || !!busy || !!pending} onClick={() =>
              void change("/updates/download", { channel, manifestId: release.id, jobId: crypto.randomUUID() })}>
              {t("Hent opdatering", "Download update")}
            </button>
            {currentJob && <span role="status">{stateText(currentJob.status, t)}</span>}
          </div>
        </div>
      </section>}
      <section className="surface">
        <header className="section-heading"><h2>{t("Downloadhistorik", "Download history")}</h2></header>
        {snapshot?.downloads.length ? <div className="table-wrap">
          <table>
            <thead><tr><th scope="col">{t("Udgivelse", "Release")}</th><th scope="col">{t("Kanal", "Channel")}</th>
              <th scope="col">Status</th><th scope="col">{t("Oprettet", "Created")}</th><th scope="col">{t("Handlinger", "Actions")}</th></tr></thead>
            <tbody>{snapshot.downloads.map(job => <tr key={job.id}>
              <td>{job.result?.manifest.version ?? job.request.manifestId.slice(0, 12)}</td>
              <td>{t(...channels[job.request.channel])}</td>
              <td><span className="status" data-state={job.status}><i aria-hidden="true" />{stateText(job.status, t)}</span>
                {job.errorCode && <small className="update-job-error">{errorText(new RequestError(0, job.errorCode), t)}</small>}</td>
              <td>{new Date(job.createdAt).toLocaleString(locale)}</td>
              <td><div className="update-controls">
                {openJob && <button type="button" className="secondary" onClick={() => openJob(job.id)}>{t("Se opgave", "View job")}</button>}
                {isPending(job) && <button type="button" className="secondary" disabled={!!busy}
                  onClick={() => void change("/updates/jobs/" + job.id + "/cancel")}>{t("Annuller", "Cancel")}</button>}
                {["failed", "recovery_required", "canceled"].includes(job.status) && <button type="button" className="secondary"
                  disabled={!snapshot.ready || !!busy} onClick={() => void change("/updates/jobs/" + job.id + "/retry")}>{t("Prøv igen", "Retry")}</button>}
              </div></td>
            </tr>)}</tbody>
          </table>
        </div> : <p className="empty">{snapshot ? t("Ingen hentninger endnu.", "No downloads yet.") : t("Indlæser hentninger…", "Loading downloads…")}</p>}
      </section>
      {hosts.length > 0 && <section className="surface">
        <header className="section-heading"><h2>{t("Agentversion pr. vært", "Agent version by host")}</h2></header>
        <div className="table-wrap"><table>
          <thead><tr><th scope="col">{t("Vært", "Host")}</th><th scope="col">{t("Agentversion", "Agent version")}</th></tr></thead>
          <tbody>{hosts.map(host => <tr key={host.id}><td>{host.name}</td><td>{host.version || "—"}</td></tr>)}</tbody>
        </table></div>
      </section>}
    </div>
  </>;
}
