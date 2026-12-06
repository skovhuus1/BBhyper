import { useEffect, useState, type FormEvent } from "react";
import { api, RequestError } from "./api";
import { errorText, type Translate } from "./i18n";

type Endpoint = { address: string; interface: string; vlan: number; mtu: number };
type NetworkSetting = { endpoint: Endpoint | null; revision: string; options: Endpoint[]; optionsAvailable: boolean };

function endpointKey(endpoint: Endpoint | null) {
  return endpoint ? [endpoint.interface, endpoint.address, endpoint.vlan, endpoint.mtu].join("/") : "";
}

function endpointLabel(endpoint: Endpoint) {
  return endpoint.interface + " · " + endpoint.address;
}

export function MigrationNetwork({ hostId, hostName, csrf, t }: {
  hostId: string; hostName: string; csrf?: string; t: Translate;
}) {
  const [setting, setSetting] = useState<NetworkSetting>();
  const [selected, setSelected] = useState("");
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [reload, setReload] = useState(0);
  const path = "/hosts/" + encodeURIComponent(hostId) + "/network/migration";

  useEffect(() => {
    const request = new AbortController();
    api<NetworkSetting>(path, "GET", undefined, undefined, { signal: request.signal })
      .then(result => {
        if (request.signal.aborted) return;
        setSetting(result);
        setSelected(endpointKey(result.endpoint));
      })
      .catch(error => { if (!request.signal.aborted) setFailure(error); });
    return () => request.abort();
  }, [path, reload]);

  function refresh() {
    setSetting(undefined);
    setFailure(null);
    setSaved(false);
    setReload(value => value + 1);
  }

  const current = endpointKey(setting?.endpoint ?? null);
  const option = setting?.options.find(endpoint => endpointKey(endpoint) === selected);
  const detail = option ?? (selected === current ? setting?.endpoint : undefined);
  const stale = failure instanceof RequestError && (failure.code === "migration_network_changed" || failure.code === "migration_endpoint_changed");
  const canSave = Boolean(csrf && setting && !busy && !stale && selected !== current && (!selected || option));

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!setting || !canSave) return;
    setBusy(true);
    setFailure(null);
    setSaved(false);
    try {
      const { revision } = await api<{ revision: string }>(path, "PUT", option ?
        { revision: setting.revision, endpoint: option } : { revision: setting.revision, clear: true }, csrf);
      setSetting({ ...setting, endpoint: option ?? null, revision });
      setSaved(true);
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  return <form className="surface" onSubmit={submit}>
    <header className="section-heading"><h2>{t("Migrationsnet", "Migration network")}</h2></header>
    <div className="fields">
      <p className="field-note">
        {t(`Vælg en forbindelse på ${hostName} til liveflytning af VM’er.`, `Choose an interface on ${hostName} for live VM migration.`)}
      </p>
      {setting ? <>
        <label>{t("Forbindelse", "Interface")}
          <select value={selected} disabled={busy || !csrf || stale} onChange={event => {
            setSelected(event.target.value);
            setFailure(null);
            setSaved(false);
          }}>
            <option value="">{t("Intet migrationsnet", "No migration network")}</option>
            {setting.endpoint && !setting.options.some(endpoint => endpointKey(endpoint) === current) &&
              <option value={current} disabled>{endpointLabel(setting.endpoint)}</option>}
            {setting.options.map(endpoint => <option key={endpointKey(endpoint)} value={endpointKey(endpoint)}>{endpointLabel(endpoint)}</option>)}
          </select>
        </label>
        {detail && <p className="field-note">
          {detail.vlan ? "VLAN " + detail.vlan : t("Uden VLAN-tag", "Untagged")} · MTU {detail.mtu}
        </p>}
        {!setting.optionsAvailable ? <p className="field-note">{t("Værten kunne ikke vise sine forbindelser.", "The host could not list its interfaces.")}</p> :
          setting.options.length === 0 && <p className="field-note">{t("Værten har ingen aktive forbindelser med en egnet IP-adresse.", "The host has no active interfaces with a suitable IP address.")}</p>}
      </> : failure === null && <p role="status">{t("Henter værtens forbindelser…", "Loading host interfaces…")}</p>}
      {failure !== null && <p role="alert" className="error">{errorText(failure, t)}</p>}
      {saved && <p role="status">{t("Migrationsnettet er gemt.", "Migration network saved.")}</p>}
      <div className="vm-form-actions">
        <button type="button" className="secondary" disabled={busy || (!setting && failure === null)} onClick={refresh}>
          {t("Opdatér forbindelser", "Refresh interfaces")}
        </button>
        {csrf && <button type="submit" className="primary" disabled={!canSave}>{busy ? t("Gemmer…", "Saving…") : t("Gem", "Save")}</button>}
      </div>
    </div>
  </form>;
}
