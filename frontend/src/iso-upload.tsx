import { useEffect, useRef, useState } from "react";
import { api, RequestError, type Host } from "./api";
import { errorText, type Translate } from "./i18n";
import { ISOStoreField } from "./iso-store-field";

import { transferISO } from "./iso-transfer";

const maxBytes = 64 * 2 ** 30;
const isoName = /^[a-z0-9][a-z0-9._-]{0,250}\.iso$/i;
const checksum = /^[0-9a-f]{64}$/i;

type PublishedISO = { name: string; bytes: number; sha256: string; verified: boolean; policy: "PERMANENT"; storageId?: string };
type UploadStatus = { size: number; offset: number; result?: PublishedISO };
type UploadEntry = {
  id: string;
  file: File;
  name: string;
  sha: string;
  offset: number;
  session?: string;
  storageId?: string;
  result?: PublishedISO;
  error?: unknown;
};
type ActiveUpload = { id: string; phase: "sending" | "reconnecting" | "verifying" | "canceling" };

function fileName(file: File, used: Set<string>) {
  const stem = file.name.slice(0, -4).replace(/[^a-z0-9._-]+/gi, "-").replace(/^[^a-z0-9]+/i, "") || "installation";
  let name = stem.slice(0, 251) + ".iso";
  for (let index = 2; used.has(name.toLowerCase()); index++) {
    const suffix = "-" + index;
    name = stem.slice(0, 251 - suffix.length) + suffix + ".iso";
  }
  used.add(name.toLowerCase());
  return name;
}

function validResult(result: PublishedISO | undefined, entry: UploadEntry, storageId: string | undefined): result is PublishedISO {
  const digest = entry.sha.trim().toLowerCase();
  return result?.name === entry.name && result.bytes === entry.file.size && result.policy === "PERMANENT" && result.storageId === storageId &&
    checksum.test(result.sha256) && (!digest || result.verified && result.sha256 === digest);
}

export function ISOUpload({ hostID, host, csrf, t, onClose, onUploaded, onChoose }: {
  hostID: string;
  host?: Host;
  csrf: string;
  t: Translate;
  onClose?: () => void;
  onUploaded?: (name: string, storageId?: string) => void;
  onChoose?: (name: string, storageId?: string) => void;
}) {
  const [entries, setEntries] = useState<UploadEntry[]>([]);
  const [active, setActive] = useState<ActiveUpload>();
  const [rejected, setRejected] = useState(0);
  const [selectedStorage, setSelectedStorage] = useState("");
  const transfer = useRef<AbortController | undefined>(undefined);
  const number = new Intl.NumberFormat(t("da-DK", "en-GB"), { maximumFractionDigits: 1 });
  const endpoint = (id: string) => "/hosts/" + hostID + "/iso-uploads/" + id;
  const pending = entries.filter(entry => !entry.result);
  const canLeave = !active && !pending.some(entry => entry.session);

  useEffect(() => () => { transfer.current?.abort(); transfer.current = undefined; }, []);

  function update(id: string, patch: Partial<UploadEntry>) {
    setEntries(list => list.map(entry => entry.id === id ? { ...entry, ...patch } : entry));
  }

  function add(files: FileList) {
    if (transfer.current || files.length === 0) return;
    const valid = Array.from(files).filter(file => /\.iso$/i.test(file.name) && file.size >= 17 * 2048 &&
      file.size <= maxBytes && file.size % 2048 === 0);
    const candidates = valid.map(file => ({ id: crypto.randomUUID(), file, sha: "", offset: 0 }));
    setRejected(files.length - valid.length);
    setEntries(previous => {
      const used = new Set(previous.map(entry => entry.name.toLowerCase()));
      return [...previous, ...candidates.map(entry => ({ ...entry, name: fileName(entry.file, used) }))];
    });
  }

  async function send(entry: UploadEntry, signal: AbortSignal) {
    const { file, id, name } = entry;
    const digest = entry.sha.trim().toLowerCase();
    if (!isoName.test(name) || (digest && !checksum.test(digest))) {
      update(id, { error: new RequestError(400, "invalid_iso_upload") });
      return;
    }
    const session = entry.session ?? crypto.randomUUID();
    const storageId = entry.session ? entry.storageId : selectedStorage || undefined;
    setActive({ id, phase: "sending" });
    update(id, { session, storageId, error: undefined });
    const path = endpoint(session);
    let accepted = false;
    try {
      const result = await transferISO<PublishedISO>({
        size: file.size, signal,
        begin: async () => {
          const state = await api<UploadStatus>(path, "POST", { action: "begin", name, size: file.size, sha256: digest || undefined, storageId }, csrf, { signal });
          accepted = true;
          return state;
        },
        append: (start, end) => api<UploadStatus>(path, "PUT", file.slice(start, end), csrf, {
          signal, headers: { "Upload-Offset": String(start), ...(storageId ? { "Upload-Storage": storageId } : {}) },
        }),
        finish: () => api<UploadStatus>(path, "POST", { action: "finish", storageId }, csrf, { signal }),
        invalid: () => new RequestError(502, "iso_transfer_interrupted"),
        retryable: failure => failure instanceof TypeError || (failure instanceof RequestError &&
          (failure.code === "host_busy" || (failure.code === "request_failed" && [408, 502, 503, 504].includes(failure.status)))),
        progress: (offset, phase) => {
          if (!signal.aborted) {
            setActive({ id, phase });
            update(id, { offset });
          }
        },
      });
      if (!validResult(result, entry, storageId)) throw new RequestError(502, "iso_transfer_interrupted");
      update(id, { session: undefined, result });
      onUploaded?.(result.name, result.storageId);
      return result;
    } catch (failure) {
      if (signal.aborted) return;
      // These errors on the first request confirm that the host did not start a session.
      const rejected = !entry.session && !accepted && failure instanceof RequestError &&
        [400, 401, 403, 404, 409, 507].includes(failure.status);
      update(id, { error: failure, session: rejected ? undefined : session });
    }
  }

  async function upload(selected: UploadEntry[]) {
    if (transfer.current || selected.length === 0) return;
    const controller = new AbortController();
    transfer.current = controller;
    try {
      for (const entry of selected) {
        if (controller.signal.aborted) break;
        const result = await send(entry, controller.signal);
        if (result && entries.length === 1 && !controller.signal.aborted) onChoose?.(result.name, result.storageId);
      }
    } finally {
      if (transfer.current === controller) {
        transfer.current = undefined;
        setActive(undefined);
      }
    }
  }

  async function cancel(entry: UploadEntry) {
    if (!entry.session || transfer.current) return;
    const controller = new AbortController();
    transfer.current = controller;
    setActive({ id: entry.id, phase: "canceling" });
    update(entry.id, { error: undefined });
    try {
      const state = await api<UploadStatus>(endpoint(entry.session), "POST", { action: "cancel", storageId: entry.storageId }, csrf, { signal: controller.signal });
      if (state.result) {
        if (!validResult(state.result, entry, entry.storageId)) throw new RequestError(502, "iso_transfer_interrupted");
        update(entry.id, { session: undefined, offset: entry.file.size, result: state.result });
        onUploaded?.(state.result.name, state.result.storageId);
      } else update(entry.id, { session: undefined, offset: 0 });
    } catch (failure) {
      if (failure instanceof RequestError && failure.code === "iso_upload_missing") update(entry.id, { session: undefined, offset: 0 });
      else if (!controller.signal.aborted) update(entry.id, { error: failure });
    } finally {
      if (transfer.current === controller) {
        transfer.current = undefined;
        setActive(undefined);
      }
    }
  }

  return <section className="full iso-browser" aria-label={t("Upload ISO", "Upload ISO")} onKeyDown={event => {
    if (event.key === "Enter" && event.target instanceof HTMLInputElement && event.target.type !== "file") event.preventDefault();
  }}>
    <div className="iso-browser-head"><strong>{t("Upload ISO til værtens bibliotek", "Upload ISO to the host library")}</strong>
      {onClose && <button type="button" className="secondary" disabled={!canLeave} onClick={onClose}>{t("Luk upload", "Close upload")}</button>}
    </div>
    <ISOStoreField host={host} t={t} value={selectedStorage} disabled={!canLeave} onSelect={setSelectedStorage} />
    <label className="iso-drop-zone" onDragOver={event => { event.preventDefault(); event.dataTransfer.dropEffect = active ? "none" : "copy"; }}
      onDrop={event => { event.preventDefault(); add(event.dataTransfer.files); }}>
      {t("Vælg eller træk ISO-filer hertil", "Choose or drop ISO files here")}
      <input type="file" accept=".iso,application/x-iso9660-image" multiple disabled={!!active} onChange={event => {
        if (event.currentTarget.files) add(event.currentTarget.files);
        event.currentTarget.value = "";
      }} />
    </label>
    {rejected > 0 && <p className="error" role="alert">{number.format(rejected)} {rejected === 1 ?
      t("fil blev afvist.", "file was rejected.") : t("filer blev afvist.", "files were rejected.")} {t("Vælg ISO-filer på op til 64 GiB.", "Choose ISO files up to 64 GiB.")}</p>}
    {pending.length > 1 && <div className="vm-heading-actions">
      <button type="button" className="primary" disabled={!!active} onClick={() => void upload(pending)}>
        {t("Upload alle i køen", "Upload all queued files")}
      </button>
    </div>}
    {entries.length > 0 && <ul className="iso-upload-list" aria-label={t("ISO-uploadkø", "ISO upload queue")}>
      {entries.map(entry => {
        const phase = active?.id === entry.id ? active.phase : undefined;
        const result = entry.result;
        return <li key={entry.id} className="iso-upload-entry" aria-label={entry.file.name}>
          <strong>{entry.file.name} · {number.format(entry.file.size / 2 ** 20)} MiB</strong>
          {result ? <>
            <p className="field-note" role="status">{t("Permanent ISO gemt", "Permanent ISO saved")} · {result.name} · <code>{result.sha256}</code></p>
            {onChoose && <div className="vm-heading-actions"><button type="button" className="secondary" disabled={!canLeave}
              onClick={() => onChoose(result.name, result.storageId)}>{t("Brug som installationsmedie", "Use as installation media")}</button></div>}
          </> : <>
            <div className="iso-browser-fields">
              <label>{t("Filnavn på værten", "Filename on the host")}<input value={entry.name} disabled={!!active || !!entry.session}
                maxLength={255} onChange={event => update(entry.id, { name: event.target.value, error: undefined })} /></label>
              <label>{t("SHA-256 (valgfri)", "SHA-256 (optional)")}<input value={entry.sha} disabled={!!active || !!entry.session}
                maxLength={64} spellCheck={false} onChange={event => update(entry.id, { sha: event.target.value, error: undefined })} /></label>
            </div>
            {(entry.session || phase) && <div className="iso-upload-progress">
              <progress value={entry.offset} max={entry.file.size} aria-label={t("Uploadet størrelse", "Uploaded size")} />
              <span role="status">{phase === "reconnecting" ? t("Forbindelsen blev afbrudt. Genoptager fra værten…", "Connection interrupted. Resuming from the host…") :
                phase === "verifying" ? t("Kontrollerer ISO-format og beregner SHA-256…", "Checking ISO format and computing SHA-256…") :
                number.format(entry.offset / 2 ** 20) + " / " + number.format(entry.file.size / 2 ** 20) + " MiB"}</span>
            </div>}
            <div className="vm-heading-actions">
              {!phase && <button type="button" className="primary" disabled={!!active} onClick={() => void upload([entry])}>
                {entry.session ? t("Genoptag upload", "Resume upload") : t("Upload ISO", "Upload ISO")}
              </button>}
              {(phase === "sending" || phase === "reconnecting" || phase === "verifying") && <button type="button" className="secondary" onClick={() => transfer.current?.abort()}>
                {t("Sæt upload på pause", "Pause upload")}</button>}
              {entry.session ? <button type="button" className="secondary" disabled={!!active} onClick={() => void cancel(entry)}>
                {t("Annullér upload", "Cancel upload")}</button> : <button type="button" className="secondary" disabled={!!active}
                onClick={() => setEntries(list => list.filter(item => item.id !== entry.id))}>{t("Fjern fra køen", "Remove from queue")}</button>}
            </div>
            {entry.error !== undefined && <p className="error" role="alert">{errorText(entry.error,t)}</p>}
          </>}
        </li>;
      })}
    </ul>}
  </section>;
}
