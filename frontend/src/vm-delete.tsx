import { useState, type FormEvent } from "react";
import { api, RequestError, type Resource, type VMDeleteJob } from "./api";
import { errorText, type Translate } from "./i18n";

type Confirmation = { revision: string; name: string };
type DiskPolicy = VMDeleteJob["request"]["diskPolicy"];
type Submission = { id: string; revision: string; confirmName: string; diskPolicy: DiskPolicy };

export function VMDelete({ vm, csrf, t, canDeleteDisk, onQueued }: {
  vm: Resource;
  csrf?: string;
  t: Translate;
  canDeleteDisk: boolean;
  onQueued: (jobId: string) => void;
}) {
  const [confirmation,setConfirmation] = useState<Confirmation>();
  const [policy,setPolicy] = useState<DiskPolicy | "">("");
  const [name,setName] = useState("");
  const [repeat,setRepeat] = useState<Submission>();
  const [busy,setBusy] = useState(false);
  const [failure,setFailure] = useState<unknown>(null);
  const hasDataDisks = Boolean(vm.dataDisks?.length);
  const stopped = !vm.stale && vm.status === "stopped";
  const obsolete = confirmation !== undefined && vm.configurationRevision !== confirmation.revision;

  function show() {
    if (!vm.configurationRevision) return;
    setConfirmation({revision: vm.configurationRevision, name: vm.name});
    setPolicy("");
    setName("");
    setFailure(null);
    setRepeat(undefined);
  }

  async function send(request: Submission) {
    if (!csrf || busy) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMDeleteJob>("/hosts/" + vm.hostId + "/vms/" + vm.externalId, "DELETE", request, csrf);
      setConfirmation(undefined);
      setRepeat(undefined);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      if (!(error instanceof RequestError) || error.status >= 500) setRepeat(request);
      else setRepeat(undefined);
    } finally {
      setBusy(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!confirmation || !policy || (policy === "delete" && !canDeleteDisk) ||
      obsolete || !stopped || name !== confirmation.name || repeat) return;
    void send({id: crypto.randomUUID(), revision: confirmation.revision, confirmName: name, diskPolicy: policy});
  }

  return <section className="vm-delete-controls" aria-label={t("Sletning af VM", "VM deletion")}>
    {vm.protection?.delete ? <p className="field-note">{errorText(new RequestError(409,"vm_delete_protected"),t)}</p> :
    confirmation ? <form className="installation-confirmation" onSubmit={submit}>
      <fieldset className="vm-delete-choices" disabled={busy || Boolean(repeat)}>
        <legend>{hasDataDisks ? t("VM-diske", "VM disks") : t("Systemdisk", "System disk")}</legend>
        <label><input type="radio" name="diskPolicy" value="keep" checked={policy === "keep"} onChange={() => setPolicy("keep")} />
          {hasDataDisks ? t("Behold systemdisken og datadiskene", "Keep the system disk and data disks") :
            t("Behold systemdisken", "Keep the system disk")}
        </label>
        {canDeleteDisk && <label><input type="radio" name="diskPolicy" value="delete" checked={policy === "delete"} onChange={() => setPolicy("delete")} />
          {hasDataDisks ? t("Slet systemdisk, datadiske og lokal VM-tilstand", "Delete the system disk, data disks and local VM state") :
            t("Slet systemdisken og lokal VM-tilstand", "Delete the system disk and local VM state")}
        </label>}
      </fieldset>
      {policy === "delete" && <p className="error">{t("Diskdata slettes permanent.", "Disk data will be permanently deleted.")}</p>}
      {vm.isoTemporary && <p>{t(
        "Sletningen afslutter installationen. Et midlertidigt katalogmedie kan blive ryddet, når det ikke længere bruges.",
        "Deletion ends the installation. Temporary catalog media may be removed when it is no longer in use.",
      )}</p>}
      <label className="vm-delete-name">{t("Skriv VM’ens navn for at bekræfte", "Enter the VM name to confirm")}
        <input value={name} onChange={event => setName(event.target.value)} placeholder={confirmation.name}
          autoComplete="off" disabled={busy || Boolean(repeat)} required />
      </label>
      {(obsolete || !stopped) && !repeat && <p className="error" role="alert">
        {t("VM’ens tilstand eller konfiguration er ændret. Åbn sletningen igen.", "The VM state or configuration changed. Open the deletion form again.")}
      </p>}
      {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
      <div className="vm-power-actions">
        <button type="button" className="secondary" disabled={busy} onClick={() => setConfirmation(undefined)}>{t("Annuller", "Cancel")}</button>
        {repeat ? <button type="button" className="primary" disabled={!csrf || busy} onClick={() => void send(repeat)}>
          {t("Prøv samme anmodning igen", "Retry the same request")}
        </button> : <button type="submit" className="primary" disabled={!csrf || busy || obsolete || !stopped || !policy || name !== confirmation.name}>
          {t("Bekræft sletning", "Confirm deletion")}
        </button>}
      </div>
    </form> : <button type="button" className="secondary" disabled={!csrf || !stopped || !vm.configurationRevision} onClick={show}>
      {t("Slet VM", "Delete VM")}
    </button>}
  </section>;
}
