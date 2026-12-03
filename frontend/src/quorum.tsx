import { useEffect, useState } from "react";
import { api, type Host, type QuorumObservation } from "./api";
import { errorText, type Language, type Translate } from "./i18n";

type Check = { observation?: QuorumObservation; error?: unknown; busy: boolean };

export default function Quorum({ hosts, loaded, language, t }: {
  hosts: Host[];
  loaded: boolean;
  language: Language;
  t: Translate;
}) {
  const [selectedID, setSelectedID] = useState("");
  const host = hosts.find(item => item.id === selectedID) ?? hosts[0];
  return <>
    <header className="page-heading">
      <div><p className="breadcrumb">{t("Infrastruktur", "Infrastructure")}</p><h1>{t("Klyngequorum", "Cluster quorum")}</h1></div>
      {host && <label>{t("Aflæs fra vært", "Observe from host")}
        <select value={host.id} onChange={event => setSelectedID(event.currentTarget.value)}>
          {hosts.map(item => <option key={item.id} value={item.id}>{item.name} · {item.datacenter}</option>)}
        </select>
      </label>}
    </header>
    {host ? <QuorumStatus key={host.id} host={host} language={language} t={t} /> :
      <p className="empty" role="status">{loaded ? t("Tilslut en vært for at læse dens quorumstatus.", "Connect a host to read its quorum status.") :
        t("Henter værter…", "Loading hosts…")}</p>}
  </>;
}

function QuorumStatus({ host, language, t }: { host: Host; language: Language; t: Translate }) {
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
  const states: Record<QuorumObservation["state"], [string, string]> = {
    confirmed: ["Quorum bekræftet", "Quorum confirmed"],
    unavailable: ["Quorum kunne ikke bekræftes", "Quorum could not be confirmed"],
    unconfigured: ["Værten er ikke tilsluttet et quorum", "This host has not been enrolled in a quorum"],
    configuration_error: ["Værtens quorumkonfiguration er ugyldig", "This host has an invalid quorum configuration"],
    authorization_disabled: ["Adgangskontrol er slået fra på quorumet", "Quorum access control is disabled"],
  };
  return <section className="surface" aria-label={t("Quorumstatus", "Quorum status")}>
    <header className="section-heading">
      <h2>{host.name}</h2>
      <button type="button" className="secondary trailing" disabled={check.busy} onClick={() => setRefresh(value => value + 1)}>
        {t("Opdatér status", "Refresh status")}
      </button>
    </header>
    <div className="quorum-summary" aria-live="polite">
      {check.error ? <p role="alert">{errorText(check.error, t)}</p> :
        status ? <p><strong>{t(...states[status.state])}</strong></p> : <p>{t("Henter quorumstatus…", "Loading quorum status…")}</p>}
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
    {status?.members && <div className="table-wrap">
      <table aria-label={t("Quorummedlemmer", "Quorum members")}>
        <thead><tr><th scope="col">{t("Medlem", "Member")}</th><th scope="col">{t("Rolle", "Role")}</th>
          <th scope="col">{t("Kontakt fra værten", "Contact from host")}</th></tr></thead>
        <tbody>{status.members.map(member => <tr key={member.id}>
          <th scope="row">{member.name || names[member.id] ?
            <>{memberName(member.id, member.name)}<br /><small className="mono">{member.id}</small></> : member.id}</th>
          <td>{member.id === status.leaderId ? t("Leder", "Leader") :
            member.learner ? t("Uden stemmeret", "Learner") : t("Stemmeberettiget", "Voter")}</td>
          <td>{member.contactConfirmed ? t("Bekræftet", "Confirmed") : t("Ukendt", "Unknown")}</td>
        </tr>)}</tbody>
      </table>
    </div>}
  </section>;
}
