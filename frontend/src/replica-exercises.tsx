import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type ReplicaExerciseJob, type ReplicaExercisePoint, type ReplicaExerciseSettings } from "./api";
import { errorText, type Translate } from "./i18n";
import { ReplicaExerciseReport } from "./replica-exercise-report";

const pointsPath = "/recovery/replica-points";
const activeStatuses = ["queued", "running", "retrying", "recovery_required"];
type Page = { points: ReplicaExercisePoint[]; nextOffset?: number };
type Submission = { pointId: string; body: ReplicaExerciseSettings & { id: string } };

function exerciseStatus(status: string | undefined, t: Translate) {
  switch (status) {
    case "queued": return t("I kø", "Queued");
    case "running": return t("Kører", "Running");
    case "retrying": return t("Prøver igen", "Retrying");
    case "recovery_required": return t("Afventer genoptagelse", "Awaiting resumption");
    case "completed": return t("Fuldført", "Completed");
    case "failed": return t("Fejlet", "Failed");
    default: return t("Ingen øvelse endnu", "No exercise yet");
  }
}

export function ReplicaExercises({ csrf, showJob, t }: { csrf?: string; showJob?: (id: string) => void; t: Translate }) {
  const [offset, setOffset] = useState(0);
  const [page, setPage] = useState<Page>();
  const [selected, setSelected] = useState("");
  const [refresh, setRefresh] = useState(0);
  const [readError, setReadError] = useState<unknown>();
  const [actionError, setActionError] = useState<unknown>();
  const [timeout, setTimeoutSeconds] = useState(240);
  const [application, setApplication] = useState("");
  const [argumentsText, setArgumentsText] = useState("");
  const [sending, setSending] = useState(false);
  const [repeat, setRepeat] = useState<Submission>();
  const busy = useRef(false);
  const point = page?.points.find(item => item.id === selected) ?? page?.points[0];
  const last = point?.lastExercise;
  const date = new Intl.DateTimeFormat(t("da-DK", "en-GB"), { dateStyle: "short", timeStyle: "medium" });

  useEffect(() => {
    if (sending) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const page = await api<Page>(pointsPath + "?offset=" + offset, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setPage(page);
          setReadError(undefined);
        }
      } catch (error) {
        if (!request.signal.aborted) setReadError(error);
      } finally {
        if (!request.signal.aborted) timer = setTimeout(read, 5000);
      }
    }
    void read();
    return () => { request.abort(); clearTimeout(timer); };
  }, [offset, refresh, sending]);

  async function send(submission: Submission) {
    if (!csrf || busy.current) return;
    busy.current = true;
    setSending(true);
    setActionError(undefined);
    try {
      const job = await api<ReplicaExerciseJob>(pointsPath + "/" + submission.pointId + "/exercises", "POST", submission.body, csrf);
      setPage(current => current ? { ...current, points: current.points.map(item => item.id === submission.pointId ?
        { ...item, lastExercise: { id: job.id, status: job.status, errorCode: job.errorCode, result: job.result } } : item) } : current);
      setRepeat(undefined);
      setRefresh(current => current + 1);
      showJob?.(job.id);
    } catch (error) {
      setRepeat(!(error instanceof RequestError) || error.status >= 500 ? submission : undefined);
      setActionError(error);
    } finally {
      busy.current = false;
      setSending(false);
    }
  }

  async function resume(id: string) {
    if (!csrf || busy.current) return;
    busy.current = true;
    setSending(true);
    setActionError(undefined);
    try {
      await api("/jobs/" + id + "/resume-replica-exercise", "POST", undefined, csrf);
      setRefresh(current => current + 1);
      showJob?.(id);
    } catch (error) {
      setActionError(error);
    } finally {
      busy.current = false;
      setSending(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!point?.available || repeat || (last && activeStatuses.includes(last.status))) return;
    const executable = application.trim();
    void send({ pointId: point.id, body: { id: crypto.randomUUID(), timeoutSeconds: timeout, application: executable || undefined,
      arguments: executable && argumentsText ? argumentsText.split(/\r?\n/) : undefined } });
  }

  function pageTo(value: number) {
    setPage(undefined);
    setSelected("");
    setActionError(undefined);
    setOffset(value);
  }

  return <section className="surface page-section-target" tabIndex={-1} id="recovery-replica-exercises"
    aria-labelledby="recovery-replica-heading">
    <header className="section-heading">
      <h2 id="recovery-replica-heading">{t("Isolerede replikaøvelser", "Isolated replica exercises")}</h2>
      <button className="secondary" type="button" onClick={() => setRefresh(current => current + 1)}>
        {t("Opdatér punkter", "Refresh points")}
      </button>
    </header>
    {readError != null && <p className="error" role="alert">{errorText(readError, t)}</p>}
    {!page && readError == null && <p className="empty" role="status">{t("Henter bekræftede punkter…", "Loading confirmed points…")}</p>}
    {page?.points.length === 0 && <p className="empty">{t("Der er endnu ingen bekræftede replikapunkter mellem værter.",
      "There are no confirmed replica points between hosts yet.")}</p>}
    {point && <div className="replica-exercise-layout">
      <div className="table-wrap">
        <table className="resource-table" aria-label={t("Bekræftede replikapunkter", "Confirmed replica points")}>
          <thead><tr><th scope="col">VM</th><th scope="col">{t("Mål", "Destination")}</th>
            <th scope="col">{t("Kildetidspunkt", "Capture time")}</th><th scope="col">{t("Seneste øvelse", "Latest exercise")}</th></tr></thead>
          <tbody>{page?.points.map(item => <tr key={item.id} data-selected={point.id === item.id}>
            <th scope="row"><button className="resource-link" type="button" aria-pressed={point.id === item.id}
              disabled={sending || Boolean(repeat)} onClick={() => { setSelected(item.id); setActionError(undefined); }}>
              <span><strong>{item.vmName}</strong>{item.sourceHostName && <small>{item.sourceHostName}</small>}</span>
            </button></th>
            <td>{item.destinationHostName}<small>{item.storeName}</small></td>
            <td><time dateTime={item.receipt.capturedAt}>{date.format(new Date(item.receipt.capturedAt))}</time></td>
            <td><span className="status" data-state={item.lastExercise?.status}>{exerciseStatus(item.lastExercise?.status, t)}</span></td>
          </tr>)}</tbody>
        </table>
      </div>
      <div className="replica-exercise-detail">
        <h3>{point.vmName}</h3>
        <p className="field-note">{t("Testgæsten starter uden netkort på", "The test guest starts without a network adapter on")} {point.destinationHostName}.</p>
        {!point.available && <p className="field-note">{t("Målværten eller mållageret er utilgængeligt for øvelser.",
          "The destination host or datastore is unavailable for exercises.")}</p>}
        {last && <>
          <div className="vm-power-actions">
            <span className="status" role="status" data-state={last.status}>{exerciseStatus(last.status, t)}</span>
            {showJob && <button className="secondary" type="button" onClick={() => showJob(last.id)}>{t("Vis opgave", "View job")}</button>}
            {last.status === "recovery_required" && <button className="secondary" type="button" disabled={!csrf || sending || Boolean(repeat)}
              onClick={() => void resume(last.id)}>{t("Genoptag øvelse", "Resume exercise")}</button>}
          </div>
          {last.errorCode && <p className="field-note">{errorText(new RequestError(409, last.errorCode), t)}</p>}
          {last.result && <ReplicaExerciseReport result={last.result} t={t} />}
        </>}
        {actionError != null && <p className="error" role="alert">{errorText(actionError, t)}</p>}
        {repeat ? <div className="vm-power-actions">
          <button className="secondary" type="button" disabled={!csrf || sending}
            onClick={() => void send(repeat)}>{t("Send samme øvelse igen", "Submit the same exercise again")}</button>
          <button className="secondary" type="button" disabled={sending} onClick={() => { setRepeat(undefined); setActionError(undefined); }}>
            {t("Luk genforsøg", "Close retry")}
          </button>
        </div> :
          <form className="installation-confirmation" onSubmit={submit}>
            <label>{t("Tidsgrænse (sekunder)", "Timeout (seconds)")}
              <input type="number" min={1} max={1800} required value={timeout || ""} disabled={sending}
                onChange={event => setTimeoutSeconds(Number(event.currentTarget.value))} />
            </label>
            <details>
              <summary>{t("Helbredstjek i gæsten", "Guest health check")}</summary>
              <label>{t("Programsti", "Executable path")}
                <input type="text" maxLength={512} value={application} disabled={sending} onChange={event => setApplication(event.currentTarget.value)} />
              </label>
              <label>{t("Argumenter, ét pr. linje", "Arguments, one per line")}
                <textarea rows={3} maxLength={4096} value={argumentsText} disabled={sending || !application.trim()}
                  onChange={event => setArgumentsText(event.currentTarget.value)} />
              </label>
            </details>
            <button type="submit" className="primary" disabled={!csrf || !point.available || sending || Boolean(last && activeStatuses.includes(last.status))}>
              {t("Start isoleret øvelse", "Start isolated exercise")}
            </button>
          </form>}
      </div>
    </div>}
    {(offset > 0 || page?.nextOffset !== undefined) && <div className="filters">
      <button type="button" className="secondary" disabled={offset === 0 || sending || Boolean(repeat)}
        onClick={() => pageTo(Math.max(0, offset - 25))}>{t("Forrige side", "Previous page")}</button>
      <button type="button" className="secondary" disabled={page?.nextOffset === undefined || sending || Boolean(repeat)}
        onClick={() => { if (page?.nextOffset) pageTo(page.nextOffset); }}>{t("Næste side", "Next page")}</button>
    </div>}
  </section>;
}
