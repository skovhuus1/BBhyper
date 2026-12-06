import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, type Host, type UpdateState } from "./api";
import { errorText, type Translate } from "./i18n";

type Check = { id: string; code?: string; affected?: string[] };
type HostReport = {
  id: string;
  name: string;
  version?: string;
  targetVersion?: string;
  alreadyCurrent: boolean;
  voter: boolean;
  leader: boolean;
  votesAfter?: number;
  votesRequired?: number;
  checks: Check[];
};
type Preflight = { clusterId: string; manifestId: string; ready: boolean; hosts: HostReport[]; order: string[] };

const checks: Record<string, [string, string]> = {
  host: ["Vært og opstart", "Host and boot"],
  quorum: ["Quorum efter genstart", "Quorum during reboot"],
  hardware: ["Diskhardware", "Disk hardware"],
  storage: ["Lagerredundans", "Storage redundancy"],
  version: ["Signeret versionsplan", "Signed update plan"],
  reserve: ["HA-reserve", "HA reserve"],
  backup: ["Afprøvet backup", "Tested backup"],
  guests: ["Flytning af gæster", "Guest migration"],
};

const reasons: Record<string, [string, string]> = {
  host_unreachable: ["Værtsagenten kunne ikke læses.", "The host agent could not be contacted."],
  boot_unconfirmed: ["Quorum har ikke bekræftet denne værts aktuelle opstart.", "Quorum has not confirmed this host’s current boot."],
  placement_paused: ["Værten tager allerede ikke imod nye placeringer.", "The host is already paused for new placements."],
  quorum_unconfirmed: ["Klyngens aktuelle medlemskab og leder kunne ikke verificeres.", "Current cluster membership and leader could not be verified."],
  quorum_voters_unidentified: ["Mindst én quorumstemme kan ikke knyttes til en værtsidentitet.", "At least one vote could not be tied to a host identity."],
  quorum_votes_insufficient: ["Genstarten vil efterlade for få bekræftede stemmer.", "Rebooting would leave too few confirmed votes."],
  smart_unconfirmed: ["Der mangler aktuel SMART-status.", "Current SMART status is unavailable."],
  smart_failed: ["En fysisk disk rapporterer SMART-fejl.", "A physical disk reports a SMART failure."],
  storage_unconfirmed: ["OpenZFS-lagerstatus kunne ikke bekræftes.", "OpenZFS storage status could not be verified."],
  storage_redundancy_unconfirmed: ["Redundans eller en sund pulje kunne ikke bekræftes.", "Redundancy or a healthy pool could not be verified."],
  boot_update_unavailable: ["Værten understøtter ikke den krævede opstartopdatering.", "The host does not support the required boot update."],
  boot_update_busy: ["En tidligere opstartopdatering kræver handling.", "A previous boot update needs attention."],
  package_not_prepared: ["Klargør denne pakke til værtens nuværende version.", "Prepare this package for the host’s current version."],
  package_plan_changed: ["Den signerede opdateringsplan skal kontrolleres og klargøres igen.", "Check and prepare the signed update plan again."],
  package_config_review: ["En konfigurationsændring kræver gennemgang og særskilt godkendelse.", "A configuration change requires review and separate approval."],
  ha_reserve_unconfirmed: ["Værtens HA-kapacitet kunne ikke verificeres.", "The host’s HA capacity could not be verified."],
  ha_reserve_insufficient: ["Den konfigurerede HA-reserve dækker ikke de krævede udfald.", "The configured HA reserve does not cover the required failures."],
  ha_reserve_hosts_unavailable: ["En vært i HA-reserven er utilgængelig eller sat på pause.", "A host in the HA reserve is unavailable or paused."],
  backup_catalog_unconfirmed: ["Backupkataloget kunne ikke læses.", "The backup catalog could not be read."],
  backup_restore_unconfirmed: ["Der mangler en bestået gendannelsesprøve for en tilgængelig backup.", "An available backup is missing a successful restore test."],
  evacuation_inventory_unavailable: ["De aktive gæster kunne ikke verificeres.", "Active workloads could not be verified."],
  evacuation_guest_blocked: ["En aktiv gæst har intet bekræftet flyttemål.", "An active workload has no verified destination."],
};

export function RollingUpdatePreflight({ hosts, state, t }: { hosts: Host[]; state: UpdateState | null; t: Translate }) {
  const [chosenCluster, setCluster] = useState("");
  const [chosenPackage, setPackage] = useState("");
  const [result, setResult] = useState<Preflight>();
  const [failure, setFailure] = useState<unknown>(null);
  const [pending, setPending] = useState(false);
  const request = useRef<AbortController | null>(null);
  useEffect(() => () => request.current?.abort(), []);

  const clusters = new Map<string, string>();
  for (const host of hosts) {
    if (host.clusterId && host.cluster) clusters.set(host.clusterId, [host.datacenter, host.cluster].filter(Boolean).join(" · "));
  }
  const packages = new Map<string, { channel: string; id: string; version: string }>();
  for (const job of [...state?.downloads ?? [], ...state?.distributions ?? [], ...state?.plans ?? []]) {
    if (job.status !== "completed" || !job.result) continue;
    const { channel, manifestId } = job.request;
    const version = "manifest" in job.result ? job.result.manifest.version : job.result.version;
    packages.set(channel + "/" + manifestId, { channel, id: manifestId, version });
  }
  const cluster = chosenCluster || (clusters.size === 1 ? clusters.keys().next().value ?? "" : "");
  const packageKey = chosenPackage || (packages.size === 1 ? packages.keys().next().value ?? "" : "");
  const selected = packages.get(packageKey);
  const current = result?.clusterId === cluster && result.manifestId === selected?.id ? result : undefined;

  async function check(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!selected || !clusters.has(cluster) || pending) return;
    const controller = new AbortController();
    request.current = controller;
    const query = new URLSearchParams({ clusterId: cluster, channel: selected.channel, manifestId: selected.id });
    setPending(true);
    setFailure(null);
    setResult(undefined);
    try {
      const report = await api<Preflight>("/updates/rolling-preflight?" + query, "GET", undefined, undefined, { signal: controller.signal });
      if (!controller.signal.aborted) setResult(report);
    } catch (error) {
      if (!controller.signal.aborted) setFailure(error);
    } finally {
      if (!controller.signal.aborted) setPending(false);
    }
  }

  if (clusters.size === 0) return null;
  return <section className="surface" aria-labelledby="rolling-update-heading">
    <header className="section-heading"><h2 id="rolling-update-heading">{t("Klyngeopdatering", "Cluster update")}</h2></header>
    <div className="update-panel">
      <form className="update-controls" onSubmit={check}>
        <label>{t("Klynge", "Cluster")}
          <select value={cluster} disabled={pending} onChange={event => {
            setCluster(event.currentTarget.value); setFailure(null); setResult(undefined);
          }}>
            <option value="">{t("Vælg klynge", "Select cluster")}</option>
            {[...clusters].map(([id, name]) => <option value={id} key={id}>{name}</option>)}
          </select>
        </label>
        <label>{t("Opdateringspakke", "Update package")}
          <select value={packageKey} disabled={pending} onChange={event => {
            setPackage(event.currentTarget.value); setFailure(null); setResult(undefined);
          }}>
            <option value="">{t("Vælg pakke", "Select package")}</option>
            {[...packages].map(([key, item]) => <option value={key} key={key}>{item.version} · {item.id.slice(0, 8)}</option>)}
          </select>
        </label>
        <button type="submit" className="primary" disabled={!cluster || !selected || pending}>
          {pending ? t("Kontrollerer klyngen…", "Checking the cluster…") : t("Kontrollér opdateringsklarhed", "Check update readiness")}
        </button>
      </form>
      {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
      {current && <>
        <p role="status">{current.ready ? t("Forhåndskontrollen er bestået.", "Preflight passed.") :
          current.hosts.length < 2 ? t("En rullende opdatering kræver mindst to tilsluttede værter.", "A rolling update requires at least two enrolled hosts.") :
            current.hosts.every(host => host.alreadyCurrent) ? t("Pakken er allerede installeret på alle værter.", "The package is already installed on every host.") :
              t("Gennemgå værternes kontroller før opdateringen.", "Review the host checks before updating.")}</p>
        {current.order.length > 0 && <p>{t("Rækkefølge", "Order")} · {current.order.map(id => current.hosts.find(host => host.id === id)?.name ?? id).join(" → ")}</p>}
        <ul className="rolling-update-hosts">
          {current.hosts.map(host => {
            const blocked = host.checks.filter(row => row.code).length;
            return <li key={host.id}><details>
              <summary>
                <strong>{host.name}</strong>
                {host.version && <span className="muted">{host.version}{host.targetVersion && !host.alreadyCurrent ? " → " + host.targetVersion : ""}</span>}
                <span className="status" data-state={blocked ? "offline" : "online"}><i aria-hidden="true" />
                  {blocked ? t("Kræver kontrol", "Needs attention") : host.alreadyCurrent ? t("Opdateret", "Up to date") : t("Klar", "Ready")}</span>
              </summary>
              <dl className="properties">
                {host.checks.map(row => {
                  const label = checks[row.id];
                  const reason = row.code ? reasons[row.code] : undefined;
                  return <div className="rolling-update-check" key={row.id}>
                    <dt>{label ? t(...label) : row.id}</dt>
                    <dd>{reason ? t(...reason) : row.code ? t("Kontrollen kunne ikke bekræftes.", "The check could not be verified.") : t("Bestået", "Passed")}
                      {row.id === "quorum" && host.votesRequired ? <small>{host.votesAfter ?? 0} / {host.votesRequired} {t("stemmer efter genstart", "votes during reboot")}</small> : null}
                      {!!row.affected?.length && <small>{row.affected.join(", ")}</small>}
                    </dd>
                  </div>;
                })}
              </dl>
            </details></li>;
          })}
        </ul>
      </>}
    </div>
  </section>;
}
