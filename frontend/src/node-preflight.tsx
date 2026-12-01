import { useEffect, useId, useState, type FormEvent } from "react";
import { api, RequestError, type NodeBootstrapEnrollment, type NodeBootstrapPending, type NodeBootstrapStage, type NodeDependencyInstallation, type NodeDependencyProfile,
  type NodeHostKey, type NodePreflightDisk, type NodePreflightReport, type NodePreflightSummary } from "./api";
import { errorText, type Language, type Translate } from "./i18n";

const statuses = {
  compatible: ["Kompatibel", "Compatible", "online"],
  review_required: ["Kræver gennemgang", "Review required", "paused"],
  unsupported: ["Inkompatibel", "Unsupported", "offline"],
} as const;

const findings: Record<string, [string, string]> = {
  unsupported_system: ["Kræver Debian 13 på x86-64.", "Requires Debian 13 on x86-64."],
  systemd_missing: ["systemd kører ikke.", "systemd is not running."],
  incomplete_inventory: ["Noden kunne ikke levere alle inventaroplysninger.", "The node could not provide all inventory information."],
  storage_full: ["Rodfilsystemet eller /var mangler ledig plads.", "There is no space left on the root filesystem or /var."],
  existing_bbhyper: ["Der blev fundet en eksisterende BBHyper-installation.", "An existing BBHyper installation was detected."],
  existing_proxmox: ["Der blev fundet en eksisterende Proxmox-installation.", "An existing Proxmox installation was detected."],
  existing_xcp: ["Der blev fundet en eksisterende XCP-ng-installation.", "An existing XCP-ng installation was detected."],
  existing_vmware: ["Der blev fundet en eksisterende VMware-installation.", "An existing VMware installation was detected."],
  existing_guests: ["Der blev fundet konfigurerede eller kørende gæster.", "Configured or running guests were detected."],
  active_workloads: ["Noden kører tjenester, der kræver gennemgang.", "The node runs services that require review."],
  existing_data_mounts: ["Der blev fundet diske med eksisterende filsystemer eller datamonteringer.", "Disks with existing filesystems or data mounts were detected."],
  kvm_unavailable: ["KVM-enheden er utilgængelig. Compute kan ikke foreslås.", "The KVM device is unavailable. Compute cannot be proposed."],
  storage_candidate_missing: ["Der blev ikke fundet en separat disk uden synligt indhold.", "No separate disk without visible data was detected."],
};

export default function NodePreflight({ canEnroll, csrf, t, language }: { canEnroll: boolean; csrf?: string; t: Translate; language: Language }) {
  const [address, setAddress] = useState("");
  const [port, setPort] = useState("22");
  const [hostKey, setHostKey] = useState<NodeHostKey | null>(null);
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState<unknown>(null);
  const [historyError, setHistoryError] = useState<unknown>(null);
  const [report, setReport] = useState<NodePreflightReport | null>(null);
  const pendingId = report?.pendingEnrollment ? report.id : null;
  const [history, setHistory] = useState<NodePreflightSummary[] | null>(null);
  const date = new Intl.DateTimeFormat(language, { dateStyle: "medium", timeStyle: "short" });

  useEffect(() => {
    let active = true;
    api<NodePreflightSummary[]>("/nodes/preflights").then(rows => {
      if (active) setHistory(current => current ? [...current, ...rows.filter(row => !current.some(item => item.id === row.id))].slice(0, 10) : rows);
    },
      failure => { if (active) setHistoryError(failure); });
    return () => { active = false; };
  }, []);

  function resetTrust() {
    setHostKey(null);
    setConfirmed(false);
  }

  useEffect(() => {
    if (!pendingId) return;
    let active = true;
    let fetching = false;
    const timer = window.setInterval(async () => {
      if (fetching) return;
      fetching = true;
      try {
        const latest = await api<NodePreflightReport>("/nodes/preflights/" + pendingId);
        if (active && (latest.enrollment || latest.pendingEnrollment)) {
          setReport(current => current?.id === pendingId && current.pendingEnrollment ? {
            ...current, enrollment: latest.enrollment, pendingEnrollment: latest.pendingEnrollment,
          } : current);
        }
      } catch {
        // The saved enrollment remains visible while management reconnects.
      } finally {
        fetching = false;
      }
    }, 5000);
    return () => { active = false; window.clearInterval(timer); };
  }, [pendingId]);

  async function probe(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    resetTrust();
    setBusy("probe");
    setError(null);
    try {
      setHostKey(await api<NodeHostKey>("/nodes/ssh/host-key", "POST", { address: address.trim(), port: Number(port) }, csrf));
    } catch (failure) {
      setError(failure);
    } finally {
      setBusy("");
    }
  }

  async function inspect(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!hostKey || !confirmed || busy) return;
    const form = event.currentTarget;
    const values = Object.fromEntries(new FormData(form));
    form.reset();
    const target = { address: hostKey.address, port: hostKey.port, ip: hostKey.ip, fingerprint: hostKey.fingerprint };
    setBusy("inspect");
    setError(null);
    try {
      const observed = await api<NodePreflightReport>("/nodes/preflights", "POST", { ...target, ...values, confirmed }, csrf);
      setReport(observed);
      setHistory(current => [observed, ...(current ?? []).filter(item => item.id !== observed.id)].slice(0, 10));
    } catch (failure) {
      setError(failure);
      if (failure instanceof RequestError && (failure.code === "node_fingerprint" || failure.code === "node_target")) resetTrust();
    } finally {
      setBusy("");
    }
  }

  async function open(id: string) {
    setBusy(id);
    setError(null);
    try {
      setReport(await api<NodePreflightReport>("/nodes/preflights/" + id));
    } catch (failure) {
      setError(failure);
    } finally {
      setBusy("");
    }
  }

  return <>
    <section className="surface connection-form">
      <header className="section-heading"><h2>{t("Kontrollér en Linux-node via SSH", "Inspect a Linux node over SSH")}</h2></header>
      <form className="fields" onSubmit={probe}>
        <label>{t("IP-adresse eller hostname", "IP address or hostname")}<input value={address} required maxLength={253} disabled={!!busy}
          onChange={event => { setAddress(event.currentTarget.value); resetTrust(); }} /></label>
        <label>{t("SSH-port", "SSH port")}<input type="number" value={port} required min={1} max={65535} disabled={!!busy}
          onChange={event => { setPort(event.currentTarget.value); resetTrust(); }} /></label>
        <div className="form-actions full"><button className="secondary" disabled={!!busy || !csrf}>
          {busy === "probe" ? t("Henter fingeraftryk…", "Retrieving host key…") : t("Hent SSH-fingeraftryk", "Retrieve SSH fingerprint")}</button></div>
      </form>
      {hostKey && <form className="fields" onSubmit={inspect}>
        <p className="field-note full">{t("Sammenlign med serverens værtsnøgle via konsollen eller en anden betroet kanal.", "Compare this with the server’s host key using its console or another trusted channel.")}</p>
        <p className="field-note full mono digest">{hostKey.ip} · {hostKey.algorithm} · {hostKey.fingerprint}</p>
        <label className="vm-start full"><input type="checkbox" checked={confirmed} disabled={!!busy}
          onChange={event => setConfirmed(event.currentTarget.checked)} />{t("Jeg har verificeret SSH-fingeraftrykket", "I verified the SSH fingerprint")}</label>
        {confirmed && <>
          <SSHCredentials busy={!!busy} t={t} />
          <div className="form-actions full"><button className="primary" disabled={!!busy || !csrf}>
            {busy === "inspect" ? t("Kontrollerer noden…", "Inspecting node…") : t("Kør nodekontrol", "Run node inspection")}</button></div>
        </>}
      </form>}
      {error !== null && <p className="error" role="alert">{errorText(error, t)}</p>}
    </section>
    {report && <>
      <Report report={report} t={t} language={language} />
      {!report.enrollment && !report.pendingEnrollment && report.status !== "unsupported" && !report.findings.includes("existing_bbhyper") && <BootstrapStaging key={report.id}
        report={report} csrf={csrf} t={t} language={language} onStaged={stage => setReport(current => current?.id === report.id ? {
          ...current, stages: [stage, ...(current.stages ?? []).filter(item => item.manifestId !== stage.manifestId)].slice(0, 10),
        } : current)} />}
      {(!!report.dependencies?.length || (!report.enrollment && canEnroll && !!report.stages?.length)) && <BootstrapDependencies key={report.id}
        report={report} canInstall={canEnroll && !report.enrollment && !report.pendingEnrollment} csrf={csrf} language={language} t={t}
        onInstalled={result => setReport(current => current?.id === report.id ? {
          ...current, dependencies: [result, ...(current.dependencies ?? []).filter(item => item.manifestId !== result.manifestId)].slice(0, 10),
        } : current)} />}
      {(report.enrollment || report.pendingEnrollment || (canEnroll && !!report.stages?.length)) && <BootstrapEnrollment key={report.id}
        report={report} canEnroll={canEnroll} csrf={csrf} language={language} t={t}
        onResult={result => setReport(current => current?.id === report.id ? {
          ...current, enrollment: "pending" in result ? undefined : result, pendingEnrollment: "pending" in result ? result : undefined,
        } : current)} />}
    </>}
    <section className="surface">
      <header className="section-heading"><h2>{t("Seneste nodekontroller", "Recent node inspections")}</h2></header>
      {historyError !== null && <p className="error" role="alert">{errorText(historyError, t)}</p>}
      {!!history?.length ? <div className="table-wrap"><table>
        <thead><tr><th scope="col">{t("Node", "Node")}</th><th scope="col">Status</th><th scope="col">{t("Tidspunkt", "Time")}</th><th scope="col">{t("Handling", "Action")}</th></tr></thead>
        <tbody>{history.map(row => <tr key={row.id}>
          <td>{row.hostname || row.address}{row.hostname && <small>{row.address}</small>}</td><td><Status status={row.status} t={t} /></td>
          <td>{date.format(new Date(row.inspectedAt))}</td><td><button className="secondary" type="button" disabled={!!busy}
            onClick={() => void open(row.id)}>{t("Åbn rapport", "Open report")}</button></td>
        </tr>)}</tbody>
      </table></div> : historyError === null && <p className="empty">{history ? t("Ingen gemte nodekontroller.", "No saved node inspections.") : t("Henter nodekontroller…", "Loading node inspections…")}</p>}
    </section>
  </>;
}

function SSHCredentials({ busy, t }: { busy: boolean; t: Translate }) {
  const [user, setUser] = useState("root");
  const [method, setMethod] = useState("password");
  const methodLabel = useId();
  return <>
    <label>{t("SSH-brugernavn", "SSH username")}<input name="user" value={user} maxLength={64} disabled={busy}
      onChange={event => setUser(event.currentTarget.value.trim())} /></label>
    <label><span id={methodLabel}>{t("Loginmetode", "Authentication method")}</span>
      <select aria-labelledby={methodLabel} value={method} disabled={busy} onChange={event => setMethod(event.currentTarget.value)}>
        <option value="password">{t("Adgangskode", "Password")}</option><option value="key">{t("Privat SSH-nøgle", "Private SSH key")}</option>
      </select></label>
    {method === "password" ?
      <label className="full">{t("SSH-adgangskode", "SSH password")}<input name="password" type="password" autoComplete="off" required maxLength={1024} disabled={busy} /></label> :
      <><label className="full">{t("Privat SSH-nøgle", "Private SSH key")}<textarea name="privateKey" autoComplete="off" rows={4} required maxLength={16384} disabled={busy} /></label>
        <label className="full">{t("Nøglefrase (valgfri)", "Passphrase (optional)")}<input type="password" name="passphrase" autoComplete="off" maxLength={1024} disabled={busy} /></label></>}
  </>;
}

function BootstrapStaging({ report, csrf, language, t, onStaged }: {
  report: NodePreflightReport; csrf?: string; language: Language; t: Translate; onStaged: (stage: NodeBootstrapStage) => void;
}) {
  const [manifestId, setManifestId] = useState("");
  const [channel, setChannel] = useState("stable");
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const channelLabel = useId();
  const date = new Intl.DateTimeFormat(language, { dateStyle: "medium", timeStyle: "short" });
  const valid = /^[a-f0-9]{64}$/.test(manifestId.trim());

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!valid || !confirmed || busy) return;
    const form = event.currentTarget;
    const credentials = Object.fromEntries(new FormData(form));
    form.reset();
    setBusy(true);
    setConfirmed(false);
    setFailure(null);
    try {
      onStaged(await api<NodeBootstrapStage>(`/nodes/preflights/${report.id}/stage`, "POST",
        { ...credentials, manifestId: manifestId.trim(), channel, confirmed }, csrf));
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  return <section className="surface" aria-label={t("Klargør installationspakke", "Stage installation package")}>
    <header className="section-heading"><h2>{t("Klargør installationspakke", "Stage installation package")}</h2></header>
    <form className="fields" onSubmit={submit}>
      <label>{t("Manifest-id fra managementcachen", "Manifest ID from the management cache")}<input value={manifestId} required maxLength={64} disabled={busy}
        onChange={event => { setManifestId(event.currentTarget.value); setConfirmed(false); }} /></label>
      <label><span id={channelLabel}>{t("Pakkens kanal", "Package channel")}</span>
        <select aria-labelledby={channelLabel} value={channel} disabled={busy} onChange={event => { setChannel(event.currentTarget.value); setConfirmed(false); }}>
          <option value="stable">{t("Stabil", "Stable")}</option><option value="beta">Beta</option><option value="development">{t("Udvikling", "Development")}</option>
        </select></label>
      <p className="field-note full">{t("Noden verificerer og gemmer pakken lokalt. Installation er et særskilt trin.", "The node verifies and stores the package locally. Installation is a separate step.")}</p>
      <label className="vm-start full"><input type="checkbox" checked={confirmed} disabled={busy || !valid}
        onChange={event => setConfirmed(event.currentTarget.checked)} />{t(`Jeg har gennemgået rapporten og godkender overførsel til ${report.hostname || report.address}.`, `I reviewed the report and approve transfer to ${report.hostname || report.address}.`)}</label>
      {confirmed && <SSHCredentials busy={busy} t={t} />}
      <div className="form-actions full"><button className="primary" disabled={!valid || !confirmed || busy || !csrf}>
        {busy ? t("Overfører og verificerer…", "Transferring and verifying…") : t("Overfør og verificér", "Transfer and verify")}</button></div>
      {failure !== null && <p className="error full" role="alert">{errorText(failure, t)}</p>}
    </form>
    {!!report.stages?.length && <div className="table-wrap"><table>
      <thead><tr><th scope="col">{t("Udgivelse", "Release")}</th><th scope="col">{t("Manifest-id", "Manifest ID")}</th><th scope="col">Status</th><th scope="col">{t("Verificeret", "Verified")}</th></tr></thead>
      <tbody>{report.stages.map(stage => <tr key={stage.manifestId}>
        <td>{stage.version} · {stage.channel}</td><td className="mono digest">{stage.manifestId}</td>
        <td>{stage.reused ? t("Lokal kopi genbrugt", "Local copy reused") : t("Klargjort på noden", "Staged on the node")}</td>
        <td>{date.format(new Date(stage.confirmedAt))}</td>
      </tr>)}</tbody>
    </table></div>}
  </section>;
}

function BootstrapDependencies({ report, canInstall, csrf, language, t, onInstalled }: {
  report: NodePreflightReport; canInstall: boolean; csrf?: string; language: Language; t: Translate; onInstalled: (result: NodeDependencyInstallation) => void;
}) {
  const [profile, setProfile] = useState<NodeDependencyProfile | null>(null);
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState("");
  const [failure, setFailure] = useState<unknown>(null);
  const title = t("Installér Debian-afhængigheder", "Install Debian dependencies");
  const date = new Intl.DateTimeFormat(language, { dateStyle: "medium", timeStyle: "short" });
  const number = new Intl.NumberFormat(language, { maximumFractionDigits: 1 });
  const installed = report.dependencies?.find(item => item.manifestId === profile?.manifestId);

  async function loadProfile() {
    setProfile(null);
    setConfirmed(false);
    setFailure(null);
    setBusy("profile");
    try {
      setProfile(await api<NodeDependencyProfile>("/nodes/dependencies/profile"));
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy("");
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!profile || !confirmed || installed || busy || !csrf) return;
    const form = event.currentTarget;
    const credentials = Object.fromEntries(new FormData(form));
    form.reset();
    setConfirmed(false);
    setFailure(null);
    setBusy("install");
    try {
      onInstalled(await api<NodeDependencyInstallation>(`/nodes/preflights/${report.id}/dependencies`, "POST",
        { ...credentials, manifestId: profile.manifestId, confirmed }, csrf));
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy("");
    }
  }

  return <section className="surface" aria-label={title}>
    <header className="section-heading"><h2>{title}</h2></header>
    {canInstall && <div className="form-actions"><button type="button" className="secondary" disabled={!!busy} onClick={() => void loadProfile()}>
      {busy === "profile" ? t("Henter pakkesæt…", "Retrieving profile…") : t("Vis signeret pakkesæt", "Show signed profile")}
    </button></div>}
    {canInstall && profile && !installed && <form className="fields" onSubmit={submit}>
      <p className="field-note full mono digest">{profile.manifestId} · {number.format(profile.bytes / 1024 ** 2)} MiB</p>
      <details className="full"><summary>{t(`${profile.packages.length} pakkemål`, `${profile.packages.length} package targets`)}</summary>
        <p>{profile.packages.join(", ")}</p></details>
      <label className="vm-start full"><input type="checkbox" checked={confirmed} disabled={!!busy}
        onChange={event => setConfirmed(event.currentTarget.checked)} />
        {t("Jeg godkender installation af det viste pakkesæt på noden.", "I approve installation of this package profile on the node.")}</label>
      {confirmed && <SSHCredentials busy={!!busy} t={t} />}
      <div className="form-actions full"><button className="primary" disabled={!confirmed || !!busy || !csrf}>
        {busy === "install" ? t("Overfører og installerer…", "Transferring and installing…") : title}</button></div>
    </form>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!!report.dependencies?.length && <div className="table-wrap"><table>
      <thead><tr><th scope="col">{t("Manifest-id", "Manifest ID")}</th><th scope="col">Status</th>
        <th scope="col">{t("Kernel ved installation", "Kernel at installation")}</th><th scope="col">{t("Tidspunkt", "Time")}</th></tr></thead>
      <tbody>{report.dependencies.map(item => <tr key={item.manifestId}>
        <td className="mono digest">{item.manifestId}</td>
        <td>{t("Installeret på noden", "Installed on the node")}</td>
        <td>{item.kernel ? <>
          <span className="mono">{item.kernel.installed}</span>
          {item.kernel.rebootRequired ? <>
            <small>{t("Kørte", "Running")} <span className="mono">{item.kernel.running}</span></small>
            <small>{t("Genstart var påkrævet for at skifte kernel", "A reboot was required to switch kernels")}</small>
          </> : <small>{t("Kernel var allerede aktiv", "Kernel was already running")}</small>}
        </> : "—"}</td>
        <td>{date.format(new Date(item.installedAt))}</td>
      </tr>)}</tbody>
    </table></div>}
  </section>;
}

function BootstrapEnrollment({ report, canEnroll, csrf, language, t, onResult }: {
  report: NodePreflightReport; canEnroll: boolean; csrf?: string; language: Language; t: Translate;
  onResult: (receipt: NodeBootstrapEnrollment | NodeBootstrapPending) => void;
}) {
  const stages = report.stages ?? [];
  const [selected, setSelected] = useState(stages[0]?.manifestId ?? "");
  const [name, setName] = useState(report.hostname || report.address);
  const [datacenter, setDatacenter] = useState("");
  const [cluster, setCluster] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const [rebootApproved, setRebootApproved] = useState(false);
  const [retry, setRetry] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const selectedStage = stages.find(stage => stage.manifestId === selected) ?? stages[0];
  const receipt = report.enrollment;
  const pending = report.pendingEnrollment;
  const manifest = pending?.manifestId ?? selectedStage?.manifestId;
  const nodeName = pending?.name ?? name;
  const site = pending?.datacenter ?? datacenter;
  const grouping = pending?.cluster ?? cluster;
  const kernel = report.dependencies?.[0]?.kernel;
  const rebootKernel = pending?.kernel ?? (kernel?.rebootRequired ? kernel.installed : undefined);
  const ready = !!manifest && nodeName.trim() !== "" && site.trim() !== "";
  const title = t("Aktivér og registrér node", "Activate and register node");

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!manifest || !ready || !confirmed || busy || !csrf) return;
    const form = event.currentTarget;
    const credentials = Object.fromEntries(new FormData(form));
    form.reset();
    setBusy(true);
    setConfirmed(false);
    setRebootApproved(false);
    setFailure(null);
    try {
      onResult(await api<NodeBootstrapEnrollment | NodeBootstrapPending>(`/nodes/preflights/${report.id}/enroll`, "POST",
        { ...credentials, manifestId: manifest, name: nodeName.trim(), datacenter: site.trim(), cluster: grouping.trim(), confirmed, rebootApproved }, csrf));
      setRetry(false);
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  return <section className="surface" aria-label={title}>
    <header className="section-heading"><h2>{title}</h2></header>
    {receipt ? <>
      <p role="status">{t("Registreret hos management", "Registered with management")}</p>
      <dl className="properties">
        <dt>{t("Navn", "Name")}</dt><dd>{receipt.name}</dd>
        <dt>{t("Datacenter", "Datacenter")}</dt><dd>{receipt.datacenter}</dd>
        {receipt.cluster && <><dt>{t("Klynge", "Cluster")}</dt><dd>{receipt.cluster}</dd></>}
        <dt>{t("Agentadresse", "Agent address")}</dt><dd className="mono">{receipt.endpoint}</dd>
        <dt>{t("Version", "Version")}</dt><dd>{receipt.version}</dd>
        <dt>{t("Registreret", "Registered")}</dt>
        <dd>{new Intl.DateTimeFormat(language, { dateStyle: "medium", timeStyle: "short" }).format(new Date(receipt.enrolledAt))}</dd>
      </dl>
    </> : <>
      {pending && <>
        <p role="status">{pending.scheduledAt
          ? t("Venter på registrering efter genstart", "Waiting for registration after restart")
          : t("Registreringen er gemt og afventer opstart", "Registration is saved and waiting for boot")}</p>
        <dl className="properties">
          <dt>{t("Godkendt kernel", "Approved kernel")}</dt><dd className="mono">{pending.kernel}</dd>
          {pending.lastKernel && <><dt>{t("Senest observerede kernel", "Last observed kernel")}</dt><dd className="mono">{pending.lastKernel}</dd></>}
        </dl>
        {canEnroll && <div className="form-actions"><button type="button" className="secondary" disabled={busy} onClick={() => setRetry(!retry)}>
          {retry ? t("Luk genforsøg", "Close retry") : t("Prøv aktivering igen", "Retry activation")}</button></div>}
      </>}
      {canEnroll && (!pending || retry) && <form className="fields" onSubmit={submit}>
      <label>{t("Klargjort udgivelse", "Staged release")}<select value={manifest ?? ""} disabled={busy || !!pending}
        onChange={event => { setSelected(event.currentTarget.value); setConfirmed(false); }}>
        {pending && !stages.some(stage => stage.manifestId === pending.manifestId) &&
          <option value={pending.manifestId}>{pending.version}</option>}
        {stages.map(stage => <option key={stage.manifestId} value={stage.manifestId}>{stage.version} · {stage.channel}</option>)}
      </select></label>
      <label>{t("Nodenavn", "Node name")}<input value={nodeName} required maxLength={160} disabled={busy || !!pending}
        onChange={event => { setName(event.currentTarget.value); setConfirmed(false); }} /></label>
      <label>{t("Datacenter", "Datacenter")}<input value={site} required maxLength={160} disabled={busy || !!pending}
        onChange={event => { setDatacenter(event.currentTarget.value); setConfirmed(false); }} /></label>
      <label>{t("Klynge (valgfri)", "Cluster (optional)")}<input value={grouping} maxLength={160} disabled={busy || !!pending}
        onChange={event => { setCluster(event.currentTarget.value); setConfirmed(false); }} /></label>
      <p className="field-note full">{t(
        "Installér Debian-afhængighederne, før du aktiverer noden. Management registrerer noden, når værtsagenten svarer over mTLS.",
        "Install the Debian dependencies before activating the node. Management registers the node when its agent responds over mutual TLS.")}</p>
      <label className="vm-start full"><input type="checkbox" checked={confirmed} disabled={busy || !ready}
        onChange={event => setConfirmed(event.currentTarget.checked)} />
        {t("Jeg godkender installation af BBHyper og aktivering af værtsagenten.", "I approve BBHyper installation and host agent activation.")}</label>
      {rebootKernel && <label className="vm-start full"><input type="checkbox" checked={rebootApproved} disabled={busy || !ready}
        onChange={event => setRebootApproved(event.currentTarget.checked)} />
        {t(`Jeg godkender, at noden om nødvendigt genstarter med ${rebootKernel}.`, `I approve restarting the node with ${rebootKernel} if needed.`)}</label>}
      {confirmed && <SSHCredentials busy={busy} t={t} />}
      <div className="form-actions full"><button className="primary" disabled={!ready || !confirmed || busy || !csrf}>
        {busy ? t("Aktiverer og kontrollerer noden…", "Activating and verifying the node…") : title}</button></div>
      {failure !== null && <p className="error full" role="alert">{errorText(failure, t)}</p>}
    </form>}
    </>}
  </section>;
}

function Status({ status, t }: { status: NodePreflightSummary["status"]; t: Translate }) {
  const [da, en, state] = statuses[status];
  return <span className="status" data-state={state}><i aria-hidden="true" />{t(da, en)}</span>;
}

function Report({ report, t, language }: { report: NodePreflightReport; t: Translate; language: Language }) {
  const number = new Intl.NumberFormat(language, { maximumFractionDigits: 1 });
  const bytes = (value: number) => value < 1024 ** 3 ? `${number.format(value / 1024 ** 2)} MiB` : `${number.format(value / 1024 ** 3)} GiB`;
  return <section className="surface" aria-label={t("Nodekontrolrapport", "Node inspection report")}>
    <header className="section-heading"><h2>{report.hostname || report.address}</h2><Status status={report.status} t={t} /></header>
    <dl className="properties">
      <dt>SSH</dt><dd className="mono">{report.address} · {report.ip} · {report.port}</dd>
      <dt>{t("Fingeraftryk", "Fingerprint")}</dt><dd className="mono digest">{report.fingerprint}</dd>
      <dt>{t("System", "System")}</dt><dd>{report.os.name || report.os.id || "—"} · {report.os.kernel || "—"}</dd>
      <dt>CPU</dt><dd>{report.cpu.model || "—"} · {report.cpu.architecture || "—"} · {number.format(report.cpu.logical)} {t("logiske CPU’er", "logical CPUs")}</dd>
      <dt>{t("Virtualisering", "Virtualization")}</dt><dd>{report.cpu.virtualization || "—"} · {report.cpu.kvmDevice ? t("KVM tilgængelig", "KVM available") : t("KVM utilgængelig", "KVM unavailable")}</dd>
      <dt>RAM</dt><dd>{bytes(report.memoryBytes)}</dd>
      <dt>{t("Ledig plads", "Free space")}</dt><dd>/ · {bytes(report.rootFreeBytes)} /var · {bytes(report.varFreeBytes)}</dd>
      <dt>{t("Konfigurerede gæster", "Configured guests")}</dt><dd>{report.configuredVms} VM · {report.configuredContainers} {t("containere", "containers")}</dd>
      {!!report.virtualizationProcesses.length && <><dt>{t("Virtualiseringsprocesser", "Virtualization processes")}</dt><dd>{report.virtualizationProcesses.join(", ")}</dd></>}
      {report.proposal.name && <><dt>{t("Foreslået node", "Suggested node")}</dt><dd>{report.proposal.name}
        {!!report.proposal.roles.length && <> · {report.proposal.roles.map(role => role === "storage" ? t("Lager", "Storage") : "Compute").join(", ")}</>}
        {report.proposal.managementInterface && <> · {report.proposal.managementInterface}</>}</dd></>}
      {!!report.proposal.storageCandidates?.length && <><dt>{t("Mulige lagerdiske", "Storage candidates")}</dt><dd>{report.proposal.storageCandidates.join(", ")}</dd></>}
    </dl>
    {!!report.findings.length && <ul className="node-findings">
      {report.findings.map(item => <li key={item}>{findings[item] ? t(...findings[item]) : item}</li>)}
      {!!report.missing?.length && <li>{t("Manglende felter", "Missing fields")} · {report.missing.join(", ")}</li>}
    </ul>}
    <div className="node-inventory">
      <details open><summary>{t("Diske og RAID", "Disks and RAID")}</summary>
        {report.disks.length ? <div className="table-wrap"><table>
          <thead><tr><th scope="col">{t("Enhed", "Device")}</th><th scope="col">{t("Type", "Type")}</th><th scope="col">{t("Størrelse", "Size")}</th><th scope="col">{t("Filsystem", "Filesystem")}</th><th scope="col">{t("Monteringspunkter", "Mountpoints")}</th></tr></thead>
          <tbody><DiskRows disks={report.disks} bytes={bytes} t={t} /></tbody>
        </table></div> : <p>{t("Ingen diskoplysninger.", "No disk details.")}</p>}
      </details>
      <details><summary>{t("Netværkskort", "Network interfaces")}</summary>
        {report.interfaces.length ? <ul>{report.interfaces.map(entry => <li key={entry.name}>{entry.name} · {entry.state} · {entry.addresses.join(", ") || "—"}</li>)}</ul> : <p>{t("Ingen netværksoplysninger.", "No network details.")}</p>}
      </details>
      <details><summary>{t("Aktive tjenester", "Running services")}</summary>
        {report.services.length ? <ul>{report.services.map(service => <li key={service}>{service}</li>)}</ul> : <p>{t("Ingen aktive tjenester fundet.", "No running services found.")}</p>}
      </details>
    </div>
  </section>;
}

function DiskRows({ disks, bytes, t, depth = 0 }: { disks: NodePreflightDisk[]; bytes: (value: number) => string; t: Translate; depth?: number }) {
  return disks.map(disk => <DiskRow key={disk.name} disk={disk} bytes={bytes} depth={depth} t={t} />);
}

function DiskRow({ disk, bytes, depth, t }: { disk: NodePreflightDisk; bytes: (value: number) => string; depth: number; t: Translate }) {
  return <><tr>
    <td style={{ paddingInlineStart: `${0.65 + depth * 1.15}rem` }}><strong className="mono">{disk.name}</strong>{disk.model && <small>{disk.model}</small>}</td>
    <td>{disk.type}{disk.ro && <small>{t("Skrivebeskyttet", "Read-only")}</small>}{disk.rm && <small>{t("Flytbar", "Removable")}</small>}</td>
    <td>{bytes(disk.size)}</td><td>{disk.fstype || "—"}</td><td>{disk.mountpoints?.filter(Boolean).join(", ") || "—"}</td>
  </tr>{disk.children?.length ? <DiskRows disks={disk.children} bytes={bytes} t={t} depth={depth + 1} /> : null}</>;
}
