import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError } from "./api";
import { errorText, type Translate } from "./i18n";

type Settings = { revision?: string; enabled: boolean; intervalMinutes: number; rpoMinutes: number; allowLive?: boolean };
type Plan = Settings & {
  id: string; nextRunAt: string; availableAt: string; lastOutcome?: string;
  lastJobId?: string; lastStatus?: string; lastError?: string; lastSnapshotAt?: string;
  actualRpoSeconds?: number; rpoTargetMet?: boolean;
} & ({ destinationPoolGuid: string; destinationStoreId?: never } | { destinationPoolGuid?: never; destinationStoreId: string });
type Target = { id: string; name: string; enabled: boolean };
type Draft = { destination: string; revision?: string; enabled: boolean; interval: string; rpo: string; allowLive: boolean };

export function VMLocalReplicationPlans({ path, targets, names, fileSource, liveAvailable, csrf, t, onJob }: {
  path: string; targets: Target[]; names: ReadonlyMap<string, string>; fileSource: boolean; liveAvailable: boolean;
  csrf?: string; t: Translate; onJob?: (id: string) => void;
}) {
  const [plans, setPlans] = useState<Plan[]>();
  const [draft, setDraft] = useState<Draft>();
  const [failure, setFailure] = useState<unknown>();
  const [readError, setReadError] = useState<unknown>();
  const [saving, setSaving] = useState(false);
  const busy = useRef(false);
  const generation = useRef(0);
  const unusedTargets = targets.filter(target => !plans?.some(plan => (plan.destinationStoreId ?? plan.destinationPoolGuid) === target.id));
  const editingFilePlan = draft?.revision ?
    plans?.some(plan => plan.revision === draft.revision && Boolean(plan.destinationStoreId)) : fileSource;
  const locale = t("da-DK", "en-GB");
  const date = (timestamp: string) => new Date(timestamp).toLocaleString(locale);
  const number = new Intl.NumberFormat(locale);

  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      const version = generation.current;
      try {
        const latest = await api<Plan[]>(path, "GET", undefined, undefined, { signal: controller.signal });
        if (!controller.signal.aborted && version === generation.current) {
          setPlans(latest);
          setReadError(undefined);
        }
      } catch (error) {
        if (!controller.signal.aborted) setReadError(error);
      } finally {
        if (!controller.signal.aborted) timer = setTimeout(read, 10000);
      }
    }
    void read();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [path]);

  function edit(plan?: Plan) {
    setFailure(undefined);
    setDraft(plan ? {
      destination: plan.destinationStoreId ?? plan.destinationPoolGuid, revision: plan.revision, enabled: plan.enabled,
      interval: String(plan.intervalMinutes), rpo: String(plan.rpoMinutes), allowLive: Boolean(plan.allowLive),
    } : { destination: "", enabled: true, interval: "60", rpo: "120", allowLive: false });
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!draft?.destination || !csrf || busy.current) return;
    const intervalMinutes = Number(draft.interval);
    const rpoMinutes = Number(draft.rpo);
    if (!Number.isInteger(intervalMinutes) || intervalMinutes < 1 || !Number.isInteger(rpoMinutes) || rpoMinutes < 1) return;
    busy.current = true;
    setSaving(true);
    setFailure(undefined);
    try {
      const plan = await api<Plan>(path + "/" + encodeURIComponent(draft.destination), "PUT", {
        revision: draft.revision, enabled: draft.enabled, intervalMinutes, rpoMinutes, allowLive: draft.allowLive || undefined,
      }, csrf);
      generation.current++;
      setPlans(previous => [...(previous ?? []).filter(entry => entry.id !== plan.id), plan]);
      setDraft(undefined);
    } catch (error) {
      setFailure(error);
    } finally {
      setSaving(false);
      busy.current = false;
    }
  }

  function runStatus(plan: Plan) {
    if (plan.lastStatus === "recovery_required") return t("Afventer genoptagelse", "Awaiting recovery");
    if (plan.lastStatus === "running" || plan.lastStatus === "queued" || plan.lastStatus === "retrying") return t("Opgave i gang", "Job in progress");
    const outcome = plan.lastOutcome && plan.lastOutcome !== "queued" ? plan.lastOutcome : plan.lastError;
    if (outcome === "vm_replication_requires_stopped") return t("Afventer nedlukning af VM’en", "Waiting for the VM to shut down");
    if (outcome) return errorText(new RequestError(409, outcome), t);
    if (plan.lastStatus === "completed") return t("Fuldført", "Completed");
    return "—";
  }

  return <section className="vm-replication-plans" aria-label={t("Planlagt replikering", "Scheduled replication")}>
    <h4>{t("Planlagt replikering", "Scheduled replication")}</h4>
    {!draft && unusedTargets.some(target => target.enabled) && <button className="secondary" type="button" disabled={!csrf || !plans}
      onClick={() => edit()}>{t("Planlæg replikering", "Schedule replication")}</button>}
    {readError != null && <p className="error" role="alert">{errorText(readError, t)}</p>}
    {plans?.map(plan => <div key={plan.id} className="vm-replication-plan">
      <strong>{names.get(plan.destinationStoreId ?? plan.destinationPoolGuid) ?? plan.destinationStoreId ?? plan.destinationPoolGuid}</strong>
      <dl className="properties">
        <dt>{t("Interval", "Interval")}</dt><dd>{number.format(plan.intervalMinutes)} {t("min.", "min")}</dd>
        {plan.destinationStoreId && <><dt>{t("Kørsel", "Capture")}</dt>
          <dd>{plan.allowLive ? t("Under drift, når muligt", "Live when supported") : t("Ved stoppet VM", "When stopped")}</dd></>}
        <dt>{t("Næste kørsel", "Next run")}</dt>
        <dd>{!plan.enabled ? t("På pause", "Paused") :
          plan.lastStatus === "recovery_required" ? t("Afventer genoptagelse", "Awaiting recovery") :
          date(Date.parse(plan.availableAt) > Date.parse(plan.nextRunAt) ? plan.availableAt : plan.nextRunAt)}</dd>
        <dt>{t("Seneste opgave", "Last job")}</dt><dd>{runStatus(plan)}</dd>
        <dt>{plan.destinationStoreId ? t("Bekræftet replikapunkt", "Confirmed replica point") : t("Bekræftet snapshot", "Confirmed snapshot")}</dt>
        <dd>{plan.lastSnapshotAt ? date(plan.lastSnapshotAt) : "—"}</dd>
        <dt>{t("RPO-mål", "RPO target")}</dt><dd>{number.format(plan.rpoMinutes)} {t("min.", "min")}</dd>
        <dt>{t("Faktisk RPO", "Actual RPO")}</dt><dd>{plan.actualRpoSeconds == null ?
          plan.lastSnapshotAt ? t("Kildetidspunkt kan ikke måles", "Source time cannot be measured") :
            t("Intet bekræftet replikapunkt", "No confirmed replica point") :
          <>{number.format(Math.floor(plan.actualRpoSeconds / 60))} {t("min.", "min")} {plan.actualRpoSeconds % 60} {t("sek.", "sec")}
            {" · "}{plan.rpoTargetMet ? t("Inden for målet", "Within target") : t("Målet overskredet", "Target exceeded")}</>}</dd>
      </dl>
      <div className="vm-power-actions">
        <button className="secondary" type="button" disabled={!csrf || saving}
          onClick={() => edit(plan)}>{t("Redigér plan", "Edit plan")}</button>
        {onJob && plan.lastJobId && <button className="secondary" type="button"
          onClick={() => onJob(plan.lastJobId!)}>{t("Åbn seneste opgave", "Open last job")}</button>}
      </div>
    </div>)}
    {draft && <form className="installation-confirmation" onSubmit={save}>
      {!draft.revision && <label>{fileSource ? t("Planens mållager", "Plan destination datastore") : t("Planens målpulje", "Plan destination pool")}
        <select value={draft.destination} onChange={event => setDraft({ ...draft, destination: event.currentTarget.value })} required disabled={saving}>
          <option value="">{fileSource ? t("Vælg lager", "Choose datastore") : t("Vælg pulje", "Choose pool")}</option>
          {unusedTargets.map(target => <option key={target.id} value={target.id} disabled={!target.enabled}>{target.name}</option>)}
        </select>
      </label>}
      {editingFilePlan && (liveAvailable || draft.allowLive) && <label>
        <input type="checkbox" checked={draft.allowLive} disabled={saving}
          onChange={event => setDraft({ ...draft, allowLive: event.currentTarget.checked })} />
        {t("Tillad replikering under drift", "Allow replication while running")}
      </label>}
      {editingFilePlan && !draft.allowLive && <p className="field-note">{t("Planen venter, mens VM’en kører.", "The plan waits while the VM is running.")}</p>}
      <label>{t("Interval (minutter)", "Interval (minutes)")}
        <input type="number" min="1" step="1" value={draft.interval} disabled={saving} required
          onChange={event => setDraft({ ...draft, interval: event.currentTarget.value })} />
      </label>
      <label>{t("RPO-mål (minutter)", "RPO target (minutes)")}
        <input type="number" min="1" step="1" value={draft.rpo} disabled={saving} required
          onChange={event => setDraft({ ...draft, rpo: event.currentTarget.value })} />
      </label>
      <label><input type="checkbox" checked={draft.enabled} disabled={saving}
        onChange={event => setDraft({ ...draft, enabled: event.currentTarget.checked })} />
        {t("Aktiv plan", "Active plan")}
      </label>
      {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
      <div className="vm-power-actions">
        <button className="secondary" type="button" disabled={saving} onClick={() => setDraft(undefined)}>{t("Annuller", "Cancel")}</button>
        <button className="primary" type="submit" disabled={!csrf || saving || !draft.destination}>{t("Gem plan", "Save plan")}</button>
      </div>
    </form>}
  </section>;
}
