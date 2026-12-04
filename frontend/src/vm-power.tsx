import { useEffect, useEffectEvent, useRef, useState } from "react";
import { api, RequestError, type Resource, type VMPowerAction, type VMPowerJob } from "./api";
import { errorText, type Translate } from "./i18n";

const labels: Record<VMPowerAction, [string,string]> = {
  start: ["Start VM", "Start VM"],
  shutdown: ["Luk gæsten ned", "Shut down guest"],
  reboot: ["Genstart (hård)", "Reset VM"],
  "force-stop": ["Gennemtving stop", "Force stop"],
  pause: ["Sæt på pause", "Pause VM"],
  resume: ["Fortsæt VM", "Resume VM"],
};

export function powerActionName(action: VMPowerAction, t: Translate) {
  return t(...labels[action]);
}

export function powerActionsFor(vm: Resource): VMPowerAction[] {
  return availablePowerActions(vm).filter(action => !vm.protection?.shutdown ||
    (action !== "shutdown" && action !== "force-stop" && action !== "reboot"));
}

function availablePowerActions(vm: Resource): VMPowerAction[] {
  if (vm.stale) return [];
  if (vm.paused) return ["resume", "force-stop"];
  switch (vm.status) {
    case "stopped": return ["start"];
    case "running": return ["shutdown", "reboot", "pause", "force-stop"];
    case "suspended":
    case "stopping": return ["force-stop"];
    case "crashed": return ["start", "force-stop"];
    default: return [];
  }
}

function confirmPower(action: VMPowerAction) {
  return action === "force-stop" || action === "reboot";
}

function active(job: VMPowerJob | undefined) {
  return Boolean(job && ["queued", "running", "retrying"].includes(job.status));
}

type Submission = { id: string; action: VMPowerAction; confirmed?: boolean };

export function VMPower({ vm, csrf, initialRequest, t, onJob, onSettled }: {
  vm: Resource;
  csrf?: string;
  initialRequest?: Submission;
  t: Translate;
  onJob: (id: string) => void;
  onSettled: () => void;
}) {
  const [confirm, setConfirm] = useState(() => initialRequest && confirmPower(initialRequest.action) ? initialRequest.action : undefined);
  const [repeat, setRepeat] = useState<Submission>();
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [job, setJob] = useState<VMPowerJob>();
  const jobID = job?.id;
  const pending = active(job);
  const available = powerActionsFor(vm);
  const initialSubmitted = useRef(false);

  const submitInitial = useEffectEvent(() => {
    if (!initialRequest || initialSubmitted.current || confirmPower(initialRequest.action) || !available.includes(initialRequest.action)) return;
    initialSubmitted.current = true;
    void submit(initialRequest);
  });
  useEffect(() => { submitInitial(); }, []);

  useEffect(() => {
    if (!jobID || !pending) return;
    let open = true;
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const updated = await api<VMPowerJob>("/jobs/" + jobID);
        if (!open) return;
        setJob(updated);
        setFailure(null);
        if (!active(updated)) {
          onSettled();
          return;
        }
      } catch (error) {
        if (open) setFailure(error);
      }
      if (open) timer = setTimeout(read, 1000);
    }
    void read();
    return () => { open = false; clearTimeout(timer); };
  }, [jobID, onSettled, pending]);

  async function submit(request: Submission) {
    if (busy || pending || !csrf) return;
    setBusy(true);
    setFailure(null);
    try {
      const next = await api<VMPowerJob>("/hosts/" + vm.hostId + "/vms/" + vm.externalId + "/power", "POST", request, csrf);
      setJob(next);
      setRepeat(undefined);
      setConfirm(undefined);
      if (!active(next)) onSettled();
    } catch (error) {
      setFailure(error);
      if (!(error instanceof RequestError) || error.status >= 500) setRepeat(request);
      else setRepeat(undefined);
    } finally {
      setBusy(false);
    }
  }

  function choose(action: VMPowerAction) {
    if (confirmPower(action)) setConfirm(action);
    else void submit({id: crypto.randomUUID(), action});
  }

  const terminalError = !pending && job?.errorCode;
  return <section className="vm-power-controls" aria-label={t("VM-styring", "VM controls")}>
    {vm.protection?.shutdown && <p className="field-note">
      {errorText(new RequestError(409,"vm_shutdown_protected"),t)}
    </p>}
    {available.length > 0 && !confirm && !repeat && <>
      <h3>{t("Strøm", "Power")}</h3>
      <div className="vm-power-actions">
        {available.map(action => <button key={action} type="button" className={action === "start" || action === "resume" ? "primary" : "secondary"}
          data-force={action === "force-stop" || undefined} disabled={!csrf || pending || busy}
          onClick={() => choose(action)}>{powerActionName(action,t)}</button>)}
      </div>
    </>}
    {confirm && !repeat && <div className="installation-confirmation">
      <p>{t("Gæsten afbrydes med det samme. Ikke-gemte data kan gå tabt.", "The guest is interrupted immediately. Unsaved data may be lost.")}</p>
      <div className="vm-power-actions">
        <button type="button" className="secondary" onClick={() => setConfirm(undefined)} disabled={busy}>{t("Annuller", "Cancel")}</button>
        <button type="button" className="primary" disabled={!csrf || busy || pending || !available.includes(confirm)}
          onClick={() => void submit({id: crypto.randomUUID(), action: confirm, confirmed: true})}>
          {t("Bekræft", "Confirm")} {powerActionName(confirm,t).toLocaleLowerCase()}
        </button>
      </div>
    </div>}
    {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
    {terminalError && <p className="error" role="alert">{errorText(new RequestError(409,terminalError),t)}</p>}
    {repeat && <button type="button" className="secondary" disabled={!csrf || busy} onClick={() => void submit(repeat)}>
      {t("Prøv samme anmodning igen", "Retry the same request")}
    </button>}
    {job && <div className="vm-power-actions">
      {pending && <span role="status">{t("Venter på værten…", "Waiting for the host…")}</span>}
      <button type="button" className="secondary" onClick={() => onJob(job.id)}>{t("Vis VM-opgaven", "View VM job")}</button>
    </div>}
  </section>;
}
