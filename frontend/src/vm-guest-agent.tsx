import { useEffect, useState } from "react";
import { api, type Host, type Resource, type VMGuestAgentReport } from "./api";
import type { Translate } from "./i18n";

export function useVMGuestAgent(vm: Resource | undefined, host: Host | undefined, t: Translate) {
  const reachable = host?.status === "reachable" && !vm?.stale;
  const supported = host?.capabilities.vmGuestAgent;
  const hostId = host?.id;
  const vmId = vm?.externalId;
  const check = supported && reachable && vm?.guestAgentEnabled && vm.status === "running" && !vm.paused && hostId === vm.hostId;
  const identity = check ? JSON.stringify([hostId, vmId, vm?.configurationRevision]) : undefined;
  const [observation, setObservation] = useState<{ identity: string; report?: VMGuestAgentReport }>();
  const latest = identity && observation?.identity === identity ? observation : undefined;
  const report = latest?.report;
  useEffect(() => {
    setObservation(undefined);
    if (!identity || !hostId || !vmId) return;
    const requestIdentity = identity;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const request = new AbortController();
    const path = "/hosts/" + hostId + "/vms/" + vmId + "/guest-agent";
    async function refresh() {
      try {
        const next = await api<VMGuestAgentReport>(path, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setObservation({ identity: requestIdentity, report: next.vmId === vmId ? next : undefined });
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
  }, [identity, hostId, vmId]);

  const state = !reachable || hostId !== vm?.hostId || (latest && !report) ? "unavailable" :
    !supported ? "unsupported" :
    !vm?.guestAgentEnabled || report?.state === "disabled" ? "disabled" :
    vm?.paused ? "paused" :
    !check || report?.state === "inactive" ? "inactive" : report?.state ?? "checking";
  const labels = {
    unavailable: t("Status utilgængelig", "Status unavailable"),
    unsupported: t("Gæsteagent ikke tilgængelig på værten", "Guest agent unavailable on this host"),
    disabled: t("Gæstekanal slået fra", "Guest channel disabled"),
    paused: t("Sat på pause", "Paused"),
    inactive: t("VM’en kører ikke", "VM is not running"),
    checking: t("Kontrollerer…", "Checking…"),
    responsive: t("Installeret og kører", "Installed and running"),
    unresponsive: t("Agenten svarer ikke", "Agent is not responding"),
  };
  return { state, status: labels[state], report: state === "responsive" ? report : undefined };
}

export function vmNetworkAddresses(vm: Resource, host: Host | undefined, report: VMGuestAgentReport | undefined) {
  const live = !vm.stale && host?.status === "reachable" && vm.status === "running" && !vm.paused;
  function adapter(connected: boolean, reported: boolean, addresses: string[] | undefined, observed: string[] | undefined) {
    return {
      reported: connected && live && reported,
      addresses: connected && live ? (reported ? addresses : observed) ?? [] : [],
    };
  }
  const matchesPrimary = !!vm.networkMac && report?.adapterMac?.toLowerCase() === vm.networkMac.toLowerCase();
  return {
    primary: adapter(!!vm.networkVlan, matchesPrimary, report?.adapterAddresses, vm.networkObservedIps),
    additional: (vm.additionalNetworkAdapters ?? []).map(device => {
      const current = report?.additionalAdapters?.find(item =>
        item.slot === device.slot && item.mac.toLowerCase() === device.macAddress.toLowerCase());
      return adapter(!!device.vlan, !!current, current?.addresses, device.observedIps);
    }),
  };
}
