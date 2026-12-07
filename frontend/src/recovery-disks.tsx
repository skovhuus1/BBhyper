import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { api, RequestError, type RecoveryDisk, type RecoveryDiskInventory, type VMImportJob, type VMImportRequest } from "./api";
import { errorText, type Translate } from "./i18n";
import RecoveryDiskDiagnostic from "./recovery-disk-analysis";
import RecoveryFileBrowser from "./recovery-file-browser";

export default function RecoveryDisks({ hostId, current, capacity, t, csrf, analysisCSRF, fileCSRF, canDownloadFiles, uefi, onQueued }: {
  hostId: string; current: boolean; capacity: (bytes?: number) => string; t: Translate;
  csrf?: string; analysisCSRF?: string; fileCSRF?: string; canDownloadFiles?: boolean; uefi: boolean; onQueued: (id: string) => void;
}) {
  const title = useId();
  const [request, setRequest] = useState(0);
  const [data, setData] = useState<RecoveryDiskInventory>();
  const [failure, setFailure] = useState<unknown>(null);
  const [selected, setSelected] = useState<RecoveryDisk>();
  const [analysis, setAnalysis] = useState<RecoveryDisk & { revision: string }>();
  const [fileDisk, setFileDisk] = useState<RecoveryDisk & { revision: string }>();
  const analysisAction = useRef<HTMLButtonElement>(null);
  const fileAction = useRef<HTMLButtonElement>(null);
  const actions = !!csrf || !!analysisCSRF || !!fileCSRF;
  const loading = request > 0 && !data && failure === null;

  useEffect(() => {
    if (request === 0) return;
    const controller = new AbortController();
    void api<RecoveryDiskInventory>("/hosts/" + encodeURIComponent(hostId) + "/storage/recovery-disks",
      "GET", undefined, undefined, { signal: controller.signal }).then(
      result => { if (!controller.signal.aborted) setData(result); },
      error => { if (!controller.signal.aborted) setFailure(error); },
    );
    return () => controller.abort();
  }, [hostId, request]);

  return <section aria-labelledby={title}>
    <header className="section-heading">
      <h3 id={title}>{t("VM-diske til gendannelse", "VM disks for recovery")}</h3>
      <button type="button" className="secondary" disabled={!current || loading} onClick={() => {
        setData(undefined);
        setSelected(undefined);
        setAnalysis(undefined);
        setFileDisk(undefined);
        setFailure(null);
        setRequest(value => value + 1);
      }}>{data ? t("Søg igen", "Scan again") : t("Find VM-diske", "Find VM disks")}</button>
    </header>
    {loading && <p className="empty" role="status">{t("Læser diskene på værten…", "Reading disks on the host…")}</p>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    {current && analysis && analysisCSRF && <RecoveryDiskDiagnostic
      key={analysis.vmId + "/" + analysis.diskId + "/" + analysis.revision}
      hostId={hostId} disk={analysis} csrf={analysisCSRF} capacity={capacity} t={t}
      onClose={() => {
        setAnalysis(undefined);
        analysisAction.current?.focus();
      }} />}
    {current && fileDisk && fileCSRF && <RecoveryFileBrowser
      key={fileDisk.vmId + "/" + fileDisk.diskId + "/" + fileDisk.revision}
      source={{hostId, disk: fileDisk}} csrf={fileCSRF} canDownload={canDownloadFiles} t={t}
      onClose={() => {
        setFileDisk(undefined);
        fileAction.current?.focus();
      }} />}
    {data && <>
      {data.zfsState === "unavailable" && <p className="field-note">
        {t("OpenZFS kunne ikke læses. Listen viser kun lokalt fundne filer.", "OpenZFS could not be read. The list shows local files only.")}
      </p>}
      {data.disks.length === 0 ? <p className="empty" role="status">
        {t("Ingen diske uden aktiv VM-konfiguration fundet.", "No disks without an active VM configuration were found.")}
      </p> : <div className="table-wrap">
        <table className="resource-table" aria-labelledby={title}>
          <thead><tr>
            <th scope="col">{t("Disk", "Disk")}</th>
            <th scope="col">{t("Tidligere VM-id", "Previous VM ID")}</th>
            <th scope="col">{t("Kapacitet", "Capacity")}</th>
            <th scope="col">Status</th>
            {actions && <th scope="col">{t("Handlinger", "Actions")}</th>}
          </tr></thead>
          <tbody>{data.disks.map(disk => <tr key={disk.vmId + "/" + disk.format + "/" + disk.name}>
            <th scope="row" className="digest">{disk.name}
              <small>{disk.format === "zvol" ? "OpenZFS" : "QCOW2"}</small>
            </th>
            <td className="mono digest">{disk.vmId}</td>
            <td>{capacity(disk.sizeBytes)}</td>
            <td>{disk.review ? t("Kræver analyse", "Needs inspection") : t("Diskidentitet fundet", "Disk identified")}
              {disk.retired && <small>{t("VM slettet", "VM deleted")}</small>}
              {disk.zfsReadOnly && <small>{t("Skrivebeskyttet", "Read-only")}</small>}
            </td>
            {actions && <td><div className="recovery-disk-actions">
              {csrf && recoverable(disk) && <button className="secondary" type="button" disabled={!current}
                onClick={() => { setAnalysis(undefined); setFileDisk(undefined); setSelected(disk); }}>{t("Gendan som ny VM", "Recover as a new VM")}</button>}
              {analysisCSRF && disk.format === "qcow2" && disk.revision && <button className="secondary" type="button" disabled={!current}
                onClick={event => {
                  if (!disk.revision) return;
                  analysisAction.current = event.currentTarget;
                  setSelected(undefined);
                  setFileDisk(undefined);
                  setAnalysis({ ...disk, revision: disk.revision });
                }}>{t("Analysér disk", "Inspect disk")}</button>}
              {fileCSRF && disk.format === "qcow2" && disk.revision && <button className="secondary" type="button" disabled={!current}
                onClick={event => {
                  if (!disk.revision) return;
                  fileAction.current = event.currentTarget;
                  setSelected(undefined);
                  setAnalysis(undefined);
                  setFileDisk({ ...disk, revision: disk.revision });
                }}>{t("Gennemse filer", "Browse files")}</button>}
            </div></td>}
          </tr>)}</tbody>
        </table>
      </div>}
    </>}
    {csrf && current && selected && <RecoveryForm key={selected.vmId + "/" + selected.revision}
      hostId={hostId} disk={selected} csrf={csrf} uefi={uefi} t={t}
      onClose={() => setSelected(undefined)} onQueued={id => { setSelected(undefined); onQueued(id); }} />}
  </section>;
}

function recoverable(disk: RecoveryDisk): boolean {
  return !disk.diskId && Boolean(disk.revision) && Number.isSafeInteger(disk.sizeBytes) &&
    (disk.sizeBytes ?? 0) > 0 && (!disk.review || disk.zfsReadOnly === true) &&
    (disk.format !== "zvol" || Boolean(disk.zfsVolume));
}

function RecoveryForm({ hostId, disk, csrf, uefi, t, onClose, onQueued }: {
  hostId: string; disk: RecoveryDisk; csrf: string; uefi: boolean; t: Translate;
  onClose: () => void; onQueued: (id: string) => void;
}) {
  const title = useId();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [retry, setRetry] = useState<VMImportRequest & { id: string }>();

  async function send(input: VMImportRequest & { id: string }) {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      const job = await api<VMImportJob>("/hosts/" + encodeURIComponent(hostId) + "/disk-imports", "POST", input, csrf);
      onQueued(job.id);
    } catch (failure) {
      setError(failure);
      setRetry(!(failure instanceof RequestError) || failure.status >= 500 ? input : undefined);
    } finally {
      setBusy(false);
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || retry || !disk.revision || !disk.sizeBytes) return;
    const data = new FormData(event.currentTarget);
    const name = String(data.get("name") ?? "").trim();
    if (!name) return;
    void send({
      id: crypto.randomUUID(), name, vcpus: Number(data.get("vcpus")), memoryMiB: Number(data.get("ram")),
      diskBus: data.get("disk-bus") === "virtio" ? "virtio" : "sata",
      guestFirmware: data.get("firmware") === "uefi" ? { mode: "uefi" } : undefined,
      source: { name: disk.zfsVolume ? "disk.raw" : "disk.qcow2", revision: disk.revision, virtualBytes: disk.sizeBytes,
        recovery: { vmId: disk.vmId, zfsVolume: disk.zfsVolume,
          confirmMigrationRecord: disk.review && data.get("confirm") === "on" ? true : undefined } },
    });
  }

  return <form className="fields" aria-labelledby={title} onSubmit={submit}>
    <h4 id={title} className="full">{t("Gendan som ny VM", "Recover as a new VM")}</h4>
    <p className="field-note full"><strong>{disk.name}</strong>{" · "}
      {t("BBHyper kopierer kildedisken og opretter VM’en stoppet med frakoblet netværk.",
        "BBHyper copies the source disk and creates the VM powered off with networking disconnected.")}</p>
    {!retry && <>
      <label className="full">{t("Navn på ny VM", "New VM name")}
        <input autoFocus name="name" required maxLength={100} disabled={busy} /></label>
      <label>{t("vCPU", "vCPUs")} <input name="vcpus" type="number" min={1} max={1024} step={1} defaultValue={2} required disabled={busy} /></label>
      <label>{t("RAM (MiB)", "RAM (MiB)")} <input name="ram" type="number" min={128} step={1} defaultValue={2048} required disabled={busy} /></label>
      <label>{t("Diskcontroller", "Disk controller")} <select name="disk-bus" disabled={busy}>
        <option value="sata">SATA</option><option value="virtio">VirtIO</option>
      </select></label>
      <label>Firmware <select name="firmware" disabled={busy}>
        <option value="bios">BIOS</option>{uefi && <option value="uefi">UEFI</option>}
      </select></label>
      {disk.review && <label className="check full"><input name="confirm" type="checkbox" required disabled={busy} />
        {t("Jeg har kontrolleret migrationsvolumenet i den skrivebeskyttede pulje.",
          "I have checked the migration volume in the read-only pool.")}</label>}
    </>}
    {error !== null && <p className="error full" role="alert">
      {error instanceof RequestError && (error.code === "vm_import_changed" || error.code === "vm_import_source") ?
        t("Kildedisken er ændret eller utilgængelig. Søg efter diskene igen.",
          "The source disk has changed or is unavailable. Scan for disks again.") : errorText(error, t)}
    </p>}
    <div className="full">
      {retry ?
        <button type="button" className="primary" disabled={busy} onClick={() => void send(retry)}>
          {t("Prøv samme gendannelse igen", "Retry the same recovery")}</button> :
        <button type="submit" className="primary" disabled={busy}>{t("Opret VM fra kopi", "Create VM from copy")}</button>}
      {" "}<button type="button" className="secondary" disabled={busy} onClick={onClose}>{t("Luk", "Close")}</button>
    </div>
  </form>;
}
