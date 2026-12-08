import { useEffect, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Job, type VXLANEndpoint, type VXLANHealth, type VXLANHealthTarget, type VXLANPreview } from "./api";
import { errorText, type Translate } from "./i18n";

type EndpointInput = { hostId: string; vlan: string; local: string };
const emptyEndpoint: EndpointInput = { hostId: "", vlan: "", local: "" };

export function VXLANConnections({ hosts, csrf, t, onQueued, canManage }: {
  hosts: Host[];
  csrf?: string;
  t: Translate;
  onQueued: (id: string) => void;
  canManage: boolean;
}) {
  const [first, setFirst] = useState(emptyEndpoint);
  const [second, setSecond] = useState(emptyEndpoint);
  const [vni, setVNI] = useState("");
  const [mode, setMode] = useState<"connect" | "remove" | "status">(canManage ? "connect" : "status");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [preview, setPreview] = useState<{ id: string; plan: VXLANPreview }>();
  const [targets, setTargets] = useState<{ first: VXLANHealthTarget; second: VXLANHealthTarget }>();
  const [health, setHealth] = useState<VXLANHealth>();
  const isStatus = mode === "status";
  const remove = mode === "remove";
  const eligible = hosts.filter(host => host.capabilities.vxlanMonitoring && (isStatus || host.status === "reachable"));

  useEffect(() => {
    if (!targets) return;
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const result = await api<VXLANHealth>("/network/vxlan/status", "POST", targets, csrf);
        if (active) {
          setHealth(result);
          setFailure(null);
        }
      } catch (error) {
        if (active) {
          setHealth(undefined);
          setFailure(error);
        }
      } finally {
        if (active) timer = setTimeout(read, 10000);
      }
    }
    void read();
    return () => { active = false; clearTimeout(timer); };
  }, [targets, csrf]);

  function resetHealth() {
    setTargets(undefined);
    setHealth(undefined);
    setFailure(null);
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    if (isStatus) {
      setHealth(undefined);
      setFailure(null);
      setTargets({ first: {hostId: first.hostId, vlan: Number(first.vlan)}, second: {hostId: second.hostId, vlan: Number(second.vlan)} });
      return;
    }
    setBusy(true);
    setFailure(null);
    try {
      if (preview) {
        const job = await api<Job>("/network/vxlan", "POST", { id: preview.id, previewToken: preview.plan.previewToken }, csrf);
        onQueued(job.id);
      } else {
        const id = crypto.randomUUID();
        const endpoint = (input: EndpointInput) => ({
          hostId: input.hostId, vlan: Number(input.vlan), local: remove ? undefined : input.local.trim(),
        });
        const plan = await api<VXLANPreview>("/network/vxlan/preview", "POST", {
          id, first: endpoint(first), second: endpoint(second), vni: remove ? undefined : Number(vni), remove,
        }, csrf);
        setPreview({ id, plan });
      }
    } catch (error) {
      if (error instanceof RequestError && error.code === "vxlan_preview_required") setPreview(undefined);
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  return <form className="surface" onSubmit={submit} aria-labelledby="vxlan-heading">
    <header className="section-heading"><h2 id="vxlan-heading">{t("VXLAN mellem værter", "VXLAN between hosts")}</h2></header>
    {failure !== null && <p className="error" role="alert">{errorText(failure,t)}</p>}
    {preview ? <div className="table-wrap">
      <table>
        <caption>{preview.plan.remove ? t("Forhåndsvisning af fjernelse", "Removal preview") : t("Forhåndsvisning af forbindelse", "Connection preview")} · {preview.plan.name}</caption>
        <thead><tr>
          <th scope="col">{t("Vært", "Host")}</th><th scope="col">VLAN</th>
          <th scope="col">{t("Transportadresse", "Underlay address")}</th><th scope="col">{t("Transportvej", "Underlay path")}</th>
        </tr></thead>
        <tbody>{[preview.plan.first, preview.plan.second].map(end => <tr key={end.hostId}>
          <td>{hosts.find(host => host.id === end.hostId)?.name ?? end.hostId}</td>
          <td>{end.vlan}</td>
          <td>{binding(end)?.local}</td>
          <td>{end.underlay ? end.underlay.interface + " · MTU " + end.underlay.mtu : "—"}</td>
        </tr>)}</tbody>
      </table>
    </div> : <fieldset className="fields vm-fields" disabled={busy || eligible.length < 2}>
      <label className="full">{t("Handling", "Action")}
        <select value={mode} onChange={event => {
          setMode(event.target.value as typeof mode);
          resetHealth();
        }}>
          {canManage && <option value="connect">{t("Forbind portgrupper", "Connect port groups")}</option>}
          {canManage && <option value="remove">{t("Fjern VXLAN-forbindelse", "Remove VXLAN connection")}</option>}
          <option value="status">{t("Tjek forbindelse", "Check connection")}</option>
        </select>
      </label>
      <EndpointFields label="A" value={first} otherHostId={second.hostId} onChange={value => {setFirst(value); resetHealth();}} hosts={eligible} addresses={mode === "connect"} t={t} />
      <EndpointFields label="B" value={second} otherHostId={first.hostId} onChange={value => {setSecond(value); resetHealth();}} hosts={eligible} addresses={mode === "connect"} t={t} />
      {mode === "connect" && <label>VNI <input type="number" min={1} max={16777215} required value={vni} onChange={event => setVNI(event.target.value)} /></label>}
    </fieldset>}
    {eligible.length < 2 && <p className="empty">{t("Tilslut to tilgængelige værter med VXLAN-styring.", "Connect two reachable hosts with VXLAN management.")}</p>}
    <div className="vm-form-actions">
      {preview && <button className="secondary" type="button" disabled={busy} onClick={() => {
        setPreview(undefined);
        setFailure(null);
      }}>{t("Tilbage", "Back")}</button>}
      <button className="primary" type="submit" disabled={busy || (!preview && eligible.length < 2)}>
        {busy ? t("Arbejder…", "Working…") : preview ?
          preview.plan.remove ? t("Fjern forbindelsen", "Remove connection") : t("Forbind portgrupperne", "Connect port groups") :
          isStatus ? t("Kontrollér forbindelse", "Check connection") : t("Forhåndsvis VXLAN", "Preview VXLAN")}
      </button>
    </div>
    {isStatus && targets && !health && failure === null && <p className="empty" role="status">{t("Læser status fra værterne…", "Reading host status…")}</p>}
    {isStatus && health && <TunnelHealth health={health} hosts={hosts} t={t} />}
  </form>;
}

function TunnelHealth({health, hosts, t}: {health: VXLANHealth; hosts: Host[]; t: Translate}) {
  const summaries = {
    unavailable: t("Et endepunkts status er utilgængelig", "An endpoint status is unavailable"),
    absent: t("Begge portgrupper er uden VXLAN-tunnel", "No VXLAN tunnel on either port group"),
    mismatch: t("Tunnelindstillingerne passer ikke sammen", "Tunnel settings do not match"),
    degraded: t("En tunnelport eller transportvej kræver kontrol", "A tunnel port or underlay path needs attention"),
    matching: t("Begge tunnelporte er aktive og matcher", "Both tunnel ports are active and match"),
  };
  const states = {
    absent: t("Ingen tunnel", "No tunnel"),
    ready: t("Port og rute klar", "Port and route ready"),
    port_fault: t("OpenFlow-port utilgængelig", "OpenFlow port unavailable"),
    underlay_fault: t("Kontrollér rute og MTU", "Check route and MTU"),
  };
  const number = new Intl.NumberFormat(t("da-DK","en-GB"));
  const packetCount = (value?: string) => value === undefined ? "—" : number.format(BigInt(value));
  return <div className="table-wrap">
    <table>
      <caption>{summaries[health.summary]} · <time dateTime={health.checkedAt}>{new Date(health.checkedAt).toLocaleTimeString(t("da-DK","en-GB"))}</time></caption>
      <thead><tr>
        <th scope="col">{t("Vært", "Host")}</th><th scope="col">VLAN / VNI</th><th scope="col">Status</th>
        <th scope="col">{t("Transportvej", "Underlay path")}</th>
        <th scope="col">{t("Modtagne pakker", "Received packets")}</th>
        <th scope="col">{t("Sendte pakker", "Sent packets")}</th>
      </tr></thead>
      <tbody>{[health.first, health.second].map(end => <tr key={end.hostId}>
        <td>{hosts.find(host => host.id === end.hostId)?.name ?? end.hostId}</td>
        <td>{end.vlan} / {end.observation?.binding?.vni ?? "—"}</td>
        <td>{end.observation?.underlay?.linkDown ? t("Transportlink nede", "Underlay link down") :
          end.observation ? states[end.observation.state] : t("Status utilgængelig", "Status unavailable")}</td>
        <td>
          {end.observation?.underlay ? end.observation.underlay.interface + " · MTU " + end.observation.underlay.mtu : "—"}
          {end.observation?.binding && <small>{end.observation.binding.local} ↔ {end.observation.binding.peer}</small>}
        </td>
        <td>{packetCount(end.observation?.rxPackets)}</td>
        <td>{packetCount(end.observation?.txPackets)}</td>
      </tr>)}</tbody>
    </table>
  </div>;
}

function binding(end: VXLANEndpoint) {
  return end.after ?? end.before;
}

function EndpointFields({ label, value, otherHostId, onChange, hosts, addresses, t }: {
  label: string;
  value: EndpointInput;
  otherHostId: string;
  onChange: (input: EndpointInput) => void;
  hosts: Host[];
  addresses: boolean;
  t: Translate;
}) {
  const groups = hosts.find(host => host.id === value.hostId)?.capabilities.portGroups?.filter(group => group.vlan >= 2 && !group.internetSharing) ?? [];
  return <div className="vxlan-endpoint">
    <label>{t("Vært ", "Host ") + label}
      <select value={value.hostId} required onChange={event => onChange({ ...emptyEndpoint, hostId: event.target.value })}>
        <option value="">{t("Vælg vært", "Choose host")}</option>
        {hosts.filter(host => host.id !== otherHostId).map(host => <option key={host.id} value={host.id}>{host.name}</option>)}
      </select>
    </label>
    <label>{t("Portgruppe ", "Port group ") + label}
      <select value={value.vlan} required disabled={!value.hostId} onChange={event => onChange({ ...value, vlan: event.target.value })}>
        <option value="">{t("Vælg portgruppe", "Choose port group")}</option>
        {groups.map(group => <option key={group.vlan} value={group.vlan}>{group.name} · VLAN {group.vlan}</option>)}
      </select>
    </label>
    {addresses && <label>{t("Transportadresse ", "Underlay address ") + label}
      <input value={value.local} required maxLength={45} onChange={event => onChange({ ...value, local: event.target.value })} />
    </label>}
  </div>;
}
