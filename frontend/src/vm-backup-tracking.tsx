import { useEffect, useState } from "react";
import { api, type Host, type Resource, type VMBackupTrackingReport } from "./api";
import { errorText, type Translate } from "./i18n";

const states: Record<VMBackupTrackingReport["state"], [string, string]> = {
  unsupported: ["Ikke understøttet på denne disk", "Unsupported on this disk"],
  unavailable: ["Status utilgængelig", "Status unavailable"],
  unconfigured: ["Afventer fuld backup", "Waiting for a full backup"],
  tracking: ["Ændringskort aktivt", "Change map active"],
  needs_full: ["Kræver fuld backup", "Full backup required"],
  partial: ["Nogle ændringskort kræver fuld backup", "Some change maps require a full backup"],
};

export function useVMBackupTracking(vm: Resource, host?: Host) {
  const [result, setResult] = useState<{ key: string; report?: VMBackupTrackingReport }>();
  const [resettingDisk, setResettingDisk] = useState<string>();
  const resetting = resettingDisk !== undefined;
  const capable = host?.capabilities.vmBackupTracking === true;
  const reachable = host?.status === "reachable" && !vm.stale;
  const path = "/hosts/" + vm.hostId + "/vms/" + vm.externalId + "/backup-tracking";
  const key = [path, vm.configurationRevision, vm.status, vm.paused].join("/");
  const current = reachable && capable && result?.key === key ? result : undefined;
  const report = current?.report;
  const failed = current !== undefined && !report;

  useEffect(() => {
    if (!capable || !reachable || resetting) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      try {
        const next = await api<VMBackupTrackingReport>(path, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setResult({ key, report: next.configurationRevision && vm.configurationRevision &&
            next.configurationRevision !== vm.configurationRevision ? undefined : next });
        }
      } catch {
        if (!request.signal.aborted) setResult({ key });
      } finally {
        if (!request.signal.aborted) timer = setTimeout(() => void refresh(), 15000);
      }
    }
    void refresh();
    return () => {
      request.abort();
      clearTimeout(timer);
    };
  }, [capable, reachable, path, key, vm.configurationRevision, resetting]);

  async function reset(csrf: string, revision: string, diskId: string) {
    setResettingDisk(diskId);
    try {
      const request = diskId ? { diskId, revision, confirmed: true } : { revision, confirmed: true };
      const updated = await api<VMBackupTrackingReport>(path + "/reset", "POST", request, csrf);
      setResult({ key, report: updated.configurationRevision && vm.configurationRevision &&
        updated.configurationRevision !== vm.configurationRevision ? undefined : updated });
    } catch (failure) {
      setResult({ key });
      throw failure;
    } finally {
      setResettingDisk(undefined);
    }
  }

  function diskStatus(id: string, system: boolean, t: Translate) {
    if (!reachable || failed) return t("Status utilgængelig", "Status unavailable");
    if (!capable) return t("Ingen ændringssporing på værten", "No change tracking on this host");
    if (!report) return t("Kontrollerer…", "Checking…");
    if (system) {
      if (report.state === "unsupported" && vm.systemDiskZfsPoolGuid) {
        return t("Fuld kopi af ZFS-disken", "Full copy of the ZFS disk");
      }
      return t(...states[report.state]);
    }
    const state = report.dataDisks?.find(disk => disk.diskId === id)?.state;
    if (!state || state === "unavailable") return t("Status utilgængelig", "Status unavailable");
    if (state === "full_copy") return t("Fuld kopi ved backup", "Full copy on backup");
    return t(...states[state]);
  }

  return { report, resettingDisk, diskStatus, reset };
}

export function VMBackupTrackingReset({ tracking, diskId, diskName, csrf, t }: {
  tracking: ReturnType<typeof useVMBackupTracking>; diskId: string; diskName: string; csrf?: string; t: Translate;
}) {
  const [resetRevision, setResetRevision] = useState<string>();
  const [resetComplete, setResetComplete] = useState(false);
  const [resetError, setResetError] = useState<unknown>(null);
  const { report, resettingDisk } = tracking;
  const diskTracking = diskId ? report?.dataDisks?.find(disk => disk.diskId === diskId) : report;
  const currentRevision = diskTracking?.resetRevision;
  const resetting = resettingDisk === diskId;
  const mayReset = Boolean(csrf && currentRevision && resettingDisk === undefined);
  const confirmCurrent = mayReset && resetRevision === currentRevision;

  async function reset() {
    if (!confirmCurrent || !csrf || !resetRevision) return;
    setResetRevision(undefined);
    setResetComplete(false);
    setResetError(null);
    try {
      await tracking.reset(csrf, resetRevision, diskId);
      setResetComplete(true);
    } catch (failure) {
      setResetError(failure);
    }
  }

  if (!mayReset && !resetRevision && !resetting && !resetComplete && !resetError) return null;
  return <div className="backup-tracking-status">
    {mayReset && !resetRevision &&
      <button type="button" className="secondary" onClick={() => {
        setResetError(null);
        setResetComplete(false);
        setResetRevision(currentRevision);
      }}>{t("Nulstil ændringssporing", "Reset change tracking")}</button>}
    {resetRevision && <div className="backup-tracking-confirmation">
      <span>{t(`Næste backup af ${diskName} bliver fuld. Eksisterende gendannelsespunkter bevares.`,
        `The next backup of ${diskName} will be full. Existing recovery points are kept.`)}</span>
      {resetRevision !== currentRevision && <small role="status">{t(
        "Ændringskortet er ændret. Annullér, og åbn nulstillingen igen.",
        "The change map changed. Cancel and reopen the reset.")}</small>}
      <div>
        <button type="button" className="secondary" onClick={() => setResetRevision(undefined)}>{t("Annullér", "Cancel")}</button>
        <button type="button" className="primary" disabled={!confirmCurrent} onClick={() => void reset()}>{t("Bekræft nulstilling", "Confirm reset")}</button>
      </div>
    </div>}
    {resetting && <small role="status">{t("Nulstiller ændringssporing…", "Resetting change tracking…")}</small>}
    {resetComplete && diskTracking?.state === "unconfigured" &&
      <small role="status">{t("Ændringssporingen er nulstillet.", "Change tracking was reset.")}</small>}
    {resetError !== null && <small role="alert" className="error">{errorText(resetError, t)}</small>}
  </div>;
}
