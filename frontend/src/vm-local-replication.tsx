import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type LocalReplicationJob, type Resource } from "./api";
import { errorText, type Translate } from "./i18n";
import { VMLocalReplicationPlans } from "./vm-local-replication-plans";

type Request = { id: string; revision: string; destinationPoolGuid?: string; destinationStoreId?: string; newReplica?: boolean; live?: boolean };

function active(job: LocalReplicationJob) {
  return job.status === "queued" || job.status === "running" || job.status === "retrying" || job.status === "recovery_required";
}

export function VMLocalReplication({ vm, host, csrf, t, onJob }: {
  vm: Resource; host: Host; csrf?: string; t: Translate; onJob?: (id: string) => void;
}) {
  const vmPath = "/hosts/" + host.id + "/vms/" + vm.externalId;
  const path = vmPath + "/local-replications";
  const [history, setHistory] = useState<LocalReplicationJob[]>();
  const [historyError, setHistoryError] = useState<unknown>();
  const [failure, setFailure] = useState<unknown>();
  const [repeat, setRepeat] = useState<Request>();
  const [destination, setDestination] = useState("");
  const [newReplica, setNewReplica] = useState(false);
  const [pending, setPending] = useState(false);
  const busy = useRef(false);
  const historyVersion = useRef(0);
  const pools = host.capabilities.zfs?.pools ?? [];
  const stores = host.capabilities.vmDataStores ?? [];
  const fileSource = !vm.systemDiskZfsPoolGuid;
  const liveAvailable = fileSource && Boolean(host.capabilities.vmLiveQcow2Replication && vm.qcow2LiveEligible);
  const live = liveAvailable && vm.status === "running" && !vm.paused;
  const fileNeedsStop = fileSource && vm.status !== "stopped" && !live;
  const targets = fileSource ? stores.filter(store => store.id !== vm.systemDiskStorageId &&
    !vm.dataDisks?.some(disk => disk.storageId === store.id))
    .map(store => ({ id: store.id, name: store.name, enabled: store.freeBytes > 0 })) :
    pools.flatMap(pool => pool.guid && pool.guid !== vm.systemDiskZfsPoolGuid ?
      [{ id: pool.guid, name: pool.name, enabled: pool.health === "ONLINE" && pool.vmVolumeAvailableBytes != null }] : []);
  const planNames = new Map([
    ...pools.flatMap(pool => pool.guid ? [[pool.guid, pool.name] as const] : []),
    ...stores.map(store => [store.id, store.name] as const),
  ]);
  const selected = targets.find(target => target.id === destination);
  const ready = Boolean(selected?.enabled && !fileNeedsStop &&
    vm.configurationRevision && !vm.stale && !vm.systemDiskUnavailable && host.status === "reachable");
  const current = history?.find(active);
  const base = history?.find(job => (fileSource ? job.request.destinationStoreId === destination :
    job.request.destinationPoolGuid === destination && job.request.sourcePoolGuid === vm.systemDiskZfsPoolGuid) &&
    (job.status === "completed" || job.errorCode === "vm_replication_base"));

  useEffect(() => {
    let disposed = false;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function refresh() {
      const version = historyVersion.current;
      try {
        const jobs = await api<LocalReplicationJob[]>(path, "GET", undefined, undefined, { signal: controller.signal });
        if (!disposed && historyVersion.current === version) {
          setHistory(jobs);
          setHistoryError(undefined);
        }
      } catch (error) {
        if (!disposed) setHistoryError(error);
      } finally {
        if (!disposed) timer = setTimeout(refresh, 5000);
      }
    }
    void refresh();
    return () => { disposed = true; controller.abort(); clearTimeout(timer); };
  }, [path]);

  async function send(request: Request) {
    if (!csrf || busy.current) return;
    busy.current = true;
    setPending(true);
    setFailure(undefined);
    try {
      const job = await api<LocalReplicationJob>(path, "POST", request, csrf);
      historyVersion.current++;
      setHistory(previous => [job, ...(previous ?? []).filter(entry => entry.id !== job.id)].slice(0, 20));
      setRepeat(undefined);
      setNewReplica(false);
    } catch (error) {
      setFailure(error);
      setRepeat(!(error instanceof RequestError) || error.status >= 500 ? request : undefined);
    } finally {
      busy.current = false;
      setPending(false);
    }
  }

  async function resume(job: LocalReplicationJob) {
    if (!csrf || busy.current) return;
    busy.current = true;
    setPending(true);
    setFailure(undefined);
    try {
      await api("/jobs/" + job.id + "/resume-local-replication", "POST", undefined, csrf);
      historyVersion.current++;
      setHistory(previous => previous?.map(entry => entry.id === job.id ? { ...entry, status: "queued", errorCode: undefined } : entry));
    } catch (error) {
      setFailure(error);
    } finally {
      busy.current = false;
      setPending(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!ready || !vm.configurationRevision || current || repeat || !history || pending) return;
    const target = fileSource ? { destinationStoreId: destination } : { destinationPoolGuid: destination };
    void send({ id: crypto.randomUUID(), revision: vm.configurationRevision, ...target, live: live || undefined,
      newReplica: newReplica ? true : undefined });
  }

  const locale = t("da-DK", "en-GB");
  const number = new Intl.NumberFormat(locale);
  const destinationLabel = fileSource ? t("Mållager", "Destination datastore") : t("Målpulje", "Destination pool");
  function destinationName(job: LocalReplicationJob) {
    const store = job.request.destinationStoreId;
    return store ? stores.find(item => item.id === store)?.name ?? store :
      pools.find(pool => pool.guid === job.request.destinationPoolGuid)?.name ?? job.request.destinationPoolGuid;
  }
  const status = (job: LocalReplicationJob) => {
    if (job.status === "completed") return t("Fuldført", "Completed");
    if (job.status === "recovery_required") return t("Afventer genoptagelse", "Awaiting recovery");
    if (job.status === "failed") return t("Fejlet", "Failed");
    if (job.status === "retrying") return t("Prøver igen", "Retrying");
    if (job.phase === "vm_replication_on_host" || job.status === "running") return t("Kopierer på værten", "Copying on host");
    return t("I kø", "Queued");
  };
  return <section className="detail-vm-tools vm-local-replication" aria-label={t("Lokal replikering", "Local replication")}>
    <h3>{t("Lokal replikering", "Local replication")}</h3>
    <form className="installation-confirmation" onSubmit={submit}>
      <label>{destinationLabel}
        <select value={destination} onChange={event => {
          setDestination(event.currentTarget.value);
          setNewReplica(false);
          setFailure(undefined);
        }} disabled={pending || Boolean(current || repeat)} required>
          <option value="">{fileSource ? t("Vælg lokalt lager", "Choose local datastore") : t("Vælg OpenZFS-pulje", "Choose OpenZFS pool")}</option>
          {targets.map(target => <option key={target.id} value={target.id} disabled={!target.enabled}>{target.name}</option>)}
        </select>
      </label>
      {fileNeedsStop && <p className="field-note">{t("Luk VM’en ned før replikering.", "Shut down the VM before replicating.")}</p>}
      {!targets.some(target => target.enabled) &&
        <p className="field-note">{fileSource ? t("Vælg et skrivbart lokalt lager med plads uden VM’ens diske.", "Choose a writable local datastore with free space that holds none of this VM’s disks.") :
          t("Tilslut en anden skrivbar OpenZFS-pulje på værten.", "Connect a separate writable OpenZFS pool on this host.")}</p>}
      {base && <label><input type="checkbox" checked={newReplica} disabled={pending || Boolean(current || repeat)}
        onChange={event => setNewReplica(event.currentTarget.checked)} />
        {t("Start en ny fuld replika", "Start a new full replica")}
      </label>}
      {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
      {repeat ? <button type="button" className="primary" disabled={!csrf || pending} onClick={() => void send(repeat)}>
        {t("Send samme opgave igen", "Resend the same job")}
      </button> : <button className="primary" type="submit" disabled={!csrf || pending || !history || !ready || Boolean(current)}>
        {live ? t("Replikér under drift", "Replicate while running") : fileSource ?
          t("Replikér VM-diske", "Replicate VM disks") : t("Replikér systemdisk", "Replicate system disk")}
      </button>}
    </form>
    {historyError != null && <p className="error" role="alert">{errorText(historyError, t)}</p>}
    {Boolean(history?.length) && <div className="table-scroll"><table>
      <thead><tr><th>{destinationLabel}</th><th>{t("Status", "Status")}</th>
        <th>{t("Kildetidspunkt", "Source time")}</th><th>{t("Skrevet eller sendt", "Written or sent")}</th><th>{t("Opgave", "Job")}</th></tr></thead>
      <tbody>{history?.map(job => <tr key={job.id}>
        <td>{destinationName(job)}</td>
        <td><span>{status(job)}</span>{job.request.live && <small className="field-note"> {t("Under drift", "Live")}</small>}
          {job.errorCode && <small className="field-note"> {errorText(new RequestError(409, job.errorCode), t)}</small>}</td>
        <td>{job.result ? new Date(job.result.capturedAt).toLocaleString(locale) : "—"}</td>
        <td>{job.result ? job.result.reused ? t("Punkt genbrugt", "Point reused") :
          number.format("chunkWrittenBytes" in job.result ? job.result.chunkWrittenBytes : job.result.streamBytes) + " B" : "—"}</td>
        <td><div className="vm-power-actions">
          {onJob && <button className="secondary" type="button" onClick={() => onJob(job.id)}>{t("Åbn opgave", "Open job")}</button>}
          {job.status === "recovery_required" && <button className="secondary" type="button"
            disabled={!csrf || pending} onClick={() => void resume(job)}>{t("Genoptag", "Resume")}</button>}
        </div></td>
      </tr>)}</tbody>
    </table></div>}
    <VMLocalReplicationPlans path={vmPath + "/local-replication-plans"} targets={targets} fileSource={fileSource} liveAvailable={liveAvailable}
      names={planNames} csrf={csrf} t={t} onJob={onJob} />
  </section>;
}
