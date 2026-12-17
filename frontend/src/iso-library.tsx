import { StudioExplorer } from "./studio-explorer";
import { useEffect, useRef, useState } from "react";
import { api, RequestError, type ExternalISO, type HiddenISOPage, type Host, type ISODeleteJob, type ISOEntry, type ISOLibrary, type ISOStore, type PeerISOSource } from "./api";
import { errorText, type Translate } from "./i18n";

type Selection = { filePath: string } | { reference: ExternalISO };
type LibraryFile = { file: ExternalISO; absolute: string };
const maxSelection = 30;

function managedFile(file: ExternalISO) {
  const managed = file.store === "library" ||
    /^local-iso-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(file.store);
  return managed && /^[A-Za-z0-9][A-Za-z0-9._-]{0,250}\.[iI][sS][oO]$/.test(file.path);
}

export function ISOBrowser({ host, sourceHosts = [], csrf, t, onChoose, onCopy, onClose, library }: {
  host: Host;
  sourceHosts?: Host[];
  csrf: string;
  t: Translate;
  onChoose?: (reference: ExternalISO) => void;
  onCopy?: (source: PeerISOSource) => void;
  onClose?: () => void;
  library?: { canHide: boolean; canDelete: boolean; onQueued: (jobID: string) => void };
}) {
  const [sourceID, setSourceID] = useState(host.id);
  const [stores, setStores] = useState<ISOStore[]>();
  const [shared, setShared] = useState<Set<string>>(new Set());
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
  const [marked, setMarked] = useState(new Map<string, LibraryFile>());
  const [confirmation, setConfirmation] = useState<LibraryFile[]>();
  const [copied, setCopied] = useState(false);
  const [listVersion, setListVersion] = useState(0);
  const [showHidden, setShowHidden] = useState(false);
  const [updating, setUpdating] = useState(false);
  const [notice, setNotice] = useState("");
  const selection = useRef(0);
  const verification = useRef<AbortController | undefined>(undefined);
  const endpoint = "/hosts/" + sourceID + "/iso-library";
  const destination = "/hosts/" + host.id + "/iso-library";
  const remote = sourceID !== host.id;
  const sourceHost = sourceHosts.find(item => item.id === sourceID);
  const canShare = remote && !!host.capabilities.isoShared && !!sourceHost?.capabilities.isoShared;
  const canCopy = remote && !!host.capabilities.isoPeer && !!host.capabilities.isoImport && !!sourceHost?.capabilities.isoPeer;
  const store = stores?.find(item => item.id === storeID);

  useEffect(() => {
    let active = true;
    setError(null);
    setStores(undefined);
    const source = api<ISOLibrary>(endpoint, "POST", {}, csrf);
    const target = canShare ? api<ISOLibrary>(destination, "POST", {}, csrf) : undefined;
    Promise.all([source, target]).then(([data, targetData]) => {
      if (!active) return;
      const targetShares = new Set((targetData?.stores ?? []).flatMap(item => item.available && item.sharedId ? [item.sharedId] : []));
      const accessible = (data.stores ?? []).filter(item => !remote || canCopy || !!item.sharedId && targetShares.has(item.sharedId));
      setShared(targetShares);
      setStores(accessible);
      setStoreID(accessible.find(item => item.available)?.id ?? "");
    }).catch(error => { if (active) setError(error); });
    return () => { active = false; };
  }, [endpoint, destination, csrf, retry, remote, canShare, canCopy]);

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
  }, [endpoint, csrf, storeID, folder, filter, after, listVersion]);

  useEffect(() => () => { selection.current++; verification.current?.abort(); }, []);

  function navigate(store: string, directory: string, search = "") {
    if (store === storeID && directory === folder && search === filter && after === "") return;
    setStoreID(store);
    setFolder(directory);
    setFilter(search);
    setAfter("");
    setEntries([]);
    setNext(undefined);
    setError(null);
  }

  function fileKey(file: ExternalISO) {
    return file.store + "\0" + file.path;
  }

  function toggle(file: ExternalISO) {
    const directory = stores?.find(store => store.id === file.store)?.directory;
    if (!directory || confirmation || updating) return;
    setCopied(false);
    setMarked(previous => {
      const key = fileKey(file);
      const next = new Map(previous);
      if (next.has(key)) next.delete(key);
      else if (next.size < maxSelection) next.set(key, { file, absolute: directory + "/" + file.path });
      return next;
    });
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
      const file = data.file.iso;
      if (library) {
        toggle(file);
        return;
      }
      if (!remote) {
        onChoose?.(file);
        return;
      }
      const shareID = stores?.find(item => item.id === file.store)?.sharedId;
      if (shareID && shared.has(shareID)) {
        try {
          const reference = await api<ExternalISO>(destination + "/shared", "POST", {
            sourceHostId: sourceID, source: file,
          }, csrf, { signal: controller.signal });
          if (token === selection.current) onChoose?.(reference);
          return;
        } catch (failure) {
          if (!canCopy || !(failure instanceof RequestError) || !["iso_share_unavailable", "iso_share_mismatch"].includes(failure.code)) throw failure;
        }
      }
      if (!canCopy) throw new RequestError(409, "iso_share_unavailable");
      if (token === selection.current) onCopy?.({ hostId: sourceID, file });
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
  const selected = [...marked.values()];
  const deletable = selected.length > 0 && selected.every(({ file }) => managedFile(file));
  const hideable = selected.length > 0 && selected.every(({ file }) => !managedFile(file));
  async function changeVisibility(files: ExternalISO[], hidden: boolean) {
    if (updating) return;
    setUpdating(true);
    setNotice("");
    setError(null);
    try {
      await api<{ changed: number }>(endpoint + "/hidden", "POST", { files, hidden }, csrf);
      if (hidden) setMarked(new Map());
      setAfter("");
      setEntries([]);
      setNext(undefined);
      setListVersion(version => version + 1);
      setNotice(hidden ? t("ISO-henvisningerne er skjult i biblioteket.", "The ISO references were hidden from the library.") :
        t("ISO-henvisningen er vist i biblioteket igen.", "The ISO reference is visible in the library again."));
    } catch (failure) {
      setError(failure);
    } finally {
      setUpdating(false);
    }
  }
  async function copyPaths() {
    try {
      await navigator.clipboard.writeText(selected.map(item => item.absolute).join("\n"));
      setCopied(true);
    } catch (failure) {
      setError(failure);
    }
  }
  return <section className="full iso-browser" aria-label={t("ISO-lager", "ISO storage")}>
    {!library && <div className="iso-browser-head">
      <strong>{t("Vælg en ISO på værten", "Choose an ISO on the host")}</strong>
      <button type="button" className="secondary" onClick={onClose}>{t("Luk lagerbrowser", "Close storage browser")}</button>
    </div>}
    {sourceHosts.length > 0 && <label>{t("Kildevært", "Source host")}<select value={sourceID} disabled={choosing} onChange={event => {
      setSourceID(event.target.value);
      setFilePath("");
      setStores(undefined);
      navigate("", "");
    }}>
      <option value={host.id}>{t("Destinationsværten", "Destination host")}</option>
      {sourceHosts.map(host => <option key={host.id} value={host.id}>{[host.datacenter, host.cluster, host.name].filter(Boolean).join(" / ")}</option>)}
    </select></label>}
    <div className="iso-browser-fields">
      <label>{t("Lager", "Storage")}<select value={storeID} disabled={choosing || !stores?.length} onChange={event => navigate(event.target.value, "")}>
        {!storeID && <option value="">{t("Vælg lager", "Choose storage")}</option>}
        {stores?.map(item => <option key={item.id} value={item.id} disabled={!item.available}>
          {item.id === "library" ? t("ISO-bibliotek", "ISO library") : item.name}
          {remote && item.sharedId && shared.has(item.sharedId) && " · " + t("Fælles lager", "Shared storage")}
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
    {library&&<StudioExplorer key={storeID+"/"+parts.join("/")} label={t("Mediekort","Media map")} t={t} entries={entries.map(entry=>({
      id:entry.path,title:entry.name,icon:"storage",note:entry.directory?t("Mappe","Folder"):"ISO",
      path:[{label:t("Sti","Path"),value:entry.path},{label:t("Størrelse","Size"),value:entry.bytes===undefined?"—":number.format(entry.bytes/2**20)+" MiB"},
        {label:t("Ændret","Modified"),value:entry.modified?date.format(new Date(entry.modified)):"—"}],
      action:t("Åbn mappe","Open folder"),open:entry.directory&&!choosing&&!updating&&!confirmation?()=>navigate(storeID,entry.path):undefined
    }))}/>}
    {entries.length > 0 && <div className="table-wrap iso-browser-table"><table>
      <thead><tr>{library && <th scope="col">{t("Markér", "Select")}</th>}<th scope="col">{t("Navn", "Name")}</th><th scope="col">{t("Type", "Type")}</th>
        <th scope="col">{t("Størrelse", "Size")}</th><th scope="col">{t("Ændret", "Modified")}</th></tr></thead>
      <tbody>{entries.map(entry => <tr key={entry.path}>
        {library && <td className="iso-selection">{entry.iso && <input type="checkbox" aria-label={t("Markér ", "Select ") + entry.name}
          checked={marked.has(fileKey(entry.iso))} disabled={updating || !!confirmation || (marked.size >= maxSelection && !marked.has(fileKey(entry.iso)))}
          onChange={() => { if (entry.iso) toggle(entry.iso); }} />}</td>}
        <td><button className="resource-link" type="button" disabled={choosing} onClick={() => {
          if (entry.directory) navigate(storeID, entry.path);
          else if (entry.iso) {
            if (library) toggle(entry.iso);
            else void choose({ reference: entry.iso });
          }
        }}>{entry.name}</button></td>
        <td>{entry.directory ? t("Mappe", "Folder") : "ISO"}</td>
        <td>{entry.bytes === undefined ? "—" : number.format(entry.bytes / 2 ** 20) + " MiB"}</td>
        <td>{entry.modified ? date.format(new Date(entry.modified)) : "—"}</td>
      </tr>)}</tbody>
    </table></div>}
    {loading && <p className="field-note" role="status">{t("Indlæser mappe…", "Loading folder…")}</p>}
    {remote && stores?.length === 0 && error === null && <p className="field-note">{t("Værterne har ingen registrerede fælles ISO-lagre.", "The hosts have no registered shared ISO stores.")}</p>}
    {remote && choosing && <p className="field-note" role="status">{t("Kontrollerer adgang til ISO’en…", "Checking access to the ISO…")}</p>}
    {store && !loading && entries.length === 0 && !next && error === null && <p className="field-note">{t("Ingen mapper eller ISO-filer matcher.", "No matching folders or ISO files.")}</p>}
    {next && <button type="button" className="secondary" disabled={loading || choosing} onClick={() => setAfter(next)}>{t("Vis flere", "Show more")}</button>}
    <div className="iso-browser-fields">
      <label>{t("Absolut ISO-sti på værten", "Absolute ISO path on the host")}
        <input value={filePath} maxLength={3072} placeholder="/mnt/storage/iso/image.iso" disabled={choosing || !!confirmation} onChange={event => setFilePath(event.target.value)}
          onKeyDown={event => {
            if (event.key === "Enter") {
              event.preventDefault();
              if (!choosing && filePath.trim()) void choose({ filePath: filePath.trim() });
            }
          }} />
      </label>
      <button type="button" className="secondary" disabled={choosing || !!confirmation || !filePath.trim()} onClick={() => void choose({ filePath: filePath.trim() })}>
        {library ? t("Markér ISO-sti", "Select ISO path") : t("Brug ISO-sti", "Use ISO path")}
      </button>
    </div>
    {library && selected.length > 0 && <div className="iso-browser-fields">
      <span className="field-note" role="status">{t("Markeret", "Selected")} {selected.length}/{maxSelection}</span>
      <button type="button" className="secondary" disabled={!!confirmation} onClick={() => void copyPaths()}>
        {copied ? t("Filstier kopieret", "File paths copied") : t("Kopiér valgte filstier", "Copy selected paths")}
      </button>
      <button type="button" className="secondary" disabled={!!confirmation} onClick={() => { setMarked(new Map()); setCopied(false); }}>
        {t("Ryd valg", "Clear selection")}
      </button>
      {library.canDelete && <button type="button" className="secondary" disabled={updating || !deletable || !!confirmation} onClick={() => setConfirmation(selected)}>
        {t("Slet valgte ISO-filer", "Delete selected ISO files")}
      </button>}
      {library.canHide && hideable && <button type="button" className="secondary" disabled={updating || !!confirmation}
        onClick={() => void changeVisibility(selected.map(item => item.file), true)}>
        {t("Skjul valgte i biblioteket", "Hide selected from the library")}
      </button>}
      {library.canDelete && !deletable && !hideable && <p className="field-note">{t("Vælg kun filer i roden af det lokale ISO-bibliotek for at slette dem.",
        "Select only files at the root of the local ISO library to delete them.")}</p>}
    </div>}
    {library?.canHide && <div>
      <button type="button" className="secondary" aria-expanded={showHidden} onClick={() => setShowHidden(value => !value)}>
        {t("Skjulte ISO-henvisninger", "Hidden ISO references")}
      </button>
    </div>}
    {library?.canHide && showHidden && <HiddenISOs key={listVersion} endpoint={endpoint + "/hidden"} t={t} busy={updating || !!confirmation}
      onRestore={file => void changeVisibility([file], false)} />}
    {notice && <p className="field-note" role="status">{notice}</p>}
    {library && confirmation && <ISODeleteConfirmation files={confirmation} host={host} csrf={csrf} t={t}
      onCancel={() => setConfirmation(undefined)} onQueued={library.onQueued} />}
    {error !== null && <p className="error" role="alert">{errorText(error,t)}</p>}
    {!stores && error !== null && <button type="button" className="secondary" onClick={() => setRetry(value => value + 1)}>{t("Genindlæs lagre", "Reload stores")}</button>}
  </section>;
}

function HiddenISOs({ endpoint, t, busy, onRestore }: {
  endpoint: string;
  t: Translate;
  busy: boolean;
  onRestore: (file: ExternalISO) => void;
}) {
  const [files, setFiles] = useState<HiddenISOPage["files"]>([]);
  const [after, setAfter] = useState("");
  const [next, setNext] = useState<string>();
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(true);
  useEffect(() => {
    const request = new AbortController();
    setLoading(true);
    setError(null);
    api<HiddenISOPage>(endpoint + (after ? "?after=" + after : ""), "GET", undefined, undefined, { signal: request.signal })
      .then(page => {
        if (request.signal.aborted) return;
        setFiles(current => after ? [...current, ...page.files] : page.files);
        setNext(page.next);
      }).catch(failure => { if (!request.signal.aborted) setError(failure); })
      .finally(() => { if (!request.signal.aborted) setLoading(false); });
    return () => request.abort();
  }, [endpoint, after]);
  return <section className="installation-confirmation" aria-label={t("Skjulte ISO-henvisninger", "Hidden ISO references")}>
    {loading && <p className="field-note" role="status">{t("Henter skjulte ISO-henvisninger…", "Loading hidden ISO references…")}</p>}
    {error !== null && <p className="error" role="alert">{errorText(error,t)}</p>}
    {!loading && error === null && files.length === 0 && <p className="field-note">{t("Der er ingen skjulte ISO-henvisninger.", "There are no hidden ISO references.")}</p>}
    {files.length > 0 && <div className="table-wrap iso-browser-table"><table>
      <thead><tr><th scope="col">{t("Lager", "Storage")}</th><th scope="col">{t("Filsti", "File path")}</th>
        <th scope="col">{t("Skjult siden", "Hidden since")}</th><th scope="col">{t("Handling", "Action")}</th></tr></thead>
      <tbody>{files.map(({ file, hiddenAt }) => <tr key={file.revision}>
        <td>{file.store}</td><td className="iso-confirmation-list">{file.path}</td>
        <td>{new Date(hiddenAt).toLocaleString(t("da-DK", "en-GB"))}</td>
        <td><button type="button" className="secondary" disabled={busy} onClick={() => onRestore(file)}>
          {t("Vis i biblioteket", "Show in library")}
        </button></td>
      </tr>)}</tbody>
    </table></div>}
    {next && <button type="button" className="secondary" disabled={loading || busy} onClick={() => setAfter(next)}>
      {t("Vis flere", "Show more")}
    </button>}
  </section>;
}

function ISODeleteConfirmation({ files, host, csrf, t, onCancel, onQueued }: {
  files: LibraryFile[];
  host: Host;
  csrf: string;
  t: Translate;
  onCancel: () => void;
  onQueued: (id: string) => void;
}) {
  const [failure, setFailure] = useState<unknown>(null);
  const [saving, setSaving] = useState(false);
  const busy = useRef(false);
  const pending = useRef<{ id: string; file: ExternalISO }[] | undefined>(undefined);
  async function confirm() {
    if (busy.current) return;
    busy.current = true;
    setSaving(true);
    setFailure(null);
    pending.current ??= files.map(({ file }) => ({ id: crypto.randomUUID(), file }));
    try {
      const jobs = await api<ISODeleteJob[]>("/hosts/" + host.id + "/iso-library/delete", "POST",
        { confirmed: true, items: pending.current }, csrf);
      onQueued(jobs[0].id);
    } catch (error) {
      setFailure(error);
    } finally {
      setSaving(false);
      busy.current = false;
    }
  }
  return <section className="installation-confirmation" aria-label={t("Bekræft ISO-sletning", "Confirm ISO deletion")}>
    <p>{t("Disse filer slettes permanent fra værten", "These files will be permanently deleted from host")} <strong>{host.name}</strong>.</p>
    <ul className="iso-confirmation-list">{files.map(({ file, absolute }) => <li key={file.path}>{absolute}</li>)}</ul>
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    <div className="vm-power-actions">
      <button type="button" className="secondary" disabled={saving} onClick={onCancel}>{t("Annuller", "Cancel")}</button>
      <button type="button" className="primary" disabled={saving} onClick={() => void confirm()}>
        {saving ? t("Opretter opgaver…", "Queuing jobs…") : t("Bekræft permanent sletning", "Confirm permanent deletion")}
      </button>
    </div>
  </section>;
}
