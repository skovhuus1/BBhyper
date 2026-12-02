import { Fragment, useState, type FormEvent } from "react";
import { api, RequestError, type DiskLimits, type Resource, type VMDiskLimitsJob } from "./api";
import { errorText, type Translate } from "./i18n";

type Submission = { id: string; revision: string; diskLimits: DiskLimits };

const maximumLimit = 10 ** 15;
const limitFields = [
  { key: "readBytesPerSecond", label: ["Læsning (byte/s)", "Read (bytes/s)"] },
  { key: "writeBytesPerSecond", label: ["Skrivning (byte/s)", "Write (bytes/s)"] },
  { key: "readIops", label: ["Læsning (IOPS)", "Read (IOPS)"] },
  { key: "writeIops", label: ["Skrivning (IOPS)", "Write (IOPS)"] },
] as const;

export function DiskLimitValues({ limits, t }: { limits: DiskLimits; t: Translate }) {
  return <>{limitFields.map(({ key, label }) => <Fragment key={key}>
    <dt>{t(label[0], label[1])}</dt><dd>{limits[key] || t("Ubegrænset", "Unlimited")}</dd>
  </Fragment>)}</>;
}

export function VMDiskLimits({ vm, csrf, t, onQueued }: {
  vm: Resource;
  csrf?: string;
  t: Translate;
  onQueued: (jobId: string) => void;
}) {
  const [base, setBase] = useState<{ revision: string; diskLimits?: DiskLimits }>();
  const [repeat, setRepeat] = useState<Submission>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const revision = vm.configurationRevision;
  const available = !vm.stale && (vm.status === "running" || vm.status === "stopped" || vm.status === "crashed" || vm.paused) &&
    (!vm.ubuntuInstallPhase || vm.installationFinished);
  const obsolete = base !== undefined && revision !== base.revision;

  async function send(request: Submission) {
    if (busy || !csrf) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMDiskLimitsJob>("/hosts/" + vm.hostId + "/vms/" + vm.externalId + "/disk-limits", "POST", request, csrf);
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
    const form = new FormData(event.currentTarget);
    const limits: DiskLimits = { readBytesPerSecond: 0, writeBytesPerSecond: 0, readIops: 0, writeIops: 0 };
    for (const { key } of limitFields) {
      const value = form.get(key);
      const limit = Number(value);
      if (!value || !Number.isSafeInteger(limit) || limit < 0 || limit > maximumLimit) return;
      limits[key] = limit;
    }
    void send({ id: crypto.randomUUID(), revision: base.revision, diskLimits: limits });
  }

  return <div className="vm-edit-controls">
    {!base ? <button type="button" className="secondary" disabled={!available || !revision || !csrf}
      onClick={() => {
        if (revision) setBase({ revision, diskLimits: vm.diskLimits });
        setFailure(null);
      }}>{t("I/O-grænser for systemdisk", "System disk I/O limits")}</button> :
      <form className="installation-confirmation" onSubmit={submit}>
        <fieldset className="vm-edit-fields" disabled={busy || Boolean(repeat)} aria-label={t("I/O-grænser for systemdisk", "System disk I/O limits")}>
          {limitFields.map(({ key, label }) => <label key={key}>{t(label[0], label[1])}
            <input name={key} type="number" step={1} required min={0} max={maximumLimit} defaultValue={base.diskLimits?.[key] ?? 0}
              aria-describedby="disk-limits-units" />
          </label>)}
        </fieldset>
        <small id="disk-limits-units">{t("Brug 0 for ubegrænset. Grænserne gemmes til næste opstart.", "Enter 0 for unlimited. Limits are saved for the next boot.")}</small>
        {(obsolete || !available) && !repeat && <p className="error" role="alert">{t("Genåbn handlingen fra den aktuelle VM-konfiguration.", "Reopen the action from the current VM configuration.")}</p>}
        {failure != null && <p className="error" role="alert">{errorText(failure,t)}</p>}
        <div className="vm-power-actions">
          <button type="button" className="secondary" disabled={busy} onClick={() => {setBase(undefined); setRepeat(undefined);}}>{t("Luk", "Close")}</button>
          {repeat ? <button type="button" className="primary" disabled={!csrf || busy} onClick={() => void send(repeat)}>{t("Send samme opgave igen", "Resend the same job")}</button> :
            <button type="submit" className="primary" disabled={!csrf || busy || obsolete || !available}>{t("Gem I/O-grænser", "Save I/O limits")}</button>}
        </div>
      </form>}
  </div>;
}
