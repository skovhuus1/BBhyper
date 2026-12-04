import { useEffect, useState, type FormEvent } from "react";
import { api, type Host, type Resource } from "./api";
import { errorText, type Language, type Translate } from "./i18n";

type Alert = {
  id: string;
  hostId: string;
  subjectId: string;
  kind: string;
  severity: string;
  source: string;
  firstSeen: string;
  lastSeen: string;
  observations: number;
  acknowledgedAt: string | null;
  resolvedAt: string | null;
  suppressed: boolean;
  pending: number;
  delivered: number;
  failed: number;
};
type Page = { alerts: Alert[]; next: string };
type Window = { id: string; hostId: string | null; reason: string; startsAt: string; endsAt: string };
type Channel = { id: string; name: string; kind: string };
type View = "active" | "history" | "settings";

const kinds: Record<string, string> = {
  smtp: "SMTP", webhook: "Webhook", slack: "Slack", teams: "Microsoft Teams", discord: "Discord",
};
const alertKinds: Record<string, [string, string]> = {
  "host.unreachable": ["Vært utilgængelig", "Host unreachable"],
  "host.cpu-high": ["Høj CPU-belastning", "High CPU usage"],
  "host.memory-pressure": ["Vedvarende hukommelsespres", "Sustained memory pressure"],
  "vm.crashed": ["Virtuel maskine stoppet uventet", "Virtual machine stopped unexpectedly"],
  "storage.unavailable": ["Lager utilgængeligt", "Storage unavailable"],
  "storage.capacity": ["Lav ledig lagerplads", "Low storage space"],
  "job.failed": ["Job fejlet", "Job failed"],
  "ha.failover.completed": ["HA-overtagelse gennemført", "HA failover completed"],
  "ha.failover.guest-responsive": ["Gæsteagent svarede efter HA-overtagelse", "Guest agent responded after HA failover"],
  "ha.failover.guest-timeout": ["Gæsteagent svarede ikke efter HA-overtagelse", "Guest agent timed out after HA failover"],
  "ha.failover.guest-interrupted": ["Gæstetjek afbrudt efter HA-overtagelse", "Guest check interrupted after HA failover"],
};

export default function Notifications({ csrf, hosts, resources, language, t, canAck, canManage, openResource, openJob }: {
  csrf?: string; hosts: Host[]; resources: Resource[]; language: Language; t: Translate; canAck: boolean; canManage: boolean;
  openResource: (hostId: string, resourceId?: string) => void; openJob: (id: string) => void;
}) {
  const [view, setView] = useState<View>("active");
  const [before, setBefore] = useState("");
  const [page, setPage] = useState<Page>();
  const [windows, setWindows] = useState<Window[]>();
  const [channels, setChannels] = useState<Channel[]>();
  const [kind, setKind] = useState("webhook");
  const [failure, setFailure] = useState<unknown>(null);
  const [actionError, setActionError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [version, setVersion] = useState(0);
  const [confirm, setConfirm] = useState<Channel>();
  const format = new Intl.DateTimeFormat(language === "da" ? "da-DK" : "en-GB", { dateStyle: "medium", timeStyle: "short" });
  const hostNames = new Map(hosts.map(host => [host.id, host.name]));
  const resourceIds = new Set(resources.map(resource => resource.id));

  useEffect(() => {
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        if (view === "settings" && canManage) {
          const [currentWindows, currentChannels] = await Promise.all([
            api<{ windows: Window[] }>("/alerts/maintenance"), api<{ channels: Channel[] }>("/alerts/channels"),
          ]);
          if (active) {
            setWindows(currentWindows.windows);
            setChannels(currentChannels.channels);
          }
        } else {
          const query = new URLSearchParams({ view, before });
          const result = await api<Page>("/alerts?" + query.toString());
          if (active) setPage(result);
        }
        if (active) setFailure(null);
      } catch (error) {
        if (active) setFailure(error);
      } finally {
        if (active) timer = setTimeout(read, 5000);
      }
    }
    void read();
    return () => { active = false; clearTimeout(timer); };
  }, [before, canManage, version, view]);

  function navigate(next: View) {
    if (view === next) return;
    setPage(undefined);
    setBefore("");
    setConfirm(undefined);
    setActionError(null);
    setFailure(null);
    setView(next);
  }

  function paginate(cursor: string) {
    setPage(undefined);
    setBefore(cursor);
  }

  async function change(path: string, input?: object) {
    if (!csrf || busy) return false;
    setBusy(true);
    setActionError(null);
    try {
      await api(path, "POST", input, csrf);
      setVersion(current => current + 1);
      return true;
    } catch (error) {
      setActionError(error);
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function addWindow(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    const data = new FormData(form);
    const starts = String(data.get("startsAt") ?? "");
    const startsAt = starts ? new Date(starts).toISOString() : undefined;
    if (await change("/alerts/maintenance", {
      hostId: String(data.get("hostId") ?? ""), reason: String(data.get("reason") ?? ""),
      minutes: Number(data.get("minutes")), startsAt,
    })) form.reset();
  }

  async function addChannel(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    if (await change("/alerts/channels", Object.fromEntries(new FormData(form)))) form.reset();
  }

  const displayedError = actionError ?? failure;
  return <>
    <header className="page-heading">
      <div><p className="breadcrumb">{t("Overvågning", "Monitoring")}</p><h1>{t("Alarmer", "Alerts")}</h1></div>
    </header>
    <div className="notification-tabs" aria-label={t("Alarmvisning", "Alert view")}>
      <button className="secondary" aria-pressed={view === "active"} onClick={() => navigate("active")}>{t("Åbne", "Open")}</button>
      <button className="secondary" aria-pressed={view === "history"} onClick={() => navigate("history")}>{t("Historik", "History")}</button>
      {canManage && <button className="secondary" aria-pressed={view === "settings"} onClick={() => navigate("settings")}>{t("Indstillinger", "Settings")}</button>}
    </div>
    {displayedError != null && <p className="alert" role="alert">{errorText(displayedError, t)}</p>}
    {view !== "settings" ? <section className="surface" aria-label={t("Alarmliste", "Alert list")}>
      {page?.alerts.length ? <div className="table-scroll"><table className="notification-table">
        <thead><tr>
          <th scope="col">{t("Alarm", "Alert")}</th><th scope="col">{t("Status", "Status")}</th>
          <th scope="col">{t("Observeret", "Observed")}</th><th scope="col">{t("Levering", "Delivery")}</th>
          <th scope="col">{t("Handling", "Action")}</th>
        </tr></thead>
        <tbody>{page.alerts.map(alert => <tr key={alert.id}>
          <td><strong>{alertKinds[alert.kind] ? t(...alertKinds[alert.kind]) : alert.kind}</strong><br />
            {(alert.kind === "job.failed" || hostNames.has(alert.hostId)) ?
              <button type="button" className="notification-link" onClick={() => alert.kind === "job.failed" ? openJob(alert.subjectId) :
                openResource(alert.hostId, resourceIds.has(alert.subjectId) ? alert.subjectId : undefined)}>
                {alert.source}
              </button> : <span>{alert.source}</span>}</td>
          <td><span className="status" data-state={alert.severity === "critical" ? "unreachable" : alert.severity === "warning" ? "suspended" : "unknown"}>
            <i aria-hidden="true" />{alert.severity === "critical" ? t("Kritisk", "Critical") : alert.severity === "warning" ? t("Advarsel", "Warning") : t("Info", "Info")}
          </span><br />
            <span>{alert.resolvedAt ? t("Afsluttet", "Resolved") : alert.acknowledgedAt ? t("Kvitteret", "Acknowledged") :
              alert.suppressed ? t("Vedligehold", "Maintenance") : t("Åben", "Open")}</span>
            {alert.resolvedAt && <><br /><time dateTime={alert.resolvedAt}>{format.format(new Date(alert.resolvedAt))}</time></>}
          </td>
          <td><time dateTime={alert.firstSeen}>{format.format(new Date(alert.firstSeen))}</time>
            {alert.observations > 1 && <><br /><small title={format.format(new Date(alert.lastSeen))}>{alert.observations} {t("observationer", "observations")}</small></>}
          </td>
          <td>{[
            alert.delivered ? alert.delivered + " " + t("sendt", "sent") : "",
            alert.pending ? alert.pending + " " + t("afventer", "pending") : "",
            alert.failed ? alert.failed + " " + t("fejlet", "failed") : "",
          ].filter(Boolean).join(" · ") || "—"}</td>
          <td>{canAck && !alert.acknowledgedAt && !alert.resolvedAt &&
            <button type="button" className="secondary" disabled={!csrf || busy} onClick={() => void change("/alerts/" + alert.id + "/ack")}>{t("Kvittér", "Acknowledge")}</button>}</td>
        </tr>)}</tbody>
      </table></div> : <p className="empty" role="status">{page ?
        (view === "active" ? t("Ingen åbne alarmer.", "No open alerts.") : t("Ingen afsluttede alarmer.", "No resolved alerts.")) :
        t("Henter alarmer…", "Loading alerts…")}</p>}
      {(before || page?.next) && <div className="notification-actions">
        {before && <button type="button" className="secondary" onClick={() => paginate("")}>{t("Nyeste", "Newest")}</button>}
        {page?.next && <button type="button" className="secondary" onClick={() => paginate(page.next)}>{t("Vis ældre", "Show older")}</button>}
      </div>}
    </section> : canManage && <>
      <section className="surface notification-section" aria-labelledby="maintenance-title">
        <h2 id="maintenance-title">{t("Vedligeholdelsesvinduer", "Maintenance windows")}</h2>
        <p>{t("Levering sættes på pause for den valgte vært eller hele organisationen.", "Delivery pauses for the selected host or the whole organization.")}</p>
        <form onSubmit={addWindow}>
          <div className="fields">
            <label><span id="alarm-scope-label">{t("Omfang", "Scope")}</span><select name="hostId" aria-labelledby="alarm-scope-label"><option value="">{t("Hele organisationen", "Whole organization")}</option>
              {hosts.map(host => <option value={host.id} key={host.id}>{host.name}</option>)}</select></label>
            <label>{t("Årsag", "Reason")}<input name="reason" maxLength={200} required /></label>
            <label>{t("Start (tom for nu)", "Start (blank for now)")}<input name="startsAt" type="datetime-local" /></label>
            <label>{t("Minutter", "Minutes")}<input name="minutes" type="number" defaultValue={60} min={1} max={43200} required /></label>
          </div>
          <div className="vm-form-actions"><button type="submit" className="primary" disabled={!csrf || busy}>{t("Planlæg vedligehold", "Schedule maintenance")}</button></div>
        </form>
        {windows?.length ? <ul className="notification-settings-list">{windows.map(window => <li key={window.id}>
          <div><strong>{window.reason}</strong><br />
            {window.hostId ? hostNames.get(window.hostId) ?? window.hostId : t("Hele organisationen", "Whole organization")} · {format.format(new Date(window.startsAt))} – {format.format(new Date(window.endsAt))}
          </div>
          <button type="button" className="secondary" disabled={!csrf || busy} onClick={() => void change("/alerts/maintenance/" + window.id + "/cancel")}>{t("Afslut vindue", "End window")}</button>
        </li>)}</ul> : <p className="empty" role="status">{windows ? t("Ingen planlagte vinduer.", "No scheduled windows.") : t("Henter vedligehold…", "Loading maintenance…")}</p>}
      </section>
      <section className="surface notification-section" aria-labelledby="channel-title">
        <h2 id="channel-title">{t("Notifikationskanaler", "Notification channels")}</h2>
        <form onSubmit={addChannel}>
          <div className="fields">
            <label>{t("Navn", "Name")}<input name="name" required maxLength={100} /></label>
            <label><span id="alarm-channel-label">{t("Kanaltype", "Channel type")}</span><select name="kind" aria-labelledby="alarm-channel-label" value={kind} onChange={event => setKind(event.target.value)}>
              {Object.entries(kinds).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
            </select></label>
            {kind === "smtp" ? <>
              <label>{t("SMTP-server og port", "SMTP server and port")}<input name="relay" required placeholder="smtp.example.org:587" /></label>
              <label>TLS<select name="tls"><option value="starttls">STARTTLS</option><option value="implicit">{t("Implicit TLS", "Implicit TLS")}</option></select></label>
              <label>{t("Afsender", "Sender")}<input name="from" type="email" required /></label>
              <label>{t("Modtager", "Recipient")}<input name="to" type="email" required /></label>
              <label>{t("SMTP-bruger (valgfri)", "SMTP user (optional)")}<input name="username" autoComplete="off" maxLength={255} /></label>
              <label>{t("SMTP-adgangskode (valgfri)", "SMTP password (optional)")}<input name="password" type="password" autoComplete="new-password" maxLength={1024} /></label>
            </> : <>
              <label>{t("HTTPS-webhook-URL", "HTTPS webhook URL")}<input name="url" type="password" autoComplete="new-password" required maxLength={4096} /></label>
              {kind === "webhook" && <label>{t("HMAC-nøgle (valgfri)", "HMAC key (optional)")}<input name="signingKey" type="password" autoComplete="new-password" maxLength={256} /></label>}
            </>}
          </div>
          <div className="vm-form-actions"><button type="submit" className="primary" disabled={!csrf || busy}>{t("Tilføj kanal", "Add channel")}</button></div>
        </form>
        {channels?.length ? <ul className="notification-settings-list">{channels.map(channel => <li key={channel.id}>
          <div><strong>{channel.name}</strong><br />{kinds[channel.kind] ?? channel.kind}</div>
          {confirm?.id === channel.id ? <div className="notification-actions">
            <button type="button" className="secondary" onClick={() => setConfirm(undefined)}>{t("Behold", "Keep")}</button>
            <button type="button" className="secondary" disabled={!csrf || busy} onClick={async () => {
              if (await change("/alerts/channels/" + channel.id + "/disable")) setConfirm(undefined);
            }}>{t("Bekræft deaktivering", "Confirm disable")}</button>
          </div> : <button type="button" className="secondary" disabled={!csrf || busy} onClick={() => setConfirm(channel)}>{t("Deaktivér", "Disable")}</button>}
        </li>)}</ul> : <p className="empty" role="status">{channels ? t("Ingen eksterne kanaler er konfigureret.", "No external channels are configured.") : t("Henter kanaler…", "Loading channels…")}</p>}
      </section>
    </>}
  </>;
}
