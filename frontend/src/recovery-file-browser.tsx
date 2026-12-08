import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { api, RequestError, type RecoveryDisk, type RecoveryDiskDownload, type RecoveryDiskFileEntry, type RecoveryDiskFilePage } from "./api";
import { errorText, type Translate } from "./i18n";

type Folder = { device: string; parts: RecoveryDiskFileEntry[]; offset: number; page: RecoveryDiskFilePage };
type Query = { action: RecoveryDiskFilePage["action"]; device?: string; pathBase64?: string; offset?: number };

type FileSource = { hostId: string; disk: RecoveryDisk & { revision: string } } |
  { pointPath: string; manifestSha256: string; name: string; diskId?: string; offsiteStageId?: string };

export default function RecoveryFileBrowser({ source, csrf, canDownload, t, onClose, onStageExpired, mountAction }: {
  source: FileSource; csrf: string; canDownload?: boolean; t: Translate; onClose: () => void; onStageExpired?: () => void;
  mountAction?: { disabled: boolean; start: (device: string) => void };
}) {
  const title = useId();
  const heading = useRef<HTMLHeadingElement>(null);
  const action = useRef<AbortController>(null);
  const [filesystemPage, setFilesystemPage] = useState<RecoveryDiskFilePage>();
  const [folder, setFolder] = useState<Folder>();
  const [selected, setSelected] = useState<{ name: string; kind: "file" | "other"; device: string; pathBase64: string }>();
  const [download, setDownload] = useState<RecoveryDiskDownload>();
  const [preparing, setPreparing] = useState(false);
  const [waiting, setWaiting] = useState(true);
  const [failure, setFailure] = useState<unknown>(null);
  const [refresh, setRefresh] = useState(0);
  const disk = "disk" in source ? source.disk : undefined;
  const manifestSha256 = "pointPath" in source ? source.manifestSha256 : undefined;
  const diskId = "pointPath" in source ? source.diskId : undefined;
  const offsiteStageId = "pointPath" in source ? source.offsiteStageId : undefined;
  const body = useMemo(() => disk ? {source: {vmId: disk.vmId, diskId: disk.diskId, revision: disk.revision}} :
    {manifestSha256, diskId, offsiteStageId}, [disk, manifestSha256, diskId, offsiteStageId]);
  const reportFailure = useCallback((error: unknown) => {
    if (onStageExpired && error instanceof RequestError && error.code === "backup_file_preparation_expired") {
      onStageExpired();
    } else {
      setFailure(error);
    }
  }, [onStageExpired]);
  const storagePath = "hostId" in source ? "/hosts/" + encodeURIComponent(source.hostId) + "/storage" : "";
  const endpoint = "pointPath" in source ? source.pointPath + "/files" : storagePath + "/recovery-disk-files";
  const prepareEndpoint = "pointPath" in source ? source.pointPath + "/file-export" : storagePath + "/recovery-disk-file-export";

  useEffect(() => {
    heading.current?.focus();
    return () => action.current?.abort();
  }, []);

  useEffect(() => {
    const request = new AbortController();
    void api<RecoveryDiskFilePage>(endpoint, "POST", { ...body, action: "filesystems" }, csrf,
      { signal: request.signal }).then(page => {
      if (!request.signal.aborted) setFilesystemPage(page);
    }, error => {
      if (!request.signal.aborted) reportFailure(error);
    }).finally(() => {
      if (!request.signal.aborted) setWaiting(false);
    });
    return () => request.abort();
  }, [endpoint, csrf, body, refresh, reportFailure]);

  useEffect(() => {
    if (!download) return;
    const expires = window.setTimeout(() => setDownload(undefined), Math.max(0, Date.parse(download.expiresAt) - Date.now()));
    return () => window.clearTimeout(expires);
  }, [download]);

  async function perform(task: (read: (query: Query) => Promise<RecoveryDiskFilePage>) => Promise<void>) {
    if (action.current) return;
    const request = new AbortController();
    action.current = request;
    setWaiting(true);
    setFailure(null);
    setSelected(undefined);
    setDownload(undefined);
    try {
      await task(query => api<RecoveryDiskFilePage>(endpoint, "POST", { ...body, ...query },
        csrf, { signal: request.signal }));
    } catch (error) {
      if (!request.signal.aborted) reportFailure(error);
    } finally {
      action.current = null;
      if (!request.signal.aborted) setWaiting(false);
    }
  }

  function openFolder(device: string, parts: RecoveryDiskFileEntry[], offset = 0) {
    void perform(async read => {
      const page = await read({ action: "directory", device, pathBase64: encodePath(parts), offset });
      setFolder({ device, parts, offset, page });
    });
  }

  function openEntry(current: Folder, item: RecoveryDiskFileEntry) {
    const parts = [...current.parts, item];
    const { device } = current;
    const pathBase64 = encodePath(parts);
    void perform(async read => {
      const entry = await read({ action: "entry", device, pathBase64 });
      if (entry.kind === "directory") {
        const page = await read({ action: "directory", device, pathBase64 });
        setFolder({ device, parts, page, offset: 0 });
      } else {
        setSelected({ name: item.name, kind: entry.kind === "file" ? "file" : "other", device, pathBase64 });
      }
    });
  }

  async function prepareDownload() {
    if (action.current || selected?.kind !== "file" || !canDownload) return;
    const request = new AbortController();
    action.current = request;
    setPreparing(true);
    setFailure(null);
    try {
      const prepared = await api<RecoveryDiskDownload>(prepareEndpoint, "POST",
        { ...body, action: "entry", device: selected.device, pathBase64: selected.pathBase64 },
        csrf, { signal: request.signal });
      if (!request.signal.aborted) setDownload(prepared);
    } catch (error) {
      if (!request.signal.aborted) reportFailure(error);
    } finally {
      action.current = null;
      if (!request.signal.aborted) setPreparing(false);
    }
  }

  const busy = waiting || preparing;
  return <section className="recovery-disk-diagnostic" aria-labelledby={title} aria-busy={busy}>
    <header className="section-heading">
      <h4 id={title} ref={heading} tabIndex={-1}>{"pointPath" in source ?
        <>{t("Filer fra backup af", "Files from backup of")} {source.name}</> :
        <>{t("Filer på", "Files on")} {source.disk.name}</>}</h4>
      <button type="button" className="secondary" onClick={onClose}>{t("Luk", "Close")}</button>
    </header>
    {waiting && <p role="status">{t("Læser fra værten…", "Reading from the host…")}</p>}
    {preparing && <p role="status">{t("Klargør filen på værten…", "Preparing the file on the host…")}</p>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {!filesystemPage && !waiting && <button className="secondary" type="button" onClick={() => {
      setWaiting(true);
      setFailure(null);
      setRefresh(count => count + 1);
    }}>{t("Prøv igen", "Retry")}</button>}
    {filesystemPage && !folder && <>
      <h5>{t("Filsystemer", "Filesystems")}</h5>
      {(filesystemPage.filesystems?.length ?? 0) === 0 ?
        <p>{t("Ingen læsbare filsystemer fundet.", "No readable filesystems were found.")}</p> :
        <ul>{filesystemPage.filesystems?.map(fs => <li key={fs.device}>
          <button type="button" className="secondary" disabled={busy}
            onClick={() => openFolder(fs.device, [])}>{fs.device} · {fs.type}</button>
          {mountAction && !fs.device.includes(":") && <button type="button" className="secondary"
            disabled={busy || mountAction.disabled} onClick={() => mountAction.start(fs.device)}>
            {t("Montér skrivebeskyttet", "Mount read-only")}
          </button>}
        </li>)}</ul>}
    </>}
    {folder && <>
      <div className="section-heading">
        <button type="button" className="secondary" disabled={busy} onClick={() => {
          if (folder.parts.length > 0) openFolder(folder.device, folder.parts.slice(0, -1));
          else {
            setFolder(undefined);
            setSelected(undefined);
            setDownload(undefined);
            setFailure(null);
          }
        }}>{folder.parts.length > 0 ? t("Op ét niveau", "Parent folder") : t("Filsystemer", "Filesystems")}</button>
        <p className="digest mono">{folder.device} {"/" + folder.parts.map(part => part.name).join("/")}</p>
      </div>
      {(folder.page.entries?.length ?? 0) === 0 ?
        <p>{t("Mappen er tom.", "This folder is empty.")}</p> :
        <div className="table-wrap">
          <table className="resource-table" aria-label={t("Indhold i mappen", "Folder contents")}>
            <thead><tr><th scope="col">{t("Navn", "Name")}</th></tr></thead>
            <tbody>{folder.page.entries?.map(entry => <tr key={entry.nameBase64 ?? entry.name}><td>
              <button type="button" className="secondary digest" disabled={busy}
                onClick={() => openEntry(folder, entry)}>{entry.name}</button>
            </td></tr>)}</tbody>
          </table>
        </div>}
      {selected && <p role="status"><strong>{selected.name}</strong>{" · "}{selected.kind === "file" ?
        t("Almindelig fil", "Regular file") : t("Link eller særlig filtype", "Link or special file type")}</p>}
      {canDownload && selected?.kind === "file" && (download ?
        <a className="primary" href={"/api/v1/recovery-files/" + encodeURIComponent(download.id)}
          download={download.name}>{t("Hent fil", "Download file")}</a> :
        <button className="primary" type="button" disabled={busy} onClick={() => void prepareDownload()}>
          {t("Klargør fil til download", "Prepare file for download")}</button>)}
      {(folder.offset > 0 || folder.page.nextOffset) && <div className="section-heading">
        <button type="button" className="secondary" disabled={busy || folder.offset === 0}
          onClick={() => openFolder(folder.device, folder.parts, Math.max(0, folder.offset - 200))}>
          {t("Forrige side", "Previous page")}</button>
        <button type="button" className="secondary" disabled={busy || !folder.page.nextOffset}
          onClick={() => openFolder(folder.device, folder.parts, folder.page.nextOffset)}>
          {t("Næste side", "Next page")}</button>
      </div>}
    </>}
  </section>;
}

function encodePath(parts: RecoveryDiskFileEntry[]): string {
  const encoder = new TextEncoder();
  const raw = parts.map(part => part.nameBase64 ? atob(part.nameBase64) :
    Array.from(encoder.encode(part.name), byte => String.fromCharCode(byte)).join(""));
  return btoa("/" + raw.join("/"));
}
