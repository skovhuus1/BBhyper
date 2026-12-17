import { StudioBoard } from "./studio-board";
import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Resource, type VMDataDiskConnection, type VMDataDiskRemoval, type VMDataDiskTransfer, type VMEditJob } from "./api";
import { errorText, type Translate } from "./i18n";
import { VMDiskResize } from "./vm-disk-resize";
import { diskSnapshotText, vmDiskLocations } from "./vm-disk-locations";
import { VMStorageMove } from "./vm-storage-move";
import { useVMBackupTracking, VMBackupTrackingReset } from "./vm-backup-tracking";

type DiskChange = { controller: boolean } | { diskGiB: number; storageId?: string } |
  { connection: VMDataDiskConnection } | { transfer: VMDataDiskTransfer } | { removal: VMDataDiskRemoval };
type DiskRequest = { id: string; revision: string } & DiskChange;

export function VMDataDisks({ vm, host, hostVMs, csrf, canAllocate, canDeleteDisk, moveCSRF, resizeCSRF, backupResetCSRF, selectedDiskId, t, onQueued }: {
  vm: Resource;
  host?: Host;
  hostVMs: Resource[];
  csrf?: string;
  canAllocate: boolean;
  canDeleteDisk: boolean;
  moveCSRF?: string;
  resizeCSRF?: string;
  backupResetCSRF?: string;
  selectedDiskId?: string;
  t: Translate;
  onQueued: (jobId: string) => void;
}) {
  const sizeHint = useId();
  const tracking = useVMBackupTracking(vm, host);
  const heading = useId();
  const selectedRow = useRef<HTMLTableRowElement>(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [repeat, setRepeat] = useState<DiskRequest>();
  const [storageId, setStorageId] = useState("");
  const [movingDisk, setMovingDisk] = useState<string>();
  const [resizingDisk, setResizingDisk] = useState<string>();
  const [removalTarget, setRemovalTarget] = useState<{ diskId: string; revision: string }>();
  const [confirmName, setConfirmName] = useState("");
  const [sourceDisk, setSourceDisk] = useState<{value:string;revision:string}>();
  const disks = vm.dataDisks ?? [];
  const stores = host?.capabilities.vmDataStores ?? [];
  const storageAvailable = !storageId || stores.some(store => store.id === storageId);
  const revision = vm.configurationRevision;
  const stopped = vm.status === "stopped" || vm.status === "failed";
  const running = vm.status === "running" && !vm.paused;
  const supported = host?.capabilities.vmDataDisks === true;
  const canEdit = Boolean(csrf && revision && supported && host?.status === "reachable" && !vm.stale);
  const canMove = Boolean(moveCSRF && revision && host?.capabilities.vmFileStorageMove &&
    host?.status === "reachable" && !vm.stale && !vm.clustered && (running || stopped));
  const installationReady = !vm.ubuntuInstallPhase || vm.ubuntuInstallPhase === "verified";
  const canChangeConnection = canEdit && canAllocate && installationReady && !vm.clustered &&
    host?.capabilities.vmDataDiskConnection === true && disks.length > 0;
  const canResize = Boolean(resizeCSRF && revision && host?.capabilities.vmDataDiskResize && host.status === "reachable" &&
    !vm.stale && !vm.clustered && installationReady && (running || stopped));
  const diskToResize = disks.find(disk => disk.id === resizingDisk && !disk.snapshotDependencies?.snapshots);
  const diskToMove = disks.find(disk => disk.id === movingDisk && !(running && disk.snapshotDependencies?.snapshots));
  const diskToRemove = disks.find(disk => disk.id === removalTarget?.diskId);
  const showRemoval = canEdit && canDeleteDisk && !vm.clustered && host?.capabilities.vmDataDiskRemoval === true;
  const mayRemove = showRemoval && stopped && !vm.protection?.delete;
  const removalCurrent = mayRemove && diskToRemove?.disconnected && !diskToRemove.attached &&
    !diskToRemove.snapshotDependencies?.snapshots && removalTarget?.revision === revision;
  const showActions = (canMove || canResize || showRemoval) && disks.length > 0 || canChangeConnection && stopped;
  const canAdd = canEdit && canAllocate && !vm.clustered && disks.length < 8 && installationReady &&
    (stopped || running && vm.dataDiskController);
  const canTransfer = canEdit && Boolean(moveCSRF) && stopped && !vm.clustered && disks.length < 8 &&
    installationReady && host?.capabilities.vmDataDiskTransfer === true;
  const transferChoices = canTransfer ? hostVMs.flatMap(source => {
    if (source.externalId === vm.externalId || source.hostId !== vm.hostId || source.stale || source.clustered ||
      source.status !== "stopped" && source.status !== "failed" ||
      source.ubuntuInstallPhase && source.ubuntuInstallPhase !== "verified") return [];
    const sourceRevision = source.configurationRevision;
    if (!sourceRevision) return [];
    return (source.dataDisks ?? []).filter(disk => disk.disconnected && !disk.attached).map(disk => ({
      value: source.externalId + "/" + disk.id,
      source,
      disk,
      transfer: { sourceVmId: source.externalId, sourceRevision, diskId: disk.id },
    }));
  }) : [];
  const transfer = transferChoices.find(choice => choice.value === sourceDisk?.value &&
    choice.transfer.sourceRevision===sourceDisk.revision)?.transfer;
  function selectTransfer(value:string){
    const choice=transferChoices.find(c=>c.value===value);
    setSourceDisk(choice?{value,revision:choice.transfer.sourceRevision}:undefined);
  }
  const diskLocations = vmDiskLocations(vm, host, t);
  const number = new Intl.NumberFormat(t("da-DK", "en-GB"), { maximumFractionDigits: 2 });
  const size = (bytes?: number) => bytes == null ? "—" : number.format(bytes / 2 ** 30) + " GiB";

  useEffect(() => {
    selectedRow.current?.focus({ preventScroll: true });
    selectedRow.current?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [selectedDiskId]);

  function request(change: DiskChange) {
    if (!revision) return;
    void send({ id: crypto.randomUUID(), revision, ...change });
  }

  async function send(input: DiskRequest) {
    if (!csrf || busy || !canEdit || ("removal" in input && !showRemoval)) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>("/hosts/" + vm.hostId + "/vms/" + vm.externalId + "/data-disks", "PATCH", input, csrf);
      setRepeat(undefined);
      setRemovalTarget(undefined);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      setRepeat(!(error instanceof RequestError) || error.status >= 500 ? input : undefined);
    } finally {
      setBusy(false);
    }
  }

  function remove(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!removalTarget || !removalCurrent || confirmName !== vm.name || busy || repeat) return;
    void send({ id: crypto.randomUUID(), revision: removalTarget.revision,
      removal: { diskId: removalTarget.diskId, confirmName } });
  }

  function add(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canAdd || busy || repeat || !storageAvailable) return;
    const diskGiB = Number(new FormData(event.currentTarget).get("dataDiskGiB"));
    if (!Number.isSafeInteger(diskGiB) || diskGiB < 1 || diskGiB > 8_589_934_591) {
      setFailure(new RequestError(400, "invalid_vm_edit"));
      return;
    }
    request({ diskGiB, storageId: storageId || undefined });
  }

  return <section className="vm-settings-section vm-data-disks" aria-labelledby={heading}>
    <h4 id={heading}>{t("Virtuelle diske", "Virtual disks")}</h4>
    <div className="table-wrap">
      <table className="resource-table vm-disk-table" aria-labelledby={heading}>
        <thead><tr>
          <th scope="col">{t("Disk", "Disk")}</th>
          <th scope="col">{t("Kapacitet", "Capacity")}</th>
          <th scope="col">{t("Format", "Format")}</th>
          <th scope="col">{t("Lager", "Storage")}</th>
          <th scope="col">{t("Bagvedliggende diske", "Backing disks")}</th>
          <th scope="col">Status</th>
          {showActions && <th scope="col">{t("Handlinger", "Actions")}</th>}
        </tr></thead>
        <tbody>{diskLocations.map(disk => {
          const dataDisk = disks.find(data => data.id === disk.id);
          const internalSnapshots = disk.format === "QCOW2" && Boolean(disk.snapshotDependencies?.snapshots);
          const snapshotsBlockChange = t("Disken har interne snapshots", "The disk has internal snapshots");
          return <tr key={disk.id} data-selected={disk.id === selectedDiskId || undefined}
            ref={disk.id === selectedDiskId ? selectedRow : undefined} tabIndex={disk.id === selectedDiskId ? -1 : undefined}>
            <th scope="row">{disk.name}</th>
            <td><span>{size(disk.virtualBytes)}</span>
              {disk.allocatedBytes !== undefined && <small>{size(disk.allocatedBytes)} {t("optaget", "allocated")}</small>}
              <small>CBT · {tracking.diskStatus(disk.id, disk.id === vm.externalId, t)}</small>
              <VMBackupTrackingReset key={vm.configurationRevision} tracking={tracking}
                diskId={disk.id === vm.externalId ? "" : disk.id} diskName={disk.name} csrf={backupResetCSRF} t={t} />
            </td>
            <td>{disk.format}<small>{diskSnapshotText(disk, t)}</small></td>
            <td><span>{disk.storage}</span>{disk.device && <small><code>{disk.device}</code></small>}</td>
            <td>{disk.disks.length > 0 ? disk.disks.map(device => <code key={device}>{device}</code>) :
              <span className="field-note">{t("Ukendt", "Unknown")}</span>}</td>
            <td>{disk.status}</td>
            {showActions && <td><div className="vm-data-disk-row-actions">
              {dataDisk && canMove && (stopped || dataDisk.attached && !dataDisk.disconnected) &&
                <button type="button" className="secondary" aria-expanded={movingDisk === disk.id}
                  disabled={running && internalSnapshots} title={running && internalSnapshots ?
                    t("Stop VM’en før flytning af en disk med interne snapshots", "Stop the VM before moving a disk with internal snapshots") : undefined}
                  onClick={() => {
                    setResizingDisk(undefined);
                    setRemovalTarget(undefined);
                    setMovingDisk(movingDisk === disk.id ? undefined : disk.id);
                  }}>
                  {running ? t("Flyt under drift", "Move live") : t("Flyt disk", "Move disk")}
                </button>}
              {dataDisk && canResize && (stopped || dataDisk.attached && !dataDisk.disconnected) &&
                <button type="button" className="secondary" aria-expanded={resizingDisk === disk.id}
                  disabled={internalSnapshots} title={internalSnapshots ? snapshotsBlockChange : undefined}
                  aria-label={t("Udvid datadisk", "Extend data disk") + " " + dataDisk.slot}
                  onClick={() => {
                    setMovingDisk(undefined);
                    setRemovalTarget(undefined);
                    setResizingDisk(resizingDisk === disk.id ? undefined : disk.id);
                  }}>{t("Udvid", "Extend")}</button>}
              {dataDisk && canChangeConnection && stopped &&
                <button type="button" className="secondary" disabled={busy || Boolean(repeat)}
                  onClick={() => {
                    setMovingDisk(undefined);
                    setResizingDisk(undefined);
                    setRemovalTarget(undefined);
                    request({ connection: { diskId: dataDisk.id, action: dataDisk.disconnected ? "connect" : "disconnect" } });
                  }}>
                  {dataDisk.disconnected ? t("Tilslut igen", "Reconnect") : t("Frakobl", "Disconnect")}
                </button>}
              {dataDisk && showRemoval && <button type="button" className="secondary"
                aria-label={t("Slet datadisk", "Delete data disk") + " " + dataDisk.slot}
                aria-expanded={removalTarget?.diskId === disk.id}
                disabled={!mayRemove || !dataDisk.disconnected || dataDisk.attached || internalSnapshots || busy || Boolean(repeat)}
                title={internalSnapshots ? snapshotsBlockChange :
                  vm.protection?.delete ? t("VM’en er slettebeskyttet", "The VM is protected from deletion") :
                  !stopped ? t("Stop VM’en først", "Stop the VM first") :
                    !dataDisk.disconnected ? t("Frakobl datadisken først", "Disconnect the data disk first") : undefined}
                onClick={() => {
                  if (!revision) return;
                  setResizingDisk(undefined);
                  setMovingDisk(undefined);
                  setFailure(null);
                  setConfirmName("");
                  setRemovalTarget({ diskId: dataDisk.id, revision });
                }}>{t("Slet", "Delete")}</button>}
            </div></td>}
          </tr>;
        })}</tbody>
      </table>
    </div>
    {removalTarget && diskToRemove && <form className="installation-confirmation"
      aria-label={t("Slet datadisk", "Delete data disk") + " " + diskToRemove.slot} onSubmit={remove}>
      <p className="error">{t("Dataene på denne disk slettes permanent.", "The data on this disk will be permanently deleted.")}</p>
      <p>{vm.name} · {t("Datadisk", "Data disk")} {diskToRemove.slot} · {size(diskToRemove.sizeGiB * 2 ** 30)} · {
        diskLocations.find(disk => disk.id === diskToRemove.id)?.storage
      }</p>
      <label className="vm-delete-name">{t("Skriv VM’ens navn for at bekræfte", "Enter the VM name to confirm")}
        <input value={confirmName} onChange={event => setConfirmName(event.currentTarget.value)} placeholder={vm.name}
          autoComplete="off" disabled={busy || Boolean(repeat)} required />
      </label>
      {!removalCurrent && !repeat && <p className="error" role="alert">
        {t("Diskens eller VM’ens tilstand er ændret. Åbn handlingen igen.", "The disk or VM state changed. Reopen the deletion form.")}
      </p>}
      <div className="vm-power-actions">
        <button type="button" className="secondary" disabled={busy || Boolean(repeat)} onClick={() => setRemovalTarget(undefined)}>
          {t("Annuller", "Cancel")}
        </button>
        <button type="submit" className="primary" disabled={!removalCurrent || confirmName !== vm.name || busy || Boolean(repeat)}>
          {t("Bekræft sletning", "Confirm deletion")}
        </button>
      </div>
    </form>}
    {diskToResize && canResize && <VMDiskResize key={diskToResize.id} vm={vm} dataDisk={diskToResize} csrf={resizeCSRF} t={t}
      onClose={() => setResizingDisk(undefined)}
      onQueued={id => { setResizingDisk(undefined); onQueued(id); }} />}
    {diskToMove && canMove && host && <VMStorageMove key={diskToMove.id + "/" + String(running)}
      dataDiskId={diskToMove.id} vm={vm} host={host} csrf={moveCSRF} t={t} initiallyOpen live={running}
      onClose={() => setMovingDisk(undefined)}
      onQueued={id => { setMovingDisk(undefined); onQueued(id); }} />}
    {disks.length === 0 && <p className="field-note">{t("Ingen ekstra datadiske", "No additional data disks")}</p>}
    {canChangeConnection && <p className="field-note">{stopped ?
      t("En frakoblet disk bliver på lageret og kan tilsluttes igen.", "A disconnected disk stays on its datastore and can be reconnected.") :
      t("Stop VM’en for at frakoble en datadisk eller tilslutte den igen.", "Stop the VM to disconnect or reconnect a data disk.")}</p>}
    {canEdit && canAllocate && (vm.clustered ? <p className="field-note">
      {t("Lokale datadiske kan tilføjes til VM’er med lokalt ejerskab.", "Local data disks can be added to VMs with local ownership.")}
    </p> : running && !vm.dataDiskController ? <p className="field-note">
      {t("Stop VM’en for at klargøre live-tilslutning eller tilføje en datadisk.", "Stop the VM to prepare live attachment or add a data disk.")}
    </p> : disks.length === 8 ? <p className="field-note">{t("Alle otte diskpladser er i brug.", "All eight disk slots are in use.")}</p> : null)}
    {canEdit && stopped && !vm.clustered && installationReady && disks.length === 0 && !repeat &&
      <div className="vm-data-disk-toolbar">
        <button type="button" className="secondary" disabled={busy}
          onClick={() => request({ controller: !vm.dataDiskController })}>
          {vm.dataDiskController ? t("Fjern klargøring", "Remove preparation") : t("Klargør live-tilslutning", "Prepare live attachment")}
        </button>
        {vm.dataDiskController && <small className="field-note">
          {t("Datadiske kan tilsluttes efter næste opstart.", "Data disks can be attached after the next boot.")}
        </small>}
      </div>}
    {canAdd && !repeat && <form className="vm-memory-target" onSubmit={add}>
      <label>{t("Datadiskens kapacitet (GiB)", "Data disk capacity (GiB)")}
        <input type="number" name="dataDiskGiB" defaultValue="16" min={1} max={8_589_934_591}
          step={1} required disabled={busy} aria-describedby={sizeHint} />
      </label>
      {(stores.length > 0 || storageId) && <label>{t("Lager til datadisk", "Data disk storage")}
        <select value={storageId} onChange={event => {
          setStorageId(event.currentTarget.value);
          setFailure(null);
        }} disabled={busy}>
          <option value="">{t("Lokalt værtslager", "Local host storage")}</option>
          {stores.map(store => <option key={store.id} value={store.id}>
            {store.name} · {size(store.freeBytes)} {t("ledig", "free")}
          </option>)}
          {!storageAvailable && <option value={storageId} disabled>{t("Valgt lager er utilgængeligt", "Selected storage is unavailable")}</option>}
        </select>
      </label>}
      <button type="submit" className="secondary" disabled={busy || !storageAvailable}>{t("Tilføj datadisk", "Add data disk")}</button>
      <small id={sizeHint} className="field-note">
        {running ? t("BBHyper tilslutter disken, mens VM’en kører.", "BBHyper attaches the disk while the VM runs.") :
          t("Disken tilsluttes ved næste opstart.", "The disk attaches at the next boot.")}
      </small>
    </form>}
    {canTransfer && !repeat && <details className="vm-data-disk-transfer">
      <summary>{t("Tilslut eksisterende disk", "Attach existing disk")}</summary>
      {transferChoices.length === 0 ? <p className="field-note">
        {t("Frakobl først en datadisk på en anden stoppet VM på denne vært.", "First disconnect a data disk from another stopped VM on this host.")}
      </p> : <form className="vm-memory-target" onSubmit={event => {
        event.preventDefault();
        if (transfer && !busy) request({ transfer });
      }}>
        <div className="full">
          <StudioBoard label={t("Flyt frakoblet disk","Move disconnected disk")} t={t} disabled={busy}
            cards={transferChoices.map(c=>({id:JSON.stringify([c.value,c.transfer.sourceRevision]),title:c.source.name,
              note:t("Datadisk ","Data disk ")+c.disk.slot+" · "+size(c.disk.sizeGiB*2**30)}))}
            targets={[{id:vm.id,title:vm.name,note:t("Modtager","Destination")}]}
            move={key=>{
              const source=transferChoices.find(c=>JSON.stringify([c.value,c.transfer.sourceRevision])===key);
              if(source&&!busy)selectTransfer(source.value);
            }}/>
          {sourceDisk&&!transfer&&<p role="status">{t("Kilden er ændret. Vælg disk igen.","Source changed. Select the disk again.")}</p>}
        </div>
        <label>{t("Kilde-VM og disk", "Source VM and disk")}
          <select value={transfer ? sourceDisk?.value??"" : ""} onChange={event => selectTransfer(event.currentTarget.value)} disabled={busy} required>
            <option value="">{t("Vælg en frakoblet datadisk", "Select a disconnected data disk")}</option>
            {transferChoices.map(choice => <option key={choice.value} value={choice.value}>
              {choice.source.name} · {t("Datadisk", "Data disk")} {choice.disk.slot} · {size(choice.disk.sizeGiB * 2 ** 30)} · {
                choice.disk.storageId ? stores.find(store => store.id === choice.disk.storageId)?.name ??
                  t("Monteret lager", "Mounted storage") : t("Lokalt værtslager", "Local host storage")
              }
            </option>)}
          </select>
        </label>
        <button type="submit" className="secondary" disabled={busy || !transfer}>
          {t("Overdrag og tilslut", "Transfer and attach")}
        </button>
        <small className="field-note">
          {t("Disken flyttes fra kilde-VM’en til denne VM og bliver på sit nuværende lager.", "The disk moves from the source VM to this VM and stays on its current datastore.")}
        </small>
      </form>}
    </details>}
    {repeat && <div className="vm-data-disk-toolbar">
      <button type="button" className="secondary" disabled={busy || !canEdit} onClick={() => void send(repeat)}>
        {t("Prøv samme anmodning igen", "Retry the same request")}
      </button>
    </div>}
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
  </section>;
}
