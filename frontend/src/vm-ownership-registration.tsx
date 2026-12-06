import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type VMOwnershipRegistrationJob } from "./api";
import { errorText, type Translate } from "./i18n";

type RegistrationView = { status: string; revision?: string; jobId?: string };

export function VMOwnershipRegistration({ host, vm, csrf, t, openJob }: {
  host: string; vm: string; csrf?: string; t: Translate; openJob?: (id: string) => void;
}) {
  const [view, setView] = useState<RegistrationView>();
  const [failure, setFailure] = useState<unknown>(null);
  const [refresh, setRefresh] = useState(0);
  const [intent, setIntent] = useState<string>();
  const [busy, setBusy] = useState(false);
  const opener = useRef<HTMLButtonElement>(null);
  const path = "/hosts/" + encodeURIComponent(host) + "/vms/" + encodeURIComponent(vm) + "/ownership-registration";

  useEffect(() => {
    const request = new AbortController();
    api<RegistrationView>(path, "GET", undefined, undefined, { signal: request.signal })
      .then(result => { if (!request.signal.aborted) setView(result); })
      .catch(error => { if (!request.signal.aborted) setFailure(error); });
    return () => request.abort();
  }, [path, refresh]);

  function reload() {
    setView(undefined);
    setFailure(null);
    setIntent(undefined);
    setRefresh(value => value + 1);
  }

  function back() {
    setIntent(undefined);
    setFailure(null);
    requestAnimationFrame(() => opener.current?.focus());
  }

  const stale = failure instanceof RequestError && (failure.status === 409 || failure.status === 404);
  const jobId = view?.jobId;
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!csrf || !intent || !view?.revision || stale || busy) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMOwnershipRegistrationJob>(path, "POST", { id: intent, revision: view.revision }, csrf);
      if (job.id !== intent || job.kind !== "vm.ownership.register") throw new RequestError(502, "vm_ownership_unavailable");
      setIntent(undefined);
      setView({ status: "pending", jobId: job.id });
      openJob?.(job.id);
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  return <div className="vm-migration-toolbar">
    {failure !== null && <p role="alert" className="error">{errorText(failure, t)}</p>}
    {!view && failure === null && <p role="status">{t("Tjekker VM’ens klyngeejerskab…", "Checking VM cluster ownership…")}</p>}
    {view?.status === "pending" && <div>
      <p role="status">{t("Registreringsopgaven er oprettet.", "The registration job has been created.")}</p>
      {jobId && openJob && <button className="secondary" type="button" onClick={() => openJob(jobId)}>{t("Se opgave", "View job")}</button>}
    </div>}
    {view?.status === "registered" && <p role="status">{t("VM’en er registreret. Start den for at se flyttemål.", "The VM is registered. Start it to view destinations.")}</p>}
    {view && !["ready", "pending", "registered"].includes(view.status) && <p role="status">
      {errorText(new RequestError(409, view.status), t)}
    </p>}
    {view?.status === "ready" && csrf && (!intent ? <button className="primary" type="button" ref={opener}
      onClick={() => setIntent(crypto.randomUUID())}>{t("Registrér i klyngen", "Register in cluster")}</button> :
      <form className="vm-migration-confirm" onSubmit={submit} aria-label={t("Bekræft klyngeregistrering", "Confirm cluster registration")}>
        <p>{t("Klyngen registrerer den nuværende vært som VM’ens første ejer. VM’en forbliver stoppet.",
          "The cluster records the current host as the VM’s first owner. The VM stays stopped.")}</p>
        <div className="vm-migration-confirm-actions">
          <button type="button" className="secondary" disabled={busy} onClick={back}>{t("Tilbage", "Back")}</button>
          <button type={stale ? "button" : "submit"} className="primary" autoFocus disabled={busy} onClick={stale ? reload : undefined}>
            {stale ? t("Kontrollér igen", "Check again") :
              busy ? t("Opretter opgave…", "Queuing job…") :
                failure ? t("Prøv igen", "Try again") : t("Bekræft registrering", "Confirm registration")}
          </button>
        </div>
      </form>)}
    {!view && failure !== null && <button type="button" className="secondary" onClick={reload}>{t("Prøv igen", "Try again")}</button>}
  </div>;
}
