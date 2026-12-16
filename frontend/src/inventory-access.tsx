import { useEffect, useState } from "react";
import { api } from "./api";
import { errorText, type Translate } from "./i18n";

type Entry = { unavailable?: boolean; kind: string; id: string; name: string; direct: string[]; inherited: string[] };

export function InventoryAccess({ account, csrf, t }: { account?: string; csrf?: string; t: Translate }) {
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

  async function change(row: Entry, grant: boolean) {
    if (!account || !csrf || busy) return;
    setBusy(true);
    setFailure(null);
    setNotice("");
    try {
      await api(path, "PATCH", {kind: row.kind, id: row.id, role: "read-only", grant}, csrf);
      setNotice(grant ? t("Direkte læseadgang tilføjet.", "Direct read access added.") :
        t("Direkte læseadgang fjernet. Arvede rettigheder gælder stadig.", "Direct read access removed. Inherited rights still apply."));
      setVersion(v => v + 1);
    } catch (error) { setFailure(error); }
    finally { setBusy(false); }
  }
  const matches = items?.filter(row => [kinds[row.kind], row.name, row.id].join(" ").toLowerCase().includes(query.trim().toLowerCase()));
  return <section className="inventory-grants surface">
    <header className="section-heading">
      <h3>{t("Læseadgang til ressourcer","Resource read access")}</h3>
      {account && <button className="secondary" type="button" disabled={busy} aria-expanded={open} onClick={() => setOpen(v => !v)}>
        {open ? t("Luk", "Close") : t("Vis adgang", "Show access")}</button>}
    </header>
    {open && <div>
      {csrf && <p>{t("Adgang gælder også underliggende ressourcer. Fjernelse af en direkte rolle ændrer ikke organisationens roller.",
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
          {csrf && (direct || !row.unavailable && !row.direct.length && !row.inherited.length) && <button className="secondary" type="button" disabled={busy}
            onClick={() => void change(row,!direct)}>{direct ? t("Fjern direkte læseadgang", "Remove direct read access") : t("Giv læseadgang", "Grant read access")}</button>}
        </li>;
      })}</ul>
    </div>}
  </section>;
}
