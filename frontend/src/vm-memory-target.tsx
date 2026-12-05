import { useState, type FormEvent } from "react";
import { api, RequestError, type Resource, type VMEditJob } from "./api";
import { errorText, type Translate } from "./i18n";

type Request = { id: string; revision: string; memoryTargetMiB: number };

export function VMMemoryTarget({ vm, csrf, t, onQueued }: {
  vm: Resource;
  csrf: string;
  t: Translate;
  onQueued: (jobId: string) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [repeat, setRepeat] = useState<Request>();
  const maximum = (vm.totalMemory ?? 0) / 2 ** 20;
  const minimum = vm.memoryBalloon?.minimumMiB;
  const revision = vm.configurationRevision;
  if (!minimum || !revision) return null;
  const target = vm.memoryBalloon?.targetMiB ?? maximum;

  async function send(input: Request) {
    if (busy) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>(`/hosts/${vm.hostId}/vms/${vm.externalId}/configuration`, "PATCH", input, csrf);
      setRepeat(undefined);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      if (!(error instanceof RequestError) || error.status >= 500) setRepeat(input);
      else setRepeat(undefined);
    } finally {
      setBusy(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const memoryTargetMiB = Number(new FormData(event.currentTarget).get("memoryTarget"));
    if (!revision || !minimum || !Number.isSafeInteger(memoryTargetMiB) || memoryTargetMiB < minimum || memoryTargetMiB > maximum) {
      setFailure(new RequestError(400, "vm_memory_balloon_range"));
      return;
    }
    void send({ id: crypto.randomUUID(), revision, memoryTargetMiB });
  }

  return <form className="vm-memory-target" onSubmit={submit}>
    <label>{t("Mål for RAM (MiB)", "RAM target (MiB)")}
      <input type="number" name="memoryTarget" min={minimum} max={maximum} defaultValue={target}
        required disabled={busy || !!repeat} />
    </label>
    {repeat ? <button type="button" className="secondary" disabled={busy} onClick={() => void send(repeat)}>
      {t("Prøv igen", "Retry")}
    </button> : <button type="submit" className="secondary" disabled={busy}>
      {t("Anvend RAM-mål", "Apply RAM target")}
    </button>}
    {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
  </form>;
}
