import { useEffect, useState } from "react";
import { api, type Host, type Resource, type VMGuestAgentReport } from "./api";
import type { Translate } from "./i18n";

export function VMGuestAgent({ vm, host, t, showAddresses = false }: {
  vm: Resource;
  host: Host;
  t: Translate;
  showAddresses?: boolean;
}) {
  const [report, setReport] = useState<VMGuestAgentReport>();
  const [failed, setFailed] = useState(false);
  const reachable = host.status === "reachable" && !vm.stale;
  const check = reachable && vm.guestAgentEnabled && vm.status === "running" && !vm.paused;
  useEffect(() => {
    if (!check) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const request = new AbortController();
    const path = "/hosts/" + host.id + "/vms/" + vm.externalId + "/guest-agent";
    setReport(undefined);
    setFailed(false);
    async function refresh() {
      try {
        const next = await api<VMGuestAgentReport>(path, "GET", undefined, undefined, { signal: request.signal });
        if (!request.signal.aborted) {
          setReport(next);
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
  }, [check, host.id, vm.externalId, vm.configurationRevision]);

  const status = !reachable || (check && failed) ? t("Status utilgængelig", "Status unavailable") :
    !vm.guestAgentEnabled || (check && report?.state === "disabled") ? t("Deaktiveret", "Disabled") :
    vm.paused ? t("Sat på pause", "Paused") :
    !check || report?.state === "inactive" ? t("VM’en kører ikke", "VM is not running") :
    !report ? t("Kontrollerer…", "Checking…") :
    report.state === "responsive" ? t("Svarer", "Responding") : t("Svarer ikke", "Not responding");
  return <>
    <dt>{t("Gæsteagent", "Guest agent")}</dt><dd>{status}</dd>
    {showAddresses && check && !failed && report?.state === "responsive" && <>
      <dt>{t("Gæstens IP-adresser", "Guest IP addresses")}</dt>
      <dd>{!report.addressesKnown ? t("IP-adresser kunne ikke aflæses", "Could not read IP addresses") :
        report.addresses?.length ? report.addresses.map(address => <div key={address} className="digest">{address}</div>) :
        t("Ingen adresser rapporteret", "No addresses reported")}</dd>
    </>}
  </>;
}
