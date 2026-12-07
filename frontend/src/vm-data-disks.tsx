import { useId, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Resource, type VMEditJob } from "./api";
import { errorText, type Translate } from "./i18n";

type DiskRequest = { id: string; revision: string } & ({ controller: boolean } | { diskGiB: number });

export function VMDataDisks({ vm, host, csrf, canAllocate, t, onQueued }: {
  vm: Resource;
  host?: Host;
  csrf?: string;
  canAllocate: boolean;
  t: Translate;
  onQueued: (jobId: string) => void;
}) {
  const sizeHint = useId();
  const heading = useId();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [repeat, setRepeat] = useState<DiskRequest>();
  const disks = vm.dataDisks ?? [];
  const revision = vm.configurationRevision;
  const stopped = vm.status === "stopped" || vm.status === "failed";
  const running = vm.status === "running" && !vm.paused;
  const supported = host?.capabilities.vmDataDisks === true;
  const canEdit = Boolean(csrf && revision && supported && host?.status === "reachable" && !vm.stale);
  const installationReady = !vm.ubuntuInstallPhase || vm.ubuntuInstallPhase === "verified";
  const canAdd = canEdit && canAllocate && !vm.clustered && disks.length < 8 && installationReady &&
    (stopped || running && vm.dataDiskController);

  if (!supported && !vm.dataDiskController && disks.length === 0) return null;

  function request(change: { controller: boolean } | { diskGiB: number }) {
    if (!revision) return;
    void send({ id: crypto.randomUUID(), revision, ...change });
  }

  async function send(input: DiskRequest) {
    if (!csrf || busy || !canEdit) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>("/hosts/" + vm.hostId + "/vms/" + vm.externalId + "/data-disks", "PATCH", input, csrf);
      setRepeat(undefined);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      setRepeat(!(error instanceof RequestError) || error.status >= 500 ? input : undefined);
    } finally {
      setBusy(false);
    }
  }

  function add(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canAdd || busy || repeat) return;
    const diskGiB = Number(new FormData(event.currentTarget).get("dataDiskGiB"));
    if (!Number.isSafeInteger(diskGiB) || diskGiB < 1 || diskGiB > 8_589_934_591) {
      setFailure(new RequestError(400, "invalid_vm_edit"));
      return;
    }
    request({ diskGiB });
  }

  return <section className="vm-settings-section vm-data-disks" aria-labelledby={heading}>
    <h4 id={heading}>{t("Datadiske", "Data disks")}</h4>
    {disks.length ? <ul className="vm-data-disks-list">
      {disks.map(disk => <li key={disk.id}>
        <strong>{t("Datadisk", "Data disk")} {disk.slot}</strong>
        <span>{disk.sizeGiB.toLocaleString(t("da-DK", "en-GB"))} GiB</span>
        <span>{vm.stale ? t("Status afventer", "Status pending") :
          disk.attached ? t("Tilsluttet", "Attached") : stopped ?
            t("Tilsluttes ved opstart", "Attaches at boot") : t("Afventer værtens bekræftelse", "Waiting for host confirmation")}</span>
      </li>)}
    </ul> : <p className="field-note">{t("Ingen datadiske", "No data disks")}</p>}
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
      <button type="submit" className="secondary" disabled={busy}>{t("Tilføj datadisk", "Add data disk")}</button>
      <small id={sizeHint} className="field-note">
        {running ? t("BBHyper tilslutter den lokale disk, mens VM’en kører.", "BBHyper attaches the local disk while the VM runs.") :
          t("Den lokale disk tilsluttes ved næste opstart.", "The local disk attaches at the next boot.")}
      </small>
    </form>}
    {repeat && <div className="vm-data-disk-toolbar">
      <button type="button" className="secondary" disabled={busy || !canEdit} onClick={() => void send(repeat)}>
        {t("Prøv samme anmodning igen", "Retry the same request")}
      </button>
    </div>}
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
  </section>;
}
