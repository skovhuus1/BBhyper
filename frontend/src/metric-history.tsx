import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { api, type MetricHistory as History, type MetricPoint, type Resource } from "./api";
import { errorText, type Language, type Translate } from "./i18n";
import { PageSummary, PageTabPanel, PageTabs } from "./page-summary";

type Channel = Exclude<keyof MetricPoint, "at">;
type Slot = { at: number; point?: MetricPoint };
type Series = { channel: Channel; label: string };
type Chart = { id: string; label: string; title: string; icon: string; series: Series[]; format: (value: number) => string; maximum?: number };

type MetricHistoryProps = {
  language: Language; t: Translate; onClose?: () => void; embedded?: boolean; overviewFilters?: ReactNode;
} & ({
  resource: Resource; disk?: { id: string; name: string }; pool?: never;
} | {
  resource?: never; disk?: never; pool: { hostId: string; guid: string; name: string };
});

export default function MetricHistory({ resource, language, t, onClose, embedded, overviewFilters, disk, pool }: MetricHistoryProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const id = useId();
  const overview = overviewFilters !== undefined;
  const datastore = resource?.kind === "storage";
  const diskCharts = disk !== undefined || datastore || pool !== undefined;
  const overviewTab = "metrics-overview";
  const [tab, setTab] = useState(overviewTab);
  const [period, setPeriod] = useState(diskCharts ? "10m" : overview ? "24h" : "1h");
  const [response, setResponse] = useState<{ key: string; history: History }>();
  const [error, setError] = useState<{ key: string; value: unknown }>();
  const [selected, setSelected] = useState<number>();
  const [refresh, setRefresh] = useState(0);
  const endpoint = pool ? "/hosts/" + encodeURIComponent(pool.hostId) + "/storage/zfs/" + encodeURIComponent(pool.guid) + "/metrics" :
    disk ? "/hardware/disks/" + encodeURIComponent(resource.hostId) + "/" +
    encodeURIComponent(disk.id) + "/metrics" : "/inventory/" + encodeURIComponent(resource.id) + "/metrics";
  const requestKey = endpoint + "?period=" + period;
  const history = response?.key === requestKey ? response.history : undefined;
  const failure = error?.key === requestKey ? error.value : null;
  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    const trigger = document.activeElement;
    element.showModal();
    return () => {
      element.close();
      if (trigger instanceof HTMLElement && trigger.isConnected) trigger.focus({ preventScroll: true });
    };
  }, []);

  useEffect(() => {
    const request = new AbortController();
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const result = await api<History>(requestKey, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setResponse({ key: requestKey, history: result });
          setError(undefined);
        }
      } catch (error) {
        if (!request.signal.aborted) setError({ key: requestKey, value: error });
      } finally {
        if (!request.signal.aborted) next = setTimeout(read, 30_000);
      }
    }
    void read();
    return () => { request.abort(); clearTimeout(next); };
  }, [requestKey, refresh]);

  const slots = useMemo(() => history ? metricSlots(history) : [], [history]);
  const locale = language === "da" ? "da-DK" : "en-GB";
  const timestamp = new Intl.DateTimeFormat(locale, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
  const tickTime = new Intl.DateTimeFormat(locale, ["10m", "1h", "24h"].includes(period) ?
    { hour: "2-digit", minute: "2-digit" } : { day: "numeric", month: "short" });
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 1 });
  const last = slots.reduce((index, slot, current) => slot.point === undefined ? index : current, -1);
  const requested = slots.findIndex(slot => slot.at === selected);
  const cursor = requested >= 0 ? requested : last;
  const notCurrent = Boolean(failure) || resource?.stale || history?.stale;

  function choose(index: number) {
    if (slots[index]) setSelected(slots[index].at);
  }
  function quantity(value: number, units: string[], base: number) {
    let size = value;
    let unit = 0;
    while (size >= base && unit < units.length - 1) {
      size /= base;
      unit++;
    }
    return number.format(size) + " " + units[unit];
  }
  const percent = (value: number) => number.format(value) + " %";
  const bytes = (value: number) => quantity(value, ["B", "KiB", "MiB", "GiB", "TiB"], 1024);
  const diskRate = (value: number) => bytes(value) + "/s";
  const networkRate = (value: number) => quantity(value * 8, ["bit/s", "kbit/s", "Mbit/s", "Gbit/s", "Tbit/s"], 1000);
  const ram = resource?.kind === "vm" ? t("RAM på værten", "Host RAM") : "RAM";
  const read = t("Læsning", "Read");
  const write = t("Skrivning", "Write");
  const diskActivity: Chart[] = pool ? [
    { id: "pool-queue", label: t("I/O-kø", "I/O queue"), title: t("Ventende og aktive I/O-forespørgsler", "Pending and active I/O"), icon: "storage",
      format: value => number.format(value), series: [
        { channel: "poolPendingIO", label: t("Ventende", "Pending") },
        { channel: "poolActiveIO", label: t("Aktive", "Active") },
      ] },
  ] : [
    { id: "disk-busy", label: t("Aktiv tid", "Busy time"), title: t("Blok-enhedens aktive tid", "Block device busy time"), icon: "storage",
      maximum: 100, format: percent, series: [{ channel: "diskBusyPercent", label: t("Aktiv tid", "Busy time") }] },
    { id: "disk-queue", label: t("Kødybde", "Queue depth"), title: t("Gennemsnitlig kødybde", "Average queue depth"), icon: "storage",
      format: value => number.format(value), series: [{ channel: "diskQueueDepth", label: t("I/O i kø og under behandling", "Queued and in-flight I/O") }] },
  ];
  const charts: Chart[] = diskCharts ? [
    { id: "disk-iops", label: "IOPS", title: "IOPS", icon: "pulse", format: value => number.format(value) + " IOPS",
      series: [{ channel: "diskReadIOPS", label: read }, { channel: "diskWriteIOPS", label: write }] },
    { id: "disk-rate", label: t("Overførsel", "Throughput"), title: t("Overførselshastighed", "Throughput"), icon: "storage", format: diskRate,
      series: [{ channel: "diskReadBytesPerSecond", label: read }, { channel: "diskWriteBytesPerSecond", label: write }] },
    { id: "disk-latency", label: t("Svartid", "Latency"), title: t("Gennemsnitlig svartid", "Average latency"), icon: "pulse",
      format: value => number.format(value) + " ms",
      series: [{ channel: "diskReadLatencyMs", label: read }, { channel: "diskWriteLatencyMs", label: write }] },
    ...diskActivity,
  ] : [
    { id: "metrics-cpu", label: "CPU", title: overview ? t("CPU-forbrug", "CPU usage") : "CPU", icon: "pulse", maximum: 100, format: percent,
      series: [{ channel: "cpuPercent", label: "CPU" }] },
    { id: "metrics-ram", label: "RAM", title: ram, icon: "host", format: bytes,
      series: [{ channel: "memoryBytes", label: t("Forbrug", "Usage") }] },
    { id: "metrics-disk", label: "Disk I/O", title: t("Diskaktivitet", "Disk activity"), icon: "storage", format: diskRate,
      series: [{ channel: "diskReadBytesPerSecond", label: t("Læsning", "Read") },
        { channel: "diskWriteBytesPerSecond", label: t("Skrivning", "Write") }] },
    { id: "metrics-network", label: t("Netværk", "Network"), title: t("Netværkstrafik", "Network traffic"), icon: "link", format: overview ? networkRate : diskRate,
      series: [{ channel: "receiveBytesPerSecond", label: t("Ind", "In") },
        { channel: "sendBytesPerSecond", label: t("Ud", "Out") }] },
  ];
  const tabs = [{ id: overviewTab, label: t("Oversigt", "Overview"), icon: "overview" }, ...charts];
  const ranges = [
    ...(diskCharts ? [{ value: "10m", short: t("10 min.", "10 min"), label: t("Seneste 10 minutter", "Last 10 minutes") }] : []),
    { value: "1h", short: t("1 time", "1 hour"), label: t("Seneste time", "Last hour") },
    { value: "24h", short: t("24 timer", "24 hours"), label: t("Seneste døgn", "Last 24 hours") },
    { value: "7d", short: t("7 dage", "7 days"), label: t("Seneste 7 dage", "Last 7 days") },
    { value: "retained", short: t("Hele historikken", "All retained history"), label: t("Hele historikken", "All retained history") },
  ];
  const lastPoint = slots[last]?.point;
  const reading = (value: number | null | undefined, format: (value: number) => string) => value == null ? "—" : format(value);
  const total = (a: number | null | undefined, b: number | null | undefined) => a == null || b == null ? null : a + b;
  const memoryNote = resource?.kind === "host" && resource.totalMemory && lastPoint?.memoryBytes != null ?
    reading(lastPoint.memoryBytes * 100 / resource.totalMemory, percent) + " · " + bytes(resource.totalMemory) : undefined;
  function selectPeriod(value: string) {
    setSelected(undefined);
    setPeriod(value);
  }
  function downloadCSV() {
    if (!history?.points.length) return;
    const columns: Channel[] = diskCharts ? charts.flatMap(chart => chart.series.map(series => series.channel)) :
      ["cpuPercent", "ioWaitPercent", "memoryBytes", "diskReadBytesPerSecond",
      "diskWriteBytesPerSecond", "receiveBytesPerSecond", "sendBytesPerSecond"];
    const lines = ["at," + columns.join(","), ...history.points.map(point =>
      [new Date(point.at).toISOString(), ...columns.map(column => point[column] ?? "")].join(","))];
    const url = URL.createObjectURL(new Blob([lines.join("\r\n") + "\r\n"], { type: "text/csv;charset=utf-8" }));
    const link = document.createElement("a");
    link.href = url;
    link.download = "bbhyper-metrics-" + period + ".csv";
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 0);
  }
  function renderCharts(active: string) {
    return <div className="metrics-history-grid" data-single={active !== overviewTab}>
      {charts.filter(chart => active === overviewTab || chart.id === active).map(chart =>
        <MetricChart key={chart.id} {...chart} slots={slots} cursor={cursor} choose={choose}
          tickTime={tickTime} t={t} detailed={overview || diskCharts} />)}
    </div>;
  }

  const content = <>
    {overview && <>
      <PageTabs label={t("Målingstype", "Metric type")} active={tab} items={tabs} onSelect={setTab} />
      <PageSummary label={t("Seneste målinger", "Latest measurements")} items={[
        { label: t("CPU-forbrug", "CPU usage"), icon: "pulse", value: reading(lastPoint?.cpuPercent, percent),
          note: lastPoint?.ioWaitPercent != null ? t("I/O-ventetid", "I/O wait") + " · " + percent(lastPoint.ioWaitPercent) : undefined },
        { label: ram, icon: "host", value: reading(lastPoint?.memoryBytes, bytes), note: memoryNote },
        { label: "Disk I/O", icon: "storage", value: reading(total(lastPoint?.diskReadBytesPerSecond, lastPoint?.diskWriteBytesPerSecond), diskRate) },
        { label: t("Netværkstrafik", "Network traffic"), icon: "link", value: reading(total(lastPoint?.receiveBytesPerSecond, lastPoint?.sendBytesPerSecond), networkRate) },
      ]} />
      <section className="surface monitoring-controls" aria-labelledby={id + "-period"}>
        <header className="section-heading">
          <h2 id={id + "-period"}>{t("Måleperiode", "Measurement period")}</h2>
          {history?.lastSampleAt && <span className="monitoring-last">{t("Seneste måling", "Last sample")} · {timestamp.format(new Date(history.lastSampleAt))}</span>}
        </header>
        <div className="monitoring-controls-row">
          {overviewFilters}
          <div className="monitoring-ranges" role="group" aria-labelledby={id + "-period"}>
            {ranges.map(range => <button key={range.value} className="secondary" type="button" aria-pressed={period === range.value}
              onClick={() => selectPeriod(range.value)}>{range.short}</button>)}
          </div>
          <div className="monitoring-controls-actions">
            <button type="button" className="secondary" disabled={!history?.points.length} onClick={downloadCSV}>{t("Eksportér CSV", "Export CSV")}</button>
            <button type="button" className="secondary" onClick={() => setRefresh(previous => previous + 1)}>{t("Opdatér", "Refresh")}</button>
          </div>
        </div>
      </section>
    </>}
    {!overview && <header className="metrics-history-heading">
      <div>
        <h2 id={id + "-title"}>{t("Forbrugshistorik", "Usage history")} · {pool?.name ?? disk?.name ?? resource?.name}</h2>
        {datastore && resource?.storageBacking && <p>{t("Blok-enhed", "Block device")} · <code>{resource.storageBacking.device}</code></p>}
        {pool && <p>{t("Målt på ZFS-puljen", "Measured at the ZFS pool")}</p>}
        {history?.lastSampleAt && <p>{t("Seneste måling", "Last sample")} {timestamp.format(new Date(history.lastSampleAt))}</p>}
      </div>
      <div className="metrics-history-actions">
        <label>{t("Periode", "Period")}
          <select value={period} onChange={event => selectPeriod(event.currentTarget.value)}>
            {ranges.map(range => <option key={range.value} value={range.value}>{range.label}</option>)}
          </select>
        </label>
        {diskCharts && <button type="button" className="secondary" disabled={!history?.points.length} onClick={downloadCSV}>{t("Eksportér CSV", "Export CSV")}</button>}
        {onClose && <button type="button" className="secondary" onClick={onClose}>{t("Luk", "Close")}</button>}
      </div>
    </header>}
    {history && (history.lastSampleAt || history.points.length > 0) && notCurrent &&
      <p className="metrics-stale" role="status">{t("Forældede målinger", "Stale measurements")}</p>}
    {failure != null && <p className="empty" role="alert">{errorText(failure, t)}</p>}
    {history === undefined && failure === null && <p className="empty" role="status">{t("Henter målinger…", "Loading measurements…")}</p>}
    {history?.points.length === 0 && <p className="empty">{t("Ingen målinger i perioden.", "No measurements in this period.")}</p>}
    {overview && tabs.map(item => <PageTabPanel key={item.id} id={item.id} active={tab}>
      {item.id === tab && last >= 0 && renderCharts(tab)}
    </PageTabPanel>)}
    {history !== undefined && last >= 0 && <>
      {!overview && renderCharts(overviewTab)}
      <div className="metrics-time-control">
        <label htmlFor={id + "-time"}>{t("Tidspunkt", "Time")} <output htmlFor={id + "-time"}>{timestamp.format(slots[cursor].at)}</output></label>
        <input id={id + "-time"} type="range" min={0} max={slots.length - 1} value={cursor}
          aria-valuetext={timestamp.format(slots[cursor].at)} onChange={event => choose(event.currentTarget.valueAsNumber)} />
        <div><time>{timestamp.format(slots[0].at)}</time><time>{timestamp.format(Date.parse(history.to))}</time></div>
      </div>
    </>}
  </>;
  if (overview) return <div className="metrics-overview">{content}</div>;
  if (embedded) return <section className="metrics-dialog surface metrics-embedded" aria-labelledby={id + "-title"}>{content}</section>;
  return <dialog ref={dialog} className="metrics-dialog surface" aria-labelledby={id + "-title"} onCancel={event => {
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

function MetricChart({ title, slots, series, cursor, choose, format, maximum, tickTime, t, detailed }: {
  title: string; slots: Slot[]; series: Series[]; cursor: number; choose: (index: number) => void;
  format: (value: number) => string; maximum?: number; tickTime: Intl.DateTimeFormat; t: Translate; detailed: boolean;
}) {
  const ref = useRef<HTMLCanvasElement>(null);
  const measured = slots.some(slot => series.some(({channel}) => slot.point?.[channel] != null));
  const peak = Math.max(1, ...slots.flatMap(slot => series.map(({channel}) => slot.point?.[channel] ?? 0)));
  const step = 10 ** Math.floor(Math.log10(peak));
  const ceiling = maximum ?? Math.ceil(peak / step) * step;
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
      for (const value of [0, ceiling / 4, ceiling / 2, ceiling * .75, ceiling]) {
        context.moveTo(4, y(value));
        context.lineTo(width - 4, y(value));
      }
      if (detailed) for (let tick = 0; tick <= 4; tick++) {
        const offset = x((slots.length - 1) * tick / 4);
        context.moveTo(offset, 5);
        context.lineTo(offset, height - 5);
      }
      context.stroke();
      if (cursor >= 0) {
        context.strokeStyle = styles.getPropertyValue("--line-strong");
        context.beginPath();
        context.moveTo(x(cursor), 3);
        context.lineTo(x(cursor), height - 3);
        context.stroke();
      }
      series.forEach(({channel}) => {
        const color = styles.getPropertyValue("--metric-" + channel).trim() || styles.getPropertyValue("--selection-ink");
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
    const theme = new MutationObserver(draw);
    theme.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
    draw();
    return () => { observer.disconnect(); theme.disconnect(); };
  }, [slots, series, cursor, measured, ceiling, detailed]);

  return <figure className="metric-chart" aria-label={title} data-detailed={detailed}>
    <figcaption><strong>{title}</strong>{measured && !detailed && <small>{format(ceiling)}</small>}</figcaption>
    {measured ? <div className="metric-plot">
      {detailed && <div className="metric-scale" aria-hidden="true">{[1, .75, .5, .25, 0].map(amount =>
        <span key={amount}>{format(ceiling * amount)}</span>)}</div>}
      <canvas ref={ref} aria-hidden="true" onPointerMove={event => {
        if (event.pointerType === "touch") return;
        const bounds = event.currentTarget.getBoundingClientRect();
        if (bounds.width > 8) choose(Math.max(0, Math.min(slots.length - 1,
          Math.round((event.clientX - bounds.left - 4) * (slots.length - 1) / (bounds.width - 8)))));
      }} />
      {detailed && <div className="metric-ticks" aria-hidden="true">{[0, .25, .5, .75, 1].map(tick =>
        <time key={tick}>{tickTime.format(slots[Math.round(tick * (slots.length - 1))].at)}</time>)}</div>}
    </div> : <p>{t("Ingen målinger", "No measurements")}</p>}
    {measured && <dl className="metrics-values">{series.map(({channel, label}) => {
      const value = slots[cursor]?.point?.[channel];
      return <div key={channel} data-channel={channel}><dt>{label}</dt><dd>{value == null ? "—" : format(value)}</dd></div>;
    })}</dl>}
  </figure>;
}
