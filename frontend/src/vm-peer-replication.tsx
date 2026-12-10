import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type PeerReplicationJob, type PeerReplicationOverview, type Resource } from "./api";
import { errorText, type Translate } from "./i18n";
import { VMPeerReplicationPlans } from "./vm-peer-replication-plans";

type Request = Omit<PeerReplicationJob["request"], "vmId" | "replicaId"> & { id: string };

export function VMPeerReplication({ vm, host, hosts, csrf, t, onJob }: {
  vm: Resource; host: Host; hosts: Host[]; csrf?: string; t: Translate; onJob?: (id: string) => void;
}) {
  const [sourceStore, setSourceStore] = useState("");
  const [targetID, setTargetID] = useState("");
  const [targetStore, setTargetStore] = useState("");
  const [newReplica, setNewReplica] = useState(false);
  const [overview, setOverview] = useState<PeerReplicationOverview>();
  const [historyFailure, setHistoryFailure] = useState<unknown>();
  const [failure, setFailure] = useState<unknown>();
  const [pending, setPending] = useState(false);
  const [repeat, setRepeat] = useState<Request>();
  const [refresh, setRefresh] = useState(0);
  const busy = useRef(false);
  const vmPath = "/hosts/" + host.id + "/vms/" + vm.externalId;
  const path = vmPath + "/peer-replications";
  const supported = Boolean(!vm.systemDiskZfsPoolGuid && host.capabilities.vmQcow2ReplicaPeer);
  const targetQuery = targetID && targetStore ? "?" + new URLSearchParams({
    destinationHostId: targetID, destinationStoreId: targetStore,
  }) : "";
  const targets = hosts.filter(item => item.id !== host.id && item.capabilities.vmQcow2ReplicaPeer);
  const target = targets.find(item => item.id === targetID);
  const targetStores = target?.capabilities.vmDataStores ?? [];
  const sourceStores = (host.capabilities.vmDataStores ?? []).filter(store => store.id !== vm.systemDiskStorageId &&
    !vm.dataDisks?.some(disk => disk.storageId === store.id));
  const live = Boolean(vm.status === "running" && !vm.paused &&
    host.capabilities.vmLiveQcow2Replication && vm.qcow2LiveEligible);
  const ready = Boolean((live || vm.status === "stopped") && vm.configurationRevision && !vm.systemDiskUnavailable &&
    !vm.stale && host.status === "reachable" && host.capabilities.vmQcow2ReplicaPeer);
  const validStores = Boolean(target?.status === "reachable" && sourceStores.some(store => store.id === sourceStore && store.freeBytes > 0) &&
    targetStores.some(store => store.id === targetStore && store.freeBytes > 0));
  const recent = overview?.jobs.filter(job => !targetQuery ||
    (job.request.destinationHostId === targetID && job.request.destinationStoreId === targetStore)) ?? [];
  const active = recent.find(job => ["queued", "running", "retrying", "recovery_required"].includes(job.status));
  const last = overview?.lastConfirmed;
  const point = last?.receipt.storeId === targetStore ? last : undefined;

  useEffect(() => {
    if (!supported) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const result = await api<PeerReplicationOverview>(path + targetQuery, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setOverview(result);
          setHistoryFailure(undefined);
        }
      } catch (error) {
        if (!request.signal.aborted) setHistoryFailure(error);
      } finally {
        if (!request.signal.aborted) timer = setTimeout(read, 5000);
      }
    }
    void read();
    return () => { request.abort(); clearTimeout(timer); };
  }, [path, targetQuery, refresh, supported]);

  async function send(request: Request) {
    if (!csrf || busy.current) return;
    busy.current = true;
    setPending(true);
    setFailure(undefined);
    try {
      const job = await api<PeerReplicationJob>(path, "POST", request, csrf);
      setOverview(previous => ({ ...previous, jobs: [job, ...(previous?.jobs ?? []).filter(item => item.id !== job.id)] }));
      setRepeat(undefined);
      setNewReplica(false);
      setRefresh(current => current + 1);
      onJob?.(job.id);
    } catch (error) {
      setFailure(error);
      setRepeat(!(error instanceof RequestError) || error.status >= 500 ? request : undefined);
    } finally {
      busy.current = false;
      setPending(false);
    }
  }

  async function resume(job: PeerReplicationJob) {
    if (!csrf || busy.current) return;
    busy.current = true;
    setPending(true);
    setFailure(undefined);
    try {
      await api("/jobs/" + job.id + "/resume-peer-replication", "POST", undefined, csrf);
      setRefresh(current => current + 1);
      onJob?.(job.id);
    } catch (error) {
      setFailure(error);
    } finally {
      busy.current = false;
      setPending(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!ready || !validStores || !vm.configurationRevision || active || repeat || pending) return;
    void send({ id: crypto.randomUUID(), revision: vm.configurationRevision, sourceStoreId: sourceStore,
      destinationHostId: targetID, destinationStoreId: targetStore, live: live || undefined, newReplica: newReplica || undefined });
  }

  const locale = t("da-DK", "en-GB");
  function status(job: PeerReplicationJob) {
    if (job.status === "completed") return t("Fuldført", "Completed");
    if (job.status === "failed") return t("Fejlet", "Failed");
    if (job.status === "retrying") return t("Prøver igen", "Retrying");
    if (job.status === "recovery_required") return t("Afventer genoptagelse", "Awaiting resumption");
    if (job.phase === "vm_peer_replication_transfer") return t("Overfører til målværten", "Transferring to destination");
    if (job.status === "running" || job.phase === "vm_peer_replication_capture") return t("Opretter kildepunkt", "Capturing source point");
    return t("I kø", "Queued");
  }

  const plans = <VMPeerReplicationPlans path={vmPath + "/peer-replication-plans"} targets={targets}
    sourceStores={sourceStores} csrf={csrf} t={t} onJob={onJob} canConfigure={supported} />;
  if (!supported) return plans;

  return <section className="detail-vm-tools vm-local-replication" aria-label={t("Replikering mellem værter", "Replication between hosts")}>
    <h3>{t("Replikering mellem værter", "Replication between hosts")}</h3>
    <form className="installation-confirmation" onSubmit={submit}>
      <label>{t("Lager til kildepunkt", "Source point datastore")}
        <select value={sourceStore} onChange={event => setSourceStore(event.target.value)} disabled={pending || Boolean(repeat)}>
          <option value="">{t("Vælg lager på kilden", "Select source datastore")}</option>
          {sourceStores.map(store => <option key={store.id} value={store.id} disabled={store.freeBytes === 0}>{store.name}</option>)}
        </select>
      </label>
      <label>{t("Målvært", "Destination host")}
        <select value={targetID} onChange={event => {
          setTargetID(event.target.value); setTargetStore(""); setNewReplica(false); setOverview(undefined);
        }} disabled={pending || Boolean(repeat)}>
          <option value="">{t("Vælg vært", "Select host")}</option>
          {targets.map(item => <option key={item.id} value={item.id}>
            {item.name}{item.status !== "reachable" ? " · " + t("Utilgængelig", "Unavailable") : ""}
          </option>)}
        </select>
      </label>
      <label>{t("Mållager", "Destination datastore")}
        <select value={targetStore} onChange={event => {
          setTargetStore(event.target.value); setNewReplica(false); setOverview(undefined);
        }} disabled={pending || Boolean(repeat) || !targetID}>
          <option value="">{t("Vælg lager på målværten", "Select destination datastore")}</option>
          {targetStores.map(store => <option key={store.id} value={store.id} disabled={store.freeBytes === 0}>{store.name}</option>)}
        </select>
      </label>
      {point && <label>
        <input type="checkbox" checked={newReplica} onChange={event => setNewReplica(event.target.checked)} disabled={pending || Boolean(repeat)} />
        {t("Start en ny fuld replika", "Start a new full replica")}
      </label>}
      <button type="submit" className="primary" disabled={!csrf || !ready || !validStores || Boolean(active || repeat) || pending}>
        {live ? t("Replikér under drift", "Replicate while running") : t("Replikér til værten", "Replicate to host")}
      </button>
    </form>
    {!sourceStores.length && <p className="field-note">{t("Vælg et særskilt lager på kildeværten til replikapunktet.", "Add a separate datastore on the source host for the replica point.")}</p>}
    {!targets.some(item => item.status === "reachable") &&
      <p className="field-note">{t("Ingen kompatibel målvært er online.", "No compatible destination host is online.")}</p>}
    {!ready && vm.status === "running" && !live && <p className="field-note">{t("Stop VM’en for at replikere denne diskopsætning.", "Stop the VM to replicate this disk layout.")}</p>}
    {historyFailure != null && <p className="error" role="alert">{errorText(historyFailure, t)}</p>}
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {repeat && <button type="button" className="secondary" disabled={pending || !csrf} onClick={() => void send(repeat)}>
      {t("Send samme opgave igen", "Submit the same job again")}
    </button>}
    {point && <dl className="properties">
      <dt>{t("Seneste bekræftede punkt", "Latest confirmed point")}</dt><dd>{new Date(point.receipt.capturedAt).toLocaleString(locale)}</dd>
      <dt>{t("Alder på gendannelsespunkt (RPO)", "Recovery point age (RPO)")}</dt>
      <dd>{point.actualRpoSeconds === undefined ? "—" : new Intl.NumberFormat(locale).format(point.actualRpoSeconds) + " s"}</dd>
    </dl>}
    {recent.length > 0 && <div className="table-scroll"><table>
      <thead><tr><th>{t("Målvært", "Destination host")}</th><th>{t("Status", "Status")}</th><th>{t("Opgave", "Job")}</th></tr></thead>
      <tbody>{recent.slice(0, 5).map(job => <tr key={job.id}>
        <td>{hosts.find(item => item.id === job.request.destinationHostId)?.name ?? job.request.destinationHostId}</td>
        <td>{status(job)}{job.errorCode && <small className="field-note"> {errorText(new RequestError(409, job.errorCode), t)}</small>}</td>
        <td><div className="vm-power-actions">
          {onJob && <button type="button" className="secondary" onClick={() => onJob(job.id)}>{t("Vis opgave", "View job")}</button>}
          {job.status === "recovery_required" && <button type="button" className="secondary" disabled={!csrf || pending} onClick={() => void resume(job)}>
            {t("Genoptag", "Resume")}
          </button>}
        </div></td>
      </tr>)}</tbody>
    </table></div>}
    {plans}
  </section>;
}
