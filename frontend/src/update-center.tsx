import { QuickUpdate } from "./quick-update";
import { StudioExplorer } from "./studio-explorer";
import { PageSections, PageSummary } from "./page-summary";
import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { api, RequestError, type BootNodeUpdate, type BootUpdateJob, type Host, type HostBootUpdate, type NodeUpdateJob, type UpdateChannel, type UpdateJob, type UpdateRelease, type UpdateState } from "./api";
import { errorText, type Language, type Translate } from "./i18n";
import { bootActionName, stateText } from "./vms";

const channels: Record<UpdateChannel, [string, string]> = {
  stable: ["Stabil", "Stable"],
  beta: ["Beta", "Beta"],
  development: ["Udvikling", "Development"],
};

function isPending(job: UpdateJob | NodeUpdateJob | BootUpdateJob) {
  return job.status === "queued" || job.status === "retrying";
}

const bootLabels: Record<BootNodeUpdate["state"], [string, string]> = {
  scheduled: ["Afventer genstart", "Waiting for reboot"],
  rebooting: ["Genstart iværksat", "Reboot requested"],
  reboot_failed: ["Genstart fejlede", "Reboot failed"],
  installed: ["Installeret", "Installed"],
  failed: ["Installation fejlede", "Installation failed"],
  recovery_required: ["Kræver gendannelse", "Recovery required"],
  canceled: ["Annulleret", "Canceled"],
  not_scheduled: ["Ingen aktiv reservation", "No active reservation"],
};

function UpdateTable({ labelledBy, headers, rows, focusRow }: {
  labelledBy: string;
  headers: string[];
  rows: { id: string; cells: ReactNode[] }[];
  focusRow?: { id: string; ref: RefObject<HTMLTableRowElement | null> };
}) {
  return <div className="table-wrap update-table">
    <table role="table" aria-labelledby={labelledBy}>
      <thead role="rowgroup"><tr role="row">{headers.map(header =>
        <th key={header} scope="col" role="columnheader">{header}</th>)}</tr></thead>
      <tbody role="rowgroup">{rows.map(({ id, cells }) => <tr key={id} role="row"
        ref={focusRow?.id === id ? focusRow.ref : undefined} tabIndex={focusRow?.id === id ? -1 : undefined}>
        {headers.map((header, index) => {
          const value = cells[index];
          return <td key={header} role="cell" data-empty={value == null || value === false ? "true" : undefined}>
            <span className="update-cell-label" aria-hidden="true">{header}</span>
            <div className="update-cell-value">{value}</div>
          </td>;
        })}
      </tr>)}</tbody>
    </table>
  </div>;
}

function BootObservation({ job, observation, locale, t }: {
  job: BootUpdateJob;
  observation?: HostBootUpdate;
  locale: string;
  t: Translate;
}) {
  if (!observation) {
    return <span>{t("Afventer første værtsstatus", "Waiting for the first host status")}</span>;
  }
  const update = observation.boot.update;
  const observed = new Date(observation.observedAt);
  const predatesJob = observed.getTime() < Date.parse(job.createdAt);
  return <>
    <span>{!update ? t("Ingen aktiv reservation", "No active reservation") :
      update.planId === job.request.planId ? `${t(...bootLabels[update.state])} · ${update.version}` :
        t("Værten rapporterer en anden plan", "The host reports a different plan")}</span>
    <small className="update-job-error">
      {predatesJob ? t("Målt før opgaven", "Observed before this job") : t("Senest observeret", "Last observed")}{" "}
      <time dateTime={observation.observedAt}>{observed.toLocaleString(locale)}</time>
    </small>
  </>;
}

export default function UpdateCenter({ canPower, csrf, hosts, language, t, openJob, focus }: {
  canPower: boolean;
  csrf?: string;
  hosts: Host[];
  language: Language;
  t: Translate;
  openJob?: (id: string) => void;
  focus?: { hostId: string };
}) {
  const [snapshot, setSnapshot] = useState<UpdateState | null>(null);
  const [channel, setChannel] = useState<UpdateChannel>("stable");
  const [release, setRelease] = useState<UpdateRelease | null>();
  const [busy, markBusy] = useState("");
  const pollGeneration=useRef(0);
  function setBusy(action:string){
    if(action)pollGeneration.current++;
    markBusy(action);
  }
  const [readError, setReadError] = useState<unknown>(null);
  const [actionError, setActionError] = useState<unknown>(null);
  const [deliveryHost, setDeliveryHost] = useState("");
  const [deliveryPackage, setDeliveryPackage] = useState("");
  const [offlineID, setOfflineID] = useState("");
  const [offlineChannel, setOfflineChannel] = useState<UpdateChannel>("stable");
  const initializedChannel = useRef(false);
  const deliveryRequest = useRef<{ key: string; jobId: string } | null>(null);
  const planRequests = useRef(new Map<string, string>());
  const [approval, setApproval] = useState<{ jobId: string; revision: string; config: boolean } | null>(null);
  const [vmReview,setVMReview]=useState<{hostId:string}>();
  const [restartApproval, setRestartApproval] = useState<{ hostId: string; revision: string } | null>(null);
  const focusedRow = useRef<HTMLTableRowElement>(null);
  const hasFocusedHost = !!focus && !!snapshot?.bootHosts?.some(host => host.hostId === focus.hostId && host.boot.update);

  useEffect(() => {
    if (!hasFocusedHost) return;
    focusedRow.current?.scrollIntoView({ block: "nearest", inline: "nearest" });
    focusedRow.current?.focus({ preventScroll: true });
  }, [focus, hasFocusedHost]);

  useEffect(() => {
    // Only the active operation may refresh status while it is running.
    if(busy)return;
    let active = true;
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      const generation=pollGeneration.current;
      try {
        const state = await api<UpdateState>("/updates");
        if (active && generation===pollGeneration.current) {
          if (!initializedChannel.current && state.installedVersion) {
            initializedChannel.current = true;
            const installed = state.installedVersion;
            const initial = installed.includes("-dev.") ? "development" : installed.includes("-beta.") ? "beta" : "stable";
            setChannel(initial);
            setOfflineChannel(initial);
          }
          setSnapshot(state);
          setReadError(null);
        }
      } catch (error) {
        if (active && generation===pollGeneration.current) setReadError(error);
      } finally {
        if (active) next = setTimeout(read, 3000);
      }
    }
    void read();
    return () => { active = false; clearTimeout(next); };
  }, [busy]);

  async function evacuate(clusterId:string,nodes:HostBootUpdate[],form:HTMLFormElement) {
    if(!csrf||busy)return;
    const data=new FormData(form);
    const source=String(data.get("source"));
    const vm=String(data.get("vm")||"");
    const target=String(data.get("target")||"");
    const origin=nodes.find(n=>n.hostId===source);
    const destination=nodes.find(n=>n.hostId===target);
    const label=vm?origin?.guests?.find(g=>g.id===vm)?.name:undefined;
    if(!origin || vm && (!label||!destination||source===target))return;
    const summary=vm?label+" · "+origin.host+" → "+destination?.host:t("Evakuér alle egnede VM’er og lås for nye placeringer på ","Evacuate eligible VMs and block new placements on ")+origin.host;
    if(!window.confirm(summary+"\n"+t("Liveflytning foretrækkes. Andre profiler kræver nedlukning og genstart af gæsten. Værten genstartes ikke.","Live migration is preferred. Other profiles require guest shutdown and restart. The host will not reboot.")))return;
    setBusy("rollout");setActionError(null);
    try {
      await api("/updates/clusters/"+clusterId+"/rollout","POST",{id:crypto.randomUUID(),source,approved:true,...(vm?{action:"migrate",vm,target}:{action:"maintenance"})},csrf);
      setSnapshot(await api<UpdateState>("/updates"));
    } catch(error){setActionError(error)} finally{setBusy("")}
  }

  async function rollout(clusterId: string, action: "start" | "resume" | "cancel", id: string, move=false) {
    if (!csrf || busy || !snapshot) return;
    const nodes = snapshot.bootHosts?.filter(h => h.clusterId === clusterId) ?? [];
    const sequence = snapshot.rollouts?.find(r => r.id === id);
    const evacuate=sequence?.evacuate ?? move;
    const automatic=sequence ? !!sequence.steps[0]?.automatic : move;
    const order = sequence ? sequence.steps.slice(sequence.index).map(s=>nodes.find(h=>h.hostId===s.hostId)?.host ?? s.hostId) : nodes.map(h=>h.host);
    if (!window.confirm(action==="cancel"&&sequence?.steps[0]?.mode==="maintenance"?t("Afslut vedligeholdelse og tillad nye placeringer?","Leave maintenance and allow new placements?"):action === "cancel" ? t("Stop resten af udrulningen? En afsendt genstart kan fortsætte.", "Stop the remaining rollout? A dispatched restart may continue.") :
      automatic ? t("Flyt kompatible VM’er live. Ved forskellige CPU- eller QEMU-profiler lukkes VM’en ned og startes på målet med nedetid. Ubekræftet lager eller netværk stopper opdateringen. Godkend rækkefølgen. ","Live migrate compatible VMs. Different CPU or QEMU profiles require shutdown and restart with downtime. Unverified storage or networking pauses the update. Approve this order. ")+order.join(" → ") :
      evacuate ? t("Egnede VM’er lukkes ned og startes på en anden vært. Det afbryder driften. Kræver delt QCOW2-disk, samme VM-konfiguration og klyngeejerskab. Godkend flytning og genstart i denne rækkefølge. ","Eligible VMs shut down and restart on another host, causing downtime. Requires shared QCOW2, matching VM configuration and cluster ownership. Approve migration and reboot in this order. ")+order.join(" → ") :
      t("Godkend én genstart ad gangen. Aktive gæster sætter forløbet på pause. ", "Approve one restart at a time. Active guests pause the rollout. ") + order.join(" → "))) return;
    setBusy("rollout"); setActionError(null);
    try {
      await api("/updates/clusters/"+clusterId+"/rollout","POST",{id,action,approved:true,evacuate,automatic,
        hosts:nodes.map(h=>({hostId:h.hostId, revision:h.boot.revision}))},csrf);
      setSnapshot(await api<UpdateState>("/updates"));
    } catch (error) {setActionError(error);}
    finally {setBusy("");}
  }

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
      const job = await api<UpdateJob | NodeUpdateJob | BootUpdateJob>(path, "POST", data, csrf);
      setSnapshot(current => {
        if (!current) return current;
        if (job.kind === "update.boot") {
          return { ...current, bootJobs: [job, ...(current.bootJobs ?? []).filter(item => item.id !== job.id)].slice(0, 30) };
        }
        if (job.kind === "update.plan" || job.kind === "update.prepare") {
          return { ...current, plans: [job, ...(current.plans ?? []).filter(item => item.id !== job.id)].slice(0, 30) };
        }
        const field = job.kind === "update.deliver" ? "distributions" : "downloads";
        return { ...current, [field]: [job, ...(current[field] ?? []).filter(item => item.id !== job.id)].slice(0, 30) };
      });
      return true;
    } catch (error) {
      setActionError(error);
      return false;
    } finally {
      setBusy("");
    }
  }

  const locale = language === "da" ? "da-DK" : "en-GB";
  const currentJob = snapshot?.downloads.find(job => job.request.manifestId === release?.id);
  const pending = currentJob && (isPending(currentJob) || currentJob.status === "running");
  const packageSize = release?.manifest.artifacts.find(artifact => artifact.name === "bbhyper-update-amd64.tar.zst")?.size;
  const packages = new Map((snapshot?.downloads ?? [])
    .filter(job => job.status === "completed" && job.result)
    .map(job => [job.request.manifestId, job]));
  const chosen = packages.get(deliveryPackage);
  const manifestId = chosen?.request.manifestId ?? offlineID.trim();
  const deliveryChannel = chosen?.request.channel ?? offlineChannel;
  const canSend = !!snapshot?.distributionReady && !busy && hosts.some(host => host.id === deliveryHost) && /^[a-f0-9]{64}$/.test(manifestId);
  const hostNames = new Map(hosts.map(host => [host.id, host.name]));
  const bootHosts = new Map((snapshot?.bootHosts ?? []).map(host => [host.hostId, host]));
  const pendingBootHosts = new Set((snapshot?.bootJobs ?? [])
    .filter(job => job.status === "running" || isPending(job)).map(job => job.hostId));

  async function sendPackage() {
    if (!canSend) return;
    const key = `${deliveryHost}/${deliveryChannel}/${manifestId}`;
    if (deliveryRequest.current?.key !== key) deliveryRequest.current = { key, jobId: crypto.randomUUID() };
    if (await change("/updates/distribute", { hostId: deliveryHost, channel: deliveryChannel, manifestId, jobId: deliveryRequest.current.jobId })) {
      deliveryRequest.current = null;
    }
  }

  async function submitNodePlan(path: string) {
    let jobId = planRequests.current.get(path);
    if (!jobId) {
      jobId = crypto.randomUUID();
      planRequests.current.set(path, jobId);
    }
    if (await change(path, { jobId })) planRequests.current.delete(path);
  }

  async function submitBootAction(path: string, input: { revision: string; replaceConfig?: boolean; planId?: string; approved?: boolean }) {
    const key = `${path}/${input.revision}/${input.planId ?? ""}/${input.replaceConfig ?? false}`;
    let jobId = planRequests.current.get(key);
    if (!jobId) {
      jobId = crypto.randomUUID();
      planRequests.current.set(key, jobId);
    }
    if (await change(path, { ...input, jobId })) {
      planRequests.current.delete(key);
      setApproval(null);
      setRestartApproval(null);
    }
  }

  function planUnavailable(sourceJobId: string, prepare: boolean) {
    return !!snapshot?.plans?.some(job => job.request.sourceJobId === sourceJobId &&
      (job.status === "running" || isPending(job) || (prepare && (job.status === "completed" || job.errorCode === "update_plan_changed"))));
  }
  return <>
    <header className="page-heading">
      <div className="page-heading-identity">
        <span className="page-heading-icon"><span className="symbol symbol-update" aria-hidden="true" /></span>
        <div><h1>{t("Opdateringscenter", "Update Center")}</h1>
          <p>{t("Administrer signerede udgaver og installation på værterne.", "Manage signed releases and installation on hosts.")}</p></div>
      </div>
    </header>
    <PageSections label={t("Opdateringsafsnit", "Update sections")} items={[
      { id: "update-source", label: t("Udgaver", "Releases") },
      { id: "update-downloads-heading", label: t("Downloadhistorik", "Download history") },
      { id: "update-distribution-heading", label: t("Distribution", "Distribution") },
      ...(snapshot?.plans?.length ? [{ id: "update-plans-heading", label: t("Planer", "Plans") }] : []),
      ...(snapshot?.bootJobs?.length ? [{ id: "update-boot-jobs-heading", label: t("Startopgaver", "Boot jobs") }] : []),
      ...(hosts.length ? [{ id: "update-agent-heading", label: t("Værter", "Hosts") }] : []),
    ]} />
    {snapshot && <PageSummary label={t("Versionsoverblik", "Version overview")} items={[
      {label:t("Installeret version", "Installed version"), value:snapshot.installedVersion || "—", icon:"update"},
      {label:t("Fundet udgave", "Discovered release"), value:release?.manifest.version ?? "—", icon:"storage"},
      {label:t("Værter", "Hosts"), value:hosts.length, icon:"host"},
      {label:t("Udgivelseskilde", "Release source"), value:snapshot.ready ? t("Klar", "Ready") : t("Kræver handling", "Needs attention"), icon:"pulse"},
    ]} />}
    {readError !== null && <p role="alert" className="error">{errorText(readError, t)}</p>}
    {actionError !== null && <p role="alert" className="error">{errorText(actionError, t)}</p>}
    <div className="update-layout">
      {snapshot && csrf && <QuickUpdate review={vmReview} state={snapshot} hosts={hosts} csrf={csrf} canPower={canPower} release={release} busy={busy} setBusy={setBusy} refresh={setSnapshot} t={t} focus={focus?.hostId}/>}
      <div className="update-release-layout">
        <section className="surface page-section-target" tabIndex={-1} id="update-source" aria-labelledby="update-source-heading">
          <header className="section-heading"><h2 id="update-source-heading">{t("Udgivelseskilde", "Release source")}</h2></header>
          <div className="update-panel">
            <dl className="update-summary">
              <div><dt>{t("Installeret version", "Installed version")}</dt><dd>{snapshot?.installedVersion || "—"}</dd></div>
              <div><dt>{t("Udgivelseskilde", "Release source")}</dt><dd>{t("BBHyper · via Management API", "BBHyper · via Management API")}</dd></div>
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
        {release && <section className="surface update-release">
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
      </div>
      <section className="surface">
        <header className="section-heading"><h2 id="update-downloads-heading" className="page-section-target" tabIndex={-1}>{t("Downloadhistorik", "Download history")}</h2></header>
        {snapshot?.downloads.length ? <UpdateTable labelledBy="update-downloads-heading"
          headers={[t("Udgivelse", "Release"), t("Kanal", "Channel"), "Status", t("Oprettet", "Created"), t("Handlinger", "Actions")]}
          rows={snapshot.downloads.map(job => ({ id: job.id, cells: [
              job.result?.manifest.version ?? job.request.manifestId.slice(0, 12),
              t(...channels[job.request.channel]),
              <><span className="status" data-state={job.status}><i aria-hidden="true" />{stateText(job.status, t)}</span>
                {job.errorCode && <small className="update-job-error">{errorText(new RequestError(0, job.errorCode), t)}</small>}</>,
              <time dateTime={job.createdAt}>{new Date(job.createdAt).toLocaleString(locale)}</time>,
              <div className="update-controls">
                {openJob && <button type="button" className="secondary" onClick={() => openJob(job.id)}>{t("Se opgave", "View job")}</button>}
                {isPending(job) && <button type="button" className="secondary" disabled={!!busy}
                  onClick={() => void change("/updates/jobs/" + job.id + "/cancel")}>{t("Annuller", "Cancel")}</button>}
                {["failed", "recovery_required", "canceled"].includes(job.status) && <button type="button" className="secondary"
                  disabled={!snapshot.ready || !!busy} onClick={() => void change("/updates/jobs/" + job.id + "/retry")}>{t("Prøv igen", "Retry")}</button>}
              </div>,
            ] }))} /> : <p className="empty">{snapshot ? t("Ingen hentninger endnu.", "No downloads yet.") : t("Indlæser hentninger…", "Loading downloads…")}</p>}
      </section>
      <section className="surface">
        <header className="section-heading"><h2 id="update-distribution-heading" className="page-section-target" tabIndex={-1}>{t("Distribuér opdateringspakke", "Distribute update package")}</h2></header>
        <div className="update-panel">
          <form className="update-controls" onSubmit={event => { event.preventDefault(); void sendPackage(); }}>
            <label><span id="update-destination-label">{t("Destinationsnode", "Destination node")}</span>
              <select aria-labelledby="update-destination-label" value={deliveryHost} disabled={!!busy} onChange={event => setDeliveryHost(event.currentTarget.value)}>
                <option value="">{t("Vælg node", "Select a node")}</option>
                {hosts.map(host => <option key={host.id} value={host.id}>{host.name}</option>)}
              </select>
            </label>
            <label><span id="update-package-label">{t("Pakke", "Package")}</span>
              <select aria-labelledby="update-package-label" value={deliveryPackage} disabled={!!busy} onChange={event => setDeliveryPackage(event.currentTarget.value)}>
                <option value="">{t("Angiv manifest-id", "Enter manifest ID")}</option>
                {[...packages].map(([id, job]) => <option key={id} value={id}>
                  {job.result?.manifest.version ?? id} · {t(...channels[job.request.channel])}
                </option>)}
              </select>
            </label>
            {!chosen && <>
              <label><span id="update-offline-id-label">{t("Manifest-id fra import", "Manifest ID from import")}</span>
                <input aria-labelledby="update-offline-id-label" value={offlineID} maxLength={64} disabled={!!busy} onChange={event => setOfflineID(event.currentTarget.value)} />
              </label>
              <label><span id="update-offline-channel-label">{t("Pakkens kanal", "Package channel")}</span>
                <select aria-labelledby="update-offline-channel-label" value={offlineChannel} disabled={!!busy} onChange={event => setOfflineChannel(event.currentTarget.value as UpdateChannel)}>
                  {Object.entries(channels).map(([value, name]) => <option key={value} value={value}>{t(...name)}</option>)}
                </select>
              </label>
            </>}
            <button type="submit" className="primary" disabled={!canSend}>{t("Send pakke", "Send package")}</button>
          </form>
        </div>
        {!!snapshot?.distributions?.length && <UpdateTable labelledBy="update-distribution-heading"
          headers={[t("Node", "Node"), t("Udgivelse", "Release"), "Status", t("Handlinger", "Actions")]}
          rows={snapshot.distributions.map(job => ({ id: job.id, cells: [
            hostNames.get(job.hostId) ?? job.hostId,
            job.result?.manifest.version ?? job.request.manifestId.slice(0, 12),
            <><span className="status" data-state={job.status}><i aria-hidden="true" />{stateText(job.status, t)}</span>
              {job.errorCode && <small className="update-job-error">{errorText(new RequestError(0, job.errorCode), t)}</small>}</>,
            <div className="update-controls">
              {openJob && <button type="button" className="secondary" onClick={() => openJob(job.id)}>{t("Se opgave", "View job")}</button>}
              {job.status === "completed" && <button type="button" className="secondary" disabled={!!busy || !snapshot.distributionReady || planUnavailable(job.id, false)}
                onClick={() => void submitNodePlan("/updates/distributions/" + job.id + "/plan")}>{t("Forhåndsvis på noden", "Preview on node")}</button>}
              {isPending(job) && <button type="button" className="secondary" disabled={!!busy}
                onClick={() => void change("/updates/distributions/" + job.id + "/cancel")}>{t("Annuller", "Cancel")}</button>}
              {["failed", "recovery_required", "canceled"].includes(job.status) && <button type="button" className="secondary"
                disabled={!snapshot.distributionReady || !!busy} onClick={() => void change("/updates/distributions/" + job.id + "/retry")}>{t("Prøv igen", "Retry")}</button>}
            </div>,
          ] }))} />}
      </section>
      {!!snapshot?.plans?.length && <section className="surface">
        <header className="section-heading"><h2 id="update-plans-heading" className="page-section-target" tabIndex={-1}>{t("Nodeplaner", "Node update plans")}</h2></header>
        <UpdateTable labelledBy="update-plans-heading"
          headers={[t("Node", "Node"), t("Versioner", "Versions"), t("Filændringer", "File changes"), "Status", t("Handlinger", "Actions")]}
          rows={snapshot.plans.map(job => {
            const result = job.status === "completed" ? job.result : undefined;
            const preparing = job.kind === "update.prepare";
            const path = `/updates/${preparing ? "preparations" : "plans"}/${job.id}`;
            const observation = bootHosts.get(job.hostId);
            const reservation = observation?.boot.update;
            const canSchedule = observation?.ready && !pendingBootHosts.has(job.hostId) &&
              (!reservation || !["scheduled", "rebooting", "reboot_failed"].includes(reservation.state)) &&
              !(reservation?.state === "installed" && reservation.planId === result?.planId);
            return { id: job.id, cells: [
              hostNames.get(job.hostId) ?? job.hostId,
              result ? `${result.installedVersion} → ${result.version}` : "—",
              result && <>
                <span>{result.add} {t("tilføjes", "added")} · {result.replace} {t("udskiftes", "replaced")} · {result.keep} {t("beholdes", "kept")}</span>
                {!!result.reviewConfig.length && <details><summary>{t("Konfiguration til gennemgang", "Configuration to review")}</summary>
                  <ul>{result.reviewConfig.map(file => <li className="mono" key={file}>{file}</li>)}</ul>
                </details>}
              </>,
              <><span className="status" data-state={job.status}><i aria-hidden="true" />{job.status === "completed" ?
                (preparing ? t("Klargjort", "Prepared") : t("Kompatibel", "Compatible")) : stateText(job.status, t)}</span>
                {job.errorCode && <small className="update-job-error">{errorText(new RequestError(0, job.errorCode), t)}</small>}</>,
              <div className="update-controls">
                {openJob && <button type="button" className="secondary" onClick={() => openJob(job.id)}>{t("Se opgave", "View job")}</button>}
                {!preparing && job.status === "completed" && result && <button type="button" className="primary"
                  disabled={!!busy || !snapshot.distributionReady || planUnavailable(job.id, true)}
                  onClick={() => void submitNodePlan(path + "/prepare")}>{t("Godkend og klargør plan", "Approve and prepare plan")}</button>}
                {preparing && result && observation && canSchedule && approval?.jobId !== job.id && <button type="button" className="primary" disabled={!!busy}
                  onClick={() => setApproval({ jobId: job.id, revision: observation.boot.revision, config: false })}>
                  {t("Planlæg til næste genstart", "Schedule on next reboot")}</button>}
                {preparing && result && approval?.jobId === job.id && <div className="update-panel">
                  <p>{t("Værten installerer pakken ved næste genstart.", "The host installs the package on the next reboot.")}</p>
                  {!!result.reviewConfig.length && <label><input type="checkbox" checked={approval.config}
                    onChange={event => setApproval({ ...approval, config: event.currentTarget.checked })} />
                    {t("Godkend udskiftning af de viste konfigurationsfiler", "Approve replacement of the listed configuration files")}</label>}
                  <div className="update-controls">
                    <button type="button" className="primary" disabled={!!busy || !canSchedule || observation?.boot.revision !== approval.revision ||
                      (result.reviewConfig.length > 0 && !approval.config)}
                      onClick={() => void submitBootAction(path + "/schedule", { revision: approval.revision, replaceConfig: approval.config })}>
                      {t("Godkend opstartopdatering", "Approve boot update")}</button>
                    <button type="button" className="secondary" onClick={() => setApproval(null)}>{t("Luk", "Close")}</button>
                  </div>
                </div>}
                {isPending(job) && <button type="button" className="secondary" disabled={!!busy}
                  onClick={() => void change(path + "/cancel")}>{t("Annuller", "Cancel")}</button>}
                {["failed", "recovery_required", "canceled"].includes(job.status) && job.errorCode !== "update_plan_changed" &&
                  <button type="button" className="secondary" disabled={!!busy || !snapshot.distributionReady}
                    onClick={() => void change(path + "/retry")}>{t("Prøv igen", "Retry")}</button>}
              </div>,
            ] };
          })} />
      </section>}
      {snapshot && [...new Set([...(snapshot.bootHosts??[]).map(h=>h.clusterId), ...(snapshot.rollouts??[]).map(r=>r.clusterId)])].map(clusterId=>{
        if(!clusterId) return null;
        const nodes=(snapshot.bootHosts??[]).filter(h=>h.clusterId===clusterId);
        const plan=snapshot.rollouts?.find(r=>r.clusterId===clusterId);
        const nodeName=(id:string)=>nodes.find(n=>n.hostId===id)?.host??id;
        const transferring=plan?.moves?.some(m=>m.phase!=="confirmed");
        const active=plan && ["running","paused"].includes(plan.state);
        const ready=nodes.length>=2 && nodes.every(h=>h.ready && h.canReboot && h.boot.update?.state==="scheduled" && h.boot.update.version===nodes[0].boot.update?.version);
        if(!plan && !ready && nodes.length<2) return null;
        const mode=plan?.steps[0]?.mode;
        const title=mode==="maintenance"?t("Vedligeholdelse","Maintenance"):mode==="migrate"||!ready&&!plan?t("VM-flytning","VM migration"):t("Klyngeopdatering","Cluster update");
        const labels:Record<string,string>={maintenance:t("Værten er tømt og lukket for nye placeringer","Host drained and closed for placement"),running:t("I gang","Running"),paused:t("På pause","Paused"),completed:t("Fuldført","Completed"),failed:t("Fejlet","Failed"),canceled:t("Annulleret","Canceled"),
          release:t("Frigiver kilde","Releasing source"),activate:t("Aktiverer mål","Activating target"),verify:t("Kontrollerer begge værter","Checking both hosts"),confirmed:t("Bekræftet","Confirmed"),
          migrating:t("Liveflytning af VM","Live migration"),releasing:t("Normal flytning med nedetid","Cold migration with downtime"),activating:t("Starter VM på målserveren","Starting VM on destination"),verifying:t("Kontrollerer VM på begge værter","Checking VM on both hosts"),moved:t("Flytning bekræftet","Move confirmed"),
          no_target:t("Ingen klargjort vært med ledig kapacitet og en tilsvarende VM","No prepared host with free capacity and a matching VM"),move_failed:t("Flytning ubekræftet. Kontrollér begge værter, og genoptag samme flytning.","Unconfirmed move. Check both hosts and resume the same move."),
          guest_health:t("Kontrollér flyttede VM’er. Entydig drift på målet er ikke bekræftet.","Check migrated VMs. Exclusive operation on the destination is unconfirmed."),
          guests:t("Flyt eller stop aktive gæster","Move or stop active guests"),health:t("Værtsfejl","Host failure"),timeout:t("Tidsgrænsen er nået","Timed out"),
          rebooting:t("Afventer genstart og versionskontrol","Awaiting reboot and version check"),reservation:t("En genstart er reserveret","A restart is reserved"),
          observation:t("Kontrollér værtskontakt","Check host contact"),membership:t("Klyngens medlemmer er ændret","Cluster membership changed"),permission:t("Godkendelsen er ikke længere gyldig","Approval expired"),
          job:t("Kontrollér genstartsopgaven","Check reboot job"),plan:t("Opdateringsplanen er ændret","Update plan changed"),conflict:t("Kontrollér andre opgaver","Check other jobs")};
        const progress=plan && (active || !ready);
        const ordered=progress ? plan.steps.map(s=>({id:s.hostId,name:nodeName(s.hostId)})) : nodes.map(n=>({id:n.hostId,name:n.host}));
        return <section className="surface rollout-panel" key={clusterId}>
          <header className="section-heading">
            <h2>{title} · {nodes[0]?.cluster??clusterId}</h2>
            {plan && <span className="rollout-state" data-state={plan.state}>{labels[plan.state]}</span>}
          </header>
          {plan && <p role="status">{mode?nodeName(plan.steps[0].hostId):plan.index+"/"+plan.steps.length+" · "+plan.steps[0]?.version} {plan.reason && " · "+labels[plan.reason]}</p>}
          {plan?.reason==="no_target" && <p>{t("Tilbage på kilden", "Remaining on source")} · {nodes.find(n=>n.hostId===plan.steps[plan.index]?.hostId)?.guests?.map(g=>g.name).join(", ")}</p>}
          <ol className="rollout-hosts" aria-label={t("Opdateringsrækkefølge","Update order")}>
            {ordered.map((n,i)=>{
              const done=progress && i<plan.index;
              const current=active && i===plan.index;
              return <li key={n.id} data-done={!!done} aria-current={current?"step":undefined}>
                <span>{done?"✓":i+1}</span><div><strong>{n.name}</strong>
                <small>{done?t("Opdateret","Updated"):current?t("Aktuel","Current"):progress?t("Afventer","Waiting"):t("Planlagt","Scheduled")}</small></div>
              </li>;
            })}
          </ol>
          {!!plan?.moves?.length && <details className="rollout-moves" open={transferring}>
            <summary>{t("VM-flytninger","VM migrations")} · {plan.moves.length}</summary>
            {plan.moves.map(m=><div className="rollout-move" key={m.from+m.vm}>
              <div><strong title={m.vm}>{m.name||m.vm}</strong>
                {m.reason && <small className="update-job-error">{m.reason==="profile"?t("CPU eller QEMU er ikke livekompatibel","CPU or QEMU is not live-compatible"):t("VM-profilen kræver genstart","VM profile requires restart")}</small>}</div>
              <span>{nodeName(m.from)} → {nodeName(m.to)}</span>
              <span className="rollout-method" data-live={m.live}>{m.live?t("Liveflytning","Live migration"):t("Normal flytning med nedetid","Cold migration with downtime")}</span>
              <span>{labels[m.phase]}</span>
            </div>)}
          </details>}
          {csrf&&!active&&nodes.length>=2&&<EvacuationControls nodes={nodes} t={t} busy={!!busy} submit={form=>void evacuate(clusterId,nodes,form)}/>}
          {ready && !active && <p className="rollout-help">{t("Automatisk flytning foretrækker liveflytning. Ved forskellige profiler genstartes VM’en på målet med nedetid.","Automatic migration prefers live migration. Different profiles require downtime to restart the VM on the destination.")}</p>}
          {csrf && <div className="account-actions">
            {ready && !active && <button className="secondary" disabled={!!busy} onClick={()=>void rollout(clusterId,"start",crypto.randomUUID())}>{t("Opdatér én vært ad gangen","Update one host at a time")} · {nodes[0].boot.update?.version}</button>}
            {ready && !active && <button className="primary" disabled={!!busy} onClick={()=>void rollout(clusterId,"start",crypto.randomUUID(),true)}>{t("Flyt VM’er automatisk og opdatér","Move VMs automatically and update")}</button>}
            {plan?.state==="paused" && plan.reason!=="maintenance" && <button className="primary" disabled={!!busy} onClick={()=>void rollout(clusterId,"resume",plan.id)}>{t("Genoptag","Resume")}</button>}
            {active && !transferring && <button className="secondary" disabled={!!busy} onClick={()=>void rollout(clusterId,"cancel",plan.id)}>{mode==="maintenance"?t("Afslut vedligeholdelse","Leave maintenance"):mode?t("Annuller flytning","Cancel migration"):t("Stop udrulning","Stop rollout")}</button>}
          </div>}
        </section>;
      })}
      {!!snapshot?.bootHosts?.some(host => host.boot.update) && <section className="surface">
        <header className="section-heading"><h2 id="update-boot-hosts-heading">{t("Værternes opstartopdateringer", "Host boot updates")}</h2></header>
        <UpdateTable labelledBy="update-boot-hosts-heading"
          focusRow={focus ? { id: focus.hostId, ref: focusedRow } : undefined}
          headers={[t("Vært", "Host"), t("Version", "Version"), "Status", t("Observeret", "Observed"), t("Handlinger", "Actions")]}
          rows={snapshot.bootHosts.flatMap(host => {
            const update = host.boot.update;
            if (!update) return [];
            const pending = update.state === "scheduled" || update.state === "reboot_failed";
            const blocked = !!busy || pendingBootHosts.has(host.hostId) || snapshot.rollouts?.some(r=>r.clusterId===host.clusterId && ["running","paused"].includes(r.state));
            const approving = restartApproval?.hostId === host.hostId;
            const reason = host.blockedGuests?.length ? t("Stop aktive LXC-containere og kontrollér gæstestatus · ", "Stop active LXC containers and check guest status · ")+host.blockedGuests.join(", ") : host.guests?.length ? t("Aktive VM’er · ", "Active VMs · ") + host.guests.map(g=>g.name).join(", ") : host.restartBlocker && {
              reservation: t("En genstart afventer bekræftelse i klyngen.", "A cluster restart awaits confirmation."),
              guests: t("Flyt eller stop aktive gæster, og opdatér værtsstatus.", "Move or stop active guests and refresh host status."),
              health: t("Kontrollér opdateringsfejl på de andre værter.", "Check peer hosts for update failures."),
              observation: t("Afventer frisk status fra alle klyngeværter.", "Waiting for all cluster hosts to report.")
            }[host.restartBlocker];
            return [{ id: host.hostId, cells: [
              <>{host.host}{host.cluster && <small> · {host.cluster}</small>}</>,
              update.version,
              <>{t(...bootLabels[update.state])}{pending && reason && <small className="update-job-error">{reason}</small>}{update.error && <small className="update-job-error">{update.error}</small>}</>,
              <time dateTime={host.observedAt}>{new Date(host.observedAt).toLocaleString(locale)}</time>,
              pending && host.ready && <div className="update-controls">
                {host.canReboot && !!host.guests?.length && csrf && <button type="button" className="primary" aria-haspopup="dialog"
                  disabled={blocked} onClick={()=>{setRestartApproval(null);setVMReview({hostId:host.hostId})}}>
                  {bootActionName("reboot",t)}…</button>}
                {host.canReboot && !reason && !approving && <button type="button" className="primary" disabled={blocked}
                  onClick={() => setRestartApproval({ hostId: host.hostId, revision: host.boot.revision })}>{bootActionName("reboot", t)}</button>}
                <button type="button" className="secondary" disabled={blocked}
                  onClick={() => void submitBootAction(`/updates/hosts/${host.hostId}/cancel-scheduled`, { revision: host.boot.revision, planId: update.planId })}>
                  {bootActionName("cancel", t)}</button>
                {host.canReboot && !reason && approving && <div className="update-panel">
                  <p>{t("Godkend genstart nu, når aktive gæster er stoppet eller flyttet.", "Approve an immediate reboot once active guests have been stopped or moved.")}</p>
                  <div className="update-controls">
                    <button type="button" className="primary" disabled={blocked || !!reason || restartApproval.revision !== host.boot.revision}
                      onClick={() => void submitBootAction(`/updates/hosts/${host.hostId}/reboot`, { approved: true,
                        revision: restartApproval.revision, planId: update.planId })}>{t("Bekræft genstart af vært", "Confirm host reboot")}</button>
                    <button type="button" className="secondary" onClick={() => setRestartApproval(null)}>{t("Luk", "Close")}</button>
                  </div>
                </div>}
              </div>,
            ] }];
          })} />
      </section>}
      {!!snapshot?.bootJobs?.length && <section className="surface">
        <header className="section-heading"><h2 id="update-boot-jobs-heading" className="page-section-target" tabIndex={-1}>{t("Opstartopgaver", "Boot update jobs")}</h2></header>
        <UpdateTable labelledBy="update-boot-jobs-heading"
          headers={[t("Vært", "Host"), t("Handling", "Action"), t("Opgavestatus", "Job status"),
            t("Seneste værtsstatus", "Last host status"), t("Handlinger", "Actions")]}
          rows={snapshot.bootJobs.map(job => {
            const observation=bootHosts.get(job.hostId);
            const retryable=["failed","recovery_required","canceled"].includes(job.status);
            const currentReboot=retryable && job.request.action==="reboot" && observation?.boot.update &&
              observation.boot.update.planId===job.request.planId && ["scheduled","reboot_failed"].includes(observation.boot.update.state);
            const path = `/updates/boot-jobs/${job.id}`;
            return { id: job.id, cells: [
              hostNames.get(job.hostId) ?? job.hostId,
              bootActionName(job.request.action, t),
              <><span className="status" data-state={job.status}><i aria-hidden="true" />{stateText(job.status, t)}</span>
                {job.status === "completed" && job.result && bootLabels[job.result.state] &&
                  <small className="update-job-error">{t(...bootLabels[job.result.state])}</small>}
                {job.errorCode && <small className="update-job-error">{errorText(new RequestError(0, job.errorCode), t)}</small>}</>,
              <BootObservation job={job} observation={bootHosts.get(job.hostId)} locale={locale} t={t} />,
              <div className="update-controls">
                {openJob && <button type="button" className="secondary" onClick={() => openJob(job.id)}>{t("Se opgave", "View job")}</button>}
                {isPending(job) && <button type="button" className="secondary" disabled={!!busy} onClick={() => void change(path + "/cancel")}>
                  {t("Annullér opgave", "Cancel job")}</button>}
                {currentReboot && <button type="button" className="secondary" disabled={!!busy}
                  onClick={()=>{setRestartApproval(null);
                    if(observation?.guests?.length && csrf)setVMReview({hostId:job.hostId});
                    else document.getElementById("update-boot-hosts-heading")?.scrollIntoView({block:"start"});
                  }}>{t("Gennemgå genstart","Review reboot")}</button>}
                {retryable && job.request.action!=="reboot" && !["update_boot_changed", "update_boot_workloads_active", "update_boot_backup_active"].includes(job.errorCode ?? "") &&
                  <button type="button" className="secondary" disabled={!!busy} onClick={() => void change(path + "/retry")}>
                    {t("Prøv igen", "Retry")}</button>}
              </div>,
            ] };
          })} />
      </section>}
      {!!snapshot?.installations?.length && <section className="surface">
        <header className="section-heading"><h2 id="update-installed-heading">{t("Bekræftede nodeopdateringer", "Confirmed node updates")}</h2></header>
        <UpdateTable labelledBy="update-installed-heading"
          headers={[t("Vært", "Host"), t("Versioner", "Versions"), t("Kanal", "Channel"),
            t("Kørende kernel", "Running kernel"), t("Første kontakt med ny version", "First contact on new version")]}
          rows={snapshot.installations.map(item => {
            const preparation = snapshot.plans?.find(job => job.kind === "update.prepare" && job.status === "completed" &&
              job.hostId === item.hostId && job.result?.planId === item.planId && job.result.manifestId === item.manifestId);
            return { id: `${item.hostId}/${item.planId}`, cells: [
              item.host,
              <>{item.previousVersion} → {item.version}
                {preparation && openJob && <div><button type="button" className="secondary" onClick={() => openJob(preparation.id)}>
                  {t("Se godkendt plan", "View approved plan")}
                </button></div>}</>,
              t(...channels[item.channel]),
              item.kernel,
              <time dateTime={item.observedAt}>{new Date(item.observedAt).toLocaleString(locale)}</time>,
            ] };
          })} />
      </section>}
      {hosts.length > 0 && <section className="surface">
        <header className="section-heading"><h2 id="update-agent-heading" className="page-section-target" tabIndex={-1}>{t("Agentversion pr. vært", "Agent version by host")}</h2></header>
        <StudioExplorer label={t("Versionskort","Version map")} t={t} entries={hosts.map(h=>({
          id:h.id,title:h.name,note:h.version,icon:"host",
          path:[{label:t("Datacenter","Datacenter"),value:h.datacenter},{label:t("Klynge","Cluster"),value:h.cluster},
            {label:t("Agentversion","Agent version"),value:h.version}]
        }))}/>
        <UpdateTable labelledBy="update-agent-heading" headers={[t("Vært", "Host"), t("Agentversion", "Agent version")]}
          rows={hosts.map(host => ({ id: host.id, cells: [host.name, host.version || "—"] }))} />
      </section>}
    </div>
  </>;
}

function EvacuationControls({nodes,t,busy,submit}:{nodes:HostBootUpdate[];t:Translate;busy:boolean;submit:(form:HTMLFormElement)=>void}){
  const [id,select]=useState(nodes[0].hostId);
  const source=nodes.find(n=>n.hostId===id)??nodes[0];
  const [vm,pick]=useState("");
  const guests=source.guests??[];
  const valid=!vm||guests.some(g=>g.id===vm);
  const peers=nodes.filter(h=>h.hostId!==source.hostId&&h.ready);
  return <details className="rollout-moves"><summary>{t("Flyt en VM eller sæt en vært i vedligeholdelse","Move a VM or enter maintenance")}</summary>
    <form className="evacuation-controls" onSubmit={e=>{e.preventDefault();submit(e.currentTarget)}}>
      <label>{t("Fra vært","Source host")}<select name="source" value={source.hostId} onChange={e=>{select(e.target.value);pick("")}}>{nodes.map(h=><option key={h.hostId} value={h.hostId}>{h.host}</option>)}</select></label>
      <label>{t("Opgave","Operation")}<select name="vm" value={vm} onChange={e=>pick(e.target.value)}><option value="">{t("Vedligeholdelse · alle VM’er","Maintenance · all VMs")}</option>{guests.map(g=><option key={g.id} value={g.id}>{g.name}</option>)}</select></label>
      {vm&&<label>{t("Til vært","Destination host")}<select name="target" required>{peers.map(h=><option key={h.hostId} value={h.hostId}>{h.host}</option>)}</select></label>}
      <button className="secondary" disabled={busy||!source.ready||!valid||!peers.length}>{vm?t("Flyt VM","Move VM"):t("Start vedligeholdelse","Enter maintenance")}</button>
    </form>
    <small>{t("Kræver delt QCOW2 og tilsvarende VM på målet. Forskellige profiler medfører nedetid. Værten genstartes ikke.","Requires shared QCOW2 and a matching target VM. Different profiles cause downtime. The host will not reboot.")}</small>
  </details>
}
