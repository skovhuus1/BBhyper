import { useEffect, useState } from "react";
import { api, type ZFSDatasetInventory } from "./api";
import { errorText, type Translate } from "./i18n";

const pageSize = 50;
const types: Record<ZFSDatasetInventory["datasets"][number]["type"], [string, string]> = {
  filesystem: ["Filsystem", "Filesystem"],
  volume: ["Volumen", "Volume"],
  snapshot: ["Snapshot", "Snapshot"],
};

export default function ZFSDatasets({ hostId, poolGUID, poolName, capacity, t }: {
  hostId: string; poolGUID: string; poolName: string; capacity: (bytes?: number) => string; t: Translate;
}) {
  const [request, setRequest] = useState(0);
  const [data, setData] = useState<ZFSDatasetInventory>();
  const [failure, setFailure] = useState<unknown>(null);
  const [query, setQuery] = useState("");
  const [index, setIndex] = useState(0);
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
  return <section id="zfs-datasets" aria-label={title}>
    <header className="section-heading">
      <h3>{title}</h3>
      <button className="secondary" type="button" disabled={!data && failure === null} onClick={() => {
        setData(undefined); setFailure(null); setRequest(value => value + 1);
      }}>{t("Opdatér datasæt", "Refresh datasets")}</button>
    </header>
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!data && failure === null && <p className="empty" role="status">{t("Henter datasæt…", "Loading datasets…")}</p>}
    {data && <>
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
            </tr></thead>
            <tbody>{filtered.slice(page * pageSize, (page + 1) * pageSize).map(item => <tr key={item.name}>
              <th scope="row"><code>{item.name}</code></th><td>{t(...types[item.type])}</td><td>{item.compression || "—"}</td>
              <td>{capacity(item.usedBytes)}</td><td>{capacity(item.availableBytes)}</td>
              <td>{capacity(item.referencedBytes)}</td><td>{capacity(item.volumeBytes)}</td>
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
