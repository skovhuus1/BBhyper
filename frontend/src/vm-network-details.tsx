import { useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Resource, type VMEditJob } from "./api";
import { errorText, type Translate } from "./i18n";
import { useVMGuestAgent } from "./vm-guest-agent";
import { VMNetworkPolicy } from "./vm-network-policy";
import { nicModelLabel } from "./vm-nic-model";

export function VMNetworkDetails({ vm, host, network, networkName, t, rateCSRF, onQueued }: {
  vm: Resource; host?: Host; network: string; networkName?: string; t: Translate; rateCSRF?: string; onQueued?: (id: string) => void;
}) {
  const { report, status: agentStatus } = useVMGuestAgent(vm, host, t);
  const [editingPolicy, setEditingPolicy] = useState(false);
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
  const showRate = !!host?.capabilities.vmNetworkRate || !!vm.networkEgressKBps;
  const showPolicy = !!host?.capabilities.vmGuestPolicy || !!vm.guestPolicy;
  const canEditPolicy = !!(host?.capabilities.vmGuestPolicy && rateCSRF && onQueued);
  const policyMutable = !vm.stale && !!vm.configurationRevision && (vm.status === "stopped" || vm.status === "failed");
  const allowedIPs = vm.guestPolicy?.allowedIPs ?? [];
  const rules = vm.guestPolicy?.rules ?? [];
  const rate = vm.networkEgressKBps ? vm.networkEgressKBps.toLocaleString() : t("Ubegrænset", "Unlimited");
  const labels = [t("Enhed", "Device"), t("MAC-adresse", "MAC address"), t("Værts-MTU", "Host MTU"),
    t("Netværk", "Network"), ...(showRate ? [t("Udgående grænse (kB/s)", "Outbound limit (kB/s)")] : []),
    t("IP-adresser", "IP addresses"),
    ...(showPolicy ? [t("Tilladte kilde-IP’er", "Allowed source IPs"), t("Trafikregler", "Traffic rules")] : []),
    t("Status", "Status")];

  return <>
    {connected ? <div className="table-wrap vm-network-table">
      <table aria-label={t("Virtuelle netkort", "Virtual network adapters")}>
        <thead><tr>{labels.map(label => <th key={label} scope="col">{label}</th>)}</tr></thead>
        <tbody><tr>
          <th scope="row">VIF 0<small>{nicModelLabel(vm.nicModel)}</small></th>
          <td className="mono">{vm.networkMac ?? "—"}</td>
          <td>{!vm.stale && vm.networkMtu ? vm.networkMtu : "—"}</td>
          <td><strong>{networkName ?? network}</strong>
            {networkName && <small>VLAN {vm.networkVlan}</small>}
            {vm.networkSwitch && <small className="mono">{vm.networkSwitch}</small>}
          </td>
          {showRate && <td>{rate}
            {host?.capabilities.vmNetworkRate && rateCSRF && onQueued && <VMOutboundRate vm={vm} t={t} csrf={rateCSRF} onQueued={onQueued} />}
          </td>}
          <td>{addresses.length ? <ul className="vm-network-addresses">{addresses.map(address =>
            <li key={address} className="mono">{address}</li>)}</ul> : <span className="muted">{addressStatus}</span>}</td>
          {showPolicy && <>
            <td>{allowedIPs.length ? <ul className="vm-network-addresses">{allowedIPs.map(address =>
              <li key={address} className="mono">{address}</li>)}</ul> : t("Alle", "All")}</td>
            <td className="vm-network-rule-cell">{rules.length > 0 ?
              <details><summary>{rules.length === 1 ? t("1 regel", "1 rule") : rules.length + t(" regler", " rules")}</summary>
                <ol>{rules.map((rule, index) => <li key={index}>
                  {rule.direction === "in" ? t("Indgående", "Inbound") : t("Udgående", "Outbound")} ·
                  {" "}{rule.action === "allow" ? t("Tillad", "Allow") : t("Blokér", "Block")} ·
                  {" "}{rule.protocol === "any" ? t("Al IP-trafik", "Any IP traffic") : rule.protocol.toUpperCase()}
                  {rule.port ? " " + rule.port : ""}{rule.peer ? " · " + rule.peer : ""}
                </li>)}</ol>
              </details> : <span className="muted">{t("Ingen regler", "No rules")}</span>}
              {!!vm.guestPolicy && <small>{!vm.stale && vm.guestPolicyActive === true ? t("Politik aktiv", "Policy active") :
                policyMutable ? t("Anvendes ved opstart", "Applies on start") : t("Aktivering ubekræftet", "Activation unconfirmed")}</small>}
              {canEditPolicy && <button className="secondary" type="button" disabled={!policyMutable && !editingPolicy}
                aria-expanded={editingPolicy} onClick={() => setEditingPolicy(value => !value)}>
                {editingPolicy ? t("Luk redigering", "Close editor") : t("Redigér politik", "Edit policy")}
              </button>}
            </td>
          </>}
          <td className="vm-network-link-state">{status}</td>
        </tr></tbody>
      </table>
    </div> : <p className="empty">{t("Ingen virtuelle netkort er tilsluttet.", "No virtual network adapters are attached.")}</p>}
    {connected && editingPolicy && canEditPolicy && rateCSRF && onQueued &&
      <VMNetworkPolicy vm={vm} t={t} csrf={rateCSRF} onQueued={onQueued} onClose={() => setEditingPolicy(false)} />}
    <dl className="properties">
      <dt>{t("Gæsteagent", "Guest agent")}</dt><dd>{agentStatus}</dd>
      {otherAddresses.length > 0 && <>
        <dt>{t("Øvrige rapporterede IP-adresser", "Other reported IP addresses")}</dt>
        <dd><ul className="vm-network-addresses">{otherAddresses.map(address => <li key={address} className="mono">{address}</li>)}</ul></dd>
      </>}
    </dl>
  </>;
}

type RateRequest = { id: string; revision: string; networkEgressKBps: number };

function VMOutboundRate({ vm, csrf, t, onQueued }: { vm: Resource; csrf: string; t: Translate; onQueued: (id: string) => void }) {
  const [editing, setEditing] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [retry, setRetry] = useState<RateRequest>();
  const available = !vm.stale && vm.status === "stopped" && !!vm.configurationRevision;

  async function send(input: RateRequest) {
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>(`/hosts/${vm.hostId}/vms/${vm.externalId}/network-rate`, "PATCH", input, csrf);
      setEditing(false);
      setRetry(undefined);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      setRetry(!(error instanceof RequestError) || error.status >= 500 ? input : undefined);
    } finally {
      setBusy(false);
    }
  }

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!available || busy || retry || !vm.configurationRevision) return;
    const data = new FormData(event.currentTarget);
    void send({ id: crypto.randomUUID(), revision: vm.configurationRevision, networkEgressKBps: Number(data.get("rate")) });
  }

  return editing ? <form className="vm-network-rate-form" onSubmit={save}>
    <label>{t("Udgående grænse (kB/s)", "Outbound limit (kB/s)")}
      <input type="number" name="rate" min={0} max={Math.floor(0xffffffff / 8)} defaultValue={vm.networkEgressKBps ?? 0}
        required disabled={busy || !!retry || !available} />
    </label>
    <small>{t("Brug 0 for ubegrænset.", "Use 0 for unlimited.")}</small>
    {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
    <div className="form-actions">
      {retry ? <button type="button" className="primary" disabled={busy} onClick={() => void send(retry)}>{t("Prøv igen", "Retry")}</button> :
        <button type="submit" className="primary" disabled={busy || !available}>{t("Gem", "Save")}</button>}
      <button type="button" className="secondary" disabled={busy} onClick={() => { setEditing(false); setFailure(null); setRetry(undefined); }}>
        {t("Annullér", "Cancel")}
      </button>
    </div>
  </form> : <button className="secondary" type="button" disabled={!available} onClick={() => setEditing(true)}
    title={!available ? t("VM’en skal være stoppet", "The VM must be stopped") : undefined}>
    {t("Redigér udgående grænse", "Edit outbound limit")}
  </button>;
}
