import { useEffect, useRef, useState } from "react";
import { api, RequestError } from "./api";
import { errorText, type Translate } from "./i18n";

const chunkBytes = 4 * 2 ** 20;
const maxBytes = 64 * 2 ** 30;
const isoName = /^[a-z0-9][a-z0-9._-]{0,250}\.iso$/i;
const checksum = /^[0-9a-f]{64}$/i;
type PublishedISO = { name: string; bytes: number; sha256: string; verified: boolean; policy: "PERMANENT" };
type UploadStatus = { size: number; offset: number; result?: PublishedISO };

export function ISOUpload({ hostID, csrf, t, onClose, onUploaded }: {
  hostID: string;
  csrf: string;
  t: Translate;
  onClose?: () => void;
  onUploaded?: (name: string) => void;
}) {
  const [file, setFile] = useState<File>();
  const [name, setName] = useState("");
  const [sha, setSHA] = useState("");
  const [offset, setOffset] = useState(0);
  const [phase, setPhase] = useState<"ready" | "sending" | "verifying" | "canceling">("ready");
  const [published, setPublished] = useState<PublishedISO>();
  const [error, setError] = useState<unknown>(null);
  const currentID = useRef<string | undefined>(undefined);
  const transfer = useRef<AbortController | undefined>(undefined);
  const inputRef = useRef<HTMLInputElement>(null);
  const blocked = phase !== "ready" || currentID.current !== undefined;
  const number = new Intl.NumberFormat(t("da-DK", "en-GB"), { maximumFractionDigits: 1 });
  const endpoint = (id: string) => "/hosts/" + hostID + "/iso-uploads/" + id;

  useEffect(() => () => { transfer.current?.abort(); transfer.current = undefined; }, []);

  function choose(candidate?: File) {
    setError(null);
    setFile(undefined);
    setName("");
    setSHA("");
    setOffset(0);
    setPublished(undefined);
    if (!candidate) return;
    if (!/\.iso$/i.test(candidate.name) || candidate.size < 17 * 2048 || candidate.size > maxBytes || candidate.size % 2048 !== 0) {
      setError(new RequestError(400, "invalid_iso_upload"));
      return;
    }
    const stem = candidate.name.slice(0, -4).replace(/[^a-z0-9._-]+/gi, "-").replace(/^[^a-z0-9]+/i, "");
    setName((stem.slice(0, 251) || "installation") + ".iso");
    setFile(candidate);
  }

  async function send() {
    if (!file || transfer.current) return;
    const digest = sha.trim().toLowerCase();
    if (!isoName.test(name) || (digest && !checksum.test(digest))) {
      setError(new RequestError(400, "invalid_iso_upload"));
      return;
    }
    const id = currentID.current ?? crypto.randomUUID();
    currentID.current = id;
    const controller = new AbortController();
    transfer.current = controller;
    const { signal } = controller;
    setPhase("sending");
    setError(null);
    const path = endpoint(id);
    try {
      let state = await api<UploadStatus>(path, "POST", { action: "begin", name, size: file.size, sha256: digest || undefined }, csrf, { signal });
      while (true) {
        if (state.size !== file.size || !Number.isSafeInteger(state.offset) || state.offset < 0 || state.offset > file.size ||
          (state.offset !== file.size && state.offset % chunkBytes !== 0)) throw new RequestError(502, "iso_transfer_interrupted");
        setOffset(state.offset);
        if (state.offset === file.size) break;
        const start = state.offset;
        const end = Math.min(file.size, start + chunkBytes);
        state = await api<UploadStatus>(path, "PUT", file.slice(start, end), csrf, { signal, headers: { "Upload-Offset": String(start) } });
        if (state.offset !== end) throw new RequestError(502, "iso_upload_offset");
      }
      if (!state.result) {
        setPhase("verifying");
        state = await api<UploadStatus>(path, "POST", { action: "finish" }, csrf, { signal });
      }
      const result = state.result;
      if (result?.name !== name || result.bytes !== file.size || result.policy !== "PERMANENT" || !checksum.test(result.sha256) ||
        (digest && (!result.verified || result.sha256 !== digest))) throw new RequestError(502, "iso_transfer_interrupted");
      currentID.current = undefined;
      setPublished(result);
      setFile(undefined);
      if (inputRef.current) inputRef.current.value = "";
      onUploaded?.(result.name);
    } catch (failure) {
      if (!signal.aborted) setError(failure);
    } finally {
      if (transfer.current === controller) {
        transfer.current = undefined;
        setPhase("ready");
      }
    }
  }

  async function cancel() {
    const id = currentID.current;
    if (!id || transfer.current) return;
    const controller = new AbortController();
    transfer.current = controller;
    setPhase("canceling");
    setError(null);
    try {
      const status = await api<UploadStatus>(endpoint(id), "POST", { action: "cancel" }, csrf, { signal: controller.signal });
      choose(undefined);
      currentID.current = undefined;
      setPublished(status.result);
      if (status.result) onUploaded?.(status.result.name);
    } catch (failure) {
      if (failure instanceof RequestError && failure.code === "iso_upload_missing") {
        choose(undefined);
        currentID.current = undefined;
      } else if (!controller.signal.aborted) setError(failure);
    } finally {
      if (transfer.current === controller) {
        transfer.current = undefined;
        setPhase("ready");
        if (!currentID.current && inputRef.current) inputRef.current.value = "";
      }
    }
  }

  return <section className="full iso-browser" aria-label={t("Upload ISO", "Upload ISO")} onKeyDown={event => {
    if (event.key === "Enter" && event.target instanceof HTMLInputElement && event.target.type !== "file") event.preventDefault();
  }}>
    <div className="iso-browser-head"><strong>{t("Upload ISO til værtens bibliotek", "Upload ISO to the host library")}</strong>
      {onClose && <button type="button" className="secondary" disabled={blocked} onClick={onClose}>{t("Luk upload", "Close upload")}</button>}
    </div>
    <label className="iso-drop-zone" onDragOver={event => { event.preventDefault(); event.dataTransfer.dropEffect = blocked ? "none" : "copy"; }}
      onDrop={event => {
        event.preventDefault();
        if (blocked) return;
        if (event.dataTransfer.files.length === 1) {
          if (inputRef.current) inputRef.current.value = "";
          choose(event.dataTransfer.files[0]);
        }
        else setError(new RequestError(400, "invalid_iso_upload"));
      }}>
      {t("Vælg eller træk en ISO-fil hertil", "Choose or drop an ISO file here")}
      <input type="file" accept=".iso,application/x-iso9660-image" ref={inputRef} disabled={blocked}
        onChange={event => choose(event.target.files?.[0])} />
    </label>
    {file && <>
      <p className="field-note">{file.name} · {number.format(file.size / 2 ** 20)} MiB</p>
      <div className="iso-browser-fields">
        <label>{t("Filnavn på værten", "Filename on the host")}<input value={name} disabled={blocked}
          maxLength={255} onChange={event => setName(event.target.value)} /></label>
        <label>{t("SHA-256 (valgfri)", "SHA-256 (optional)")}<input value={sha} disabled={blocked}
          maxLength={64} spellCheck={false} onChange={event => setSHA(event.target.value)} /></label>
      </div>
      {blocked && <div className="iso-upload-progress">
        <progress value={offset} max={file.size} aria-label={t("Uploadet størrelse", "Uploaded size")} />
        <span role="status">{phase === "verifying" ? t("Kontrollerer ISO-format og beregner SHA-256…", "Checking ISO format and computing SHA-256…") :
          number.format(offset / 2 ** 20) + " / " + number.format(file.size / 2 ** 20) + " MiB"}</span>
      </div>}
      <div className="vm-heading-actions">
        {phase === "ready" && <button type="button" className="primary" onClick={() => void send()}>
          {currentID.current ? t("Genoptag upload", "Resume upload") : t("Upload ISO", "Upload ISO")}
        </button>}
        {(phase === "sending" || phase === "verifying") && <button type="button" className="secondary" onClick={() => transfer.current?.abort()}>
          {t("Sæt upload på pause", "Pause upload")}</button>}
        {currentID.current && <button type="button" className="secondary" disabled={phase !== "ready"} onClick={() => void cancel()}>
          {t("Annullér upload", "Cancel upload")}</button>}
      </div>
    </>}
    {published && <p className="field-note" role="status">{t("Permanent ISO gemt", "Permanent ISO saved")} · {published.name} · <code>{published.sha256}</code></p>}
    {error !== null && <p className="error" role="alert">{errorText(error,t)}</p>}
  </section>;
}
