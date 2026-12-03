import { useState, type FormEvent } from "react";
import { api, RequestError, type Host, type Resource, type VMStorageMoveJob } from "./api";
import { errorText, type Translate } from "./i18n";

type Request = { id: string; revision: string; destinationPoolGuid?: string };

export function VMStorageMove({ vm, host, csrf, t, onQueued, initiallyOpen, live }: {
  vm: Resource;
  host: Host;
  csrf?: string;
  t: Translate;
  onQueued: (jobId: string) => void;
  initiallyOpen: boolean;
  live: boolean;
}) {
  const [revision, setRevision] = useState(initiallyOpen ? vm.configurationRevision : undefined);
  const [repeat, setRepeat] = useState<Request>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const available = !vm.stale && vm.configurationRevision && (live ? vm.status === "running" : vm.status === "stopped" || vm.status === "failed");
  const obsolete = revision !== undefined && vm.configurationRevision !== revision;
  const pools = host.capabilities.zfs?.pools ?? [];
  const source = pools.find(pool => pool.guid === vm.systemDiskZfsPoolGuid);
  const destinations = pools.filter(pool => pool.guid && pool.guid !== vm.systemDiskZfsPoolGuid);
  const number = new Intl.NumberFormat(t("da-DK", "en-GB"), { maximumFractionDigits: 1 });
  const label = live ? t("Flyt systemdisk under drift", "Move system disk live") : t("Flyt systemdisk", "Move system disk");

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
    if (!revision || obsolete || !available || repeat) return;
    const destination = String(new FormData(event.currentTarget).get("destination") ?? "");
    if (destination && !destinations.some(pool => pool.guid === destination)) return;
    void send({ id: crypto.randomUUID(), revision, destinationPoolGuid: destination || undefined });
  }

  if (!revision) return <button type="button" className="secondary" disabled={!available || !csrf}
    title={!available ? live ? t("Start VM’en før liveflytning", "Start the VM before moving its disk live") :
      t("Stop VM’en før diskflytning", "Stop the VM before moving its disk") : undefined}
    onClick={() => {setRevision(vm.configurationRevision); setFailure(null);}}>{label}</button>;

  return <form className="installation-confirmation" onSubmit={submit}>
    <p>{t("Kildepulje", "Source pool")} {source?.name ?? vm.systemDiskZfsPoolGuid}</p>
    <label>{t("Målpulje", "Destination pool")}
      <select name="destination" disabled={busy || Boolean(repeat)}>
        <option value="">{t("Vælg automatisk efter lagerpolitik og plads", "Select automatically by storage policy and capacity")}</option>
        {destinations.map(pool => <option key={pool.guid} value={pool.guid}>
          {pool.name}{pool.vmVolumeAvailableBytes === undefined ? " · " + pool.health :
            " · " + number.format(pool.vmVolumeAvailableBytes / 2 ** 30) + " GiB " + t("ledig", "free")}
        </option>)}
      </select>
    </label>
    <p>{live ? t("VM’en kører under kopieringen. Diskvalget skiftes under en kort pause.",
      "The VM runs during copying. It pauses briefly while the disk changes.") :
      t("Flytningen sættes på pause, hvis der mangler en kompatibel pulje med ledig plads.",
        "The move pauses if no compatible pool has enough free capacity.")}</p>
    {(obsolete || !available) && !repeat &&
      <p className="error" role="alert">{t("Genåbn handlingen fra den opdaterede VM-visning.", "Reopen the action from the updated VM view.")}</p>}
    {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
    <div className="vm-power-actions">
      <button type="button" className="secondary" disabled={busy}
        onClick={() => {setRevision(undefined); setRepeat(undefined);}}>{t("Luk", "Close")}</button>
      {repeat ? <button type="button" className="primary" disabled={!csrf || busy} onClick={() => void send(repeat)}>
        {t("Send samme opgave igen", "Resend the same job")}
      </button> : <button type="submit" className="primary" disabled={!csrf || busy || obsolete || !available}>{label}</button>}
    </div>
  </form>;
}
