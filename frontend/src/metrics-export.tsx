import { StudioExplorer } from "./studio-explorer";
import { useEffect, useState, type FormEvent } from "react";
import { api } from "./api";
import { errorText, type Language, type Translate } from "./i18n";

type Token = {
  id: string;
  name: string;
  createdAt: string;
  expiresAt: string;
  scope?: string;
  ownerId?: string;
  enabled?: boolean;
  revokedAt: string | null;
};

export default function MetricsExport({ csrf, language, t, apiMode = false }: {
  apiMode?: boolean; csrf?: string; language: Language; t: Translate;
}) {
  const [scopes, setScopes] = useState<string[]>([]);
  const endpoint = apiMode ? "/tokens" : "/metrics/tokens";
  const title = apiMode ? t("API-tokens", "API tokens") : t("Målingstokens", "Metrics tokens");
  const scopeNames: Record<string, string> = {
    "inventory.read": t("Inventar", "Inventory"),
    "tasks.read": t("Opgaver", "Jobs"),
    "metrics.read": t("Målehistorik", "Metric history"),
    "features.read": t("Funktionsregister", "Feature registry"),
    "audit.read": t("Auditlog", "Audit log"),
  };
  const [tokens, setTokens] = useState<Token[]>();
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [disclosure, setDisclosure] = useState<{ token: Token; secret: string }>();
  const [confirm, setConfirm] = useState<string>();
  const [copied, setCopied] = useState<boolean>();
  const format = new Intl.DateTimeFormat(language === "da" ? "da-DK" : "en-GB", { dateStyle: "medium", timeStyle: "short" });

  useEffect(() => {
    let active = true;
    void api<{ tokens: Token[]; scopes?: string[] }>(endpoint).then(
      data => { if (active) { setTokens(data.tokens); setScopes(data.scopes ?? []); } },
      error => { if (active) setFailure(error); },
    );
    return () => { active = false; };
  }, [endpoint]);

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const form = event.currentTarget;
    const data = new FormData(form);
    setBusy(true);
    setFailure(null);
    try {
      const result = await api<{ token: Token; secret: string }>(endpoint, "POST", {
        ...(apiMode ? { scope: String(data.get("scope") ?? "") } : {}),
        name: String(data.get("name") ?? ""),
        days: Number(data.get("days")),
      }, csrf);
      setDisclosure(result);
      setCopied(undefined);
      setTokens(current => [result.token, ...(current ?? [])]);
      form.reset();
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  async function revoke(token: Token) {
    if (busy) return;
    setBusy(true);
    setFailure(null);
    try {
      await api(endpoint + "/" + encodeURIComponent(token.id) + "/revoke", "POST", undefined, csrf);
      setConfirm(undefined);
      if (disclosure?.token.id === token.id) setDisclosure(undefined);
      setTokens(current => current?.map(entry => entry.id === token.id
        ? { ...entry, revokedAt: new Date().toISOString() } : entry));
      const current = await api<{ tokens: Token[]; scopes?: string[] }>(endpoint);
      setTokens(current.tokens);
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  async function copy() {
    if (!disclosure) return;
    try {
      await navigator.clipboard.writeText(disclosure.secret);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }

  return <>
    <header className="page-heading">
      {apiMode ? <div><p className="breadcrumb">{t("Administration", "Administration")}</p><h1>{title}</h1></div> :
      <div><p className="breadcrumb">{t("Overvågning", "Monitoring")}</p><h1>{t("Målingseksport", "Metrics export")}</h1></div>}
    </header>
    {apiMode ? <section className="surface metric-export-endpoint">
      <p>{t("Hvert token giver læseadgang til ét område i organisationen. Det kræver, at ejeren fortsat har rettighederne. Brug tokenet uden sessionscookie.", "Each token grants read access to one area in the organization. The owner must retain the permissions. Use the token without a session cookie.")}</p>
      <code>Authorization: Bearer &lt;token&gt;</code>
    </section> : <section className="surface metric-export-endpoint" aria-label={t("Overvågningsintegration", "Monitoring integration")}>
      <code>{new URL("/metrics", window.location.href).href}</code>
      <div>
        <a className="secondary" href="/monitoring/bbhyper-prometheus.yml" download>{t("Prometheus-konfiguration", "Prometheus configuration")}</a>
        <a className="secondary" href="/monitoring/bbhyper-grafana.json" download>{t("Grafana-dashboard", "Grafana dashboard")}</a>
      </div>
    </section>}
    {failure != null && <p className="alert" role="alert">{errorText(failure, t)}</p>}
    <form className="surface metric-token-form" onSubmit={create}>
      <header className="section-heading"><h2>{apiMode ? t("Opret API-token", "Create API token") : t("Opret målingstoken", "Create metrics token")}</h2></header>
      <div className="fields">
        <label>{t("Navn", "Name")}<input name="name" required maxLength={100} /></label>
        {apiMode && <label>{t("Læseadgang", "Read access")}
          <select name="scope" required disabled={busy || !scopes.length}>
            {scopes.map(scope => <option key={scope} value={scope}>{scopeNames[scope] ?? scope} ({scope})</option>)}
          </select>
        </label>}
        <label>{t("Gyldig i dage", "Valid for days")}<input name="days" type="number" min={1} max={365} defaultValue={90} required /></label>
      </div>
      {apiMode && tokens && !scopes.length && <p role="status">{t("Din rolle har ingen læserettigheder til API-tokens.", "Your role has no read scopes available for API tokens.")}</p>}
      <div className="vm-form-actions"><button type="submit" className="primary" disabled={busy || !csrf || tokens === undefined || (apiMode && !scopes.length)}>
        {t("Opret token", "Create token")}
      </button></div>
    </form>
    {disclosure && <section className="surface metric-token-disclosure" aria-labelledby="metrics-token-once">
      <h2 id="metrics-token-once">{disclosure.token.name}</h2>
      <p>{apiMode ? t("Gem tokenet nu. Det vises kun én gang.", "Save the token now. It is shown only once.") : t("Kopiér tokenet til Prometheus. Det vises kun ved oprettelse.", "Copy the token to Prometheus. It is shown only when created.")}</p>
      <label>{apiMode ? t("API-token", "API token") : t("Målingstoken", "Metrics token")}
        <input readOnly value={disclosure.secret} onFocus={event => event.currentTarget.select()} autoComplete="off" spellCheck={false} />
      </label>
      <div className="metric-token-actions">
        <button type="button" className="secondary" onClick={() => void copy()}>{t("Kopiér token", "Copy token")}</button>
        <button type="button" className="secondary" onClick={() => setDisclosure(undefined)}>{t("Skjul token", "Hide token")}</button>
        {copied !== undefined && <span role="status">{copied ? t("Kopieret", "Copied") : t("Markér og kopiér tokenet manuelt.", "Select and copy the token manually.")}</span>}
      </div>
    </section>}
    <section className="surface" aria-label={title}>
      <header className="section-heading"><h2>{title}</h2></header>
      {tokens === undefined && failure === null && <p className="empty" role="status">{t("Henter tokens…", "Loading tokens…")}</p>}
      {tokens?.length === 0 && <p className="empty">{t("Ingen tokens oprettet.", "No tokens created.")}</p>}
      {tokens&&<StudioExplorer timeline label={t("Udløb af tokens","Token expiry")} t={t}
        entries={[...tokens].sort((a,b)=>Date.parse(a.expiresAt)-Date.parse(b.expiresAt)).map(token=>({
          id:token.id,title:token.name,icon:"list",note:format.format(new Date(token.expiresAt)),
          path:[...(apiMode?[{label:t("Læseadgang","Read access"),value:token.scope}]:[]),
            {label:"Status",value:token.revokedAt?t("Tilbagekaldt","Revoked"):Date.parse(token.expiresAt)<=Date.now()?t("Udløbet","Expired"):token.enabled===false?t("Deaktiveret","Disabled"):t("Aktivt","Active")},
            {label:t("Udløb","Expiry"),value:format.format(new Date(token.expiresAt))}]
        }))}/>}
      {!!tokens?.length && <div className="table-scroll"><table className="metric-tokens">
        <thead><tr><th scope="col">{t("Navn", "Name")}</th>{apiMode && <><th scope="col">{t("Læseadgang", "Read access")}</th><th scope="col">{t("Ejer-id", "Owner ID")}</th></>}<th scope="col">{t("Status", "Status")}</th>
          <th scope="col">{t("Udløb", "Expires")}</th><th scope="col">{t("Handling", "Action")}</th></tr></thead>
        <tbody>{tokens.map(token => {
          const expired = Date.parse(token.expiresAt) <= Date.now();
          const state = token.revokedAt ? t("Tilbagekaldt", "Revoked") : expired ? t("Udløbet", "Expired") : token.enabled === false ? t("Deaktiveret", "Disabled") : t("Aktivt", "Active");
          return <tr key={token.id}>
            <th scope="row">{token.name}</th>{apiMode && <><td>{token.scope}</td><td>{token.ownerId}</td></>}<td>{state}</td>
            <td><time dateTime={token.expiresAt}>{format.format(new Date(token.expiresAt))}</time></td>
            <td>{!token.revokedAt && (confirm === token.id ? <div className="metric-token-actions">
              <button type="button" className="secondary" disabled={busy} onClick={() => void revoke(token)}>{t("Bekræft tilbagekaldelse", "Confirm revocation")}</button>
              <button type="button" className="secondary" disabled={busy} onClick={() => setConfirm(undefined)}>{t("Annuller", "Cancel")}</button>
            </div> : <button type="button" className="secondary" disabled={busy || !csrf}
              aria-label={t("Tilbagekald ", "Revoke ") + token.name} onClick={() => setConfirm(token.id)}>
              {t("Tilbagekald", "Revoke")}
            </button>)}</td>
          </tr>;
        })}</tbody>
      </table></div>}
    </section>
  </>;
}
