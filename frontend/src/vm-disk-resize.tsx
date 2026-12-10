import { useState, type FormEvent } from "react";
import { api, RequestError, type Resource, type VMDiskResizeJob } from "./api";
import { errorText, type Translate } from "./i18n";

type Submission = { id: string; revision: string; diskGiB: number; dataDiskId?: string };

export function VMDiskResize({ vm, dataDisk, csrf, t, onQueued, onClose }: {
  vm: Resource;
  dataDisk?: NonNullable<Resource["dataDisks"]>[number];
  csrf?: string;
  t: Translate;
  onQueued: (jobId: string) => void;
  onClose?: () => void;
}) {
  const revision = vm.configurationRevision;
  const current = dataDisk?.sizeGiB ?? (vm.totalDisk ?? 0) / 2 ** 30;
  const [base, setBase] = useState(() => dataDisk && revision ? { revision, diskGiB: current } : undefined);
  const [repeat, setRepeat] = useState<Submission>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const running = vm.status === "running" && !vm.paused;
  const stopped = vm.status === "stopped" || vm.status === "failed";
  const installationReady = !vm.ubuntuInstallPhase || (dataDisk ? vm.ubuntuInstallPhase === "verified" : vm.installationFinished);
  const available = !vm.stale && (dataDisk ? stopped || running && dataDisk.attached && !dataDisk.disconnected : running) &&
    installationReady;
  const obsolete = base !== undefined && revision !== base.revision;
  const action = dataDisk ? t("Udvid datadisk", "Extend data disk") + " " + dataDisk.slot :
    t("Udvid systemdisk", "Extend system disk");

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
    if (!Number.isSafeInteger(diskGiB) || diskGiB <= base.diskGiB || diskGiB > 2 ** 33 - 1) return;
    void send({ id: crypto.randomUUID(), revision: base.revision, diskGiB, dataDiskId: dataDisk?.id });
  }

  if (!base) return <button type="button" className="secondary" disabled={!available || !revision || !current || !csrf}
    onClick={() => {
      if (revision) setBase({ revision, diskGiB: current });
      setFailure(null);
    }} title={!available ? t("VM’en skal køre for at udvide systemdisken", "The VM must be running to extend its system disk") : undefined}>
    {action}
  </button>;

  return <form className="installation-confirmation" aria-label={action} onSubmit={submit}>
    <label>{t("Ny størrelse (GiB)", "New size (GiB)")}<input name="diskGiB" type="number" step={1} required
      min={Math.floor(base.diskGiB) + 1} max={2 ** 33 - 1} disabled={busy || Boolean(repeat)} /></label>
    <p>{t("Nuværende størrelse", "Current size")} {base.diskGiB.toLocaleString(t("da-DK", "en-GB"), {maximumFractionDigits: 3})} GiB. {t("Udvid derefter partitionen og filsystemet i gæsten, når det er nødvendigt.",
      "Extend the partition and file system inside the guest afterward when needed.")}</p>
    {(obsolete || !available) && !repeat && <p className="error" role="alert">{dataDisk ?
      t("Genåbn handlingen fra diskens aktuelle status.", "Reopen the action using the disk’s current state.") :
      t("Genåbn handlingen fra en aktuel, kørende VM.", "Reopen the action from a current, running VM.")}</p>}
    {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
    <div className="vm-power-actions">
      <button type="button" className="secondary" disabled={busy} onClick={() => {
        setBase(undefined);
        setRepeat(undefined);
        onClose?.();
      }}>{t("Luk", "Close")}</button>
      {repeat ? <button type="button" className="primary" disabled={!csrf || busy} onClick={() => void send(repeat)}>{t("Send samme opgave igen", "Resend the same job")}</button> :
        <button type="submit" className="primary" disabled={!csrf || busy || obsolete || !available}>{action}</button>}
    </div>
  </form>;
}
