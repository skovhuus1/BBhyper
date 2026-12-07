import { useEffect, useId, useState } from "react";
import { api, type RecoveryDiskInventory } from "./api";
import { errorText, type Translate } from "./i18n";

export default function RecoveryDisks({ hostId, current, capacity, t }: {
  hostId: string; current: boolean; capacity: (bytes?: number) => string; t: Translate;
}) {
  const title = useId();
  const [request, setRequest] = useState(0);
  const [data, setData] = useState<RecoveryDiskInventory>();
  const [failure, setFailure] = useState<unknown>(null);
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
        setFailure(null);
        setRequest(value => value + 1);
      }}>{data ? t("Søg igen", "Scan again") : t("Find VM-diske", "Find VM disks")}</button>
    </header>
    {loading && <p className="empty" role="status">{t("Læser diskene på værten…", "Reading disks on the host…")}</p>}
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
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
          </tr>)}</tbody>
        </table>
      </div>}
    </>}
  </section>;
}
