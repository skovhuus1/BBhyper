import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type RollingUpdateJob, type UpdateState } from "./api";
import { errorText, type Translate } from "./i18n";
import { RollingUpdateProgress, rollingUpdateActive, rollingUpdateCheckLabel, rollingUpdateCheckReason } from "./rolling-update-progress";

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
type Preflight = { clusterId: string; channel: string; manifestId: string; ready: boolean; revision?: string; hosts: HostReport[]; order: string[] };

export function RollingUpdatePreflight({ hosts, state, t, csrf, canStart, openJob, onQueued }: {
  hosts: Host[]; state: UpdateState | null; t: Translate; csrf?: string; canStart: boolean;
  openJob?: (id: string) => void; onQueued: (job: RollingUpdateJob) => void;
}) {
  const [chosenCluster, setCluster] = useState("");
  const [chosenPackage, setPackage] = useState("");
  const [result, setResult] = useState<Preflight>();
  const [failure, setFailure] = useState<unknown>(null);
  const [pending, setPending] = useState(false);
  const [approving, setApproving] = useState(false);
  const [approved, setApproved] = useState(false);
  const request = useRef<AbortController | null>(null);
  const approvalRequest = useRef<{ key: string; id: string } | undefined>(undefined);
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
  const current = result?.clusterId === cluster && result.manifestId === selected?.id &&
    result.channel === selected?.channel ? result : undefined;
  const jobs = state?.rollingJobs?.filter(job => job.request.plan.clusterId === cluster) ?? [];
  const latest = jobs.find(rollingUpdateActive) ?? jobs[0];
  const active = latest && rollingUpdateActive(latest);

  async function check(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!selected || !clusters.has(cluster) || pending) return;
    const controller = new AbortController();
    request.current = controller;
    const query = new URLSearchParams({ clusterId: cluster, channel: selected.channel, manifestId: selected.id });
    setPending(true);
    setFailure(null);
    setResult(undefined);
    setApproved(false);
    try {
      const report = await api<Preflight>("/updates/rolling-preflight?" + query, "GET", undefined, undefined, { signal: controller.signal });
      if (!controller.signal.aborted) setResult(report);
    } catch (error) {
      if (!controller.signal.aborted) setFailure(error);
    } finally {
      if (!controller.signal.aborted) setPending(false);
    }
  }

  async function start(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!current?.revision || !selected || !approved || active || approving || !canStart || !csrf) return;
    const key = [cluster, selected.channel, selected.id, current.revision].join("/");
    if (approvalRequest.current?.key !== key) approvalRequest.current = { key, id: crypto.randomUUID() };
    setApproving(true);
    setFailure(null);
    try {
      const job = await api<RollingUpdateJob>("/updates/rolling-jobs", "POST", {
        id: approvalRequest.current.id, clusterId: cluster, channel: selected.channel, manifestId: selected.id,
        revision: current.revision, approveReboots: true,
      }, csrf);
      onQueued(job);
      setApproved(false);
      setResult(undefined);
      approvalRequest.current = undefined;
    } catch (error) {
      if (error instanceof RequestError && error.code === "rolling_update_plan_changed") {
        setResult(undefined);
        setApproved(false);
        approvalRequest.current = undefined;
      }
      setFailure(error);
    } finally {
      setApproving(false);
    }
  }

  if (clusters.size === 0) return null;
  return <section className="surface" aria-labelledby="rolling-update-heading">
    <header className="section-heading"><h2 id="rolling-update-heading">{t("Klyngeopdatering", "Cluster update")}</h2></header>
    <div className="update-panel">
      <form className="update-controls" onSubmit={check}>
        <label>{t("Klynge", "Cluster")}
          <select value={cluster} disabled={pending || approving} onChange={event => {
            setCluster(event.currentTarget.value); setFailure(null); setResult(undefined); setApproved(false);
          }}>
            <option value="">{t("Vælg klynge", "Select cluster")}</option>
            {[...clusters].map(([id, name]) => <option value={id} key={id}>{name}</option>)}
          </select>
        </label>
        <label>{t("Opdateringspakke", "Update package")}
          <select value={packageKey} disabled={pending || approving || active} onChange={event => {
            setPackage(event.currentTarget.value); setFailure(null); setResult(undefined); setApproved(false);
          }}>
            <option value="">{t("Vælg pakke", "Select package")}</option>
            {[...packages].map(([key, item]) => <option value={key} key={key}>{item.version} · {item.id.slice(0, 8)}</option>)}
          </select>
        </label>
        <button type="submit" className="primary" disabled={!cluster || !selected || pending || approving || active}>
          {pending ? t("Kontrollerer klyngen…", "Checking the cluster…") : t("Kontrollér opdateringsklarhed", "Check update readiness")}
        </button>
      </form>
      {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
      {latest && <RollingUpdateProgress job={latest} t={t} openJob={openJob} />}
      {current && <>
        <p role="status">{current.ready ? t("Forhåndskontrollen er bestået.", "Preflight passed.") :
          current.hosts.length < 2 ? t("En rullende opdatering kræver mindst to tilsluttede værter.", "A rolling update requires at least two enrolled hosts.") :
            current.hosts.every(host => host.alreadyCurrent) ? t("Pakken er allerede installeret på alle værter.", "The package is already installed on every host.") :
              t("Gennemgå værternes kontroller før opdateringen.", "Review the host checks before updating.")}</p>
        {current.order.length > 0 && <p>{t("Rækkefølge", "Order")} · {current.order.map(id => current.hosts.find(host => host.id === id)?.name ?? id).join(" → ")}</p>}
        <ul className="rolling-update-hosts">
          {current.hosts.map(host => {
            const blocked = host.checks.filter(row => row.code).length;
            return <li key={host.id}><details open={blocked > 0}>
              <summary>
                <strong>{host.name}</strong>
                {host.version && <span className="muted">{host.version}{host.targetVersion && !host.alreadyCurrent ? " → " + host.targetVersion : ""}</span>}
                <span className="status" data-state={blocked ? "offline" : "online"}><i aria-hidden="true" />
                  {blocked ? t("Kræver kontrol", "Needs attention") : host.alreadyCurrent ? t("Opdateret", "Up to date") : t("Klar", "Ready")}</span>
              </summary>
              <dl className="properties">
                {host.checks.map(row => {
                  const reason = row.code ? rollingUpdateCheckReason(row.code, t) : undefined;
                  return <div className="rolling-update-check" key={row.id}>
                    <dt>{rollingUpdateCheckLabel(row.id, t)}</dt>
                    <dd>{reason ?? (row.code ? t("Kontrollen kunne ikke bekræftes.", "The check could not be verified.") : t("Bestået", "Passed"))}
                      {row.id === "quorum" && host.votesRequired ? <small>{host.votesAfter ?? 0} / {host.votesRequired} {t("stemmer efter genstart", "votes during reboot")}</small> : null}
                      {!!row.affected?.length && <small>{row.affected.join(", ")}</small>}
                      {row.code && !reason && <small>{row.code}</small>}
                    </dd>
                  </div>;
                })}
              </dl>
            </details></li>;
          })}
        </ul>
        {current.ready && current.revision && !active && (canStart ? <form className="rolling-update-approval" onSubmit={start}>
          <label className="vm-start"><input type="checkbox" checked={approved}
            onChange={event => setApproved(event.currentTarget.checked)} disabled={approving} />
            {t("Jeg godkender, at BBHyper flytter gæster og genstarter værterne én ad gangen.",
              "I approve BBHyper moving workloads and rebooting hosts one at a time.")}</label>
          <button type="submit" className="primary" disabled={!csrf || !approved || approving}>
            {approving ? t("Kontrollerer og bestiller…", "Checking and submitting…") : t("Start klyngeopdatering", "Start cluster update")}
          </button>
        </form> : <p className="field-note">
          {t("Start kræver tilladelse til liveflytning.", "Starting requires live migration permission.")}
        </p>)}
      </>}
    </div>
  </section>;
}
