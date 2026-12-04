import type { Host, Resource } from "./api";
import type { Translate } from "./i18n";
import { useVMGuestAgent } from "./vm-guest-agent";

export function VMNetworkDetails({ vm, host, network, t }: { vm: Resource; host?: Host; network: string; t: Translate }) {
  const { report, status: agentStatus } = useVMGuestAgent(vm, host, t);
  const connected = vm.networkVlan != null && vm.networkVlan > 0;
  const hasAdapterReport = !!vm.networkMac && report?.adapterMac === vm.networkMac;
  const addresses = hasAdapterReport ? report?.adapterAddresses ?? [] : [];
  const otherAddresses = report?.addresses?.filter(address => !addresses.includes(address)) ?? [];
  const status = vm.stale || host?.status !== "reachable" ? t("Ukendt", "Unknown") :
    vm.status === "stopped" ? t("Tilsluttes ved opstart", "Connects on start") :
    vm.paused ? t("På pause", "Paused") :
    vm.networkLinkUp === true ? t("Forbindelse oppe", "Link up") :
    vm.networkLinkUp === false ? t("Forbindelse nede", "Link down") : t("Konfigureret", "Configured");
  const addressStatus = hasAdapterReport ? t("Ingen adresser rapporteret", "No addresses reported") :
    report?.addressesKnown ? t("Ingen IP knyttet til netkortet", "No IP associated with this adapter") :
    t("Ingen IP-observation", "No IP observation");
  const labels = [t("Enhed", "Device"), t("MAC-adresse", "MAC address"), t("Værts-MTU", "Host MTU"),
    t("Netværk", "Network"), t("IP-adresser", "IP addresses"), t("Status", "Status")];

  return <>
    {connected ? <div className="table-wrap vm-network-table">
      <table aria-label={t("Virtuelle netkort", "Virtual network adapters")}>
        <thead><tr>{labels.map(label => <th key={label} scope="col">{label}</th>)}</tr></thead>
        <tbody><tr>
          <th scope="row">VIF 0<small>VirtIO</small></th>
          <td className="mono">{vm.networkMac ?? "—"}</td>
          <td>{!vm.stale && vm.networkMtu ? vm.networkMtu : "—"}</td>
          <td><strong>{network}</strong>{vm.networkSwitch && <small className="mono">{vm.networkSwitch}</small>}</td>
          <td>{addresses.length ? <ul className="vm-network-addresses">{addresses.map(address =>
            <li key={address} className="mono">{address}</li>)}</ul> : <span className="muted">{addressStatus}</span>}</td>
          <td>{status}</td>
        </tr></tbody>
      </table>
    </div> : <p className="empty">{t("Ingen virtuelle netkort er tilsluttet.", "No virtual network adapters are attached.")}</p>}
    <dl className="properties">
      <dt>{t("Gæsteagent", "Guest agent")}</dt><dd>{agentStatus}</dd>
      {otherAddresses.length > 0 && <>
        <dt>{t("Øvrige rapporterede IP-adresser", "Other reported IP addresses")}</dt>
        <dd><ul className="vm-network-addresses">{otherAddresses.map(address => <li key={address} className="mono">{address}</li>)}</ul></dd>
      </>}
    </dl>
  </>;
}
