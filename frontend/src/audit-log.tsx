import { StudioExplorer } from "./studio-explorer";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { api } from "./api";
import { errorText, type Language, type Translate } from "./i18n";

const outcomes = {
  success: ["Gennemført", "Succeeded"],
  denied: ["Afvist", "Denied"],
  failed: ["Fejlet", "Failed"],
  queued: ["I kø", "Queued"],
  requested: ["Anmodet", "Requested"],
  recorded: ["Registreret", "Recorded"],
} satisfies Record<string, [string, string]>;

const actionLabels: Record<string, [string, string]> = {
  "auth.user.create": ["Opret bruger", "Create user"],
  "auth.user.change": ["Ændr bruger", "Change user"],
  "auth.user.role": ["Skift brugerrolle", "Change user role"],
  "auth.role.create": ["Opret brugerdefineret rolle", "Create custom role"],
  "auth.role.update": ["Rediger brugerdefineret rolle", "Edit custom role"],
  "auth.role.delete": ["Slet brugerdefineret rolle", "Delete custom role"],
  "auth.user.enable": ["Aktivér bruger", "Enable user"],
  "auth.user.disable": ["Deaktivér bruger", "Disable user"],
  "auth.bootstrap": ["Opret første administrator", "Create first administrator"],
  "auth.login": ["Log ind", "Sign in"],
  "auth.logout": ["Log ud", "Sign out"],
  "network.mirror.start": ["Start portspejling", "Start port mirroring"],
  "network.mirror.stop": ["Stop portspejling", "Stop port mirroring"],
};

type AuditEntry = {
  id: string;
  actorId: string;
  actor: string;
  action: string;
  subjectId?: string;
  subject?: string;
  result: keyof typeof outcomes;
  occurredAt: string;
};

type AuditPage = { entries: AuditEntry[]; next?: string };
type AuditQuery = { search: string; result: string; before: string };

export default function AuditLog({ language, t }: { language: Language; t: Translate }) {
  const [search, setSearch] = useState("");
  const [result, setResult] = useState("");
  const [query, setQuery] = useState<AuditQuery>({ search: "", result: "", before: "" });
  const [data, setData] = useState<AuditPage>();
  const [selectedID, setSelectedID] = useState<string>();
  const [failure, setFailure] = useState<unknown>(null);
  const [loading, setLoading] = useState(true);
  const detail = useRef<HTMLElement>(null);
  const selectedButton = useRef<HTMLButtonElement>(null);
  const selected = data?.entries.find(entry => entry.id === selectedID) ?? data?.entries[0];
  const formatDate = new Intl.DateTimeFormat(language === "da" ? "da-DK" : "en-GB",
    { dateStyle: "medium", timeStyle: "medium" });
  const actionLabel = (action: string) => actionLabels[action] ? t(...actionLabels[action]) : action;

  useEffect(() => {
    const controller = new AbortController();
    const params = new URLSearchParams(query);
    void api<AuditPage>("/audit?" + params, "GET", undefined, undefined, { signal: controller.signal }).then(page => {
      if (controller.signal.aborted) return;
      setData(previous => query.before && previous ? { ...page, entries: [...previous.entries, ...page.entries] } : page);
    }).catch(error => {
      if (!controller.signal.aborted) setFailure(error);
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false);
    });
    return () => controller.abort();
  }, [query]);

  function load(next: AuditQuery) {
    setFailure(null);
    setLoading(true);
    if (!next.before) {
      setData(undefined);
      setSelectedID(undefined);
    }
    setQuery(next);
  }

  function applyFilters(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    load({ search: search.trim(), result, before: "" });
  }

  function badge(value: AuditEntry["result"]) {
    const colors = { success: "reachable", denied: "unreachable", failed: "unreachable",
      queued: "paused", requested: "paused", recorded: "unknown" };
    return <span className="status" data-state={colors[value]}><i aria-hidden="true" />{t(...outcomes[value])}</span>;
  }

  return <>
    <header className="page-heading">
      <div className="page-heading-identity">
        <span className="page-heading-icon"><span className="symbol symbol-list" aria-hidden="true" /></span>
        <div><h1>{t("Auditlog", "Audit log")}</h1>
          <p>{t("Se hvem der udførte en handling, hvornår den skete, og hvad resultatet blev.",
            "See who performed an action, when it happened, and its result.")}</p></div>
      </div>
      <button type="button" className="secondary" disabled={loading} onClick={() => load({ ...query, before: "" })}>
        {t("Opdatér log", "Refresh log")}
      </button>
    </header>
    <div className="audit-layout">
      <section className="surface" aria-labelledby="audit-entries">
        <header className="section-heading"><h2 id="audit-entries">{t("Registrerede handlinger", "Recorded actions")}</h2></header>
        <form className="audit-filters" onSubmit={applyFilters}>
          <label>{t("Aktør, handling eller mål", "Actor, action or target")}
            <input type="search" maxLength={64} value={search} onChange={event => setSearch(event.currentTarget.value)} />
          </label>
          <label>{t("Resultat", "Result")}
            <select value={result} onChange={event => setResult(event.currentTarget.value)}>
              <option value="">{t("Alle resultater", "All results")}</option>
              {Object.entries(outcomes).map(([id, label]) => <option key={id} value={id}>{t(...label)}</option>)}
            </select>
          </label>
          <button type="submit" className="primary">{t("Søg", "Search")}</button>
        </form>
        {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
        {data&&<StudioExplorer timeline t={t} label={t("Hændelsesforløb","Audit timeline")} entries={[...data.entries].reverse().map(e=>({
          id:e.id,title:actionLabel(e.action),note:formatDate.format(new Date(e.occurredAt)),icon:"list",
          path:[{label:t("Aktør","Actor"),value:e.actor},{label:t("Mål","Target"),value:e.subject??e.subjectId},
            {label:t("Resultat","Result"),value:badge(e.result)}],
          action:t("Vis detaljer","View details"),open:button=>{
            selectedButton.current=button;
            setSelectedID(e.id);
            requestAnimationFrame(()=>detail.current?.focus());
          }
        }))}/>}
        {data && data.entries.length > 0 && <div className="table-wrap update-table audit-table">
          <table aria-labelledby="audit-entries" role="table">
            <thead role="rowgroup"><tr role="row">
              {[t("Tidspunkt", "Time"), t("Handling", "Action"), t("Aktør", "Actor"),
                t("Mål", "Target"), t("Resultat", "Result")].map(label => <th key={label} role="columnheader" scope="col">{label}</th>)}
            </tr></thead>
            <tbody role="rowgroup">{data.entries.map(entry => <tr key={entry.id} role="row" data-selected={entry.id === selected?.id || undefined}>
              <td role="cell"><span className="update-cell-label" aria-hidden="true">{t("Tidspunkt", "Time")}</span>
                <time dateTime={entry.occurredAt}>{formatDate.format(new Date(entry.occurredAt))}</time></td>
              <td role="cell"><span className="update-cell-label" aria-hidden="true">{t("Handling", "Action")}</span>
                <button type="button" className="workspace-link" aria-pressed={entry.id === selected?.id} onClick={event => {
                  setSelectedID(entry.id);
                  selectedButton.current = event.currentTarget;
                  if (window.matchMedia("(max-width: 64rem)").matches) detail.current?.focus();
                }}>
                  {actionLabel(entry.action)}
                </button></td>
              <td role="cell"><span className="update-cell-label" aria-hidden="true">{t("Aktør", "Actor")}</span>{entry.actor}</td>
              <td role="cell"><span className="update-cell-label" aria-hidden="true">{t("Mål", "Target")}</span>
                {entry.subject ?? entry.subjectId ?? "—"}</td>
              <td role="cell"><span className="update-cell-label" aria-hidden="true">{t("Resultat", "Result")}</span>{badge(entry.result)}</td>
            </tr>)}</tbody>
          </table>
        </div>}
        {data?.entries.length === 0 && <p className="empty" role="status">{query.search || query.result ?
          t("Ingen handlinger matcher søgningen.", "No actions match the filters.") :
          t("Der er endnu ingen registrerede handlinger.", "There are no recorded actions yet.")}</p>}
        {loading && <p className="empty" role="status">{t("Henter auditlog…", "Loading audit log…")}</p>}
        {data?.next && <footer className="audit-page-actions">
          <button type="button" className="secondary" disabled={loading} onClick={() => load({ ...query, before: data.next ?? "" })}>
            {t("Vis flere", "Show more")}
          </button>
        </footer>}
      </section>
      {selected && <aside ref={detail} className="surface audit-details" aria-labelledby="audit-details" tabIndex={-1}>
        <header className="section-heading"><h2 id="audit-details">{t("Hændelsesdetaljer", "Event details")}</h2></header>
        <dl className="properties" aria-live="polite">
          <dt>{t("Handling", "Action")}</dt><dd>{actionLabel(selected.action)}</dd>
          {actionLabels[selected.action] && <><dt>{t("Handlingskode", "Action code")}</dt><dd className="mono">{selected.action}</dd></>}
          <dt>{t("Resultat", "Result")}</dt><dd>{badge(selected.result)}</dd>
          <dt>{t("Tidspunkt", "Time")}</dt><dd><time dateTime={selected.occurredAt}>{formatDate.format(new Date(selected.occurredAt))}</time></dd>
          <dt>{t("Aktør", "Actor")}</dt><dd>{selected.actor}</dd>
          <dt>{t("Aktør-id", "Actor ID")}</dt><dd className="mono">{selected.actorId}</dd>
          {selected.subject && <><dt>{t("Mål", "Target")}</dt><dd>{selected.subject}</dd></>}
          {selected.subjectId && <><dt>{t("Mål-id", "Target ID")}</dt><dd className="mono">{selected.subjectId}</dd></>}
          <dt>{t("Hændelses-id", "Event ID")}</dt><dd className="mono">{selected.id}</dd>
        </dl>
        {selectedID && <footer className="audit-page-actions audit-detail-return">
          <button type="button" className="secondary" onClick={() => selectedButton.current?.focus()}>
            {t("Tilbage til handling", "Back to action")}
          </button>
        </footer>}
      </aside>}
    </div>
  </>;
}
