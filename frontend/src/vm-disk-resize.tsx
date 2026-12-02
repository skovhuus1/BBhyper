import { useState, type FormEvent } from "react";
import { api, RequestError, type Resource, type VMDiskResizeJob } from "./api";
import { errorText, type Translate } from "./i18n";

type Submission = { id: string; revision: string; diskGiB: number };

export function VMDiskResize({ vm, csrf, t, onQueued }: {
  vm: Resource;
  csrf?: string;
  t: Translate;
  onQueued: (jobId: string) => void;
}) {
  const [base, setBase] = useState<{ revision: string; diskGiB: number }>();
  const [repeat, setRepeat] = useState<Submission>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const revision = vm.configurationRevision;
  const current = (vm.totalDisk ?? 0) / 2 ** 30;
  const available = !vm.stale && vm.status === "running" && !vm.paused &&
    (!vm.ubuntuInstallPhase || vm.installationFinished);
  const obsolete = base !== undefined && revision !== base.revision;

  async function send(request: Submission) {
    if (busy || !csrf) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMDiskResizeJob>("/hosts/" + vm.hostId + "/vms/" + vm.externalId + "/disk-resize", "POST", request, csrf);
      setBase(undefined);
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
    if (!base || obsolete || !available || repeat) return;
    const diskGiB = Number(new FormData(event.currentTarget).get("diskGiB"));
    if (!Number.isSafeInteger(diskGiB) || diskGiB <= base.diskGiB) return;
    void send({ id: crypto.randomUUID(), revision: base.revision, diskGiB });
  }

  if (!base) return <button type="button" className="secondary" disabled={!available || !revision || !current || !csrf}
    onClick={() => {
      if (revision) setBase({ revision, diskGiB: current });
      setFailure(null);
    }} title={!available ? t("VM’en skal køre for at udvide systemdisken", "The VM must be running to extend its system disk") : undefined}>
    {t("Udvid systemdisk", "Extend system disk")}
  </button>;

  return <form className="installation-confirmation" onSubmit={submit}>
    <label>{t("Ny størrelse (GiB)", "New size (GiB)")}<input name="diskGiB" type="number" step={1} required
      min={Math.floor(base.diskGiB) + 1} max={2 ** 33 - 1} disabled={busy || Boolean(repeat)} /></label>
    <p>{t("Nuværende størrelse", "Current size")} {base.diskGiB.toLocaleString(t("da-DK", "en-GB"), {maximumFractionDigits: 3})} GiB. {t("Udvid derefter partitionen og filsystemet i gæsten, når det er nødvendigt.",
      "Extend the partition and file system inside the guest afterward when needed.")}</p>
    {(obsolete || !available) && !repeat && <p className="error" role="alert">{t("Genåbn handlingen fra en aktuel, kørende VM.", "Reopen the action from a current, running VM.")}</p>}
    {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
    <div className="vm-power-actions">
      <button type="button" className="secondary" disabled={busy} onClick={() => {setBase(undefined); setRepeat(undefined);}}>{t("Luk", "Close")}</button>
      {repeat ? <button type="button" className="primary" disabled={!csrf || busy} onClick={() => void send(repeat)}>{t("Send samme opgave igen", "Resend the same job")}</button> :
        <button type="submit" className="primary" disabled={!csrf || busy || obsolete || !available}>{t("Udvid systemdisk", "Extend system disk")}</button>}
    </div>
  </form>;
}
