import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type Host, type PeerReplicationPlan, type PeerReplicationPlanInput } from "./api";
import { errorText, type Translate } from "./i18n";

type Destination = Pick<PeerReplicationPlan, "destinationHostId" | "destinationStoreId">;
type Draft = PeerReplicationPlanInput & Destination;
type Stores = NonNullable<Host["capabilities"]["vmDataStores"]>;

const emptyDraft: Draft = {
  sourceStoreId: "", destinationHostId: "", destinationStoreId: "", enabled: true, intervalMinutes: 60, rpoMinutes: 120,
};

function planInput(plan: PeerReplicationPlanInput): PeerReplicationPlanInput {
  const { revision, sourceStoreId, enabled, intervalMinutes, rpoMinutes, allowLive } = plan;
  return { revision, sourceStoreId, enabled, intervalMinutes, rpoMinutes, allowLive };
}

export function VMPeerReplicationPlans({ path, targets, sourceStores, csrf, t, onJob, canConfigure }: {
  path: string; targets: Host[]; sourceStores: Stores; csrf?: string; t: Translate; onJob?: (id: string) => void; canConfigure: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [plans, setPlans] = useState<PeerReplicationPlan[]>();
  const [readError, setReadError] = useState<unknown>();
  const [saveError, setSaveError] = useState<unknown>();
  const [draft, setDraft] = useState<Draft>();
  const [saving, setSaving] = useState(false);
  const busy = useRef(false);
  const form = useRef<HTMLFormElement>(null);
  const locale = t("da-DK", "en-GB");
  const numbers = new Intl.NumberFormat(locale);
  const chosenTarget = targets.find(host => host.id === draft?.destinationHostId);
  const chosenStores = chosenTarget?.capabilities.vmDataStores ?? [];
  const editing = Boolean(draft);
  const savedRevision = plans?.find(plan => plan.destinationHostId === draft?.destinationHostId &&
    plan.destinationStoreId === draft?.destinationStoreId);
  const changed = savedRevision && savedRevision.revision !== draft?.revision;

  useEffect(() => {
    if ((!open && canConfigure) || saving) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const result = await api<PeerReplicationPlan[]>(path, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setPlans(result);
          setReadError(undefined);
        }
      } catch (error) {
        if (!request.signal.aborted) setReadError(error);
      } finally {
        if (!request.signal.aborted && open) timer = setTimeout(read, 5000);
      }
    }
    void read();
    return () => { request.abort(); clearTimeout(timer); };
  }, [open, path, saving, canConfigure]);

  useEffect(() => {
    if (editing) form.current?.focus();
  }, [editing]);

  function edit(value: Draft) {
    setSaveError(undefined);
    setDraft(value);
  }

  async function save(destination: Destination, input: PeerReplicationPlanInput, closeEditor: boolean) {
    if (!csrf || busy.current) return;
    busy.current = true;
    setSaving(true);
    setSaveError(undefined);
    try {
      const saved = await api<PeerReplicationPlan>(
        path + "/" + destination.destinationHostId + "/" + destination.destinationStoreId, "PUT", input, csrf,
      );
      setPlans(current => [...(current ?? []).filter(plan => plan.id !== saved.id), saved]);
      if (closeEditor) setDraft(undefined);
    } catch (error) {
      setSaveError(error);
    } finally {
      setSaving(false);
      busy.current = false;
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!draft?.sourceStoreId || !draft.destinationHostId || !draft.destinationStoreId) return;
    void save(draft, planInput(draft), true);
  }

  function status(plan: PeerReplicationPlan) {
    const code = plan.lastOutcome && plan.lastOutcome !== "queued" ? plan.lastOutcome : plan.lastError;
    if (code === "vm_peer_replication_permission_revoked" && !plan.enabled) {
      return t("Planens ejer har mistet replikeringsrettigheden. En administrator med adgang kan aktivere planen igen.",
        "The schedule owner lost replication permission. An authorized administrator can enable the schedule again.");
    }
    if (code) return errorText(new RequestError(409, code), t);
    if (plan.lastStatus === "queued") return t("I kø", "Queued");
    if (plan.lastStatus === "running") return t("Kører", "Running");
    if (plan.lastStatus === "retrying") return t("Prøver igen", "Retrying");
    if (plan.lastStatus === "recovery_required") return t("Afventer genoptagelse i opgavehistorikken", "Awaiting resumption in job history");
    if (plan.lastStatus === "completed") return t("Fuldført", "Completed");
    return undefined;
  }

  if (!canConfigure && !plans?.length) return null;

  return <details className={canConfigure ? undefined : "detail-vm-tools vm-local-replication"}
    onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>{t("Planlagt replikering", "Scheduled replication")}</summary>
    <div className="vm-replication-plans">
      {!canConfigure && <p className="field-note">
        {t("Kildens aktuelle diskopsætning eller vært understøtter ikke replikering mellem værter.",
          "The current source disk layout or host does not support replication between hosts.")}
      </p>}
      {readError != null && <p className="error" role="alert">{errorText(readError, t)}</p>}
      {saveError != null && <p className="error" role="alert">{errorText(saveError, t)}</p>}
      {plans?.map(plan => {
        const target = targets.find(host => host.id === plan.destinationHostId);
        const storage = target?.capabilities.vmDataStores?.find(store => store.id === plan.destinationStoreId);
        const confirmed = plan.lastConfirmed;
        const state = status(plan);
        const jobID = plan.lastJobId;
        return <article className="vm-replication-plan" key={plan.id}>
          <strong>{target?.name ?? plan.destinationHostId} · {storage?.name ?? plan.destinationStoreId}</strong>
          <dl className="properties">
            <dt>{t("Plan", "Schedule")}</dt>
            <dd>{plan.enabled ? t("Aktiv", "Active") : t("Sat på pause", "Paused")} · {plan.intervalMinutes} min.</dd>
            {plan.enabled && <>
              <dt>{t("Næste forsøg", "Next attempt")}</dt>
              <dd>{new Date(Math.max(Date.parse(plan.nextRunAt), Date.parse(plan.availableAt))).toLocaleString(locale)}</dd>
            </>}
            <dt>{t("RPO-mål", "RPO target")}</dt>
            <dd>{plan.recoveryRpoSeconds === undefined ? plan.rpoMinutes + " min." : plan.recoveryRpoSeconds + " s"}</dd>
            {plan.recoveryPlanId && <>
              <dt>{t("Administreres i", "Managed in")}</dt><dd>{t("Gendannelsescenteret", "Recovery Center")}</dd>
            </>}
            <dt>{t("Seneste bekræftede punkt", "Latest confirmed point")}</dt>
            <dd>{confirmed ? new Date(confirmed.receipt.capturedAt).toLocaleString(locale) : t("Endnu ikke bekræftet", "Awaiting first confirmation")}</dd>
            {confirmed?.actualRpoSeconds !== undefined && <>
              <dt>{t("Alder på punkt", "Recovery point age")}</dt>
              <dd>{numbers.format(confirmed.actualRpoSeconds)} s · {plan.rpoTargetMet ?
                t("Inden for RPO-målet", "Within RPO target") : t("Over RPO-målet", "Over RPO target")}</dd>
            </>}
            {state && <><dt>{t("Opgavestatus", "Job status")}</dt><dd>{state}</dd></>}
          </dl>
          <div className="vm-power-actions">
            {!plan.recoveryPlanId && <button type="button" className="secondary" disabled={!csrf || saving || Boolean(draft) || !canConfigure}
              onClick={() => edit({ ...planInput(plan), destinationHostId: plan.destinationHostId, destinationStoreId: plan.destinationStoreId })}>
              {t("Redigér plan", "Edit schedule")}
            </button>}
            {!plan.recoveryPlanId && <button type="button" className="secondary" disabled={!csrf || saving || Boolean(draft) || (!plan.enabled && !canConfigure)}
              onClick={() => void save(plan, { ...planInput(plan), enabled: !plan.enabled }, false)}>
              {plan.enabled ? t("Sæt planen på pause", "Pause schedule") : t("Aktivér plan", "Enable schedule")}
            </button>}
            {jobID && onJob && <button type="button" className="secondary" onClick={() => onJob(jobID)}>
              {t("Vis planens opgave", "View scheduled job")}
            </button>}
          </div>
        </article>;
      })}
      {!draft && canConfigure && <button type="button" className="secondary" disabled={!plans || !csrf || saving}
        onClick={() => edit(emptyDraft)}>{t("Opret replikeringsplan", "Create replication schedule")}</button>}
      {draft && canConfigure && <form className="installation-confirmation" ref={form} tabIndex={-1}
        aria-label={t("Plan for replikering mellem værter", "Replication schedule between hosts")} onSubmit={submit}>
        <label>{t("Målvært for planen", "Destination host for schedule")}
          <select required disabled={saving || Boolean(draft.revision)} value={draft.destinationHostId}
            onChange={event => setDraft({ ...draft, destinationHostId: event.target.value, destinationStoreId: "" })}>
            <option value="">{t("Vælg vært", "Select host")}</option>
            {targets.map(host => <option key={host.id} value={host.id}>{host.name}</option>)}
            {draft.destinationHostId && !chosenTarget && <option value={draft.destinationHostId}>{draft.destinationHostId}</option>}
          </select>
        </label>
        <label>{t("Mållager for planen", "Destination datastore for schedule")}
          <select required disabled={saving || !draft.destinationHostId || Boolean(draft.revision)} value={draft.destinationStoreId}
            onChange={event => setDraft({ ...draft, destinationStoreId: event.target.value })}>
            <option value="">{t("Vælg mållager", "Select destination datastore")}</option>
            {chosenStores.map(store => <option key={store.id} value={store.id}>{store.name}</option>)}
            {draft.destinationStoreId && !chosenStores.some(store => store.id === draft.destinationStoreId) &&
              <option value={draft.destinationStoreId}>{draft.destinationStoreId}</option>}
          </select>
        </label>
        <label>{t("Kildelager for planen", "Source datastore for schedule")}
          <select required disabled={saving} value={draft.sourceStoreId}
            onChange={event => setDraft({ ...draft, sourceStoreId: event.target.value })}>
            <option value="">{t("Vælg kildelager", "Select source datastore")}</option>
            {sourceStores.map(store => <option key={store.id} value={store.id}>{store.name}</option>)}
            {draft.sourceStoreId && !sourceStores.some(store => store.id === draft.sourceStoreId) &&
              <option value={draft.sourceStoreId}>{draft.sourceStoreId}</option>}
          </select>
        </label>
        <label>{t("Interval (minutter)", "Interval (minutes)")}
          <input required type="number" min={1} max={525600} disabled={saving} value={draft.intervalMinutes || ""}
            onChange={event => setDraft({ ...draft, intervalMinutes: Number(event.target.value) })} />
        </label>
        <label>{t("RPO-mål (minutter)", "RPO target (minutes)")}
          <input required type="number" min={1} max={525600} disabled={saving} value={draft.rpoMinutes || ""}
            onChange={event => setDraft({ ...draft, rpoMinutes: Number(event.target.value) })} />
        </label>
        <label>
          <input type="checkbox" disabled={saving} checked={Boolean(draft.allowLive)}
            onChange={event => setDraft({ ...draft, allowLive: event.target.checked })} />
          {t("Replikér under drift, når diskene understøtter det", "Replicate while running when supported by the disks")}
        </label>
        <p className="field-note">{t("En plan på pause starter ingen nye overførsler. En påbegyndt overførsel kan gennemføres.",
          "A paused schedule starts no new transfers. A transfer already underway can complete.")}</p>
        <div className="vm-power-actions">
          <button type="submit" className="primary" disabled={!csrf || saving || changed}>{t("Gem plan", "Save schedule")}</button>
          {changed && <button type="button" className="secondary"
            onClick={() => edit({ ...planInput(savedRevision), destinationHostId: savedRevision.destinationHostId, destinationStoreId: savedRevision.destinationStoreId })}>
            {t("Hent gemte indstillinger", "Load saved settings")}
          </button>}
          <button type="button" className="secondary" disabled={saving} onClick={() => { setDraft(undefined); setSaveError(undefined); }}>
            {t("Fortryd", "Cancel")}
          </button>
        </div>
      </form>}
    </div>
  </details>;
}
