import { useState, type FormEvent } from "react";
import { api, RequestError, type Host, type SharedPortGroupJob, type SharedPortGroupPreview } from "./api";
import { errorText, type Translate } from "./i18n";

const maxHosts = 8;

export function SharedPortGroups({ hosts, csrf, t, onQueued }: {
  hosts: Host[];
  csrf?: string;
  t: Translate;
  onQueued: (id: string) => void;
}) {
  const [cluster, setCluster] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [name, setName] = useState("");
  const [vlan, setVlan] = useState("");
  const [pending, setPending] = useState<{ id: string; plan: SharedPortGroupPreview }>();
  const [confirmed, setConfirmed] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);

  const grouped = new Map<string, Host[]>();
  for (const host of hosts) {
    if (!host.clusterId || host.status !== "reachable" || !host.capabilities.sharedPortGroups) continue;
    const peers = grouped.get(host.clusterId) ?? [];
    peers.push(host);
    grouped.set(host.clusterId, peers);
  }
  const clusters = Array.from(grouped).filter(([, peers]) => peers.length >= 2);
  const clusterID = clusters.some(([id]) => id === cluster) ? cluster : clusters[0]?.[0];
  const candidates = grouped.get(clusterID ?? "") ?? [];
  const hostIds = candidates.filter(host => selected.includes(host.id)).map(host => host.id);

  function revise() {
    setPending(undefined);
    setConfirmed(false);
    setFailure(null);
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !csrf || (!pending && hostIds.length < 2) || (pending && !confirmed)) return;
    setBusy(true);
    setFailure(null);
    try {
      if (pending) {
        const job = await api<SharedPortGroupJob>("/network/shared-port-groups", "POST", {
          id: pending.id, previewToken: pending.plan.previewToken, sharedNetworkConfirmed: confirmed,
        }, csrf);
        revise();
        setName("");
        setVlan("");
        setSelected([]);
        onQueued(job.id);
      } else {
        const id = crypto.randomUUID();
        const plan = await api<SharedPortGroupPreview>("/network/shared-port-groups/preview", "POST", {
          id, hostIds, name: name.trim(), vlan: Number(vlan),
        }, csrf);
        setPending({ id, plan });
      }
    } catch (error) {
      if (error instanceof RequestError && ["shared_port_group_preview_required", "shared_port_group_scope"].includes(error.code)) revise();
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  return <details className="surface shared-port-group">
    <summary className="section-heading">{t("Fælles portgrupper", "Shared port groups")}</summary>
    {!clusterID ? <p className="empty">{t("Kræver mindst to tilgængelige værter i samme klynge med understøttelse af fælles portgrupper.",
      "Requires at least two reachable hosts in the same cluster that support shared port groups.")}</p> :
      <form className="detail" onSubmit={submit}>
        {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
        {pending ? <>
          <dl className="properties">
            <dt>{t("Portgruppe", "Port group")}</dt><dd>{pending.plan.name}</dd>
            <dt>VLAN</dt><dd>{pending.plan.vlan}</dd>
            <dt>{t("Værter", "Hosts")}</dt><dd><ul>
              {pending.plan.hosts.map(host => <li key={host.hostId}>{hosts.find(item => item.id === host.hostId)?.name ?? host.hostId}</li>)}
            </ul></dd>
          </dl>
          <div className="fields"><label className="full shared-port-group-choice">
            <input type="checkbox" checked={confirmed} disabled={busy} onChange={event => setConfirmed(event.target.checked)} />
            {t("VLAN’et fører til samme netværk på alle de valgte værter.", "This VLAN leads to the same network on all selected hosts.")}
          </label></div>
        </> : <fieldset className="fields vm-fields" disabled={busy || !csrf}>
          <label className="full">{t("Klynge", "Cluster")}
            <select value={clusterID} onChange={event => {
              setCluster(event.target.value);
              setSelected([]);
            }}>
              {clusters.map(([id, [first]]) => <option key={id} value={id}>{[first.datacenter, first.cluster].filter(Boolean).join(" / ")}</option>)}
            </select>
          </label>
          <label>{t("Navn", "Name")}<input value={name} onChange={event => setName(event.target.value)} required maxLength={80} /></label>
          <label>VLAN<input value={vlan} onChange={event => setVlan(event.target.value)} type="number" min={2} max={4094} required /></label>
          <fieldset className="full shared-port-group-hosts">
            <legend>{t("Værter", "Hosts")}</legend>
            {candidates.map(host => <label key={host.id} className="shared-port-group-choice">
              <input type="checkbox" checked={hostIds.includes(host.id)}
                disabled={!hostIds.includes(host.id) && hostIds.length >= maxHosts}
                onChange={event => setSelected(event.target.checked ? [...hostIds, host.id] : hostIds.filter(id => id !== host.id))} />
              {host.name}
            </label>)}
          </fieldset>
        </fieldset>}
        <div className="vm-form-actions">
          {pending && <button className="secondary" type="button" disabled={busy} onClick={revise}>{t("Tilbage", "Back")}</button>}
          <button type="submit" className="primary" disabled={busy || !csrf || (pending ? !confirmed : hostIds.length < 2)}>
            {busy ? t("Arbejder…", "Working…") : pending ? t("Opret fælles portgruppe", "Create shared port group") : t("Forhåndsvis", "Preview")}
          </button>
        </div>
      </form>}
  </details>;
}
