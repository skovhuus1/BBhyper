import { useEffect, useState } from "react";
import { api, type Host, type Resource, type VMGuestAgentReport } from "./api";
import type { Translate } from "./i18n";

export function useVMGuestAgent(vm: Resource, host: Host | undefined, t: Translate) {
  const [observation, setObservation] = useState<{ report: VMGuestAgentReport; revision?: string }>();
  const [failed, setFailed] = useState(false);
  const reachable = host?.status === "reachable" && !vm.stale;
  const supported = host?.capabilities.vmGuestAgent;
  const check = supported && reachable && vm.guestAgentEnabled && vm.status === "running" && !vm.paused;
  const hostId = host?.id;
  const revision = vm.configurationRevision;
  const report = observation?.report.vmId === vm.externalId && observation?.revision === revision ? observation.report : undefined;
  useEffect(() => {
    if (!check || !hostId) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const request = new AbortController();
    const path = "/hosts/" + hostId + "/vms/" + vm.externalId + "/guest-agent";
    setObservation(undefined);
    setFailed(false);
    async function refresh() {
      try {
        const next = await api<VMGuestAgentReport>(path, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted && next.vmId === vm.externalId) {
          setObservation({ report: next, revision });
          setFailed(false);
        }
      } catch {
        if (!request.signal.aborted) setFailed(true);
      } finally {
        if (!request.signal.aborted) timer = setTimeout(() => void refresh(), 10000);
      }
    }
    void refresh();
    return () => {
      request.abort();
      clearTimeout(timer);
    };
  }, [check, hostId, vm.externalId, revision]);

  const status = !supported ? t("Gæsteagent ikke tilgængelig på værten", "Guest agent unavailable on this host") :
    !reachable || (check && failed) ? t("Status utilgængelig", "Status unavailable") :
    !vm.guestAgentEnabled || (check && report?.state === "disabled") ? t("Deaktiveret", "Disabled") :
    vm.paused ? t("Sat på pause", "Paused") :
    !check || report?.state === "inactive" ? t("VM’en kører ikke", "VM is not running") :
    !report ? t("Kontrollerer…", "Checking…") :
    report.state === "responsive" ? t("Svarer", "Responding") : t("Svarer ikke", "Not responding");
  return { status, report: check && !failed && report?.state === "responsive" ? report : undefined };
}

export function VMGuestAgent({ vm, host, t }: { vm: Resource; host: Host; t: Translate }) {
  const { status } = useVMGuestAgent(vm, host, t);
  return <><dt>{t("Gæsteagent", "Guest agent")}</dt><dd>{status}</dd></>;
}
