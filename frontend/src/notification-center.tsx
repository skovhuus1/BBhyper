import { useEffect, useId, useRef, useState } from "react";
import { api } from "./api";
import { errorText, jobErrorText, type Language, type Translate } from "./i18n";
import { alertSeverity, alertSource, alertTitle } from "./notification-labels";

type InboxAlert = { id: string; kind: string; severity: string; source: string; firstSeen: string; jobErrorCode?: string };
type Inbox = { alerts: InboxAlert[]; critical: number; total: number };

export function NotificationCenter({ csrf, t, language, openAlerts }: {
  csrf?: string; t: Translate; language: Language; openAlerts: () => void;
}) {
  const id = useId();
  const [open, setOpen] = useState(false);
  const [inbox, setInbox] = useState<Inbox>();
  const [readError, setReadError] = useState<unknown>(null);
  const [actionError, setActionError] = useState<unknown>(null);
  const [acknowledging, setAcknowledging] = useState("");
  const [acknowledged, setAcknowledged] = useState("");
  const [refresh, setRefresh] = useState(0);
  const root = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const activeRequest = useRef<AbortController>(null);
  const format = new Intl.DateTimeFormat(language === "da" ? "da-DK" : "en-GB", { dateStyle: "medium", timeStyle: "short" });

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    const request = new AbortController();
    activeRequest.current = request;
    async function read() {
      try {
        if (document.visibilityState === "visible") {
          const value = await api<Inbox>("/alerts/inbox", "GET", undefined, undefined, { signal: request.signal });
          if (!request.signal.aborted) {
            setInbox(value);
            setReadError(null);
          }
        }
      } catch (error) {
        if (!request.signal.aborted) setReadError(error);
      } finally {
        if (!request.signal.aborted) timer = setTimeout(read, open ? 5000 : 10000);
      }
    }
    function onVisibilityChange() {
      if (document.visibilityState === "visible") setRefresh(value => value + 1);
    }
    void read();
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      request.abort();
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [open, refresh]);

  useEffect(() => {
    if (!open) return;
    heading.current?.focus();
    function dismiss(event: PointerEvent) {
      if (event.target instanceof Node && !root.current?.contains(event.target)) setOpen(false);
    }
    document.addEventListener("pointerdown", dismiss);
    return () => document.removeEventListener("pointerdown", dismiss);
  }, [open]);

  useEffect(() => {
    function refreshInbox() {
      activeRequest.current?.abort();
      setRefresh(value => value + 1);
    }
    window.addEventListener("bbhyper:alert-ack", refreshInbox);
    return () => window.removeEventListener("bbhyper:alert-ack", refreshInbox);
  }, []);

  function close() {
    setOpen(false);
    trigger.current?.focus();
  }

  async function acknowledge(alert: InboxAlert) {
    if (!csrf || acknowledging) return;
    setAcknowledging(alert.id);
    setAcknowledged("");
    setActionError(null);
    try {
      await api("/alerts/" + alert.id + "/ack", "POST", undefined, csrf);
      window.dispatchEvent(new CustomEvent("bbhyper:alert-ack", { detail: alert.id }));
      activeRequest.current?.abort();
      setInbox(current => !current?.alerts.some(item => item.id === alert.id) ? current : {
        alerts: current.alerts.filter(item => item.id !== alert.id),
        total: current.total - 1,
        critical: current.critical - Number(alert.severity === "critical"),
      });
      setAcknowledged(alertTitle(alert, t));
      if (root.current?.contains(document.activeElement)) heading.current?.focus();
    } catch (error) {
      setActionError(error);
    } finally {
      setAcknowledging("");
    }
  }

  const total = inbox?.total ?? 0;
  const title = t("Notifikationscenter", "Notification center");
  const count = total === 1 ? t("1 ukvitteret alarm", "1 unacknowledged alert") :
    total ? t(`${total} ukvitterede alarmer`, `${total} unacknowledged alerts`) : "";
  const failure = actionError ?? readError;
  return <div ref={root} className="notification-center" onKeyDown={event => {
    if (event.key === "Escape" && open) {
      event.stopPropagation();
      close();
    }
  }}>
    <button ref={trigger} className="platform-icon notification-trigger" type="button" aria-expanded={open} aria-controls={id}
      aria-label={count ? `${title} · ${count}` : title} title={count || title}
      onClick={() => { setOpen(value => !value); setActionError(null); setAcknowledged(""); }}>
      <span className="symbol symbol-alert" aria-hidden="true" />
      {total > 0 && <span className="notification-count" data-critical={Boolean(inbox?.critical)} aria-hidden="true">{total > 99 ? "99+" : total}</span>}
    </button>
    <section className="notification-panel" id={id} aria-labelledby={id + "-heading"} hidden={!open}>
      <header>
        <h2 id={id + "-heading"} tabIndex={-1} ref={heading}>{title}</h2>
        <button className="secondary" type="button" onClick={close}>{t("Luk", "Close")}</button>
      </header>
      {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
      {acknowledged && <p className="notification-result" role="status">{t("Kvitteret", "Acknowledged")} · {acknowledged}</p>}
      {inbox?.alerts.length ? <ul className="notification-inbox">
        {inbox.alerts.map(alert => {
          const severity = alertSeverity(alert.severity, t);
          return <li key={alert.id}>
            <div className="notification-item">
              <span className="status" data-state={severity.state}><i aria-hidden="true" />{severity.label}</span>
              <strong>{alertTitle(alert, t)}</strong>
              {alert.jobErrorCode && <small>{jobErrorText(alert.jobErrorCode, t)}</small>}
              <span>{alertSource(alert, t)} · <time dateTime={alert.firstSeen}>{format.format(new Date(alert.firstSeen))}</time></span>
            </div>
            {csrf && <button className="secondary" type="button" aria-disabled={Boolean(acknowledging)}
              aria-label={`${t("Kvittér", "Acknowledge")} · ${alertTitle(alert, t)} · ${alertSource(alert, t)}`}
              onClick={() => void acknowledge(alert)}>
              {acknowledging === alert.id ? t("Kvitterer…", "Acknowledging…") : t("Kvittér", "Acknowledge")}
            </button>}
          </li>;
        })}
      </ul> : failure == null && <p className="empty" role="status">{inbox ?
        t("Ingen ukvitterede alarmer.", "No unacknowledged alerts.") : t("Henter alarmer…", "Loading alerts…")}</p>}
      <footer>
        {total > (inbox?.alerts.length ?? 0) && <span>{count}</span>}
        <button className="secondary" type="button" onClick={() => { close(); openAlerts(); }}>
          {t("Se alle alarmer", "View all alerts")}
        </button>
      </footer>
    </section>
  </div>;
}
