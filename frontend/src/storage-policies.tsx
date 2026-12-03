import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, type Host, type VMStoragePolicy, type ZFSPool } from "./api";
import { errorText, type Translate } from "./i18n";

export function policyAllowsPool(policy: VMStoragePolicy, pool: ZFSPool) {
  const { poolGuids, vdevFailures, media } = policy.requirements;
  return (!poolGuids?.length || Boolean(pool.guid && poolGuids.includes(pool.guid))) &&
    (pool.vmPlacement?.vdevFailures ?? 0) >= vdevFailures &&
    (media !== "solid-state" || Boolean(pool.vmPlacement?.solidState));
}

export default function StoragePolicies({ hosts, csrf, t }: { hosts: Host[]; csrf: string; t: Translate }) {
  const [policies, setPolicies] = useState<VMStoragePolicy[]>();
  const [draft, setDraft] = useState<VMStoragePolicy>();
  const [archive, setArchive] = useState<VMStoragePolicy>();
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const busy = useRef(false);
  const poolNames = new Map<string, string>();
  for (const host of hosts) {
    for (const pool of host.capabilities.zfs?.pools ?? []) {
      if (pool.guid) poolNames.set(pool.guid, host.name + " / " + pool.name);
    }
  }
  const allowed = draft?.requirements.poolGuids ?? [];
  for (const guid of allowed) {
    if (!poolNames.has(guid)) poolNames.set(guid, guid);
  }

  useEffect(() => {
    const request = new AbortController();
    void api<VMStoragePolicy[]>("/storage-policies", "GET", undefined, undefined, { signal: request.signal })
      .then(result => { if (!request.signal.aborted) setPolicies(result); },
        failure => { if (!request.signal.aborted) setError(failure); })
      .finally(() => { if (!request.signal.aborted) setLoading(false); });
    return () => request.abort();
  }, [refresh]);

  function reload() {
    setError(null);
    setLoading(true);
    setRefresh(previous => previous + 1);
  }

  function edit(policy?: VMStoragePolicy) {
    setArchive(undefined);
    setError(null);
    setDraft(policy ?? { id: crypto.randomUUID(), revision: 0, name: "", requirements: {
      media: "any", vdevFailures: 0, minimumFreeGiB: 0,
    } });
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!draft || busy.current) return;
    await change("/storage-policies/" + draft.id, "PUT", draft);
  }

  async function change(path: string, method: "PUT" | "DELETE", input?: VMStoragePolicy) {
    if (busy.current) return;
    busy.current = true;
    setSaving(true);
    setError(null);
    try {
      await api<VMStoragePolicy | undefined>(path, method, input, csrf);
      setDraft(undefined);
      setArchive(undefined);
      reload();
    } catch (failure) {
      setError(failure);
    } finally {
      busy.current = false;
      setSaving(false);
    }
  }

  return <section className="surface" aria-labelledby="storage-policies-heading">
    <header className="section-heading">
      <h2 id="storage-policies-heading">{t("Lagerpolitikker", "Storage policies")}</h2>
      <button className="secondary" type="button" disabled={saving} onClick={() => edit()}>{t("Opret politik", "Create policy")}</button>
      <button className="secondary" type="button" disabled={loading || saving} onClick={reload}>{t("Opdatér liste", "Refresh list")}</button>
    </header>
    {loading && <p className="empty" role="status">{t("Henter lagerpolitikker…", "Loading storage policies…")}</p>}
    {error !== null && <p className="error" role="alert">{errorText(error, t)}</p>}
    {policies?.length === 0 && <p className="empty">{t("Der er ingen aktive lagerpolitikker.", "There are no active storage policies.")}</p>}
    {policies && policies.length > 0 && <div className="table-wrap">
      <table className="resource-table">
        <thead><tr><th scope="col">{t("Navn", "Name")}</th><th scope="col">{t("Diskfejl", "Disk failures")}</th>
          <th scope="col">{t("Diskmedie", "Disk media")}</th><th scope="col">{t("Minimum ledigt", "Minimum free")}</th>
          <th scope="col">{t("Automatisk balancering", "Automatic balancing")}</th>
          <th scope="col">{t("Handlinger", "Actions")}</th></tr></thead>
        <tbody>{policies.map(policy => <tr key={policy.id}>
          <th scope="row">{policy.name}<small>{t("Revision", "Revision")} {policy.revision}</small></th>
          <td>{policy.requirements.vdevFailures}</td>
          <td>{policy.requirements.media === "solid-state" ? "SSD" : t("Alle", "Any")}</td>
          <td>{policy.requirements.minimumFreeGiB} GiB</td>
          <td>{policy.automaticBalancing ? t("Til", "On") : t("Fra", "Off")}</td>
          <td><button className="secondary" type="button" disabled={saving} onClick={() => edit(policy)}>{t("Redigér", "Edit")}</button>
            <button className="secondary" type="button" disabled={saving} onClick={() => {
              setDraft(undefined);
              setError(null);
              setArchive(policy);
            }}>{t("Arkivér", "Archive")}</button></td>
        </tr>)}</tbody>
      </table>
    </div>}
    {archive && <div className="section-heading">
      <span>{t("Arkivér", "Archive")} {archive.name}?</span>
      <button className="secondary" type="button" disabled={saving} onClick={() => setArchive(undefined)}>{t("Annullér", "Cancel")}</button>
      <button className="primary" type="button" disabled={saving} onClick={() =>
        void change("/storage-policies/" + archive.id + "?revision=" + archive.revision, "DELETE")}>
        {t("Bekræft arkivering", "Confirm archive")}
      </button>
    </div>}
    {draft && <form onSubmit={save} aria-label={t("Lagerpolitik", "Storage policy")}>
      <fieldset className="fields vm-fields" disabled={saving}>
        <label>{t("Navn", "Name")}<input value={draft.name} required maxLength={80}
          onChange={event => setDraft({ ...draft, name: event.target.value })} /></label>
        <label>{t("Diskfejl, som puljen skal kunne tåle", "Disk failures the pool must tolerate")}
          <select value={draft.requirements.vdevFailures} onChange={event =>
            setDraft({ ...draft, requirements: { ...draft.requirements, vdevFailures: Number(event.target.value) } })}>
            {[0, 1, 2, 3].map(count => <option key={count} value={count}>{count}</option>)}
          </select>
        </label>
        <label>{t("Diskmedie", "Disk media")}
          <select value={draft.requirements.media} onChange={event => setDraft({ ...draft, requirements: {
            ...draft.requirements, media: event.target.value === "solid-state" ? "solid-state" : "any",
          } })}>
            <option value="any">{t("Alle diskmedier", "Any disk media")}</option>
            <option value="solid-state">{t("Kun SSD", "SSD only")}</option>
          </select>
        </label>
        <label>{t("Ledig plads efter oprettelse (GiB)", "Free space after creation (GiB)")}
          <input type="number" min={draft.automaticBalancing ? 1 : 0} step={1} required value={draft.requirements.minimumFreeGiB}
            onChange={event => setDraft({ ...draft, requirements: { ...draft.requirements, minimumFreeGiB: Number(event.target.value) } })} />
        </label>
        <label className="vm-start full">
          <input type="checkbox" checked={Boolean(draft.automaticBalancing)}
            onChange={event => setDraft({ ...draft, automaticBalancing: event.target.checked })} />
          {t("Flyt stoppede VM’er automatisk, når kildepuljen er under politikkens minimum for ledig plads",
            "Automatically move stopped VMs when the source pool falls below the policy’s minimum free space")}
        </label>
        <fieldset className="full">
          <legend>{t("Tilladte OpenZFS-puljer", "Allowed OpenZFS pools")}</legend>
          <p className="field-note">{t("Med tomt valg kan BBHyper bruge alle puljer, der opfylder politikken.", "An empty selection allows any pool that meets the policy.")}</p>
          {Array.from(poolNames, ([guid, name]) => <label key={guid} className="vm-start"><input type="checkbox"
            checked={allowed.includes(guid)} disabled={allowed.length >= 64 && !allowed.includes(guid)}
            onChange={event => setDraft({ ...draft, requirements: { ...draft.requirements,
              poolGuids: event.target.checked ? [...allowed, guid] : allowed.filter(item => item !== guid),
            } })} />{name}</label>)}
        </fieldset>
        <div className="full">
          <button className="secondary" type="button" onClick={() => setDraft(undefined)}>{t("Annullér", "Cancel")}</button>
          <button className="primary" type="submit">{t("Gem politik", "Save policy")}</button>
        </div>
      </fieldset>
    </form>}
  </section>;
}
