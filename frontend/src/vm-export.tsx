import { useRef, useState } from "react";
import { api, RequestError, type Resource, type VMExportJob } from "./api";
import { errorText, type Translate } from "./i18n";

type ExportRequest = { id: string; revision: string };

export function VMExport({ vm, csrf, t, onQueued }: {
  vm: Resource;
  csrf?: string;
  t: Translate;
  onQueued: (jobId: string) => void;
}) {
  const [submitted, setSubmitted] = useState<ExportRequest>();
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(false);
  const busy = useRef(false);
  const revision = vm.configurationRevision;
  const ready = revision && !vm.stale && vm.status === "stopped" && !vm.guestFirmware?.tpm2;

  async function submit() {
    if (!csrf || busy.current) return;
    const request = submitted ?? (ready && revision ? { id: crypto.randomUUID(), revision } : undefined);
    if (!request) return;
    busy.current = true;
    setLoading(true);
    setError(null);
    try {
      const job = await api<VMExportJob>("/hosts/" + vm.hostId + "/vms/" + vm.externalId + "/exports", "POST", request, csrf);
      setSubmitted(undefined);
      onQueued(job.id);
    } catch (failure) {
      setSubmitted(failure instanceof RequestError && failure.status < 500 ? undefined : request);
      setError(failure);
    } finally {
      busy.current = false;
      setLoading(false);
    }
  }

  const reason = vm.guestFirmware?.tpm2
    ? t("OVA-eksport kan ikke overføre virtuel TPM.", "OVA export cannot transfer a virtual TPM.")
    : t("VM’en skal være stoppet.", "The VM must be stopped.");
  return <section className="vm-edit-controls" aria-label={t("VM-eksport", "VM export")}>
    <button className="secondary" type="button" disabled={!csrf || loading || (!ready && !submitted)}
      title={!ready && !submitted ? reason : undefined} onClick={() => void submit()}>
      {loading ? t("Opretter eksport…", "Queuing export…") : submitted ? t("Prøv eksport igen", "Retry export") : t("Eksportér OVA", "Export OVA")}
    </button>
    {error !== null && <p role="alert" className="error">{errorText(error, t)}</p>}
  </section>;
}
