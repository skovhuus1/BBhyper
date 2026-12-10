import { useEffect, useRef, useState } from "react";
import { api, RequestError, type Host, type PeerReplicationPlan, type RecoveryPlan, type RecoveryPlanRun, type RecoveryPlanRunDetail,
  type Resource } from "./api";
import { errorText, type Translate } from "./i18n";
import { RecoveryPlanEditor } from "./recovery-plan-editor";
import { ReplicaExerciseReport } from "./replica-exercise-report";

const plansPath = "/recovery/plans";
type RunRequest = { id: string; revision: string };

function state(status: string, t: Translate) {
  switch (status) {
    case "pending": return t("Afventer", "Waiting");
    case "queued": return t("I kø", "Queued");
    case "running": return t("Kører", "Running");
    case "retrying": return t("Prøver igen", "Retrying");
    case "recovery_required": return t("Afventer genoptagelse", "Awaiting resumption");
    case "completed": return t("Fuldført", "Completed");
    case "failed": return t("Fejlet", "Failed");
    case "skipped": return t("Sprunget over", "Skipped");
    default: return status;
  }
}

export function RecoveryPlans({ csrf, showJob, hosts, resources, canScheduleReplication, t }: {
  csrf?: string; showJob?: (id: string) => void; hosts: Host[]; resources: Resource[]; canScheduleReplication: boolean; t: Translate;
}) {
  const [plans, setPlans] = useState<RecoveryPlan[]>();
  const [selected, setSelected] = useState("");
  const [editor, setEditor] = useState<"new" | RecoveryPlan>();
  const [refresh, setRefresh] = useState(0);
  const [failure, setFailure] = useState<unknown>();
  const plan = plans?.find(item => item.id === selected) ?? plans?.[0];
  const vmName = (id: string) => resources.find(vm => vm.kind === "vm" && vm.externalId === id)?.name ?? id;
  const hostName = (id: string) => hosts.find(host => host.id === id)?.name ?? id;
  const siteName = (id: string) => hosts.find(host => host.datacenterId === id)?.datacenter ?? id;

  useEffect(() => {
    const request = new AbortController();
    void api<RecoveryPlan[]>(plansPath, "GET", undefined, undefined, { signal: request.signal }).then(
      result => { if (!request.signal.aborted) { setPlans(result); setFailure(undefined); } },
      error => { if (!request.signal.aborted) setFailure(error); },
    );
    return () => request.abort();
  }, [refresh]);

  return <section className="surface page-section-target" tabIndex={-1} id="recovery-plans"
    aria-labelledby="recovery-plans-heading">
    <header className="section-heading">
      <h2 id="recovery-plans-heading">{t("Gendannelsesplaner", "Recovery plans")}</h2>
      <div className="vm-power-actions">
        <button type="button" className="secondary" disabled={Boolean(editor)} onClick={() => setRefresh(current => current + 1)}>
          {t("Opdatér planer", "Refresh plans")}</button>
        <button type="button" className="primary" disabled={!csrf || !plans || Boolean(editor)} onClick={() => setEditor("new")}>
          {t("Ny gendannelsesplan", "New recovery plan")}</button>
      </div>
    </header>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!plans && failure == null && <p className="empty" role="status">{t("Henter gendannelsesplaner…", "Loading recovery plans…")}</p>}
    {editor && csrf ? <RecoveryPlanEditor key={editor === "new" ? editor : editor.id} plan={editor === "new" ? undefined : editor}
      hosts={hosts} resources={resources} canScheduleReplication={canScheduleReplication} csrf={csrf} t={t}
      onCancel={() => setEditor(undefined)} onSaved={saved => {
        setPlans(current => [saved, ...(current ?? []).filter(plan => plan.id !== saved.id)]);
        setSelected(saved.id);
        setEditor(undefined);
      }} /> :
      plan ? <div className="recovery-plan-layout">
        <aside aria-label={t("Gemte planer", "Saved plans")}>
          {plans?.map(item => <button key={item.id} type="button" className="resource-link" aria-pressed={item.id === plan.id}
            onClick={() => setSelected(item.id)}>
            <span><strong>{item.config.name}</strong><small>{item.config.vms.length} {t("VM’er", "VMs")}</small></span>
          </button>)}
        </aside>
        <article className="replica-exercise-detail">
          <div className="vm-power-actions">
            <h3>{plan.config.name}</h3>
            <button type="button" className="secondary" disabled={!csrf || (plan.config.replication?.enabled && !canScheduleReplication)}
              onClick={() => setEditor(plan)}>{t("Redigér plan", "Edit plan")}</button>
          </div>
          <dl className="properties">
            <dt>{t("Primær lokation", "Primary site")}</dt><dd>{siteName(plan.config.primaryDatacenterId)}</dd>
            <dt>{t("Sekundær lokation", "Secondary site")}</dt><dd>{siteName(plan.config.secondaryDatacenterId)}</dd>
            <dt>{t("RPO-mål", "RPO target")}</dt><dd>{plan.config.rpoSeconds} s</dd>
            <dt>{t("RTO-mål", "RTO target")}</dt><dd>{plan.config.rtoSeconds} s</dd>
          </dl>
          <ol className="recovery-plan-order" aria-label={t("Opstartsrækkefølge", "Startup order")}>
            {plan.config.vms.map(vm => <li key={vm.vmId}>{vmName(vm.vmId)} · {hostName(vm.destinationHostId)}
              {vm.exerciseNetwork && <small>{vm.exerciseNetwork.segment} · {vm.exerciseNetwork.ipv4}</small>}
              {Boolean(vm.dependsOn?.length) && <small>{t("Kræver", "Requires")} {vm.dependsOn?.map(vmName).join(", ")}</small>}</li>)}
          </ol>
          {plan.config.replication?.enabled && <RecoveryPlanReplicationStatus key={plan.revision} plan={plan}
            showJob={showJob} t={t} vmName={vmName} hostName={hostName} />}
          <RecoveryPlanRuns key={plan.id} plan={plan} csrf={csrf} showJob={showJob} t={t} vmName={vmName} hostName={hostName} />
        </article>
      </div> : plans && <p className="empty">{t("Der er endnu ingen gendannelsesplaner.", "There are no recovery plans yet.")}</p>}
  </section>;
}

function RecoveryPlanReplicationStatus({ plan, showJob, vmName, hostName, t }: {
  plan: RecoveryPlan; showJob?: (id: string) => void; vmName: (id: string) => string; hostName: (id: string) => string; t: Translate;
}) {
  const [schedules, setSchedules] = useState<PeerReplicationPlan[]>();
  const [failure, setFailure] = useState<unknown>();
  const date = new Intl.DateTimeFormat(t("da-DK", "en-GB"), { dateStyle: "short", timeStyle: "short" });
  useEffect(() => {
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const result = await api<PeerReplicationPlan[]>(plansPath + "/" + plan.id + "/replication", "GET",
          undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) { setSchedules(result); setFailure(undefined); }
      } catch (error) {
        if (!request.signal.aborted) setFailure(error);
      } finally {
        if (!request.signal.aborted) timer = setTimeout(read, 5000);
      }
    }
    void read();
    return () => { request.abort(); clearTimeout(timer); };
  }, [plan.id]);

  return <section aria-labelledby="recovery-schedule-heading">
    <h4 id="recovery-schedule-heading">{t("Planlagt replikering", "Scheduled replication")} · {plan.config.replication?.intervalMinutes} min.</h4>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!schedules && failure == null && <p className="field-note" role="status">{t("Henter replikeringsstatus…", "Loading replication status…")}</p>}
    {schedules?.length === 0 && <p className="field-note">{t("Der er ingen tilgængelige replikeringsopgaver for planen.",
      "No replication schedules are available for this plan.")}</p>}
    <ul className="recovery-plan-vms">{schedules?.map(schedule => {
      const code = schedule.lastOutcome && schedule.lastOutcome !== "queued" ? schedule.lastOutcome : schedule.lastError;
      const job = schedule.lastJobId;
      const confirmed = schedule.lastConfirmed;
      const next = new Date(Math.max(Date.parse(schedule.nextRunAt), Date.parse(schedule.availableAt)));
      return <li key={schedule.id}>
        <div className="vm-power-actions">
          <strong>{vmName(schedule.vmId ?? "")} · {hostName(schedule.destinationHostId)}</strong>
          <span>{schedule.enabled ? t("Aktiv", "Active") : t("Sat på pause", "Paused")}</span>
          {job && showJob && <button className="secondary" type="button" onClick={() => showJob(job)}>
            {t("Vis replikeringsopgave", "View replication job")}</button>}
        </div>
        <dl className="properties">
          {schedule.enabled && <><dt>{t("Næste forsøg", "Next attempt")}</dt><dd>{date.format(next)}</dd></>}
          <dt>{t("Seneste bekræftede punkt", "Latest confirmed point")}</dt>
          <dd>{confirmed ? date.format(new Date(confirmed.receipt.capturedAt)) : t("Afventer første replikapunkt", "Waiting for first replica point")}</dd>
          {confirmed?.actualRpoSeconds !== undefined && <>
            <dt>{t("Alder på punkt", "Recovery point age")}</dt>
            <dd>{confirmed.actualRpoSeconds} s · {schedule.rpoTargetMet ? t("Inden for RPO-målet", "Within RPO target") :
              t("Over RPO-målet", "Over RPO target")}</dd>
          </>}
          {(code || schedule.lastStatus) && <><dt>{t("Opgavestatus", "Job status")}</dt>
            <dd>{code ? errorText(new RequestError(409, code), t) : state(schedule.lastStatus ?? "", t)}</dd></>}
        </dl>
      </li>;
    })}</ul>
  </section>;
}

function RecoveryPlanRuns({ plan, csrf, showJob, vmName, hostName, t }: {
  plan: RecoveryPlan; csrf?: string; showJob?: (id: string) => void;
  vmName: (id: string) => string; hostName: (id: string) => string; t: Translate;
}) {
  const path = plansPath + "/" + plan.id + "/runs";
  const [history, setHistory] = useState<RecoveryPlanRun[]>();
  const [runID, setRunID] = useState("");
  const [refresh, setRefresh] = useState(0);
  const [failure, setFailure] = useState<unknown>();
  const [startFailure, setStartFailure] = useState<unknown>();
  const [sending, setSending] = useState(false);
  const [repeat, setRepeat] = useState<RunRequest>();
  const busy = useRef(false);
  const selected = history?.find(run => run.id === runID) ?? history?.[0];
  const date = new Intl.DateTimeFormat(t("da-DK", "en-GB"), { dateStyle: "short", timeStyle: "medium" });

  useEffect(() => {
    if (sending) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const history = await api<RecoveryPlanRun[]>(path, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) { setHistory(history); setFailure(undefined); }
      } catch (error) {
        if (!request.signal.aborted) setFailure(error);
      } finally {
        if (!request.signal.aborted) timer = setTimeout(read, 5000);
      }
    }
    void read();
    return () => { request.abort(); clearTimeout(timer); };
  }, [path, sending, refresh]);

  async function start(input: RunRequest) {
    if (!csrf || busy.current) return;
    busy.current = true;
    setSending(true);
    setStartFailure(undefined);
    try {
      const run = await api<RecoveryPlanRun>(path, "POST", input, csrf);
      setHistory(current => [run, ...(current ?? []).filter(item => item.id !== run.id)]);
      setRunID(run.id);
      setRepeat(undefined);
      setRefresh(current => current + 1);
    } catch (error) {
      setStartFailure(error);
      setRepeat(!(error instanceof RequestError) || error.status >= 500 ? input : undefined);
    } finally {
      busy.current = false;
      setSending(false);
    }
  }

  return <div className="recovery-plan-runs">
    <div className="vm-power-actions">
      <button type="button" className="primary"
        disabled={!csrf || sending || (!repeat && (!history || history.some(run => run.status === "running")))}
        onClick={() => void start(repeat ?? { id: crypto.randomUUID(), revision: plan.revision })}>
        {repeat ? t("Send samme planøvelse igen", "Submit the same plan exercise again") :
          t("Afprøv planen isoleret", "Run isolated plan exercise")}
      </button>
      {repeat && <button className="secondary" type="button" disabled={sending} onClick={() => setRepeat(undefined)}>
        {t("Luk genforsøg", "Close retry")}</button>}
    </div>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {startFailure != null && <p className="error" role="alert">{errorText(startFailure, t)}</p>}
    {selected && <>
      <label>{t("Øvelseshistorik", "Exercise history")}
        <select value={selected.id} onChange={event => setRunID(event.currentTarget.value)}>
          {history?.map(run => <option key={run.id} value={run.id}>{date.format(new Date(run.startedAt))} · {state(run.status, t)}</option>)}
        </select>
      </label>
      <RecoveryPlanRunView key={selected.id} run={selected} t={t} showJob={showJob} vmName={vmName} hostName={hostName} />
    </>}
  </div>;
}

function RecoveryPlanRunView({ run, t, showJob, vmName, hostName }: {
  run: RecoveryPlanRun; t: Translate; showJob?: (id: string) => void;
  vmName: (id: string) => string; hostName: (id: string) => string;
}) {
  const [detail, setDetail] = useState<RecoveryPlanRunDetail>();
  const [failure, setFailure] = useState<unknown>();
  useEffect(() => {
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const result = await api<RecoveryPlanRunDetail>("/recovery/plan-runs/" + run.id, "GET", undefined, undefined, { signal: request.signal });
        if (request.signal.aborted) return;
        setDetail(result);
        setFailure(undefined);
        if (result.status === "running") timer = setTimeout(read, 3000);
      } catch (error) {
        if (!request.signal.aborted) {
          setFailure(error);
          timer = setTimeout(read, 5000);
        }
      }
    }
    void read();
    return () => { request.abort(); clearTimeout(timer); };
  }, [run.id]);
  const summary = detail ?? run;
  const networkJobID = detail?.networkJobId;
  const metric = (seconds: number | undefined, targetMet: boolean | undefined) => seconds === undefined ? t("Ikke målt", "Not measured") :
    seconds + " s · " + (targetMet ? t("Inden for målet", "Within target") : t("Over målet", "Over target"));
  return <>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    <dl className="properties" aria-label={t("Resultat for planøvelse", "Plan exercise result")}>
      <dt>{t("Status", "Status")}</dt><dd role="status">{state(summary.status, t)}</dd>
      <dt>{t("Målt RPO", "Measured RPO")}</dt><dd>{metric(summary.actualRpoSeconds, summary.rpoTargetMet)}</dd>
      <dt>{t("Målt RTO", "Measured RTO")}</dt><dd>{metric(summary.actualRtoSeconds, summary.rtoTargetMet)}</dd>
    </dl>
    {networkJobID && showJob && <button className="secondary" type="button" onClick={() => showJob(networkJobID)}>
      {t("Vis testopgave", "View exercise job")}</button>}
    {detail && <ol className="recovery-plan-vms">{detail.steps.map(step => {
      const jobID = step.jobId;
      const network = detail.config.vms[step.position]?.exerciseNetwork;
      return <li key={step.position}>
      <div className="vm-power-actions">
        <strong>{vmName(step.vmId)}</strong><span>{hostName(step.destinationHostId)}</span>
        <span className="status" data-state={step.status}>{state(step.status, t)}</span>
        {jobID && showJob && <button className="secondary" type="button" onClick={() => showJob(jobID)}>
          {t("Vis testopgave", "View exercise job")}</button>}
      </div>
      {step.errorCode && <small>{errorText(new RequestError(409, step.errorCode), t)}</small>}
      {step.addressVerified !== undefined && network && <small>
        {network.ipv4} · {step.addressVerified ?
          t("Adresse bekræftet", "Address verified") : t("Adresse kunne ikke bekræftes", "Address could not be verified")}
      </small>}
      {step.result && <details><summary>{t("Testrapport", "Exercise report")}</summary><ReplicaExerciseReport result={step.result} t={t} /></details>}
    </li>;
    })}</ol>}
  </>;
}
