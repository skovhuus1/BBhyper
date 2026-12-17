import { StudioExplorer } from "./studio-explorer";
import { PageSummary } from "./page-summary";
import { useEffect, useState, type FormEvent } from "react";
import { api, type Host, type QuorumMembershipAction, type QuorumMembershipJob, type QuorumMembershipRequest, type QuorumObservation } from "./api";
import { errorText, quorumMembershipLabel, type Language, type Translate } from "./i18n";

type Check = { observation?: QuorumObservation; error?: unknown; busy: boolean };

export default function Quorum({ hosts, loaded, language, t, csrf, onQueued }: {
  hosts: Host[];
  loaded: boolean;
  language: Language;
  t: Translate;
  csrf?: string;
  onQueued: (id: string) => void;
}) {
  const [selectedID, setSelectedID] = useState("");
  const host = hosts.find(item => item.id === selectedID) ?? hosts[0];
  return <>
    <header className="page-heading">
      <div><h1>{t("Klyngeadministration", "Cluster administration")}</h1>
        <p>{t("Medlemmer, stemmer og quorum i de tilsluttede klynger.", "Members, votes and quorum in the connected clusters.")}</p></div>
      {host && <label>{t("Aflæs fra vært", "Observe from host")}
        <select value={host.id} onChange={event => setSelectedID(event.currentTarget.value)}>
          {hosts.map(item => <option key={item.id} value={item.id}>{item.name} · {item.datacenter}</option>)}
        </select>
      </label>}
    </header>
    {loaded && hosts.length > 0 && <PageSummary label={t("Klyngeoverblik", "Cluster overview")} items={[
      {label:t("Klynger", "Clusters"), value:new Set(hosts.flatMap(item => item.clusterId ? [item.clusterId] : [])).size, icon:"cluster"},
      {label:t("Værter", "Hosts"), value:hosts.length, icon:"host"},
      {label:t("Forbundne", "Reachable"), value:hosts.filter(item => item.status === "reachable").length, icon:"pulse"},
    ]} />}
    {host ? <QuorumStatus key={host.id} host={host} language={language} t={t} csrf={csrf} onQueued={onQueued} /> :
      <p className="empty" role="status">{loaded ? t("Tilslut en vært for at læse dens quorumstatus.", "Connect a host to read its quorum status.") :
        t("Henter værter…", "Loading hosts…")}</p>}
  </>;
}

function QuorumStatus({ host, language, t, csrf, onQueued }: {
  host: Host;
  language: Language;
  t: Translate;
  csrf?: string;
  onQueued: (id: string) => void;
}) {
  const [check, setCheck] = useState<Check>({ busy: true });
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    let active = true;
    let pending: AbortController | undefined;
    let next: ReturnType<typeof setTimeout>;
    async function read() {
      if (pending || document.hidden) return;
      const request = new AbortController();
      pending = request;
      setCheck(current => ({ ...current, busy: true }));
      try {
        const observation = await api<QuorumObservation>(`/hosts/${host.id}/quorum`, "GET", undefined, undefined, { signal: request.signal });
        if (active && !request.signal.aborted) setCheck({ observation, busy: false });
      } catch (error) {
        if (active && !request.signal.aborted) setCheck({ error, busy: false });
      } finally {
        if (pending === request) {
          pending = undefined;
          if (active && !document.hidden) next = setTimeout(read, 15_000);
        }
      }
    }
    function onVisibilityChange() {
      clearTimeout(next);
      if (document.hidden) {
        pending?.abort();
        pending = undefined;
      } else {
        void read();
      }
    }
    document.addEventListener("visibilitychange", onVisibilityChange);
    void read();
    return () => {
      active = false;
      pending?.abort();
      clearTimeout(next);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [host.id, refresh]);

  const status = check.observation;
  const names = status?.hostNames ?? {};
  const memberName = (id: string, name?: string) => names[id] || name || id;
  const leader = status?.members?.find(member => member.id === status.leaderId);
  const canChange = !!(csrf && status?.manageable && status.clusterId);
  const [draft, setDraft] = useState<{ request: QuorumMembershipRequest; name?: string }>();
  const [peer, setPeer] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const [submitted, setSubmitted] = useState<(QuorumMembershipRequest & { confirmed: boolean })>();
  const [sending, setSending] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);

  function prepare(kind: QuorumMembershipAction, memberId?: string, name?: string) {
    if (!status?.clusterId || !canChange || sending) return;
    setPeer("");
    setConfirmed(false);
    setSubmitted(undefined);
    setFailure(null);
    setDraft({ request: { id: crypto.randomUUID(), clusterId: status.clusterId, kind, memberId }, name });
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!csrf || !draft || sending || draft.request.clusterId !== status?.clusterId || !canChange ||
      (draft.request.kind === "remove" && !confirmed)) return;
    const body = submitted ?? {
      ...draft.request, peerUrl: draft.request.kind === "add-learner" ? peer.trim() : undefined, confirmed,
    };
    setSubmitted(body);
    setSending(true);
    setFailure(null);
    try {
      const job = await api<QuorumMembershipJob>(`/hosts/${host.id}/quorum-membership`, "POST", body, csrf);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
    } finally {
      setSending(false);
    }
  }
  const states: Record<QuorumObservation["state"], [string, string]> = {
    confirmed: ["Quorum bekræftet", "Quorum confirmed"],
    unavailable: ["Quorum kunne ikke bekræftes", "Quorum could not be confirmed"],
    unconfigured: ["Værten er ikke tilsluttet et quorum", "This host has not been enrolled in a quorum"],
    configuration_error: ["Værtens quorumkonfiguration er ugyldig", "This host has an invalid quorum configuration"],
    authorization_disabled: ["Adgangskontrol er slået fra på quorumet", "Quorum access control is disabled"],
  };
  return <section className="surface" aria-label={t("Quorumstatus", "Quorum status")}>
    <header className="section-heading quorum-status-heading">
      <h2>{host.name}</h2>
      {canChange && <button type="button" className="secondary" disabled={sending} onClick={() => prepare("add-learner")}>
        {quorumMembershipLabel("add-learner", t)}
      </button>}
      <button type="button" className="secondary trailing" disabled={check.busy} onClick={() => setRefresh(value => value + 1)}>
        {t("Opdatér status", "Refresh status")}
      </button>
    </header>
    <div className="quorum-summary" aria-live="polite">
      {check.error ? <p role="alert">{errorText(check.error, t)}</p> :
        status ? <p><strong>{t(...states[status.state])}</strong></p> : <p>{t("Henter quorumstatus…", "Loading quorum status…")}</p>}
      {status?.state === "unconfigured" && host.capabilities.installationRole === "quorum" && <p className="muted">{t(
        "Vælg en vært i det eksisterende quorum, og tilføj et medlem uden stemmeret. Åbn opgaven for at klargøre denne vært.",
        "Select a host in the existing quorum and add a learner. Open that task to provision this host.")}</p>}
      {status && <dl className="properties">
        {status.clusterId && <><dt>{t("Klynge-id", "Cluster ID")}</dt><dd className="mono digest">{status.clusterId}</dd></>}
        {status.state === "confirmed" && <>
          <dt>{t("Stemmeberettigede medlemmer", "Voting members")}</dt><dd>{status.voters}</dd>
          <dt>{t("Stemmer krævet for quorum", "Votes required for quorum")}</dt><dd>{status.votesRequired}</dd>
          <dt>{t("Bekræftet leder", "Confirmed leader")}</dt>
          <dd>{leader ? memberName(leader.id, leader.name) : t("Afventer observation", "Awaiting observation")}</dd>
        </>}
        <dt>{t("Observeret", "Observed")}</dt>
        <dd><time dateTime={status.observedAt}>{new Intl.DateTimeFormat(language === "da" ? "da-DK" : "en-GB", {
          dateStyle: "short", timeStyle: "medium",
        }).format(new Date(status.observedAt))}</time></dd>
      </dl>}
    </div>
    {draft && <form className="quorum-membership-form" onSubmit={submit}
      aria-label={quorumMembershipLabel(draft.request.kind, t)}>
      <h3>{quorumMembershipLabel(draft.request.kind, t)}</h3>
      {draft.name && <p>{draft.name} · <span className="mono">{draft.request.memberId}</span></p>}
      {draft.request.kind === "add-learner" && <label>{t("Peerværtens HTTPS-adresse med port", "Peer HTTPS address with port")}
        <input type="url" required maxLength={512} placeholder="https://node4.example.test:2380" value={peer}
          disabled={!!submitted} onChange={event => setPeer(event.currentTarget.value)} />
      </label>}
      {draft.request.kind === "remove" && <label className="checkbox"><input type="checkbox" required checked={confirmed}
        disabled={!!submitted} onChange={event => setConfirmed(event.currentTarget.checked)} />
        {t("Jeg bekræfter, at dette medlem skal fjernes fra quorumet.", "I confirm removal of this quorum member.")}
      </label>}
      {failure ? <p className="error" role="alert">{errorText(failure, t)}</p> : null}
      <div className="form-actions">
        <button type="button" className="secondary" disabled={sending} onClick={() => setDraft(undefined)}>{t("Luk", "Close")}</button>
        <button type="submit" className="primary" disabled={!canChange || sending || status?.clusterId !== draft.request.clusterId ||
          (draft.request.kind === "add-learner" && !peer.trim()) || (draft.request.kind === "remove" && !confirmed)}>
          {sending ? t("Opretter opgave…", "Queuing job…") : t("Opret opgave", "Queue job")}
        </button>
      </div>
    </form>}
    {status?.members&&<StudioExplorer label={t("Quorumkort","Quorum map")} t={t} entries={status.members.map(m=>({
      id:m.id,title:memberName(m.id,m.name),note:m.id,icon:"host",
      path:[{label:t("Leder","Leader"),value:status.leaderId?memberName(status.leaderId,status.members?.find(x=>x.id===status.leaderId)?.name):"—"},
        {label:t("Rolle","Role"),value:m.id===status.leaderId?t("Leder","Leader"):m.learner?t("Uden stemmeret","Learner"):t("Stemmeberettiget","Voter")},
        {label:t("Kontakt","Contact"),value:m.contactConfirmed?t("Bekræftet","Confirmed"):t("Ukendt","Unknown")}]
    }))}/>}
    {status?.members && <div className="table-wrap">
      <table aria-label={t("Quorummedlemmer", "Quorum members")}>
        <thead><tr><th scope="col">{t("Medlem", "Member")}</th><th scope="col">{t("Rolle", "Role")}</th>
          <th scope="col">{t("Kontakt fra værten", "Contact from host")}</th>
          {canChange && <th scope="col">{t("Handlinger", "Actions")}</th>}</tr></thead>
        <tbody>{status.members.map(member => <tr key={member.id}>
          <th scope="row">{member.name || names[member.id] ?
            <>{memberName(member.id, member.name)}<br /><small className="mono">{member.id}</small></> : member.id}</th>
          <td>{member.id === status.leaderId ? t("Leder", "Leader") :
            member.learner ? t("Uden stemmeret", "Learner") : t("Stemmeberettiget", "Voter")}</td>
          <td>{member.contactConfirmed ? t("Bekræftet", "Confirmed") : t("Ukendt", "Unknown")}</td>
          {canChange && <td><div className="quorum-member-actions">
            {member.learner && <button type="button" className="secondary" disabled={sending || !member.name}
              onClick={() => prepare("promote-learner", member.id, memberName(member.id, member.name))}>
              {quorumMembershipLabel("promote-learner", t)}
            </button>}
            <button type="button" className="secondary" disabled={sending || (!member.learner && (status.voters ?? 0) <= 3)}
              onClick={() => prepare("remove", member.id, memberName(member.id, member.name))}>
              {quorumMembershipLabel("remove", t)}
            </button>
          </div></td>}
        </tr>)}</tbody>
      </table>
    </div>}
  </section>;
}
