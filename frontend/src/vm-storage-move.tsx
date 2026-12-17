import { useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Resource, type VMStorageMoveJob } from "./api";
import { errorText, type Translate } from "./i18n";

type Request = { id: string; revision: string; destinationPoolGuid?: string; destinationStorageId?: string; dataDiskId?: string; fileSource?: boolean };

export function VMStorageMove({ vm, host, csrf, t, onQueued, initiallyOpen, live, dataDiskId, onClose }: {
  vm: Resource;
  host: Host;
  csrf?: string;
  t: Translate;
  onQueued: (jobId: string) => void;
  initiallyOpen: boolean;
  live: boolean;
  dataDiskId?: string;
  onClose?: () => void;
}) {
  const [revision, setRevision] = useState(initiallyOpen ? vm.configurationRevision : undefined);
  const [repeat, setRepeat] = useState<Request>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const dataDisk = vm.dataDisks?.find(disk => disk.id === dataDiskId);
  const sourcePoolId = dataDiskId ? undefined : vm.systemDiskZfsPoolGuid;
  const sourceStoreId = dataDiskId ? dataDisk?.storageId : vm.systemDiskStorageId;
  const stores = host.capabilities.vmDataStores ?? [];
  const pools = host.capabilities.zfs?.pools ?? [];
  const automatic = Boolean(sourcePoolId && (live ? host.capabilities.vmStorageLiveMove : host.capabilities.vmStorageMove));
  const allowFile = host.capabilities.vmFileStorageMove && !vm.clustered &&
    (!sourcePoolId || host.capabilities.vmMixedStorageMove && !vm.storagePolicy);
  const allowPool = !dataDiskId && (automatic || !sourcePoolId && !vm.clustered && host.capabilities.vmMixedStorageMove);
  const localDestinations = allowFile ? stores.filter(store => store.id !== sourceStoreId) : [];
  const poolDestinations = allowPool ? pools.filter(pool => pool.guid && pool.guid !== sourcePoolId) : [];
  const source = sourcePoolId ? pools.find(pool => pool.guid === sourcePoolId)?.name ?? sourcePoolId :
    stores.find(store => store.id === sourceStoreId)?.name ?? sourceStoreId ?? t("Lokalt værtslager", "Local host storage");
  const runtimeReady = live ? vm.status === "running" && !vm.paused : vm.status === "stopped" || vm.status === "failed";
  const available = !vm.stale && vm.configurationRevision && runtimeReady &&
    (dataDiskId ? dataDisk && (!live || dataDisk.attached) : !vm.systemDiskUnavailable);
  const [destination, setDestination] = useState(automatic ? "automatic" : "");
  const [dragging,setDragging]=useState(false);
  const choices=[
    ...localDestinations.map(d=>({id:"local:"+d.id,name:d.name,free:d.freeBytes,ready:true})),
    ...poolDestinations.map(d=>({id:"zfs:"+d.guid,name:d.name,free:d.vmVolumeAvailableBytes,ready:d.health==="ONLINE"&&d.vmVolumeAvailableBytes!=null}))
  ];
  const planned=choices.find(c=>c.id===destination);
  const diskBytes=dataDisk?dataDisk.sizeGiB*2**30:vm.totalDisk;
  const selectedStore = localDestinations.find(store => "local:" + store.id === destination);
  const selectedPool = poolDestinations.find(pool => "zfs:" + pool.guid === destination);
  const canSubmit = destination === "automatic" && automatic || Boolean(selectedStore ||
    (selectedPool && selectedPool.health === "ONLINE" && selectedPool.vmVolumeAvailableBytes != null));
  const obsolete = revision !== undefined && vm.configurationRevision !== revision;
  const number = new Intl.NumberFormat(t("da-DK", "en-GB"), { maximumFractionDigits: 1 });
  const diskName = dataDisk ? t("Datadisk", "Data disk") + " " + dataDisk.slot : t("Systemdisk", "System disk");
  const label = live ? t("Flyt under drift", "Move live") : t("Flyt disk", "Move disk");

  async function send(request: Request) {
    if (busy || !csrf) return;
    setBusy(true);
    setFailure(null);
    try {
      const path = live ? "/live-storage-moves" : "/storage-moves";
      const job = await api<VMStorageMoveJob>("/hosts/" + host.id + "/vms/" + vm.externalId + path, "POST", request, csrf);
      setRevision(undefined);
      setRepeat(undefined);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      setRepeat(!(error instanceof RequestError) || error.status >= 500 ? request : undefined);
    } finally {
      setBusy(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!revision || obsolete || !available || repeat || !canSubmit) return;
    void send({ id: crypto.randomUUID(), revision, destinationPoolGuid: selectedPool?.guid,
      destinationStorageId: selectedStore?.id, dataDiskId, fileSource: selectedPool && !sourcePoolId ? true : undefined });
  }

  if (!revision) return <button type="button" className="secondary" disabled={!available || !csrf}
    title={!available ? live ? t("Start VM’en før liveflytning", "Start the VM before moving its disk live") :
      t("Stop VM’en før diskflytning", "Stop the VM before moving its disk") : undefined}
    onClick={() => {setRevision(vm.configurationRevision); setFailure(null);}}>{label}</button>;

  return <form className="installation-confirmation" onSubmit={submit}>
    <strong>{diskName}</strong>
    <p>{t("Kildelager", "Source storage")} · {source}</p>
    {choices.length>0&&<div className="studio-transfer">
      <span draggable={Boolean(!busy&&!repeat&&available&&!obsolete)} onDragStart={e=>{
        e.dataTransfer.setData("application/x-bbh-disk",vm.id+"/"+(dataDiskId??"system"));
        e.dataTransfer.effectAllowed="move";setDragging(true)
      }} onDragEnd={()=>setDragging(false)}>{diskName} · {source}</span>
      <span aria-hidden="true">→</span>
      <div>{choices.map(c=><button type="button" className="secondary" key={c.id}
        disabled={busy||!!repeat||!available||!!obsolete||!c.ready} aria-pressed={destination===c.id}
        onDragOver={e=>{if(dragging&&c.ready)e.preventDefault()}}
        onDrop={e=>{
          e.preventDefault();setDragging(false);
          if(!busy&&!repeat&&available&&!obsolete&&c.ready&&dragging&&e.dataTransfer.getData("application/x-bbh-disk")===vm.id+"/"+(dataDiskId??"system")){
            setDestination(c.id);setFailure(null);
          }
        }} onClick={()=>{setDestination(c.id);setFailure(null)}}>
          {c.name} · {c.free==null?"—":number.format(c.free/2**30)+" GiB "+t("ledig","free")}
      </button>)}</div>
      {planned?.free!=null&&diskBytes!=null&&<div role="status">
        {t("Ledig plads ved fuld allokering","Free space at full allocation")} · {number.format(planned.free/2**30)} → {number.format((planned.free-diskBytes)/2**30)} GiB
        <small>{t("Skøn uden metadata og snapshots. Flytningen starter først ved bekræftelse.","Estimate excluding metadata and snapshots. Moving starts only after confirmation.")}</small>
      </div>}
    </div>}
    <label>{t("Mållager", "Destination storage")}
      <select value={destination} onChange={event => {
        setDestination(event.currentTarget.value);
        setFailure(null);
      }} disabled={busy || Boolean(repeat)} required>
        <option value="">{t("Vælg lager", "Choose storage")}</option>
        {automatic && <option value="automatic">
          {t("Vælg OpenZFS-pulje efter lagerpolitik og plads", "Select an OpenZFS pool by storage policy and capacity")}
        </option>}
        {destination && !selectedStore && !selectedPool && !(destination === "automatic" && automatic) &&
          <option value={destination}>{t("Valgt lager er utilgængeligt", "Selected storage is unavailable")}</option>}
        {localDestinations.length > 0 && <optgroup label={t("Lokale lagre · QCOW2", "Local datastores · QCOW2")}>
          {localDestinations.map(store => <option key={store.id} value={"local:" + store.id}>
            {store.name} · {number.format(store.freeBytes / 2 ** 30)} GiB {t("ledig", "free")}
          </option>)}
        </optgroup>}
        {poolDestinations.length > 0 && <optgroup label="OpenZFS">
          {poolDestinations.map(pool => <option key={pool.guid} value={"zfs:" + pool.guid}
            disabled={pool.health !== "ONLINE" || pool.vmVolumeAvailableBytes == null}>
            {pool.name}{pool.vmVolumeAvailableBytes === undefined ? " · " + pool.health :
              " · " + number.format(pool.vmVolumeAvailableBytes / 2 ** 30) + " GiB " + t("ledig", "free")}
            {pool.backingDisks?.length ? " · " + pool.backingDisks.join(", ") : ""}
          </option>)}
        </optgroup>}
      </select>
    </label>
    {!automatic && !localDestinations.length && !poolDestinations.length && <p className="field-note">
      {t("Tilslut et kompatibelt mållager for at flytte disken.", "Connect a compatible destination datastore to move this disk.")}
    </p>}
    <p>{live ? t("VM’en kører under kopieringen. Diskvalget skiftes under en kort pause.",
      "The VM runs during copying. It pauses briefly while the disk changes.") :
      t("Flytningen sættes på pause, hvis der mangler ledig plads.", "The move pauses if there is not enough free space.")}</p>
    {(obsolete || !available) && !repeat &&
      <p className="error" role="alert">{t("Genåbn handlingen fra den opdaterede VM-visning.", "Reopen the action from the updated VM view.")}</p>}
    {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
    <div className="vm-power-actions">
      <button type="button" className="secondary" disabled={busy}
        onClick={() => { setRevision(undefined); setRepeat(undefined); onClose?.(); }}>{t("Luk", "Close")}</button>
      {repeat ? <button type="button" className="primary" disabled={!csrf || busy} onClick={() => void send(repeat)}>
        {t("Send samme opgave igen", "Resend the same job")}
      </button> : <button type="submit" className="primary" disabled={!csrf || busy || obsolete || !available || !canSubmit}>{label}</button>}
    </div>
  </form>;
}
