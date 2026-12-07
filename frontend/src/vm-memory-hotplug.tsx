import { useId, useState, type FormEvent } from "react";
import { api, RequestError, type Resource, type VMEditJob } from "./api";
import { errorText, type Translate } from "./i18n";

const incrementMiB = 128;
type MemoryRequest = { id: string; revision: string } & ({ capacityMiB: number } | { memoryMiB: number });

export function VMMemoryHotplug({ vm, csrf, t, onQueued }: {
  vm: Resource;
  csrf: string;
  t: Translate;
  onQueued: (jobId: string) => void;
}) {
  const hint = useId();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [repeat, setRepeat] = useState<MemoryRequest>();
  const configured = (vm.totalMemory ?? 0) / 2 ** 20;
  const capacity = vm.memoryHotplug?.capacityMiB ?? 0;
  const noSlots = vm.memoryHotplug?.dimmsMiB?.every(dimm => dimm > 0) ?? false;
  const revision = vm.configurationRevision;
  if (!configured || !revision) return null;
  const stopped = vm.status === "stopped" || vm.status === "failed";
  const running = vm.status === "running" && !vm.paused;
  if (!stopped && !running) return null;

  if (running && !capacity) return <p className="field-note">
    {t("Stop VM’en for at klargøre udvidelse af RAM under drift.", "Stop the VM to prepare live RAM expansion.")}
  </p>;
  if (running && vm.installedMemoryMiB !== configured) return <p className="field-note" role="status">
    {t("Værten har endnu ikke bekræftet den indstillede RAM. Se status under Opgaver.", "The host has yet to confirm the configured RAM. Check Tasks for the status.")}
  </p>;
  if (running && (noSlots || capacity === configured)) return <p className="field-note">
    {t("Stop VM’en for at justere loftet eller klargøre flere RAM-pladser.", "Stop the VM to adjust the limit or prepare more RAM slots.")}
  </p>;

  async function send(input: MemoryRequest) {
    if (busy) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>("/hosts/" + vm.hostId + "/vms/" + vm.externalId + "/memory-hotplug", "PATCH", input, csrf);
      setRepeat(undefined);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      setRepeat(!(error instanceof RequestError) || error.status >= 500 ? input : undefined);
    } finally {
      setBusy(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const value = Number(new FormData(event.currentTarget).get("memoryMiB"));
    if (!revision || !Number.isSafeInteger(value) || value <= configured || (value - configured) % incrementMiB !== 0 ||
      (running && value > capacity)) {
      setFailure(new RequestError(400, "vm_memory_hotplug_capacity"));
      return;
    }
    const change = stopped ? { capacityMiB: value } : { memoryMiB: value };
    void send({ id: crypto.randomUUID(), revision, ...change });
  }

  return <form className="vm-memory-target" onSubmit={submit}>
    <label>{stopped ? t("RAM-loft efter næste opstart (MiB)", "RAM limit after next boot (MiB)") : t("Ny samlet RAM (MiB)", "New total RAM (MiB)")}
      <input type="number" name="memoryMiB" min={configured + incrementMiB} max={running ? capacity : undefined}
        step={incrementMiB} defaultValue={stopped ? Math.max(capacity, configured + incrementMiB) : configured + incrementMiB}
        required disabled={busy || Boolean(repeat)} aria-describedby={hint} />
    </label>
    {repeat ? <button type="button" className="secondary" disabled={busy} onClick={() => void send(repeat)}>
      {t("Prøv igen", "Retry")}
    </button> : <>
      <button type="submit" className="secondary" disabled={busy}>
        {stopped ? t("Gem RAM-loft", "Save RAM limit") : t("Udvid RAM", "Expand RAM")}
      </button>
      {stopped && capacity > 0 && <button type="button" className="secondary" disabled={busy}
        onClick={() => void send({ id: crypto.randomUUID(), revision, capacityMiB: 0 })}>
        {t("Slå RAM-udvidelse fra", "Disable RAM expansion")}
      </button>}
    </>}
    <small id={hint} className="field-note">{stopped
      ? t("Loftet gælder fra næste opstart. Vælg et loft i trin på 128 MiB over den nuværende RAM.",
        "The limit applies from the next boot. Choose a limit in steps of 128 MiB above current RAM.")
      : t("VM’en kører videre. Gæste-OS’et skal understøtte tilføjelse af RAM under drift.",
        "The VM keeps running. The guest OS must support adding RAM while running.")}</small>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
  </form>;
}
