import { useEffect, useId, useState, type FormEvent } from "react";
import { api, RequestError, type LocalDatastoreJob, type ZFSPoolDisk, type ZFSPoolDiskRef } from "./api";
import { errorText, type Translate } from "./i18n";

type Store = { name: string; uuid: string; device?: string; parent?: string; mounted: boolean };
type ImportCandidate = ZFSPoolDiskRef & { device: string; parent?: string; uuid: string; type: "ext4" | "xfs" };
type Inventory = { disks: ZFSPoolDisk[]; datastores: Store[]; importable?: ImportCandidate[] };
type Selection = { kind: "create"; value: ZFSPoolDisk } | { kind: "import"; value: ImportCandidate } | { kind: "detach"; value: Store };
type Request = LocalDatastoreJob["request"] & { id: string; confirmation: string };
const validName = /^[A-Za-z0-9][A-Za-z0-9_-]{0,30}$/;

export function LocalDatastoreControls({ hostId, paths, refresh, csrf, t, onQueued }: {
  hostId: string; paths: string[]; refresh: number; csrf: string; t: Translate; onQueued: (jobId: string) => void;
}) {
  const heading = useId();
  const [inventory, setInventory] = useState<Inventory>();
  const [failure, setFailure] = useState<unknown>(null);
  const [selection, setSelection] = useState<Selection>();
  const [name, setName] = useState("");
  const [confirmation, setConfirmation] = useState("");
  const [busy, setBusy] = useState(false);
  const [repeat, setRepeat] = useState<Request>();
  const endpoint = "/hosts/" + encodeURIComponent(hostId) + "/storage/local-datastores";

  useEffect(() => {
    const request = new AbortController();
    setInventory(undefined);
    setFailure(null);
    api<Inventory>(endpoint, "GET", undefined, undefined, { signal: request.signal })
      .then(items => { if (!request.signal.aborted) setInventory(items); })
      .catch(error => { if (!request.signal.aborted) setFailure(error); });
    return () => request.abort();
  }, [endpoint, refresh]);

  const isSelectedDevice = (item: { device?: string; parent?: string }) =>
    Boolean((item.device && paths.includes(item.device)) || (item.parent && paths.includes(item.parent)));
  const disks = inventory?.disks.filter(item => !item.blocked && isSelectedDevice(item)) ?? [];
  const stores = inventory?.datastores.filter(isSelectedDevice) ?? [];
  const importable = inventory?.importable?.filter(isSelectedDevice) ?? [];
  let selectionCurrent = false;
  if (selection?.kind === "detach") {
    selectionCurrent = stores.some(item => item.name === selection.value.name && item.uuid === selection.value.uuid && item.mounted);
  } else if (selection) {
    const candidates = selection.kind === "create" ? disks : importable;
    selectionCurrent = candidates.some(item => item.id === selection.value.id && item.revision === selection.value.revision);
  }
  const canSubmit = selectionCurrent && validName.test(name) && confirmation === name && !busy;

  function choose(candidate: Selection) {
    setSelection(candidate);
    setName(candidate.kind === "detach" ? candidate.value.name : "");
    setConfirmation("");
    setFailure(null);
  }

  async function send(input: Request) {
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<LocalDatastoreJob>(endpoint, "POST", input, csrf);
      setSelection(undefined);
      setRepeat(undefined);
      onQueued(job.id);
    } catch (error) {
      setFailure(error);
      setRepeat(!(error instanceof RequestError) || error.status >= 500 ? input : undefined);
    } finally {
      setBusy(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canSubmit || !selection || repeat) return;
    const change = selection.kind === "detach" ? { detachId: selection.value.uuid } : {
      disk: { id: selection.value.id, revision: selection.value.revision },
      importId: selection.kind === "import" ? selection.value.uuid : undefined
    };
    void send({ id: crypto.randomUUID(), name, confirmation, ...change });
  }

  return <section className="disk-management" aria-labelledby={heading}>
    <header className="section-heading"><h3 id={heading}>{t("Lokalt lager", "Local datastore")}</h3></header>
    {!inventory && failure === null && <p className="empty" role="status">{t("Kontrollerer disken…", "Checking the disk…")}</p>}
    {inventory && !selection && <>
      {stores.map(store => <div className="disk-management-row" key={store.uuid}>
        <div><strong>{store.name}</strong><small>{store.mounted ? t("Monteret", "Mounted") : t("Afmonteret", "Unmounted")}</small></div>
        <button type="button" className="secondary" disabled={!store.mounted || busy} onClick={() => choose({ kind: "detach", value: store })}>
          {t("Afmontér lager", "Detach datastore")}
        </button>
      </div>)}
      {importable.map(candidate => <div className="disk-management-row" key={candidate.id}>
        <div><code>{candidate.device}</code><small>{candidate.type}</small></div>
        <button type="button" className="secondary" disabled={busy} onClick={() => choose({ kind: "import", value: candidate })}>
          {t("Tilslut eksisterende lager", "Attach existing datastore")}
        </button>
      </div>)}
      {disks.map(disk => <div className="disk-management-row" key={disk.id}>
        <code>{disk.device}</code>
        <button type="button" className="secondary" disabled={busy} onClick={() => choose({ kind: "create", value: disk })}>
          {t("Opret lokalt lager", "Create local datastore")}
        </button>
      </div>)}
      {stores.length === 0 && disks.length === 0 && importable.length === 0 && <p className="empty">
        {t("Vælg en tom disk eller en afmonteret ext4- eller XFS-partition.", "Select a blank disk or an unmounted ext4 or XFS partition.")}
      </p>}
    </>}
    {selection && <form className="disk-management-form" onSubmit={submit}>
      <p className="field-note">{selection.kind === "create" ?
        t("BBHyper formaterer den valgte tomme disk som ext4.", "BBHyper formats the selected blank disk as ext4.") : selection.kind === "import" ?
          t("BBHyper monterer det eksisterende filsystem med de data, der ligger på det.", "BBHyper mounts the existing filesystem with its current data.") :
          t("BBHyper afmonterer et tomt lager. Filsystem og UUID bevares.", "BBHyper detaches an empty datastore. The filesystem and UUID are preserved.")}</p>
      {selection.kind !== "detach" ? <>
        <code>{selection.value.device}</code>
        {selection.kind === "import" && <p className="field-note">{selection.value.type} · <code>{selection.value.uuid}</code></p>}
        <label>{t("Lagernavn", "Datastore name")}<input value={name} onChange={event => setName(event.currentTarget.value)}
          required maxLength={31} pattern="[A-Za-z0-9][A-Za-z0-9_\-]{0,30}" disabled={busy || Boolean(repeat)} /></label>
      </> : <strong>{name}</strong>}
      <label>{t("Skriv lagernavnet for at bekræfte", "Enter the datastore name to confirm")}
        <input value={confirmation} onChange={event => setConfirmation(event.currentTarget.value)} required maxLength={31}
          autoComplete="off" disabled={busy || Boolean(repeat)} />
      </label>
      {!selectionCurrent && !repeat && <p className="field-note">{t("Diskens tilstand er ændret. Vælg den igen.", "The disk state changed. Select it again.")}</p>}
      <div className="vm-form-actions">
        {repeat ? <button type="button" className="secondary" disabled={busy} onClick={() => void send(repeat)}>
          {t("Prøv samme anmodning igen", "Retry the same request")}
        </button> : <button type="submit" disabled={!canSubmit}>
          {selection.kind === "create" ? t("Formatér og montér", "Format and mount") : selection.kind === "import" ?
            t("Montér lager", "Mount datastore") : t("Afmontér lager", "Detach datastore")}
        </button>}
        <button type="button" className="secondary" disabled={busy}
          onClick={() => { setRepeat(undefined); setSelection(undefined); setFailure(null); }}>{t("Luk", "Close")}</button>
      </div>
    </form>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
  </section>;
}
