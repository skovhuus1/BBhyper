import { useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Job, type VXLANEndpoint, type VXLANPreview } from "./api";
import { errorText, type Translate } from "./i18n";

type EndpointInput = { hostId: string; vlan: string; local: string };
const emptyEndpoint: EndpointInput = { hostId: "", vlan: "", local: "" };

export function VXLANConnections({ hosts, csrf, t, onQueued }: {
  hosts: Host[];
  csrf?: string;
  t: Translate;
  onQueued: (id: string) => void;
}) {
  const [first, setFirst] = useState(emptyEndpoint);
  const [second, setSecond] = useState(emptyEndpoint);
  const [vni, setVNI] = useState("");
  const [remove, setRemove] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [preview, setPreview] = useState<{ id: string; plan: VXLANPreview }>();
  const eligible = hosts.filter(host => host.status === "reachable" && host.capabilities.vxlanManagement);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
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
        <select value={remove ? "remove" : "connect"} onChange={event => setRemove(event.target.value === "remove")}>
          <option value="connect">{t("Forbind portgrupper", "Connect port groups")}</option>
          <option value="remove">{t("Fjern VXLAN-forbindelse", "Remove VXLAN connection")}</option>
        </select>
      </label>
      <EndpointFields label="A" value={first} otherHostId={second.hostId} onChange={setFirst} hosts={eligible} remove={remove} t={t} />
      <EndpointFields label="B" value={second} otherHostId={first.hostId} onChange={setSecond} hosts={eligible} remove={remove} t={t} />
      {!remove && <label>VNI <input type="number" min={1} max={16777215} required value={vni} onChange={event => setVNI(event.target.value)} /></label>}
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
          t("Forhåndsvis VXLAN", "Preview VXLAN")}
      </button>
    </div>
  </form>;
}

function binding(end: VXLANEndpoint) {
  return end.after ?? end.before;
}

function EndpointFields({ label, value, otherHostId, onChange, hosts, remove, t }: {
  label: string;
  value: EndpointInput;
  otherHostId: string;
  onChange: (input: EndpointInput) => void;
  hosts: Host[];
  remove: boolean;
  t: Translate;
}) {
  const groups = hosts.find(host => host.id === value.hostId)?.capabilities.portGroups?.filter(group => group.vlan >= 2) ?? [];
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
    {!remove && <label>{t("Transportadresse ", "Underlay address ") + label}
      <input value={value.local} required maxLength={45} onChange={event => onChange({ ...value, local: event.target.value })} />
    </label>}
  </div>;
}
