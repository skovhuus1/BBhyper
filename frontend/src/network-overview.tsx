import { useEffect, useState, type ReactNode } from "react";
import { api, type GuestUplink, type Host, type Resource } from "./api";
import { PageSummary, PageTabPanel } from "./page-summary";
import type { Language, Translate } from "./i18n";
import { useHostHistory } from "./dashboard";

type ObservedPorts = { hostId: string; ports: GuestUplink[] | null };
type TrafficSample = NonNullable<GuestUplink["traffic"]>;

function uplinkIdentity(hostId: string, { device }: GuestUplink) {
  return [hostId, device.interface, device.index, device.mac].join("/");
}

function measuredTraffic(current?: TrafficSample, previous?: TrafficSample) {
  if (!current || !previous || current.sampledAtMillis <= previous.sampledAtMillis) return;
  const received = BigInt(current.receiveBytes) - BigInt(previous.receiveBytes);
  const sent = BigInt(current.sendBytes) - BigInt(previous.sendBytes);
  if (received < 0n || sent < 0n) return;
  const seconds = (current.sampledAtMillis - previous.sampledAtMillis) / 1000;
  return { receiveBytesPerSecond: Number(received) / seconds, sendBytesPerSecond: Number(sent) / seconds };
}

export function NetworkOverview({ hosts, resources, canReadMetrics, locale, t, activeSection, recentJobs, openPortGroups, openUplinks }: {
  hosts: Host[]; resources: Resource[]; canReadMetrics: boolean; locale: Language; t: Translate;
  activeSection: string;
  recentJobs?: ReactNode;
  openPortGroups: () => void;
  openUplinks: (hostId: string) => void;
}) {
  const hostKey = hosts.filter(host => host.status === "reachable" && host.capabilities.guestUplinkManagement)
    .map(host => host.id).sort().join(",");
  const [inventory, setInventory] = useState<{ key: string; hosts: ObservedPorts[]; previous: ObservedPorts[] }>();
  useEffect(() => {
    if (!hostKey) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      const results = await Promise.all(hostKey.split(",").map(async hostId => {
        try {
          const ports = await api<GuestUplink[]>("/hosts/" + encodeURIComponent(hostId) + "/network/uplinks", "GET",
            undefined, undefined, { signal: controller.signal });
          return { hostId, ports };
        } catch {
          return { hostId, ports: null };
        }
      }));
      if (!controller.signal.aborted) {
        setInventory(previous => ({
          key: hostKey, hosts: results, previous: previous?.key === hostKey ? previous.hosts : [],
        }));
        timer = setTimeout(read, 20_000);
      }
    }
    void read();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [hostKey]);

  const observed = inventory?.key === hostKey ? inventory.hosts : [];
  const ports = observed.flatMap(host => (host.ports ?? []).map(port => ({ ...port, hostId: host.hostId })));
  const previous = inventory?.key === hostKey ? inventory.previous : [];
  const previousTraffic = new Map(previous.flatMap(({ hostId, ports }) =>
    (ports ?? []).map(port => [uplinkIdentity(hostId, port), port.traffic] as const)));
  const groups = hosts.flatMap(host => (host.capabilities.portGroups ?? []).map(group => ({ ...group, host })));
  const distinctVLANs = new Set(groups.map(group => group.vlan));
  const hasPorts = observed.some(host => host.ports !== null);
  const counters = resources.filter(item => item.kind === "host" && !item.stale);
  const history = useHostHistory(canReadMetrics, counters.map(item => item.id).sort().join(","));
  const samples = counters.flatMap(record => {
    const series = history[record.id];
    const sample = !series?.stale && series?.points.at(-1);
    return sample ? [sample] : [];
  });
  const localeNumber = new Intl.NumberFormat(locale === "da" ? "da-DK" : "en-GB", { maximumFractionDigits: 2 });
  const rate = (bytesPerSecond: number) => bytesPerSecond * 8 >= 1e9 ?
    localeNumber.format(bytesPerSecond * 8 / 1e9) + " Gbit/s" : localeNumber.format(bytesPerSecond * 8 / 1e6) + " Mbit/s";
  const rx = samples.flatMap(point => point.receiveBytesPerSecond == null ? [] : [point.receiveBytesPerSecond]);
  const tx = samples.flatMap(point => point.sendBytesPerSecond == null ? [] : [point.sendBytesPerSecond]);
  const incoming = rx.reduce((total, value) => total + value, 0);
  const outgoing = tx.reduce((total, value) => total + value, 0);
  const offline = hosts.filter(host => host.status !== "reachable").length;
  const failed = observed.filter(host => host.ports === null).length;
  const attached = ports.filter(port => port.binding);
  const unavailable = attached.filter(port => !port.linkUp).length;
  const missing = hosts.length - observed.length + failed;
  const health = offline > 0 || unavailable > 0 ? "warning" : missing > 0 ? "unknown" : "reachable";
  const guests = resources.filter(item => item.kind === "vm");
  const countVMs = (host: string, vlan: number) => guests.filter(vm => vm.hostId === host &&
    (vm.networkVlan === vlan || vm.additionalNetworkAdapters?.some(adapter => adapter.vlan === vlan))).length;

  const topology = <section className="surface dash-panel">
    <header className="section-heading network-panel-heading">
      <h2><span className="symbol symbol-cluster" aria-hidden="true" />{t("Netværkstopologi", "Network topology")}</h2>
    </header>
    <div className="network-topology-hosts">{hosts.map(host => {
      const links = attached.filter(port => port.hostId === host.id);
      return <div key={host.id} className="network-topology-host">
        <strong><span className="symbol symbol-host" aria-hidden="true" />{host.name}</strong>
        {links.length ? <ul>{links.map(port => <li key={port.device.interface}>
          <button type="button" onClick={() => openUplinks(host.id)}>
            <span data-link-up={port.linkUp}>{port.device.interface}</span>
            <small>VLAN {port.binding?.groups.map(group => group.vlan).join(", ")}</small>
          </button>
        </li>)}</ul> : <small>{t("Ingen bekræftede uplinks", "No confirmed uplinks")}</small>}
      </div>;
    })}</div>
  </section>;

  const overview = <section className="network-overview">
    <PageSummary label={t("Netværksoverblik", "Network overview")} items={[
      {label:t("Værter online", "Hosts online"), value:(hosts.length - offline) + " / " + hosts.length, icon:"host"},
      {label:t("Portgrupper", "Port groups"), value:groups.length, icon:"link"},
      {label:t("VLAN", "VLANs"), value:distinctVLANs.size, icon:"cluster"},
      {label:t("Fysiske netkort", "Physical adapters"), value:hasPorts ? ports.length : "—", icon:"vm"},
      ...(canReadMetrics ? [{label:t("Aktiv trafik", "Active traffic"), value:rx.length && tx.length ? rate(incoming + outgoing) : "—",
        icon:"pulse", note:rx.length && tx.length ? "↓ " + rate(incoming) + " · ↑ " + rate(outgoing) : undefined}] : []),
    ]} />
    <div className="network-overview-grid">
      <div className="network-overview-column">
        <section className="surface dash-panel">
          <header className="section-heading network-panel-heading">
            <h2><span className="symbol symbol-link" aria-hidden="true" />{t("Portgrupper", "Port groups")} <span className="counter">{groups.length}</span></h2>
            <button type="button" className="workspace-link" onClick={openPortGroups}>{t("Se portgrupper", "View port groups")}</button>
          </header>
          {groups.length > 0 ? <div className="table-wrap"><table>
            <thead><tr><th scope="col">{t("Navn", "Name")}</th><th scope="col">{t("Vært", "Host")}</th>
              <th scope="col">VLAN</th><th scope="col">{t("VM’er", "VMs")}</th><th scope="col">{t("Forbindelse", "Connection")}</th></tr></thead>
            <tbody>{groups.map(({host, name, vlan}) => {
              const connected = attached.filter(port => port.hostId === host.id && port.binding?.groups.some(group => group.vlan === vlan));
              return <tr key={host.id + "/" + vlan}><td>{name}</td><td>{host.name}</td><td>{vlan}</td><td>{countVMs(host.id,vlan)}</td>
                <td>{connected.length ? connected.map(port => port.device.interface).join(", ") : "—"}</td></tr>;
            })}</tbody>
          </table></div> : <p className="empty">{t("Ingen portgrupper rapporteret.", "No port groups reported.")}</p>}
        </section>
        <section className="surface dash-panel">
          <header className="section-heading network-panel-heading">
            <h2><span className="symbol symbol-host" aria-hidden="true" />{t("Fysiske netværksadaptere", "Physical network adapters")}
              {hasPorts && <span className="counter">{ports.length}</span>}
            </h2>
          </header>
          {ports.length > 0 ? <div className="table-wrap"><table>
            <thead><tr><th scope="col">{t("Vært", "Host")}</th><th scope="col">Interface</th><th scope="col">MAC</th>
              <th scope="col">MTU</th><th scope="col">VLAN</th><th scope="col">{t("Hastighed", "Speed")}</th>
              <th scope="col">Duplex</th>
              {canReadMetrics && <th scope="col">{t("Trafik (ind / ud)", "Traffic (in / out)")}</th>}
              <th scope="col">Status</th></tr></thead>
            <tbody>{ports.map(port => {
              const identity = uplinkIdentity(port.hostId, port);
              const traffic = canReadMetrics ? measuredTraffic(port.traffic, previousTraffic.get(identity)) : undefined;
              return <tr key={identity}>
                <td><button className="dash-row-name" type="button" onClick={() => openUplinks(port.hostId)}>{hosts.find(host => host.id === port.hostId)?.name}</button></td>
                <td>{port.device.interface}</td><td className="mono">{port.device.mac}</td><td>{port.device.mtu}</td>
                <td>{port.binding?.groups.map(group => group.vlan).join(", ") ?? "—"}</td>
                <td>{port.speedMbps ? rate(port.speedMbps * 125_000) : "—"}</td>
                <td>{port.duplex === "full" ? t("Fuld", "Full") : port.duplex === "half" ? t("Halv", "Half") : "—"}</td>
                {canReadMetrics && <td>{traffic ? rate(traffic.receiveBytesPerSecond) + " / " + rate(traffic.sendBytesPerSecond) : "—"}</td>}
                <td>{port.linkUp ? t("Oppe", "Up") : t("Nede", "Down")}{port.blocked && " · " + t("Beskyttet", "Protected")}</td>
              </tr>;
            })}</tbody>
          </table></div> : <p className="empty">{hasPorts ? t("Ingen fysiske netværksadaptere fundet.", "No physical network adapters were found.") :
            t("Ingen måling fra de fysiske adaptere.", "No readings from physical adapters.")}</p>}
        </section>
      </div>
      <aside className="network-overview-column">
        {activeSection === "network-overview" && topology}
        <section className="surface dash-panel">
          <header className="section-heading network-panel-heading">
            <h2><span className="symbol symbol-pulse" aria-hidden="true" />{t("Netværksstatus", "Network status")}</h2>
          </header>
          <p className="network-health"><span className="status" data-state={health}><i aria-hidden="true" />
            {health === "warning" ? t("Kræver opmærksomhed", "Needs attention") :
              health === "unknown" ? t("Målinger mangler", "Readings missing") : t("Målinger rapporteret", "Readings reported")}
          </span></p>
          <dl className="dashboard-datacenter">
            <div><dt>{t("Utilgængelige værter", "Unreachable hosts")}</dt><dd>{offline}</dd></div>
            <div><dt>{t("Værter uden portmåling", "Hosts without adapter readings")}</dt><dd>{missing}</dd></div>
            <div><dt>{t("Forbundne uplinks uden link", "Attached uplinks without link")}</dt><dd>{hasPorts ? unavailable : "—"}</dd></div>
          </dl>
        </section>
      </aside>
    </div>
    {recentJobs}
  </section>;

  return <>
    <PageTabPanel id="network-overview" active={activeSection}>{overview}</PageTabPanel>
    <PageTabPanel id="network-topology" active={activeSection}>
      {activeSection === "network-topology" && topology}
    </PageTabPanel>
  </>;
}
