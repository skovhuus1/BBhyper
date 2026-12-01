import { useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Job, type PortGroupPreview } from "./api";
import { errorText, type Translate } from "./i18n";

export function GuestNetworks({ hosts, canManage, csrf, t, onQueued }: {
  hosts: Host[];
  canManage: boolean;
  csrf?: string;
  t: Translate;
  onQueued: (id: string) => void;
}) {
  const [hostID, setHostID] = useState("");
  const [name, setName] = useState("");
  const [vlan, setVlan] = useState("");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [preview, setPreview] = useState<{ id: string; hostId: string; plan: PortGroupPreview }>();
  const host = hosts.find(item => item.id === hostID) ?? hosts[0];
  const groups = host?.capabilities.portGroups ?? [];
  const writable = host?.status === "reachable" && host.capabilities.portGroupManagement;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!host || busy) return;
    setBusy(true);
    setFailure(null);
    try {
      if (preview) {
        const job = await api<Job>("/hosts/" + preview.hostId + "/network/port-groups", "POST", {
          id: preview.id, ...preview.plan,
        }, csrf);
        onQueued(job.id);
      } else {
        const id = crypto.randomUUID();
        const plan = await api<PortGroupPreview>("/hosts/" + host.id + "/network/port-groups/preview", "POST", {
          id, name: name.trim(), vlan: Number(vlan),
        }, csrf);
        setPreview({ id, hostId: host.id, plan });
      }
    } catch (error) {
      if (error instanceof RequestError && error.code === "port_group_preview_required") setPreview(undefined);
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  return <>
    <header className="page-heading"><h1>{t("Gæstenetværk", "Guest networks")}</h1></header>
    {!hosts.length && <div className="surface"><p className="empty">{t("Ingen værter er tilsluttet.", "No hosts are connected.")}</p></div>}
    {host && <div className="inventory-layout">
      <section className="surface">
        <header className="section-heading"><h2>{t("Lokale portgrupper", "Local port groups")}</h2></header>
        <div className="fields">
          <label>{t("Vært", "Host")}
            <select value={host.id} disabled={busy} onChange={event => {
              setHostID(event.target.value);
              setPreview(undefined);
              setFailure(null);
            }}>
              {hosts.map(item => <option key={item.id} value={item.id}>{[item.datacenter,item.cluster,item.name].filter(Boolean).join(" / ")}</option>)}
            </select>
          </label>
        </div>
        {groups.length > 0 ? <div className="table-wrap">
          <table>
            <thead><tr><th scope="col">{t("Portgruppe", "Port group")}</th><th scope="col">VLAN</th></tr></thead>
            <tbody>{groups.map(group => <tr key={group.vlan}>
              <td>{group.vlan === 1 ? t("Lokalt gæstenet", "Local guest network") : group.name}</td>
              <td>{group.vlan}</td>
            </tr>)}</tbody>
          </table>
        </div> : <p className="empty">{t("Værten rapporterer ingen tilgængelige portgrupper.", "The host reports no available port groups.")}</p>}
        {host.status !== "reachable" && groups.length > 0 &&
          <p className="empty">{t("Værten er utilgængelig. Sidste observation vises.", "The host is unreachable. The last observation is shown.")}</p>}
      </section>
      {canManage && <form className="surface detail" onSubmit={submit}>
        <header className="section-heading"><h2>{t("Opret portgruppe", "Create port group")}</h2></header>
        {failure !== null && <p className="error" role="alert">{errorText(failure,t)}</p>}
        {preview ? <>
          <dl className="properties">
            <dt>{t("Vært", "Host")}</dt><dd>{hosts.find(item => item.id === preview.hostId)?.name ?? preview.hostId}</dd>
            <dt>{t("Portgruppe", "Port group")}</dt><dd>{preview.plan.name}</dd>
            <dt>{t("Virtuel switch", "Virtual switch")}</dt><dd>{preview.plan.switch}</dd>
            <dt>VLAN</dt><dd>{preview.plan.vlan}</dd>
          </dl>
          <p className="empty">{t("Portgruppen bliver tilgængelig i VM-guiden.", "The port group becomes available in the VM wizard.")}</p>
        </> : <fieldset className="fields vm-fields" disabled={busy || !writable}>
          <label className="full">{t("Navn", "Name")}<input value={name} onChange={event => setName(event.target.value)} required maxLength={80} /></label>
          <label className="full">VLAN<input value={vlan} onChange={event => setVlan(event.target.value)} type="number" min={2} max={4094} required /></label>
        </fieldset>}
        {!writable && <p className="empty">{t("Værten kan ikke ændre portgrupper lige nu.", "The host cannot change port groups right now.")}</p>}
        <div className="vm-form-actions">
          {preview && <button className="secondary" type="button" disabled={busy} onClick={() => {
            setPreview(undefined);
            setFailure(null);
          }}>{t("Tilbage", "Back")}</button>}
          <button type="submit" className="primary" disabled={busy || !writable}>
            {busy ? t("Arbejder…", "Working…") : preview ? t("Opret portgruppe", "Create port group") : t("Forhåndsvis", "Preview")}
          </button>
        </div>
      </form>}
    </div>}
  </>;
}
