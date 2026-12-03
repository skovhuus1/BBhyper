import { useEffect, useMemo, useRef, useState } from "react";
import { api, type MetricHistory as History, type MetricPoint, type Resource } from "./api";
import { errorText, type Language, type Translate } from "./i18n";

type Channel = Exclude<keyof MetricPoint, "at">;
type Slot = { at: number; point?: MetricPoint };
type Series = { channel: Channel; label: string };

export default function MetricHistory({ resource, language, t, onClose, embedded }: {
  resource: Resource; language: Language; t: Translate; onClose?: () => void; embedded?: boolean;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [period, setPeriod] = useState("1h");
  const [history, setHistory] = useState<History>();
  const [failure, setFailure] = useState<unknown>(null);
  const [selected, setSelected] = useState<number>();
  useEffect(() => {
    const element = dialog.current;
    element?.showModal();
    return () => { element?.close(); };
  }, []);

  useEffect(() => {
    let active = true;
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const result = await api<History>("/inventory/" + encodeURIComponent(resource.id) + "/metrics?period=" + period);
        if (active) {
          setHistory(result);
          setFailure(null);
        }
      } catch (error) {
        if (active) setFailure(error);
      } finally {
        if (active) next = setTimeout(read, 30_000);
      }
    }
    void read();
    return () => { active = false; clearTimeout(next); };
  }, [period, resource.id]);

  const slots = useMemo(() => history ? metricSlots(history) : [], [history]);
  const locale = language === "da" ? "da-DK" : "en-GB";
  const timestamp = new Intl.DateTimeFormat(locale, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 1 });
  const last = slots.reduce((index, slot, current) => slot.point === undefined ? index : current, -1);
  const requested = slots.findIndex(slot => slot.at === selected);
  const cursor = requested >= 0 ? requested : last;
  const notCurrent = Boolean(failure) || resource.stale || history?.stale;

  function choose(index: number) {
    if (slots[index]) setSelected(slots[index].at);
  }
  function bytes(value: number, rate = false) {
    let size = value;
    let unit = 0;
    const units = ["B", "KiB", "MiB", "GiB", "TiB"];
    while (size >= 1024 && unit < units.length - 1) {
      size /= 1024;
      unit++;
    }
    return number.format(size) + " " + units[unit] + (rate ? "/s" : "");
  }

  const content = <>
    <header className="metrics-history-heading">
      <div>
        <h2 id="metrics-history-title">{t("Forbrugshistorik", "Usage history")} · {resource.name}</h2>
        {history?.lastSampleAt && <p>{t("Seneste måling", "Last sample")} {timestamp.format(new Date(history.lastSampleAt))}</p>}
      </div>
      <div className="metrics-history-actions">
        <label>{t("Periode", "Period")}
          <select value={period} onChange={event => {
            setHistory(undefined);
            setFailure(null);
            setSelected(undefined);
            setPeriod(event.currentTarget.value);
          }}>
            <option value="1h">{t("Seneste time", "Last hour")}</option>
            <option value="24h">{t("Seneste døgn", "Last 24 hours")}</option>
            <option value="7d">{t("Seneste 7 dage", "Last 7 days")}</option>
            <option value="retained">{t("Hele historikken", "All retained history")}</option>
          </select>
        </label>
        {onClose && <button type="button" className="secondary" onClick={onClose}>{t("Luk", "Close")}</button>}
      </div>
    </header>
    {history?.lastSampleAt && notCurrent && <p className="metrics-stale" role="status">{t("Forældede målinger", "Stale measurements")}</p>}
    {failure != null && <p className="empty" role="alert">{errorText(failure, t)}</p>}
    {history === undefined && failure === null && <p className="empty" role="status">{t("Henter målinger…", "Loading measurements…")}</p>}
    {history?.points.length === 0 && <p className="empty">{t("Ingen målinger i perioden.", "No measurements in this period.")}</p>}
    {history !== undefined && last >= 0 && <>
      <div className="metrics-history-grid">
        <MetricChart title="CPU" slots={slots} cursor={cursor} choose={choose} maximum={100}
          series={[{ channel: "cpuPercent", label: t("Forbrug", "Usage") }]} format={value => number.format(value) + " %"} t={t} />
        <MetricChart title={resource.kind === "vm" ? t("RAM på værten", "Host RAM") : "RAM"} slots={slots} cursor={cursor} choose={choose}
          series={[{ channel: "memoryBytes", label: t("Forbrug", "Usage") }]} format={bytes} t={t} />
        <MetricChart title={t("Diskaktivitet", "Disk activity")} slots={slots} cursor={cursor} choose={choose}
          series={[
            { channel: "diskReadBytesPerSecond", label: t("Læst", "Read") },
            { channel: "diskWriteBytesPerSecond", label: t("Skrevet", "Written") },
          ]} format={value => bytes(value, true)} t={t} />
        <MetricChart title={t("Netværkstrafik", "Network traffic")} slots={slots} cursor={cursor} choose={choose}
          series={[
            { channel: "receiveBytesPerSecond", label: t("Modtaget", "Received") },
            { channel: "sendBytesPerSecond", label: t("Sendt", "Sent") },
          ]} format={value => bytes(value, true)} t={t} />
      </div>
      <div className="metrics-time-control">
        <label htmlFor="metrics-time">{t("Tidspunkt", "Time")} <output htmlFor="metrics-time">{timestamp.format(slots[cursor].at)}</output></label>
        <input id="metrics-time" type="range" min={0} max={slots.length - 1} value={cursor}
          aria-valuetext={timestamp.format(slots[cursor].at)} onChange={event => choose(event.currentTarget.valueAsNumber)} />
        <div><time>{timestamp.format(slots[0].at)}</time><time>{timestamp.format(Date.parse(history.to))}</time></div>
      </div>
    </>}
  </>;
  if (embedded) return <section className="metrics-dialog surface metrics-embedded" aria-labelledby="metrics-history-title">{content}</section>;
  return <dialog ref={dialog} className="metrics-dialog surface" aria-labelledby="metrics-history-title" onCancel={event => {
    event.preventDefault();
    onClose?.();
  }}>{content}</dialog>;
}

function metricSlots(history: History): Slot[] {
  const start = Date.parse(history.from);
  const end = Date.parse(history.to);
  const step = history.bucketSeconds * 1000;
  if (!Number.isFinite(start) || !Number.isFinite(end) || step <= 0 || !Number.isFinite(step)) return [];
  const points = new Map(history.points.map(point => [Date.parse(point.at), point]));
  const length = Math.min(500, Math.floor((end - start) / step) + 1);
  return Array.from({ length }, (_, index) => {
    const at = start + step * index;
    return { at, point: points.get(at) };
  });
}

function MetricChart({ title, slots, series, cursor, choose, format, maximum, t }: {
  title: string; slots: Slot[]; series: Series[]; cursor: number; choose: (index: number) => void;
  format: (value: number) => string; maximum?: number; t: Translate;
}) {
  const ref = useRef<HTMLCanvasElement>(null);
  const measured = slots.some(slot => series.some(({channel}) => slot.point?.[channel] != null));
  const ceiling = maximum ?? Math.max(1, ...slots.flatMap(slot => series.map(({channel}) => slot.point?.[channel] ?? 0)));
  useEffect(() => {
    const canvas = ref.current;
    if (!canvas || !measured) return;
    function draw() {
      if (!canvas) return;
      const { width, height } = canvas.getBoundingClientRect();
      if (width <= 0 || height <= 0) return;
      const ratio = window.devicePixelRatio || 1;
      canvas.width = Math.round(width * ratio);
      canvas.height = Math.round(height * ratio);
      const context = canvas.getContext("2d");
      if (!context) return;
      context.scale(ratio, ratio);
      const styles = getComputedStyle(canvas);
      const x = (index: number) => 4 + (width - 8) * index / Math.max(1, slots.length - 1);
      const y = (value: number) => height - 5 - (height - 10) * Math.min(value, ceiling) / ceiling;
      context.strokeStyle = styles.getPropertyValue("--line");
      context.beginPath();
      for (const value of [0, ceiling / 2, ceiling]) {
        context.moveTo(4, y(value));
        context.lineTo(width - 4, y(value));
      }
      context.stroke();
      if (cursor >= 0) {
        context.strokeStyle = styles.getPropertyValue("--line-strong");
        context.beginPath();
        context.moveTo(x(cursor), 3);
        context.lineTo(x(cursor), height - 3);
        context.stroke();
      }
      series.forEach(({channel}, line) => {
        const color = styles.getPropertyValue(line === 0 ? "--selection-ink" : "--accent");
        context.strokeStyle = color;
        context.fillStyle = color;
        context.lineWidth = 1.65;
        let open = false;
        context.beginPath();
        slots.forEach((slot, index) => {
          const value = slot.point?.[channel];
          if (value == null) {
            open = false;
          } else {
            if (open) context.lineTo(x(index), y(value));
            else context.moveTo(x(index), y(value));
            const isolated = slots[index - 1]?.point?.[channel] == null && slots[index + 1]?.point?.[channel] == null;
            if (isolated || index === cursor) context.fillRect(x(index) - 1.5, y(value) - 1.5, 3, 3);
            open = true;
          }
        });
        context.stroke();
      });
    }
    const observer = new ResizeObserver(draw);
    observer.observe(canvas);
    draw();
    return () => observer.disconnect();
  }, [slots, series, cursor, measured, ceiling]);

  return <figure className="metric-chart" aria-label={title}>
    <figcaption><strong>{title}</strong>{measured && <small>{format(ceiling)}</small>}</figcaption>
    {measured ? <canvas ref={ref} aria-hidden="true" onPointerMove={event => {
      const bounds = event.currentTarget.getBoundingClientRect();
      if (bounds.width > 8) choose(Math.max(0, Math.min(slots.length - 1,
        Math.round((event.clientX - bounds.left - 4) * (slots.length - 1) / (bounds.width - 8)))));
    }} /> : <p>{t("Ingen målinger", "No measurements")}</p>}
    {measured && <dl className="metrics-values">{series.map(({channel, label}, index) => {
      const value = slots[cursor]?.point?.[channel];
      return <div key={channel} data-series={index}><dt>{label}</dt><dd>{value == null ? "—" : format(value)}</dd></div>;
    })}</dl>}
  </figure>;
}
