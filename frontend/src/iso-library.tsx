import { useEffect, useRef, useState } from "react";
import { api, RequestError, type ExternalISO, type Host, type ISOEntry, type ISOLibrary, type ISOStore } from "./api";
import { errorText, type Translate } from "./i18n";

type Selection = { filePath: string } | { reference: ExternalISO };

export function ISOBrowser({ hostID, sourceHosts, csrf, t, onChoose, onClose }: {
  hostID: string;
  sourceHosts: Host[];
  csrf: string;
  t: Translate;
  onChoose: (reference: ExternalISO) => void;
  onClose: () => void;
}) {
  const [sourceID, setSourceID] = useState(hostID);
  const [stores, setStores] = useState<ISOStore[]>();
  const [retry, setRetry] = useState(0);
  const [storeID, setStoreID] = useState("");
  const [folder, setFolder] = useState("");
  const [filter, setFilter] = useState("");
  const [after, setAfter] = useState("");
  const [entries, setEntries] = useState<ISOEntry[]>([]);
  const [next, setNext] = useState<string>();
  const [filePath, setFilePath] = useState("");
  const [loading, setLoading] = useState(false);
  const [choosing, setChoosing] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const selection = useRef(0);
  const verification = useRef<AbortController | undefined>(undefined);
  const endpoint = "/hosts/" + sourceID + "/iso-library";
  const destination = "/hosts/" + hostID + "/iso-library";
  const remote = sourceID !== hostID;
  const store = stores?.find(item => item.id === storeID);

  useEffect(() => {
    let active = true;
    setError(null);
    setStores(undefined);
    const source = api<ISOLibrary>(endpoint, "POST", {}, csrf);
    const target = remote ? api<ISOLibrary>(destination, "POST", {}, csrf) : undefined;
    Promise.all([source, target]).then(([data, targetData]) => {
      if (!active) return;
      const targetShares = new Set((targetData?.stores ?? []).filter(item => item.available && item.sharedId).map(item => item.sharedId));
      const accessible = (data.stores ?? []).filter(item => !remote || !!item.sharedId && targetShares.has(item.sharedId));
      setStores(accessible);
      setStoreID(accessible.find(item => item.available)?.id ?? "");
    }).catch(error => { if (active) setError(error); });
    return () => { active = false; };
  }, [endpoint, destination, csrf, retry, remote]);

  useEffect(() => {
    if (!storeID) return;
    let active = true;
    setLoading(true);
    setError(null);
    const timer = setTimeout(() => {
      api<ISOLibrary>(endpoint, "POST", { store: storeID, folder, filter: filter.trim(), after }, csrf)
        .then(data => {
          if (!active) return;
          setEntries(previous => after ? [...previous, ...(data.entries ?? [])] : data.entries ?? []);
          setNext(data.next);
        })
        .catch(error => { if (active) setError(error); })
        .finally(() => { if (active) setLoading(false); });
    }, filter ? 200 : 0);
    return () => { active = false; clearTimeout(timer); };
  }, [endpoint, csrf, storeID, folder, filter, after]);

  useEffect(() => () => { selection.current++; verification.current?.abort(); }, []);

  function navigate(store: string, directory: string, search = "") {
    setStoreID(store);
    setFolder(directory);
    setFilter(search);
    setAfter("");
    setEntries([]);
    setNext(undefined);
    setError(null);
  }

  async function choose(query: Selection) {
    if (verification.current) return;
    const controller = new AbortController();
    verification.current = controller;
    const token = ++selection.current;
    setChoosing(true);
    setError(null);
    try {
      const data = await api<ISOLibrary>(endpoint, "POST", query, csrf, { signal: controller.signal });
      if (token !== selection.current) return;
      if (!data.file?.iso) throw new RequestError(400, "iso_library_invalid");
      const reference = remote ? await api<ExternalISO>(destination + "/shared", "POST", {
        sourceHostId: sourceID, source: data.file.iso,
      }, csrf, { signal: controller.signal }) : data.file.iso;
      if (token === selection.current) onChoose(reference);
    } catch (error) {
      if (token === selection.current) setError(error);
    } finally {
      if (verification.current === controller) verification.current = undefined;
      if (token === selection.current) setChoosing(false);
    }
  }

  const number = new Intl.NumberFormat(t("da-DK", "en-GB"), { maximumFractionDigits: 1 });
  const date = new Intl.DateTimeFormat(t("da-DK", "en-GB"), { dateStyle: "medium", timeStyle: "short" });
  const parts = folder ? folder.split("/") : [];
  return <section className="full iso-browser" aria-label={t("ISO-lager", "ISO storage")}>
    <div className="iso-browser-head">
      <strong>{t("Vælg en ISO på værten", "Choose an ISO on the host")}</strong>
      <button type="button" className="secondary" onClick={onClose}>{t("Luk lagerbrowser", "Close storage browser")}</button>
    </div>
    {sourceHosts.length > 0 && <label>{t("Kildevært", "Source host")}<select value={sourceID} disabled={choosing} onChange={event => {
      setSourceID(event.target.value);
      setFilePath("");
      setStores(undefined);
      navigate("", "");
    }}>
      <option value={hostID}>{t("Destinationsværten", "Destination host")}</option>
      {sourceHosts.map(host => <option key={host.id} value={host.id}>{[host.datacenter, host.cluster, host.name].filter(Boolean).join(" / ")}</option>)}
    </select></label>}
    <div className="iso-browser-fields">
      <label>{t("Lager", "Storage")}<select value={storeID} disabled={choosing || !stores?.length} onChange={event => navigate(event.target.value, "")}>
        {!storeID && <option value="">{t("Vælg lager", "Choose storage")}</option>}
        {stores?.map(item => <option key={item.id} value={item.id} disabled={!item.available}>
          {item.id === "library" ? t("ISO-bibliotek", "ISO library") : item.name}
          {!item.available && " · " + t("Utilgængeligt", "Unavailable")}
        </option>)}
      </select></label>
      <label>{t("Søg i denne mappe", "Search this folder")}<input type="search" value={filter} maxLength={255} disabled={!store || choosing}
        onChange={event => navigate(storeID, folder, event.target.value)} onKeyDown={event => { if (event.key === "Enter") event.preventDefault(); }} /></label>
    </div>
    {store && <nav aria-label={t("Mappesti", "Folder path")} className="iso-browser-breadcrumb">
      <button type="button" className="secondary" disabled={!folder || choosing} onClick={() => navigate(storeID, "")}>{store.directory}</button>
      {parts.map((part, index) => <button type="button" className="secondary" key={parts.slice(0, index + 1).join("/")}
        disabled={index === parts.length - 1 || choosing} onClick={() => navigate(storeID, parts.slice(0, index + 1).join("/"))}>{part}</button>)}
    </nav>}
    {entries.length > 0 && <div className="table-wrap iso-browser-table"><table>
      <thead><tr><th scope="col">{t("Navn", "Name")}</th><th scope="col">{t("Type", "Type")}</th>
        <th scope="col">{t("Størrelse", "Size")}</th><th scope="col">{t("Ændret", "Modified")}</th></tr></thead>
      <tbody>{entries.map(entry => <tr key={entry.path}>
        <td><button className="resource-link" type="button" disabled={choosing} onClick={() => {
          if (entry.directory) navigate(storeID, entry.path);
          else if (entry.iso) void choose({ reference: entry.iso });
        }}>{entry.name}</button></td>
        <td>{entry.directory ? t("Mappe", "Folder") : "ISO"}</td>
        <td>{entry.bytes === undefined ? "—" : number.format(entry.bytes / 2 ** 20) + " MiB"}</td>
        <td>{entry.modified ? date.format(new Date(entry.modified)) : "—"}</td>
      </tr>)}</tbody>
    </table></div>}
    {loading && <p className="field-note" role="status">{t("Indlæser mappe…", "Loading folder…")}</p>}
    {remote && stores?.length === 0 && error === null && <p className="field-note">{t("Værterne har ingen registrerede fælles ISO-lagre.", "The hosts have no registered shared ISO stores.")}</p>}
    {remote && choosing && <p className="field-note" role="status">{t("Kontrollerer ISO’ens SHA-256 på begge værter…", "Checking the ISO’s SHA-256 on both hosts…")}</p>}
    {store && !loading && entries.length === 0 && error === null && <p className="field-note">{t("Ingen mapper eller ISO-filer matcher.", "No matching folders or ISO files.")}</p>}
    {next && <button type="button" className="secondary" disabled={loading || choosing} onClick={() => setAfter(next)}>{t("Vis flere", "Show more")}</button>}
    <div className="iso-browser-fields">
      <label>{t("Absolut ISO-sti på værten", "Absolute ISO path on the host")}
        <input value={filePath} maxLength={3072} placeholder="/mnt/storage/iso/image.iso" disabled={choosing} onChange={event => setFilePath(event.target.value)}
          onKeyDown={event => {
            if (event.key === "Enter") {
              event.preventDefault();
              if (!choosing && filePath.trim()) void choose({ filePath: filePath.trim() });
            }
          }} />
      </label>
      <button type="button" className="secondary" disabled={choosing || !filePath.trim()} onClick={() => void choose({ filePath: filePath.trim() })}>
        {t("Brug ISO-sti", "Use ISO path")}
      </button>
    </div>
    {error !== null && <p className="error" role="alert">{errorText(error,t)}</p>}
    {!stores && error !== null && <button type="button" className="secondary" onClick={() => setRetry(value => value + 1)}>{t("Genindlæs lagre", "Reload stores")}</button>}
  </section>;
}
