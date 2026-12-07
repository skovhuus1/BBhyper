import { useEffect, useId, useRef, useState } from "react";
import { api, type RecoveryDisk, type RecoveryDiskAnalysis } from "./api";
import { errorText, type Translate } from "./i18n";

const headers: Record<RecoveryDiskAnalysis["header"], [string, string]> = {
  standalone: ["Selvstændig QCOW2-disk", "Standalone QCOW2 disk"],
  invalid: ["Ugyldige eller ufuldstændige headerdata", "Invalid or incomplete header data"],
  "requires-backing": ["Kræver en referencedisk", "Requires a backing image"],
  encrypted: ["Disken er krypteret", "The disk is encrypted"],
  "external-data": ["Kræver en ekstern datafil", "Requires an external data file"],
  "unsupported-features": ["Disken bruger formategenskaber, der kræver særskilt analyse", "The image uses features that need separate inspection"],
};
const checks: Record<RecoveryDiskAnalysis["check"], [string, string]> = {
  "not-run": ["Headeren forklarer, hvad disken kræver før kontrol.", "The header shows what is required before a consistency check."],
  consistent: ["QCOW2-kontrollen fandt ingen fejl i diskformatets metadata.", "The QCOW2 check found no inconsistencies in the image metadata."],
  corrupted: ["QCOW2-kontrollen fandt beskadigede metadata.", "The QCOW2 check found corrupt metadata."],
  "leaked-clusters": ["QCOW2-kontrollen fandt allokerede blokke uden reference.", "The QCOW2 check found allocated clusters with no reference."],
  unavailable: ["Metadata kunne ikke kontrolleres. Brug værtskonsollen til en længere analyse.", "The consistency check could not finish. Use the host console for a longer analysis."],
};

export default function RecoveryDiskDiagnostic({ hostId, disk, csrf, capacity, t, onClose }: {
  hostId: string; disk: RecoveryDisk & { revision: string }; csrf: string; capacity: (bytes?: number) => string;
  t: Translate; onClose: () => void;
}) {
  const title = useId();
  const heading = useRef<HTMLHeadingElement>(null);
  const [result, setResult] = useState<{ report: RecoveryDiskAnalysis } | { error: unknown }>();
  const { vmId, diskId, revision } = disk;
  useEffect(() => {
    heading.current?.focus();
    const controller = new AbortController();
    const url = "/hosts/" + encodeURIComponent(hostId) + "/storage/recovery-disk-analysis";
    void api<RecoveryDiskAnalysis>(url, "POST", { vmId, diskId, revision }, csrf, { signal: controller.signal }).then(
      report => { if (!controller.signal.aborted) setResult({ report }); },
      error => { if (!controller.signal.aborted) setResult({ error }); },
    );
    return () => controller.abort();
  }, [hostId, vmId, diskId, revision, csrf]);

  const report = result && "report" in result ? result.report : undefined;
  return <section className="recovery-disk-diagnostic" aria-labelledby={title}>
    <header className="section-heading">
      <h4 id={title} ref={heading} tabIndex={-1}>{t("Diskdiagnostik", "Disk diagnostics")} · {disk.name}</h4>
      <button className="secondary" type="button" onClick={onClose}>{t("Luk", "Close")}</button>
    </header>
    {!result && <p className="empty" role="status">{t("Læser disken skrivebeskyttet…", "Inspecting the disk read-only…")}</p>}
    {result && "error" in result && <p className="error" role="alert">{errorText(result.error, t)}</p>}
    {report && <div role="status" className="recovery-disk-result">
      <strong>{t(...headers[report.header])}</strong>
      <p>{t(...checks[report.check])}</p>
      <dl className="properties">
        {report.version != null && <><dt>{t("Formatversion", "Format version")}</dt><dd>{report.version}</dd></>}
        {report.virtualBytes != null && <><dt>{t("Kapacitet", "Capacity")}</dt><dd>{capacity(report.virtualBytes)}</dd></>}
        {report.backingName && <><dt>{t("Referencediskens filnavn", "Backing image filename")}</dt><dd className="digest">{report.backingName}</dd></>}
        {report.corruptions != null && <><dt>{t("Metadatafejl", "Metadata inconsistencies")}</dt><dd>{report.corruptions}</dd></>}
        {report.leaks != null && <><dt>{t("Blokke uden reference", "Leaked clusters")}</dt><dd>{report.leaks}</dd></>}
      </dl>
      {report.dirty && <p>{t("Headeren viser en afbrudt skrivning.", "The header marks the disk as dirty.")}</p>}
      {report.corrupt && <p>{t("Headeren markerer disken som beskadiget.", "The header marks the disk as corrupt.")}</p>}
    </div>}
  </section>;
}
