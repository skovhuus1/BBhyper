import { useEffect, useState } from "react";
import { api, type Host, type Resource, type VMBackupTrackingReport } from "./api";
import type { Translate } from "./i18n";

const states: Record<VMBackupTrackingReport["state"], [string, string]> = {
  unsupported: ["Ikke understøttet på denne disk", "Unsupported on this disk"],
  unconfigured: ["Afventer første fulde backup", "Waiting for the first full backup"],
  tracking: ["Aktiv", "Active"],
  needs_full: ["Kræver fuld backup", "Full backup required"],
  partial: ["Nogle ændringskort kræver fuld backup", "Some change maps require a full backup"],
};

export function VMBackupTracking({ vm, host, t }: { vm: Resource; host: Host; t: Translate }) {
  const [report, setReport] = useState<VMBackupTrackingReport>();
  const [failed, setFailed] = useState(false);
  const reachable = host.status === "reachable" && !vm.stale;
  useEffect(() => {
    if (!reachable) return;
    const request = new AbortController();
    const path = "/hosts/" + host.id + "/vms/" + vm.externalId + "/backup-tracking";
    let timer: ReturnType<typeof setTimeout> | undefined;
    setReport(undefined);
    setFailed(false);
    async function refresh() {
      try {
        const next = await api<VMBackupTrackingReport>(path, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setReport(next);
          setFailed(false);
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
  }, [reachable, host.id, vm.externalId, vm.status, vm.configurationRevision]);

  const status = !reachable || failed ? t("Status utilgængelig", "Status unavailable") :
    report ? t(...states[report.state]) : t("Kontrollerer…", "Checking…");
  return <><dt>{t("Ændringssporing (CBT)", "Change tracking (CBT)")}</dt><dd>{status}</dd></>;
}
