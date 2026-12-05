import { useEffect, useState } from "react";
import { api, type Host, type Resource, type VMGuestAgentReport } from "./api";
import type { Translate } from "./i18n";

export function useVMGuestAgent(vm: Resource, host: Host | undefined, t: Translate) {
  const reachable = host?.status === "reachable" && !vm.stale;
  const supported = host?.capabilities.vmGuestAgent;
  const hostId = host?.id;
  const check = supported && reachable && vm.guestAgentEnabled && vm.status === "running" && !vm.paused && hostId === vm.hostId;
  const identity = check ? JSON.stringify([hostId, vm.externalId, vm.configurationRevision]) : undefined;
  const [observation, setObservation] = useState<{ identity: string; report?: VMGuestAgentReport }>();
  const latest = identity && observation?.identity === identity ? observation : undefined;
  const report = latest?.report;
  useEffect(() => {
    setObservation(undefined);
    if (!identity || !hostId) return;
    const requestIdentity = identity;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const request = new AbortController();
    const path = "/hosts/" + hostId + "/vms/" + vm.externalId + "/guest-agent";
    async function refresh() {
      try {
        const next = await api<VMGuestAgentReport>(path, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setObservation({ identity: requestIdentity, report: next.vmId === vm.externalId ? next : undefined });
        }
      } catch {
        if (!request.signal.aborted) setObservation({ identity: requestIdentity });
      } finally {
        if (!request.signal.aborted) timer = setTimeout(() => void refresh(), 10000);
      }
    }
    void refresh();
    return () => {
      request.abort();
      clearTimeout(timer);
    };
  }, [identity, hostId, vm.externalId]);

  const state = !reachable || hostId !== vm.hostId || (latest && !report) ? "unavailable" :
    !supported ? "unsupported" :
    !vm.guestAgentEnabled || report?.state === "disabled" ? "disabled" :
    vm.paused ? "paused" :
    !check || report?.state === "inactive" ? "inactive" : report?.state ?? "checking";
  const labels = {
    unavailable: t("Status utilgængelig", "Status unavailable"),
    unsupported: t("Gæsteagent ikke tilgængelig på værten", "Guest agent unavailable on this host"),
    disabled: t("Deaktiveret", "Disabled"),
    paused: t("Sat på pause", "Paused"),
    inactive: t("VM’en kører ikke", "VM is not running"),
    checking: t("Kontrollerer…", "Checking…"),
    responsive: t("Svarer", "Responding"),
    unresponsive: t("Svarer ikke", "Not responding"),
  };
  return { state, status: labels[state], report: state === "responsive" ? report : undefined };
}

export function VMGuestAgent({ vm, host, t }: { vm: Resource; host: Host; t: Translate }) {
  const { status } = useVMGuestAgent(vm, host, t);
  return <><dt>{t("Gæsteagent", "Guest agent")}</dt><dd>{status}</dd></>;
}
