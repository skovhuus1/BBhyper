import { useEffect, useState } from "react";
import { api } from "./api";
import { errorText, type Translate } from "./i18n";

type Entry = { delegated?: boolean; power?: boolean; status?: string; lastPower?: string; unavailable?: boolean; kind: string; id: string; name: string; direct: string[]; inherited: string[] };

export function InventoryAccess({ account, csrf, t, delegate, controlsOnly }: { delegate?: boolean; controlsOnly?: boolean; account?: string; csrf?: string; t: Translate }) {
  const [open, setOpen] = useState(!account);
  const [items, setItems] = useState<Entry[]>();
  const [query, setQuery] = useState("");
  const [version, setVersion] = useState(0);
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const path = account ? "/identity/users/" + encodeURIComponent(account) + "/access" : "/identity/access";
  const kinds: Record<string, string> = { datacenter: "Datacenter", cluster: t("Klynge", "Cluster"), host: t("Vært", "Host"),
    vm: "VM", storage: t("Lager","Storage"), container: "Container", "backup-server": t("Backupvært","Backup host") };
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    setFailure(null);
    setItems(undefined);
    api<Entry[]>(path, "GET", undefined, undefined, {signal: controller.signal}).then(rows => {
      if (!controller.signal.aborted) setItems(rows);
    }).catch(error => { if (!controller.signal.aborted) setFailure(error); });
    return () => controller.abort();
  }, [path, open, version]);

  async function change(row: Entry, grant: boolean, power = false) {
    if (!account || !csrf || busy) return;
    setBusy(true);
    setFailure(null);
    setNotice("");
    try {
      await api(path, "PATCH", {kind: row.kind, id: row.id, role: power ? "infrastructure-operator" : "read-only", ...(power ? {power:true} : {}), grant}, csrf);
      setNotice(power ? (grant ? t("VM-styring tildelt.", "VM control granted.") : t("Den direkte operatørrolle er fjernet.", "Direct operator role removed.")) : grant ? t("Direkte læseadgang tilføjet.", "Direct read access added.") :
        t("Direkte læseadgang fjernet. Arvede rettigheder gælder stadig.", "Direct read access removed. Inherited rights still apply."));
      setVersion(v => v + 1);
    } catch (error) { setFailure(error); }
    finally { setBusy(false); }
  }
  const actions: Record<string,string> = {
    start:t("Start","Start"), shutdown:t("Luk ned","Shut down"), pause:t("Sæt på pause","Pause"),
    resume:t("Fortsæt","Resume"), reboot:t("Genstart","Restart"), "force-stop":t("Gennemtving stop","Force stop")
  };
  async function control(row: Entry, action: string) {
    if (busy || !csrf || account || !row.power) return;
    if (!window.confirm(actions[action] + " · " + row.name + " (" + row.id + ")?" +
      (action==="force-stop" ? t(" Ikke-gemte data går tabt."," Unsaved data will be lost.") : ""))) return;
    setBusy(true); setFailure(null); setNotice("");
    try {
      const job = await api<{id:string}>(path + "/" + encodeURIComponent(row.id) + "/power","POST",
        {id:crypto.randomUUID(),action,confirmed:true},csrf);
      setNotice(t("Opgave modtaget","Job accepted") + " · " + job.id);
      setVersion(v=>v+1);
    } catch (error) {setFailure(error);}
    finally {setBusy(false);}
  }
  const visible = controlsOnly ? items?.filter(row=>row.power) : items;
  if (controlsOnly && !visible?.length && !failure) return null;
  const matches = visible?.filter(row => [kinds[row.kind], row.name, row.id].join(" ").toLowerCase().includes(query.trim().toLowerCase()));
  return <section className="inventory-grants surface">
    <header className="section-heading">
      <h3>{t("Ressourceadgang","Resource access")}</h3>
      {account && <button className="secondary" type="button" disabled={busy} aria-expanded={open} onClick={() => setOpen(v => !v)}>
        {open ? t("Luk", "Close") : t("Vis adgang", "Show access")}</button>}
    </header>
    {open && <div>
      {!account && <button className="secondary" type="button" disabled={busy} onClick={()=>setVersion(v=>v+1)}>{t("Opdatér status","Refresh status")}</button>}
      {account && csrf && <p>{t("Adgang gælder også underliggende ressourcer. Fjernelse af en direkte rolle ændrer ikke organisationens roller.",
        "Access includes child resources. Removing a direct role leaves organization roles unchanged.")}</p>}
      <div className="account-actions"><input type="search" aria-label={t("Søg i ressourcer", "Search resources")} placeholder={t("Navn, type eller ID", "Name, type or ID")} value={query} onChange={e => setQuery(e.target.value)}/>
        <button type="button" className="secondary" disabled={busy} onClick={() => setVersion(v => v+1)}>{t("Opdatér","Refresh")}</button></div>
      {failure !== null && <p className="error" role="alert">{errorText(failure,t)}</p>}
      {notice && <p role="status">{notice}</p>}
      {!items && failure === null && <p role="status">{t("Henter adgang…","Loading access…")}</p>}
      {matches?.length === 0 && <p>{t("Ingen ressourcer fundet.","No resources found.")}</p>}
      <ul className="account-permissions">{matches?.map(row => {
        const direct = row.direct.includes("read-only");
        return <li key={row.kind + row.id}>
          <strong>{row.unavailable ? t("Utilgængelig ressource","Unavailable resource") : row.name}</strong> · {kinds[row.kind]} <small title={row.id}>{row.unavailable ? row.id : row.id.slice(0,8)}</small>
          {row.direct.length > 0 && <div>{t("Direkte","Direct")} · {row.direct.join(", ")}</div>}
          {row.inherited.length > 0 && <div>{t("Arvet","Inherited")} · {row.inherited.join(", ")}</div>}
          {!row.direct.length && !row.inherited.length && <div>{t("Ingen adgang","No access")}</div>}
          {account && csrf && (direct || !row.unavailable && !row.direct.length && !row.inherited.length) && <button className="secondary" type="button" disabled={busy}
            onClick={() => void change(row,!direct)}>{direct ? t("Fjern direkte læseadgang", "Remove direct read access") : t("Giv læseadgang", "Grant read access")}</button>}
          {account && csrf && delegate && ["host","cluster","datacenter","vm"].includes(row.kind) && (row.delegated || !row.unavailable) &&
            <button type="button" className="secondary" disabled={busy} onClick={()=>{
              if(window.confirm((row.delegated?t("Fjern operatørrollen fra","Remove operator role from"):t("Giv læseadgang og styring af alle VM’er under","Grant read access and control of all VMs under"))+" "+(row.name||row.id)+"?"))
                void change(row,!row.delegated,true);
            }}>{row.delegated?t("Fjern VM-styring","Remove VM control"):t("Giv VM-styring","Grant VM control")}</button>}
          {row.power && <div>{t("VM-styring","VM control")} · {row.status}
            {row.lastPower && <span> · {t("Seneste opgave","Last job")} {row.lastPower}</span>}
          </div>}
          {!account && csrf && row.power && <div className="account-actions">
            {(row.status==="running"?["shutdown","pause","reboot","force-stop"]:row.status==="paused"?["resume","force-stop"]:row.status==="stopped"?["start"]:[]).map(action=>
              <button type="button" className="secondary" key={action} disabled={busy || ["queued","running","retrying","recovery_required"].includes(row.lastPower??"")}
                onClick={()=>void control(row,action)}>{actions[action]}</button>)}
          </div>}
        </li>;
      })}</ul>
    </div>}
  </section>;
}
