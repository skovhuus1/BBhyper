import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, type ZFSChange, type ZFSChangeJob, type ZFSDatasetInventory } from "./api";
import { errorText, type Translate } from "./i18n";

const pageSize = 50;
type Dataset = ZFSDatasetInventory["datasets"][number];
type Action = ZFSChange["action"];
const types: Record<ZFSDatasetInventory["datasets"][number]["type"], [string, string]> = {
  filesystem: ["Filsystem", "Filesystem"],
  volume: ["Volumen", "Volume"],
  snapshot: ["Snapshot", "Snapshot"],
};

export default function ZFSDatasets({ hostId, poolGUID, poolName, capacity, t, csrf, onQueued }: {
  hostId: string; poolGUID: string; poolName: string; capacity: (bytes?: number) => string; t: Translate;
  csrf?: string; onQueued: (id: string) => void;
}) {
  const [request, setRequest] = useState(0);
  const [data, setData] = useState<ZFSDatasetInventory>();
  const [failure, setFailure] = useState<unknown>(null);
  const [query, setQuery] = useState("");
  const [index, setIndex] = useState(0);
  const [editor, setEditor] = useState<{ item: Dataset; action: Action }>();
  useEffect(() => {
    let active = true;
    void api<ZFSDatasetInventory>("/hosts/" + encodeURIComponent(hostId) + "/storage/zfs/" + encodeURIComponent(poolGUID) + "/datasets").then(
      result => { if (active) setData(result); },
      error => { if (active) setFailure(error); },
    );
    return () => { active = false; };
  }, [hostId, poolGUID, request]);

  const needle = query.trim().toLocaleLowerCase();
  const filtered = data?.datasets.filter(item => item.name.toLocaleLowerCase().includes(needle)) ?? [];
  const last = Math.max(0, Math.ceil(filtered.length / pageSize) - 1);
  const page = Math.min(index, last);
  const title = t("Datasæt i ", "Datasets in ") + (data?.pool ?? poolName);
  const options = data?.compressionOptions;
  const canChange = Boolean(csrf && options?.length);
  return <section id="zfs-datasets" aria-label={title}>
    <header className="section-heading">
      <h3>{title}</h3>
      <button className="secondary" type="button" disabled={!data && failure === null} onClick={() => {
        setEditor(undefined); setData(undefined); setFailure(null); setRequest(value => value + 1);
      }}>{t("Opdatér datasæt", "Refresh datasets")}</button>
    </header>
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!data && failure === null && <p className="empty" role="status">{t("Henter datasæt…", "Loading datasets…")}</p>}
    {data && <>
      {editor && csrf && options?.length && <ZFSChangeForm key={editor.item.name + "/" + editor.action}
        hostId={hostId} poolGUID={poolGUID} item={editor.item} action={editor.action} options={options} csrf={csrf}
        t={t} close={() => setEditor(undefined)} onQueued={onQueued} />}
      <div className="filters">
        <label>{t("Filtrér efter navn", "Filter by name")} <input type="search" value={query} onChange={event => {
          setQuery(event.target.value); setIndex(0);
        }} /></label>
      </div>
      {filtered.length === 0 ? <p className="empty">{t("Ingen datasæt matcher.", "No matching datasets.")}</p> :
        <div className="table-wrap">
          <table className="resource-table" aria-label={title}>
            <thead><tr>
              <th scope="col">{t("Navn", "Name")}</th><th scope="col">{t("Type", "Type")}</th>
              <th scope="col">{t("Komprimering", "Compression")}</th><th scope="col">{t("Forbrug", "Used")}</th>
              <th scope="col">{t("Ledigt", "Free")}</th><th scope="col">{t("Refereret", "Referenced")}</th>
              <th scope="col">{t("Volumenstørrelse", "Volume size")}</th>
              {canChange && <th scope="col">{t("Handlinger", "Actions")}</th>}
            </tr></thead>
            <tbody>{filtered.slice(page * pageSize, (page + 1) * pageSize).map(item => <tr key={item.name}>
              <th scope="row"><code>{item.name}</code></th><td>{t(...types[item.type])}</td><td>{item.compression || "—"}</td>
              <td>{capacity(item.usedBytes)}</td><td>{capacity(item.availableBytes)}</td>
              <td>{capacity(item.referencedBytes)}</td><td>{capacity(item.volumeBytes)}</td>
              {canChange && <td>{item.type !== "snapshot" && <>
                {item.compression && <button className="secondary" type="button"
                  aria-label={t("Ændr komprimering for ", "Change compression for ") + item.name}
                  onClick={() => setEditor({ item, action: "compression" })}>{t("Komprimering", "Compression")}</button>}
                {item.name.length < 254 && <button className="secondary" type="button"
                  aria-label={t("Opret snapshot af ", "Create snapshot of ") + item.name}
                  onClick={() => setEditor({ item, action: "snapshot" })}>{t("Opret snapshot", "Create snapshot")}</button>}
              </>}</td>}
            </tr>)}</tbody>
          </table>
        </div>}
      {last > 0 && <div className="filters">
        <button className="secondary" type="button" disabled={page === 0}
          onClick={() => setIndex(page - 1)}>{t("Forrige", "Previous")}</button>
        <span role="status">{page + 1} / {last + 1}</span>
        <button className="secondary" type="button" disabled={page === last}
          onClick={() => setIndex(page + 1)}>{t("Næste", "Next")}</button>
      </div>}
    </>}
  </section>;
}

function ZFSChangeForm({ hostId, poolGUID, item, action, options, csrf, t, close, onQueued }: {
  hostId: string; poolGUID: string; item: Dataset; action: Action; options: string[]; csrf: string;
  t: Translate; close: () => void; onQueued: (id: string) => void;
}) {
  const [value, setValue] = useState("");
  const [saving, setSaving] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const busy = useRef(false);
  const submission = useRef<{ id: string; value: string } | undefined>(undefined);
  const snapshot = action === "snapshot";
  const title = snapshot ? t("Opret snapshot", "Create snapshot") : t("Ændr komprimering", "Change compression");
  const maxName = Math.max(0, Math.min(63, 254 - item.name.length));

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy.current || !value) return;
    const target = { poolGuid: poolGUID, datasetGuid: item.guid, dataset: item.name };
    const change: ZFSChange = snapshot ? { ...target, action: "snapshot", snapshot: value } :
      { ...target, action: "compression", compression: value, previousCompression: item.compression ?? "" };
    if (submission.current?.value !== value) submission.current = { id: crypto.randomUUID(), value };
    const id = submission.current.id;
    busy.current = true;
    setSaving(true);
    setFailure(null);
    try {
      const job = await api<ZFSChangeJob>("/hosts/" + encodeURIComponent(hostId) + "/storage/zfs/" +
        encodeURIComponent(poolGUID) + "/dataset-changes", "POST", { id, ...change }, csrf);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
    } finally {
      busy.current = false;
      setSaving(false);
    }
  }

  return <form className="fields" aria-label={title} onSubmit={submit}>
    <h4 className="full">{title} <code>{item.name}</code></h4>
    {snapshot ? <label>{t("Navn på snapshot", "Snapshot name")}
      <input value={value} onChange={event => setValue(event.target.value)} required maxLength={maxName}
        pattern={"[a-zA-Z0-9][a-zA-Z0-9._:\\-]{0," + Math.max(0, maxName - 1) + "}"} disabled={saving || maxName === 0} />
    </label> : <>
      <label>{t("Komprimering", "Compression")}
        <select required disabled={saving} value={value} onChange={event => setValue(event.target.value)}>
          <option value="">{t("Vælg komprimering", "Choose compression")}</option>
          {options.filter(option => option !== item.compression).map(option => <option key={option}>{option}</option>)}
        </select>
      </label>
      <p className="field-note full">{t("Ændringen gælder nye skrivninger og kan arves af underliggende datasæt.",
        "The change applies to new writes and can be inherited by child datasets.")}</p>
    </>}
    {failure !== null && <p className="error full" role="alert">{errorText(failure, t)}</p>}
    <div className="vm-form-actions full">
      <button className="secondary" type="button" disabled={saving} onClick={close}>{t("Annuller", "Cancel")}</button>
      <button className="primary" type="submit" disabled={saving || !value}>{saving ? t("Sætter i kø…", "Queuing…") : title}</button>
    </div>
  </form>;
}
