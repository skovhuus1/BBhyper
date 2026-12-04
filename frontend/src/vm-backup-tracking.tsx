import { useEffect, useState } from "react";
import { api, type Host, type Resource, type VMBackupTrackingReport } from "./api";
import { errorText, type Translate } from "./i18n";

const states: Record<VMBackupTrackingReport["state"], [string, string]> = {
  unsupported: ["Ikke understøttet på denne disk", "Unsupported on this disk"],
  unconfigured: ["Afventer fuld backup", "Waiting for a full backup"],
  tracking: ["Aktiv", "Active"],
  needs_full: ["Kræver fuld backup", "Full backup required"],
  partial: ["Nogle ændringskort kræver fuld backup", "Some change maps require a full backup"],
};

export function VMBackupTracking({ vm, host, csrf, t }: { vm: Resource; host: Host; csrf?: string; t: Translate }) {
  const [report, setReport] = useState<VMBackupTrackingReport>();
  const [failed, setFailed] = useState(false);
  const [resetRevision, setResetRevision] = useState<string>();
  const [resetting, setResetting] = useState(false);
  const [resetComplete, setResetComplete] = useState(false);
  const [resetError, setResetError] = useState<unknown>(null);
  const reachable = host.status === "reachable" && !vm.stale;
  const path = "/hosts/" + host.id + "/vms/" + vm.externalId + "/backup-tracking";
  useEffect(() => {
    if (!reachable || resetting) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    setFailed(false);
    async function refresh() {
      try {
        const next = await api<VMBackupTrackingReport>(path, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setReport(next);
          setFailed(false);
          if (next.state !== "unconfigured") setResetComplete(false);
        }
      } catch {
        if (!request.signal.aborted) setFailed(true);
      } finally {
        if (!request.signal.aborted) timer = setTimeout(() => void refresh(), 15000);
      }
    }
    void refresh();
    return () => {
      request.abort();
      clearTimeout(timer);
    };
  }, [reachable, path, vm.status, vm.configurationRevision, resetting]);

  async function reset() {
    if (!reachable || !csrf || !resetRevision || resetting) return;
    setResetting(true);
    setResetRevision(undefined);
    setResetComplete(false);
    setResetError(null);
    try {
      setReport(await api<VMBackupTrackingReport>(path + "/reset", "POST", { revision: resetRevision, confirmed: true }, csrf));
      setResetComplete(true);
    } catch (failure) {
      setReport(undefined);
      setResetError(failure);
    } finally {
      setResetting(false);
    }
  }

  const status = !reachable || failed ? t("Status utilgængelig", "Status unavailable") :
    report ? t(...states[report.state]) : t("Kontrollerer…", "Checking…");
  return <><dt>{t("Ændringssporing (CBT)", "Change tracking (CBT)")}</dt><dd className="backup-tracking-status">
    <span>{status}</span>
    {reachable && csrf && !failed && report?.resetRevision && !resetRevision && !resetting &&
      <button type="button" className="secondary" onClick={() => {
        setResetError(null);
        setResetRevision(report.resetRevision);
      }}>{t("Nulstil ændringssporing", "Reset change tracking")}</button>}
    {resetRevision && <div className="backup-tracking-confirmation">
      <span>{t("Næste backup af systemdisken bliver fuld. Eksisterende gendannelsespunkter bevares.",
        "The next system disk backup will be full. Existing recovery points are kept.")}</span>
      <div>
        <button type="button" className="secondary" onClick={() => setResetRevision(undefined)}>{t("Annullér", "Cancel")}</button>
        <button type="button" className="primary" disabled={!reachable || !csrf} onClick={() => void reset()}>{t("Bekræft nulstilling", "Confirm reset")}</button>
      </div>
    </div>}
    {resetting && <small role="status">{t("Nulstiller ændringssporing…", "Resetting change tracking…")}</small>}
    {resetComplete && <small role="status">{t("Ændringssporingen er nulstillet.", "Change tracking was reset.")}</small>}
    {resetError !== null && <small role="alert" className="error">{errorText(resetError, t)}</small>}
  </dd></>;
}
