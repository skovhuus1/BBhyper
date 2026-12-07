import { useId, useState, type FormEvent } from "react";
import { api, RequestError, type Resource, type VMEditJob } from "./api";
import { errorText, type Translate } from "./i18n";

type CPURequest = { id: string; revision: string } & ({ capacity: number } | { vcpus: number });

export function VMCPUHotplug({ vm, csrf, t, onQueued }: {
  vm: Resource;
  csrf: string;
  t: Translate;
  onQueued: (jobId: string) => void;
}) {
  const hint = useId();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [repeat, setRepeat] = useState<CPURequest>();
  const configured = vm.cpuCapacity;
  const capacity = vm.cpuHotplugCapacity ?? 0;
  const revision = vm.configurationRevision;
  if (!configured || !revision) return null;
  const stopped = vm.status === "stopped" || vm.status === "failed";
  const running = vm.status === "running" && !vm.paused;
  if (!stopped && !running) return null;
  if (running && capacity <= configured) {
    return <p className="field-note">{capacity
      ? t("Alle reserverede vCPU-pladser er i brug.", "All reserved vCPU slots are in use.")
      : t("Stop VM’en for at reservere vCPU-pladser til brug under drift.", "Stop the VM to reserve vCPU slots for live expansion.")}</p>;
  }

  async function send(input: CPURequest) {
    if (busy) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>("/hosts/" + vm.hostId + "/vms/" + vm.externalId + "/cpu-hotplug", "PATCH", input, csrf);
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
    const value = Number(new FormData(event.currentTarget).get("vcpuCount"));
    if (!revision || !configured || !Number.isSafeInteger(value) ||
      (stopped ? value !== 0 && value < configured : value <= configured || value > capacity)) {
      setFailure(new RequestError(400, "vm_cpu_hotplug_capacity"));
      return;
    }
    const change = stopped ? { capacity: value } : { vcpus: value };
    void send({ id: crypto.randomUUID(), revision, ...change });
  }

  return <form className="vm-memory-target" onSubmit={submit}>
    <label>{stopped ? t("Maksimalt antal vCPU ved næste start", "Maximum vCPUs at next start") : t("Nyt antal vCPU’er", "New vCPU count")}
      <input type="number" name="vcpuCount" min={stopped ? 0 : configured + 1} max={stopped ? undefined : capacity}
        defaultValue={stopped ? capacity || configured + 1 : configured + 1}
        required disabled={busy || Boolean(repeat)} aria-describedby={hint} />
    </label>
    {repeat ? <button type="button" className="secondary" disabled={busy} onClick={() => void send(repeat)}>
      {t("Prøv igen", "Retry")}
    </button> : <button type="submit" className="secondary" disabled={busy}>
      {stopped ? t("Gem vCPU-reservation", "Save vCPU reservation") : t("Tilføj vCPU’er", "Add vCPUs")}
    </button>}
    <small id={hint} className="field-note">{stopped
      ? t("Brug 0 for at slå live-udvidelse fra.", "Use 0 to disable live expansion.")
      : t("VM’en kører videre, mens værten tilføjer vCPU’er.", "The VM keeps running while the host adds vCPUs.")}</small>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
  </form>;
}
