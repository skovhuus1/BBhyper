import { useEffect, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { api, type Host, type MetricHistory, type Resource } from "./api";
import type { Language, Translate } from "./i18n";

type Usage = { used: number; total: number };
type Point = { at: number; cpu?: number; ram?: number; ioWait?: number };
type Action = { icon: string; label: string; run: () => void };
type Props = {
  hosts: Host[]; resources: Resource[]; loaded: boolean; scopeName?: string; siteCount: number;
  clusterCount: number; lastContact: string | null; canReadMetrics: boolean; actions: Action[];
  selectedHost?: Host; datacenterOverview?: boolean; recentJobs?: ReactNode; hostDetails?: boolean;
  hostTabs?: ReactNode; hostLinks?: { disks?: () => void; network?: () => void };
  t: Translate; language: Language; children?: ReactNode; onFilter: (kind: string) => void; onDocker?: () => void;
  onHost: (host: Host) => void; onVM: (id: string) => void;
  onHostMenu: (event: MouseEvent, host: Host, anchored?: boolean) => void;
  onVMMenu: (event: MouseEvent, vm: Resource, anchored?: boolean) => void;
  renderStatus: (status: string) => ReactNode; statusOf: (resource: Resource) => string;
};

function icon(name: string) {
  return <span aria-hidden="true" className={"symbol symbol-" + name} />;
}

function utilization(items: Resource[], reading: "memoryBytes" | "diskBytes", capacity: "totalMemory" | "totalDisk") {
  return items.reduce<Usage>((result, item) => {
    const used = item[reading];
    const total = item[capacity];
    if (!item.stale && used != null && total != null && total > 0) {
      result.used += used;
      result.total += total;
    }
    return result;
  }, { used: 0, total: 0 });
}

function timeSeries(histories: Record<string, MetricHistory>, hosts: Resource[]) {
  const slots = new Map<number, { cpu: Usage; ram: Usage; ioWait: Usage }>();
  const latest: Record<string, number> = {};
  const currentIOWait: Usage = { used: 0, total: 0 };
  for (const host of hosts) {
    const history = histories[host.id];
    if (!history) continue;
    const last = history.points.reduce<number | undefined>((value, point) => point.cpuPercent ?? value, undefined);
    if (last != null && !history.stale && !host.stale) latest[host.hostId] = last;
    const lastIOWait = history.points.at(-1)?.ioWaitPercent;
    if (lastIOWait != null && !history.stale && !host.stale && host.cpuCapacity) {
      currentIOWait.used += lastIOWait * host.cpuCapacity;
      currentIOWait.total += host.cpuCapacity;
    }
    for (const point of history.points) {
      const at = Date.parse(point.at);
      if (!Number.isFinite(at)) continue;
      const slot = slots.get(at) ?? {
        cpu: { used: 0, total: 0 }, ram: { used: 0, total: 0 }, ioWait: { used: 0, total: 0 },
      };
      if (point.cpuPercent != null && host.cpuCapacity) {
        slot.cpu.used += (point.cpuPercent / 100) * host.cpuCapacity;
        slot.cpu.total += host.cpuCapacity;
      }
      if (point.memoryBytes != null && host.totalMemory) {
        slot.ram.used += point.memoryBytes;
        slot.ram.total += host.totalMemory;
      }
      if (point.ioWaitPercent != null && host.cpuCapacity) {
        slot.ioWait.used += point.ioWaitPercent * host.cpuCapacity;
        slot.ioWait.total += host.cpuCapacity;
      }
      slots.set(at, slot);
    }
  }
  const points = [...slots.entries()].sort(([a], [b]) => a - b).map(([at, {cpu, ram, ioWait}]): Point => ({
    at, cpu: cpu.total ? 100 * cpu.used / cpu.total : undefined,
    ram: ram.total ? 100 * ram.used / ram.total : undefined,
    ioWait: ioWait.total ? ioWait.used / ioWait.total : undefined,
  }));
  return { latest, points, ioWaitPercent: currentIOWait.total ? currentIOWait.used / currentIOWait.total : undefined };
}

export function useHostHistory(enabled: boolean, ids: string) {
  const [results, setResults] = useState<{ ids: string; values: Record<string, MetricHistory> }>();
  useEffect(() => {
    if (!enabled || !ids) return;
    const controller = new AbortController();
    const resources = ids.split(",");
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      const values: Record<string, MetricHistory> = {};
      let next = 0;
      await Promise.all(Array.from({ length: Math.min(resources.length, 4) }, async () => {
        while (next < resources.length && !controller.signal.aborted) {
          const id = resources[next++];
          try {
            values[id] = await api<MetricHistory>("/inventory/" + encodeURIComponent(id) + "/metrics?period=24h",
              "GET", undefined, undefined, { signal: controller.signal });
          } catch {
            // A missing series leaves a gap for this host.
          }
        }
      }));
      if (controller.signal.aborted) return;
      setResults({ ids, values });
      timer = setTimeout(read, 60_000);
    }
    void read();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [enabled, ids]);
  return enabled && results?.ids === ids ? results.values : {};
}

export function hostUptime(seconds: number | undefined, t: Translate) {
  if (seconds == null) return "—";
  const hours = Math.floor(seconds / 3600);
  const minutes = Math.floor(seconds / 60) % 60;
  const days = Math.floor(hours / 24);
  return [days > 0 ? days + " " + t(days === 1 ? "dag" : "dage", days === 1 ? "day" : "days") : "",
    (hours % 24) + " " + t("t.", "hr"), minutes + " " + t("min.", "min")].filter(Boolean).join(" ");
}

export function Dashboard({ hosts, resources, loaded, scopeName, siteCount, clusterCount, lastContact, canReadMetrics, actions,
  t, language, children, onFilter, onDocker, onHost, onHostMenu, onVM, onVMMenu, renderStatus, statusOf, selectedHost, datacenterOverview, recentJobs, hostDetails, hostTabs, hostLinks }: Props) {
  const hostRecords = resources.filter(resource => resource.kind === "host");
  const virtualMachines = resources.filter(resource => resource.kind === "vm");
  const engines = resources.filter(r=>r.kind==="vm" && r.dockerHost);
  const containers = resources.filter(resource => resource.kind === "container");
  const stores = resources.filter(resource => resource.kind === "storage");
  const histories = useHostHistory(canReadMetrics, hostRecords.map(host => host.id).sort().join(","));
  const { latest, points, ioWaitPercent } = timeSeries(histories, hostRecords);
  const active = (items: Resource[]) => items.filter(resource => statusOf(resource) === "running").length;
  const online = hosts.filter(host => host.status === "reachable").length;
  const healthy = hosts.length > 0 && online === hosts.length;
  const locale = language === "da" ? "da-DK" : "en-GB";
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 1 });
  const bytes = (value: number) => value >= 2 ** 40 ? number.format(value / 2 ** 40) + " TiB" :
    number.format(value / 2 ** 30) + " GiB";
  const ram = utilization(hostRecords, "memoryBytes", "totalMemory");
  const storage = utilization(stores, "diskBytes", "totalDisk");
  const cpu = hostRecords.reduce<Usage>((total, host) => {
    if (latest[host.hostId] != null && host.cpuCapacity) {
      total.total += host.cpuCapacity;
      total.used += host.cpuCapacity * latest[host.hostId] / 100;
    }
    return total;
  }, { used: 0, total: 0 });
  const status = !loaded ? t("Indlæser inventar…", "Loading inventory…") : !hosts.length ?
    t("Ingen tilsluttede værter", "No connected hosts") : healthy ?
      t("Alle værter er online", "All hosts are online") : t("Værter kræver opmærksomhed", "Hosts need attention");
  const location = siteCount === 1 ? hosts[0]?.datacenter : scopeName;
  const hardware = selectedHost?.capabilities.hostHardware;
  const hostPoint = selectedHost?.status === "reachable" ? histories[hostRecords[0]?.id]?.points.at(-1) : undefined;
  const runtime = selectedHost?.capabilities.kvmDevice ? "KVM / QEMU" : selectedHost?.capabilities.qemu?.available ? "QEMU" : undefined;


  const local = Boolean(selectedHost && !hostDetails);
  const primary = local ? actions.filter(action => ["add", "container"].includes(action.icon)) : [];
  const shortcuts = actions.filter(action => !primary.includes(action));
  const [clock, setClock] = useState(() => new Date());
  useEffect(() => {
    const timer = setInterval(() => setClock(new Date()), 30_000);
    return () => clearInterval(timer);
  }, []);

  return <div className="dashboard" data-host-inventory={hostDetails || undefined}
    data-local-overview={Boolean(selectedHost && !hostDetails) || undefined}>
    <header className="dashboard-hero" data-host={Boolean(selectedHost)}>
      <div className="dashboard-identity">
        {selectedHost && <img className="dashboard-server" src="/bbhyper-host-server.png" alt="" /> }
        <div>
          {!selectedHost && location && <p>{location}</p>}
          <h1>{selectedHost && icon("host")}{selectedHost?.name ?? (datacenterOverview ? t("Datacenteroversigt", "Datacenter overview") : t("Driftsoversigt", "Operations dashboard"))}</h1>
          {selectedHost ? <div className="dashboard-host-status">
            {renderStatus(selectedHost.status)}
            {hardware?.model && <span>{hardware.model}</span>}
            {selectedHost.version && <span className="dashboard-host-version">BBHyper {selectedHost.version}{runtime && " · " + runtime}</span>}
            {hostDetails && hardware?.serial && <span>{t("Serienr.", "Serial")} {hardware.serial}</span>}
            {selectedHost.status === "reachable" && hardware?.uptimeSeconds != null &&
              <span>{t("Oppetid", "Uptime")} · {hostUptime(hardware.uptimeSeconds, t)}</span>}
          </div> : <div className="dashboard-facts">
          <span>{icon("site")}{siteCount} {t(siteCount === 1 ? "datacenter" : "datacentre", siteCount === 1 ? "datacenter" : "datacenters")}</span>
          <span>{icon("host")}{hosts.length} {hosts.length === 1 ? t("vært", "host") : t("værter", "hosts")}</span>
          <span>{icon("vm")}{virtualMachines.length} {virtualMachines.length === 1 ? "VM" : t("VM’er", "VMs")}</span>
          <span>{icon("container")}{containers.length} LXC</span>
          </div>}
        </div>
      </div>
      {local && selectedHost && <div className="overview-primary">
        {primary.map(({icon: name, label, run}) => <button key={name} type="button" className={name === "add" ? "primary" : "secondary"}
          onClick={run}>{icon(name)}{label}</button>)}
        <button type="button" className="secondary" aria-haspopup="menu" aria-label={t("Handlinger for ", "Actions for ") + selectedHost.name}
          onClick={event => onHostMenu(event, selectedHost, true)}>{t("Flere handlinger", "More actions")} <span aria-hidden="true">⌄</span></button>
      </div>}
      {!hostDetails && !local && <div className="dashboard-clock">
        <time dateTime={clock.toISOString()}>{clock.toLocaleDateString(locale, {dateStyle: "full"})}
          <strong>{clock.toLocaleTimeString(locale, {hour: "2-digit", minute: "2-digit"})}</strong>
        </time>
        <span className="dashboard-health" data-healthy={healthy}>{icon("pulse")}{status}</span>
      </div>}
    </header>
    {hostTabs}
    {children}
    <div className="dashboard-columns">
      <div className="dashboard-content">
        {!selectedHost && <div className="dashboard-stats">
          {[
            ["host", t("Værter", "Hosts"), hosts.length, online + " online"],
            ["vm", t("Virtuelle maskiner", "Virtual machines"), virtualMachines.length, active(virtualMachines) + t(" kører", " running")],
            onDocker ? ["container", t("Docker-VM’er", "Docker VMs"), engines.length, engines.length ? active(engines) + t(" kører", " running") : t("Åbn Docker", "Open Docker")] :
              ["container", "LXC", containers.length, active(containers) + t(" kører", " running")],
            ["storage", t("Lager", "Storage"), storage.total ? bytes(storage.total) : "—",
              storage.total ? bytes(storage.used) + t(" brugt", " used") : t("Ingen lagerdata", "No storage data")],
          ].map(([kind, label, value, note]) => <button key={kind} type="button" className="dashboard-stat" data-kind={kind}
            onClick={() => kind === "container" && onDocker ? onDocker() : onFilter(String(kind))}>
            {icon(kind === "host" ? "vm" : kind === "vm" ? "cluster" : String(kind))}
            <span>{label}<strong>{loaded ? value : "—"}</strong><small>{loaded ? note : t("Indlæser…", "Loading…")}</small></span>
          </button>)}
        </div>}
        <div className="dashboard-pair dashboard-usage">
          <section className="surface dash-panel">
            <h2>{icon("host")}{t("Ressourceforbrug", "Resource usage")}</h2>
            <div className={selectedHost ? "host-capacity" : "dashboard-rings"}>
              <Ring compact={Boolean(selectedHost)} label="CPU" usage={cpu} channel="cpu" description={cpu.total ? number.format(cpu.used) + " / " + number.format(cpu.total) + " vCPU" : "—"} />
              <Ring compact={Boolean(selectedHost)} label="RAM" usage={ram} channel="ram" description={ram.total ? bytes(ram.used) + " / " + bytes(ram.total) : "—"} />
              <Ring compact={Boolean(selectedHost)} label={t("Lager", "Storage")} usage={storage} channel="disk" description={storage.total ? bytes(storage.used) + " / " + bytes(storage.total) : "—"} />
            </div>
          </section>
          <UsageChart points={points} ioWaitPercent={ioWaitPercent} t={t} locale={locale} />
        </div>
        {local && recentJobs}
        {(!local || virtualMachines.length > 0) && <div className="dashboard-pair dashboard-tables">
          {!hostDetails && !local && <section className="surface dash-panel">
            <h2>{icon("host")}{t("Værter", "Hosts")} <button type="button" className="dash-count" onClick={() => onFilter("host")}>{hosts.length}</button></h2>
            <div className="table-wrap">
              <table>
                <thead><tr><th scope="col">{t("Navn", "Name")}</th><th scope="col">Status</th><th scope="col">CPU</th><th scope="col">RAM</th><th scope="col">{t("Lager", "Storage")}</th></tr></thead>
                <tbody>{hosts.slice(0, 5).map(host => {
                  const memory = utilization(hostRecords.filter(record => record.hostId === host.id), "memoryBytes", "totalMemory");
                  const disk = utilization(stores.filter(record => record.hostId === host.id), "diskBytes", "totalDisk");
                  return <tr key={host.id} onContextMenu={event => onHostMenu(event, host)}>
                    <td><div className="host-row-actions"><button className="dash-row-name" type="button" onClick={() => onHost(host)}>{icon("host")}{host.name}</button>
                      <button type="button" className="vm-menu-trigger" aria-haspopup="menu" aria-label={t("Handlinger for ", "Actions for ") + host.name}
                        onClick={event => onHostMenu(event, host, true)}>···</button></div></td>
                    <td>{renderStatus(host.status)}</td><td><Meter value={latest[host.id]} channel="cpu" /></td>
                    <td><Meter value={memory.total ? 100 * memory.used / memory.total : undefined} channel="ram" /></td>
                    <td><Meter value={disk.total ? 100 * disk.used / disk.total : undefined} channel="disk" /></td></tr>;
                })}</tbody>
              </table>
            </div>
            {!hosts.length && <p className="empty">{t("Ingen tilsluttede værter.", "No connected hosts.")}</p>}
          </section>}
          <section className="surface dash-panel">
            <h2>{icon("vm")}{hostDetails ? t("VM’er på værten", "VMs on this host") : t("Virtuelle maskiner", "Virtual machines")} <button type="button" className="dash-count" onClick={() => onFilter("vm")}>{virtualMachines.length}</button></h2>
            <div className="table-wrap">
              <table>
                <thead><tr><th scope="col">{t("Navn", "Name")}</th><th scope="col">Status</th>
                  <th scope="col">{hostDetails ? "vCPU" : t("Vært", "Host")}</th><th scope="col">RAM</th>
                  {hostDetails && <th scope="col">{t("Lager", "Storage")}</th>}
                  <th scope="col"><span className="sr-only">{t("Handlinger", "Actions")}</span></th>
                </tr></thead>
                <tbody>{virtualMachines.slice(0, 5).map(vm => <tr key={vm.id} onContextMenu={event => onVMMenu(event, vm)}>
                  <td><button type="button" aria-haspopup="dialog" className="dash-row-name" onClick={() => onVM(vm.id)}>{icon("vm")}{vm.name}</button></td>
                  <td>{renderStatus(statusOf(vm))}</td>
                  <td>{hostDetails ? (!vm.stale ? vm.actualVcpus ?? vm.cpuCapacity ?? "—" : "—") :
                    hosts.find(host => host.id === vm.hostId)?.name ?? "—"}</td>
                  <td>{!vm.stale && vm.totalMemory != null ? bytes(vm.totalMemory) : "—"}</td>
                  {hostDetails && <td>{!vm.stale && vm.totalDisk != null ? bytes(vm.totalDisk) : "—"}</td>}
                  <td><button type="button" className="vm-menu-trigger" aria-haspopup="menu" aria-label={t("Handlinger for ", "Actions for ") + vm.name}
                    onClick={event => onVMMenu(event, vm, true)}>···</button></td>
                </tr>)}</tbody>
              </table>
            </div>
            {!virtualMachines.length && <p className="empty">{t("Ingen virtuelle maskiner.", "No virtual machines.")}</p>}
          </section>
          {hostDetails && <section className="surface dash-panel">
            <h2>{icon("storage")}{t("Lager", "Storage")}</h2>
            <dl className="dashboard-datacenter">
              <div><dt>{t("Brugt kapacitet", "Used capacity")}</dt><dd>{storage.total ? bytes(storage.used) + " / " + bytes(storage.total) : "—"}</dd></div>
              <div><dt>{t("Forbrug", "Usage")}</dt><dd><Meter value={storage.total ? 100 * storage.used / storage.total : undefined} channel="disk" /></dd></div>
            </dl>
            {hostLinks?.disks && <button className="secondary host-detail-link" type="button" onClick={hostLinks.disks}>{t("Åbn fysiske diske", "Open physical disks")}</button>}
          </section>}
          {hostDetails && <section className="surface dash-panel">
            <h2>{icon("link")}{t("Netværk", "Network")}</h2>
            <dl className="dashboard-datacenter">
              <div><dt>{t("Værtsforbindelse", "Host connection")}</dt><dd>{renderStatus(selectedHost?.status ?? "unknown")}</dd></div>
              <div><dt>{t("Modtaget / sendt", "Received / sent")}</dt><dd>{[hostPoint?.receiveBytesPerSecond, hostPoint?.sendBytesPerSecond].map(rate =>
                rate == null ? "—" : number.format(rate / 2 ** 20) + " MiB/s").join(" / ")}</dd></div>
            </dl>
            {hostLinks?.network && <button className="secondary host-detail-link" type="button" onClick={hostLinks.network}>{t("Åbn netværk", "Open networking")}</button>}
          </section>}
        </div>}
        {!hostDetails && !local && recentJobs}
      </div>
      <aside className="dashboard-side">
        {hostDetails ? <section className="surface dash-panel dashboard-health-panel">
          <h2>{icon("host")}{t("Hardware- og sundhedsstatus", "Hardware and health")}</h2>
          <dl className="dashboard-datacenter">
            <div><dt>{t("Systemmodel", "System model")}</dt><dd>{hardware?.model ?? "—"}</dd></div>
            <div><dt>{t("CPU-temperatur", "CPU temperature")}</dt><dd>{selectedHost?.status === "reachable" && hardware?.cpuTemperature != null ? number.format(hardware.cpuTemperature) + " °C" : "—"}</dd></div>
            <div><dt>{t("Hypervisor", "Hypervisor")}</dt><dd>{runtime ?? "—"}</dd></div>
            <div><dt>{t("Linux-kernel", "Linux kernel")}</dt><dd>{selectedHost?.kernel || "—"}</dd></div>
          </dl>
        </section> : <section className="surface dash-panel">
          <h2>{icon("cluster")}{t("Datacenter", "Datacenter")}{location && <> · {location}</>}</h2>
          {!selectedHost && <div className="dashboard-topology">
            <div className="topology-base" aria-hidden="true" />
            <div className="topology-nodes">{hosts.slice(0, 3).map(host =>
              <button key={host.id} type="button" data-online={host.status === "reachable"} onClick={() => onHost(host)} aria-label={host.name} title={host.name}>
                <span aria-hidden="true" className="topology-server"><i /><i /><i /></span><small>{host.name}</small>
              </button>)}</div>
          </div>}
          <dl className="dashboard-datacenter">
            {local && <><div><dt>{icon("vm")}{t("Virtuelle maskiner", "Virtual machines")}</dt><dd><button type="button" aria-label={t("Vis virtuelle maskiner", "View virtual machines")} className="workspace-link" onClick={() => onFilter("vm")}>{virtualMachines.length}</button></dd></div>
              <div><dt>{icon("container")}LXC</dt><dd><button type="button" aria-label={t("Vis LXC-containere", "View LXC containers")} className="workspace-link" onClick={() => onFilter("container")}>{containers.length}</button></dd></div></>}
            {!local && <div><dt>{icon("pulse")}{t("Værter online", "Hosts online")}</dt><dd>{online} / {hosts.length}</dd></div>}
            {!local && <div><dt>{icon("cluster")}{t("Klynger", "Clusters")}</dt><dd>{clusterCount}</dd></div>}
            <div><dt>{icon("storage")}{t("Tilgængeligt lager", "Available storage")}</dt><dd>{storage.total ? bytes(Math.max(0, storage.total - storage.used)) : "—"}</dd></div>
          </dl>
        </section>}
        {shortcuts.length > 0 && <section className="surface dash-panel">
          <h2>{icon("bolt")}{t("Hurtige handlinger", "Quick actions")}</h2>
          <div className="dashboard-quick">{shortcuts.map(({ icon: name, label, run }) =>
            <button type="button" key={label} onClick={run}>{icon(name)}{label}</button>)}</div>
        </section>}
      </aside>
    </div>
    {hostDetails && recentJobs}
    {!hostDetails && <footer className="dashboard-footer surface">
      <strong>{icon("pulse")}{t("Systemstatus", "System status")}</strong><span>{status}</span>
      {lastContact && <time dateTime={lastContact}>{t("Seneste kontakt", "Last contact")} · {new Date(lastContact).toLocaleTimeString(locale, {hour: "2-digit", minute: "2-digit"})}</time>}
    </footer>}
  </div>;
}

export function Meter({ value, channel }: { value?: number; channel: string }) {
  const percentage = value == null ? undefined : Math.max(0, Math.min(100, Math.round(value)));
  return percentage == null ? <>—</> : <span className="dash-meter" data-channel={channel}>
    <span>{percentage} %</span><progress aria-label={channel} value={percentage} max={100} />
  </span>;
}

function Ring({ label, usage, channel, description, compact }: { compact?: boolean; label: string; usage: Usage; channel: string; description: string }) {
  const value = usage.total ? Math.round(100 * Math.max(0, Math.min(1, usage.used / usage.total))) : null;
  if (compact) return <div className="host-capacity-row" data-channel={channel}>
    <strong>{label}</strong><span>{description}</span><b>{value == null ? "—" : value + "%"}</b>
    {value != null && <progress aria-label={label} max={100} value={value} />}
  </div>;
  return <div className="dashboard-ring" data-channel={channel}>
    <div className="dashboard-ring-outer" style={{ backgroundImage: `conic-gradient(var(--channel) ${value ?? 0}%, var(--ring-track) 0)` }}>
      <strong>{value == null ? "—" : value + "%"}</strong>
    </div>
    <strong>{label}</strong><small>{description}</small>
  </div>;
}

function UsageChart({ points, ioWaitPercent, t, locale }: {
  points: Point[]; ioWaitPercent?: number; t: Translate; locale: string;
}) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const [hours, setHours] = useState(24);
  const [cursor, setCursor] = useState<number>();
  const end = points.at(-1)?.at ?? Date.now();
  const start = end - hours * 60 * 60 * 1000;
  const samples = points.filter(point => point.at >= start && (point.cpu != null || point.ram != null || point.ioWait != null));
  const selected = cursor == null ? undefined : samples.find(point => point.at === cursor);
  const formatValue = (value?: number) => value == null ? "—" : value.toLocaleString(locale, { maximumFractionDigits: 1 }) + " %";
  function inspect(at: number) {
    if (!samples.length) return;
    const nearest = samples.reduce((best, point) => Math.abs(point.at - at) < Math.abs(best.at - at) ? point : best);
    setCursor(Math.abs(nearest.at - at) <= 7 * 60000 ? nearest.at : undefined);
  }
  useEffect(() => {
    const element = canvas.current;
    const ctx = element?.getContext("2d");
    if (!element || !ctx) return;
    function draw() {
      if (!element || !ctx) return;
      const { width, height } = element.getBoundingClientRect();
      const ratio = window.devicePixelRatio || 1;
      element.width = Math.round(width * ratio);
      element.height = Math.round(height * ratio);
      ctx.scale(ratio, ratio);
      ctx.lineWidth = 1.8;
      for (const [channel, color] of [["cpu", "#00aff0"], ["ram", "#a674fa"], ["ioWait", "#72ed8f"]] as const) {
        ctx.strokeStyle = ctx.fillStyle = color;
        ctx.beginPath();
        let last = 0;
        for (const point of points) {
          const value = point[channel];
          if (value == null || point.at < start) { last = 0; continue; }
          const x = (point.at - start) / (end - start) * (width - 4) + 2;
          const y = (height - 5) * (1 - Math.min(1, Math.max(0, value / 100))) + 2;
          if (!last || point.at - last > 7 * 60 * 1000) {
            ctx.moveTo(x, y);
            ctx.fillRect(x - 1, y - 1, 2, 2);
          } else {
            ctx.lineTo(x, y);
          }
          last = point.at;
        }
        ctx.stroke();
      }
    }
    const observer = new ResizeObserver(draw);
    observer.observe(element);
    draw();
    return () => observer.disconnect();
  }, [points, start, end]);
  const clock = (at: number) => new Date(at).toLocaleTimeString(locale, {hour: "2-digit", minute: "2-digit"});
  function sampleText(point: Point) {
    return clock(point.at) + " · CPU " + formatValue(point.cpu) + " · RAM " + formatValue(point.ram) + " · I/O " + formatValue(point.ioWait);
  }
  const waitLabel = t("I/O-ventetid", "I/O wait");
  const waitValue = ioWaitPercent == null ? "—" : (ioWaitPercent / 100).toLocaleString(locale, {
    style: "percent", maximumFractionDigits: 1,
  });
  return <section className="surface dash-panel dashboard-chart">
    <h2>{icon("pulse")}{t("Forbrug", "Usage")}
      <span className="chart-period" role="group" aria-label={t("Tidsrum", "Time range")}>
        {[1, 6, 24].map(option => <button key={option} type="button" aria-pressed={option === hours}
          onClick={() => { setHours(option); setCursor(undefined); }}>{option} {t("t", "h")}</button>)}
      </span>
    </h2>
    <div className="dashboard-chart-labels"><span data-channel="cpu">CPU</span><span data-channel="ram">RAM</span>
      <span data-channel="disk" title={waitLabel}>I/O · {waitValue}</span>
    </div>
    <div className="dashboard-chart-area">
      <div className="chart-axis" aria-hidden="true"><span>100 %</span><span>75 %</span><span>50 %</span><span>25 %</span><span>0 %</span></div>
      <div className="chart-plot" onPointerMove={event => {
        const bounds = event.currentTarget.getBoundingClientRect();
        inspect(start + (event.clientX - bounds.left) / bounds.width * (end - start));
      }} onPointerLeave={() => setCursor(undefined)}>
        {selected && <div className="sample-line" style={{ left: (selected.at - start) / (end - start) * 100 + "%" }} />}
        {samples.length > 0 && <input className="sample-range" type="range" min={0} max={samples.length - 1}
          aria-label={t("Aflæs måling", "Inspect sample")}
          aria-valuetext={sampleText(selected ?? samples[samples.length - 1])}
          value={selected ? samples.indexOf(selected) : samples.length - 1}
          onChange={event => setCursor(samples[Number(event.target.value)]?.at)}
          onFocus={() => setCursor(value => value ?? samples.at(-1)?.at)} onBlur={() => setCursor(undefined)}
          onKeyDown={event => { if (event.key === "Escape") setCursor(undefined); }} />}
        {selected && <output className="sample-label">{sampleText(selected)}</output>}
        <canvas ref={canvas} aria-label={t("Historiske målinger for CPU, RAM og I/O-ventetid", "Historical CPU, RAM and I/O wait")} role="img" />
        {!samples.length && <p>{t("Ingen målinger i perioden", "No measurements in this period")}</p>}
      </div>
    </div>
    <div className="dashboard-chart-times" aria-hidden="true">{Array.from({ length: 5 }, (_, i) =>
      <span key={i}>{clock(start + (end - start) * i / 4)}</span>)}</div>
  </section>;
}
