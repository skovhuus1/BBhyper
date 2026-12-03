import { useEffect, useRef, useState } from "react";
import { api, type ZFSScrubJob, type ZFSScrubStatus } from "./api";
import { errorText, type Language, type Translate } from "./i18n";

const states: Record<ZFSScrubStatus["state"], [string, string]> = {
  idle: ["Ingen scrub registreret", "No scrub recorded"],
  running: ["Kører", "Running"],
  paused: ["På pause", "Paused"],
  completed: ["Afsluttet", "Finished"],
  canceled: ["Annulleret", "Canceled"],
  busy: ["OpenZFS har en anden aktiv scanning", "OpenZFS has another scan in progress"],
};

export function ScrubProperties({ status, language, t }: { status: ZFSScrubStatus; language: Language; t: Translate }) {
  const locale = language === "da" ? "da-DK" : "en-GB";
  const date = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" });
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 });
  return <dl className="properties">
    <dt>Status</dt><dd>{t(...states[status.state])}</dd>
    {status.startedAt && <><dt>{t("Startet", "Started")}</dt><dd>{date.format(Date.parse(status.startedAt))}</dd></>}
    {status.finishedAt && <><dt>{t("Afsluttet", "Finished")}</dt><dd>{date.format(Date.parse(status.finishedAt))}</dd></>}
    {status.progress != null && <><dt>{t("Fremskridt", "Progress")}</dt><dd>{number.format(status.progress)} %</dd></>}
    {status.etaSeconds != null && <><dt>{t("Ca. tid tilbage", "Estimated time remaining")}</dt>
      <dd>{number.format(Math.ceil(status.etaSeconds / 60))} {t("min.", "min.")}</dd></>}
    {status.repairSize != null && <><dt>{t("Data repareret", "Data repaired")}</dt><dd>{status.repairSize}</dd></>}
    {status.scanErrors != null && <><dt>{t("Fejl under scrub", "Scrub errors")}</dt><dd>{number.format(status.scanErrors)}</dd></>}
    {status.dataErrors != null && <><dt>{t("Kendte datafejl", "Known data errors")}</dt><dd>{number.format(status.dataErrors)}</dd></>}
  </dl>;
}

export default function ZFSScrub({ hostId, poolGUID, poolName, csrf, language, t, onQueued }: {
  hostId: string; poolGUID: string; poolName: string; csrf?: string; language: Language; t: Translate; onQueued: (id: string) => void;
}) {
  const [status, setStatus] = useState<ZFSScrubStatus>();
  const [loadError, setLoadError] = useState<unknown>(null);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const [refresh, setRefresh] = useState(0);
  const [saving, setSaving] = useState(false);
  const submission = useRef<string | undefined>(undefined);
  const pending = useRef(false);
  const path = "/hosts/" + encodeURIComponent(hostId) + "/storage/zfs/" + encodeURIComponent(poolGUID) + "/scrub";
  const title = t("Scrub af ", "Scrub for ") + poolName;

  useEffect(() => {
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const result = await api<ZFSScrubStatus>(path);
        if (active) {
          setStatus(result);
          setLoadError(null);
        }
      } catch (error) {
        if (active) {
          setStatus(undefined);
          setLoadError(error);
        }
      }
      if (active) timer = setTimeout(read, 15_000);
    }
    void read();
    return () => { active = false; clearTimeout(timer); };
  }, [path, refresh]);

  async function submit() {
    if (!csrf || !status?.canStart || pending.current) return;
    pending.current = true;
    submission.current ??= crypto.randomUUID();
    setSaving(true);
    setSubmitError(null);
    try {
      const job = await api<ZFSScrubJob>(path, "POST", { id: submission.current }, csrf);
      onQueued(job.id);
    } catch (error) {
      setSubmitError(error);
    } finally {
      pending.current = false;
      setSaving(false);
    }
  }

  return <section id="zfs-scrub" aria-label={title}>
    <header className="section-heading">
      <h3>{title}</h3>
      <button className="secondary" type="button" onClick={() => setRefresh(count => count + 1)}>
        {t("Opdatér status", "Refresh status")}
      </button>
    </header>
    {loadError !== null && <p className="error" role="alert">{errorText(loadError, t)}</p>}
    {!status && loadError === null && <p className="empty" role="status">{t("Henter scrubstatus…", "Loading scrub status…")}</p>}
    {status && <ScrubProperties status={status} language={language} t={t} />}
    {submitError !== null && <p className="error" role="alert">{errorText(submitError, t)}</p>}
    {csrf && status?.canStart && <button className="primary" type="button" disabled={saving} onClick={submit}>
      {saving ? t("Sætter i kø…", "Queuing…") : t("Start scrub", "Start scrub")}
    </button>}
  </section>;
}
