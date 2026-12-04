import { useEffect, useState, type FormEvent } from "react";
import { api } from "./api";
import { errorText, type Translate } from "./i18n";

type Export = { id: string; name: string; enabled: boolean; limitBytes?: number };
type NodeState = {
  enabled: boolean;
  serving: boolean;
  origin?: string;
  certificateAuthority?: string;
  exports: Export[];
  token?: string;
  tokenExportId?: string;
};
type Command = { action: string; id?: string; name?: string; limitBytes?: number };
const exportPath = "/v1/repositories/";

export function NativeBackupNode({ path, csrf, t, size }: {
  path: string; csrf?: string; t: Translate; size: (bytes: number | undefined) => string;
}) {
  const [open, setOpen] = useState(false);
  const [state, setState] = useState<NodeState>();
  const [failure, setFailure] = useState<unknown>();
  const [pending, setPending] = useState(false);
  const [revision, setRevision] = useState(0);
  const [confirmation, setConfirmation] = useState<Command>();
  const [createID, setCreateID] = useState(() => crypto.randomUUID());

  useEffect(() => {
    if (!open) return;
    let active = true;
    api<NodeState>(path).then(value => {
      if (active) setState(value);
    }).catch(error => {
      if (active) setFailure(error);
    });
    return () => { active = false; };
  }, [open, path, revision]);

  async function apply(input: Command) {
    if (pending) return false;
    setPending(true);
    setFailure(undefined);
    setConfirmation(undefined);
    try {
      setState(await api<NodeState>(path, "POST", input, csrf));
      return true;
    } catch (error) {
      setFailure(error);
      setRevision(value => value + 1);
      return false;
    } finally {
      setPending(false);
    }
  }

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    const data = new FormData(form);
    if (await apply({ action: "create-export", id: createID, name: String(data.get("name") ?? "").trim(),
      limitBytes: Number(data.get("limitGiB")) * 2 ** 30 })) {
      form.reset();
      setCreateID(crypto.randomUUID());
    }
  }

  return <section className="surface" aria-label={t("BBHyper-backupnode", "BBHyper backup node")}>
    <header className="section-heading">
      <h2>{t("BBHyper-backupnode", "BBHyper backup node")}</h2>
      <button type="button" className="secondary" aria-expanded={open} disabled={pending} onClick={() => {
        setOpen(!open); setState(undefined); setFailure(undefined); setConfirmation(undefined);
      }}>{open ? t("Luk", "Close") : t("Administrér", "Manage")}</button>
    </header>
    {open && <div className="native-backup-node">
      {failure !== undefined && <p className="error" role="alert">{errorText(failure, t)}</p>}
      {!state && (failure
        ? <button type="button" className="secondary" onClick={() => { setFailure(undefined); setRevision(value => value + 1); }}>
          {t("Prøv igen", "Retry")}</button>
        : <p role="status">{t("Henter backupnodens status…", "Loading backup node status…")}</p>)}
      {state && <>
        <div className="actions">
          <span className="status" data-state={state.serving ? "available" : "unknown"} role="status">
            {state.serving ? t("Modtager sikkerhedskopier", "Receiving backups") :
              state.enabled ? t("Aktiveret, tjeneste utilgængelig", "Enabled, service unavailable") : t("Rolle deaktiveret", "Role disabled")}
          </span>
          {(!state.enabled || !state.serving) && <button type="button" disabled={pending || !state.origin}
            onClick={() => void apply({ action: "enable" })}>
            {state.enabled ? t("Start tjenesten", "Start service") : t("Aktivér backuprolle", "Enable backup role")}
          </button>}
          {state.enabled && <button type="button" className="secondary" disabled={pending}
            onClick={() => setConfirmation({ action: "disable" })}>{t("Deaktivér backuprolle", "Disable backup role")}</button>}
        </div>
        {!state.origin && <p>{t("Værten skal have en management-IP og et gyldigt TLS-certifikat.",
          "The host needs a management IP address and a valid TLS certificate.")}</p>}
        {confirmation && <div className="native-backup-confirmation" role="group" aria-label={t("Bekræft ændring", "Confirm change")}>
          <p>{confirmation.action === "rotate-token" ? t("Det nuværende token udløber straks. Opdatér afsenderen med det nye token.",
            "The existing token expires immediately. Update the source with the new token.") :
            t("Afsendere mister adgang. De gemte sikkerhedskopier bevares.", "Sources lose access. Stored backups are kept.")}</p>
          <div className="actions">
            <button type="button" onClick={() => void apply(confirmation)}>{t("Bekræft", "Confirm")}</button>
            <button type="button" className="secondary" onClick={() => setConfirmation(undefined)}>{t("Annullér", "Cancel")}</button>
          </div>
        </div>}
        {state.exports.length > 0 && <div className="table-wrap">
          <table className="resource-table native-backup-exports">
            <thead><tr><th scope="col">{t("Eksport", "Export")}</th><th scope="col">Status</th>
              <th scope="col">{t("Lagergrænse", "Storage limit")}</th><th scope="col">{t("Handlinger", "Actions")}</th></tr></thead>
            <tbody>{state.exports.map(item => <tr key={item.id}>
              <th scope="row">{item.name}{state.origin && <input className="native-backup-address" readOnly autoComplete="off"
                aria-label={t("HTTPS-adresse for " + item.name, "HTTPS address for " + item.name)}
                value={state.origin + exportPath + item.id + "/"} />}</th>
              <td><span className="native-backup-mobile-label">Status</span>{item.enabled ? t("Tilladt", "Allowed") : t("Deaktiveret", "Disabled")}</td>
              <td><span className="native-backup-mobile-label">{t("Lagergrænse", "Storage limit")}</span>
                {item.limitBytes ? size(item.limitBytes) : t("Ledig plads", "Available space")}</td>
              <td><div className="actions">
                <button type="button" className="secondary" disabled={pending}
                  onClick={() => item.enabled ? setConfirmation({ action: "disable-export", id: item.id }) :
                    void apply({ action: "enable-export", id: item.id })}>
                  {item.enabled ? t("Deaktivér eksport", "Disable export") : t("Aktivér eksport", "Enable export")}
                </button>
                <button type="button" className="secondary" disabled={pending}
                  onClick={() => setConfirmation({ action: "rotate-token", id: item.id })}>{t("Forny token", "Rotate token")}</button>
              </div></td>
            </tr>)}</tbody>
          </table>
        </div>}
        {state.token && <div className="native-backup-confirmation">
          <p role="status">{t("Kopiér det nye token til afsenderen. Det vises kun her.", "Copy the new token to the source. It is shown only here.")}</p>
          <strong>{state.exports.find(item => item.id === state.tokenExportId)?.name}</strong>
          <label>{t("Adgangstoken", "Access token")}
            <input readOnly autoComplete="off" value={state.token} />
          </label>
          <button type="button" className="secondary" onClick={() => setState({ ...state, token: undefined, tokenExportId: undefined })}>
            {t("Skjul token", "Hide token")}
          </button>
        </div>}
        {state.certificateAuthority && state.exports.length > 0 && <details>
          <summary>{t("TLS-certifikat til afsenderen", "TLS certificate for the source")}</summary>
          <label>{t("TLS-certifikat (PEM)", "TLS certificate (PEM)")}
            <textarea readOnly rows={4} value={state.certificateAuthority} />
          </label>
        </details>}
        {state.enabled && <form onSubmit={create} className="native-backup-create">
          <fieldset className="repository-setup-grid" disabled={pending}>
            <label>{t("Navn på ny eksport", "New export name")}<input name="name" required maxLength={80} /></label>
            <label>{t("Lagergrænse i GiB", "Storage limit in GiB")}
              <input name="limitGiB" type="number" min={1} max={1048576} step={1} placeholder={t("Ledig plads", "Available space")} />
            </label>
          </fieldset>
          <button type="submit" disabled={pending}>{t("Opret eksport", "Create export")}</button>
        </form>}
      </>}
    </div>}
  </section>;
}
