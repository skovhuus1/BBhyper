import { useEffect, useState } from "react";
import { api, type LiveMigrationDestinationView } from "./api";
import { errorText, type Translate } from "./i18n";

const reasons: Record<string, [string, string]> = {
  source_unreachable: ["Kildeværtens VM-status er utilgængelig.", "The source host’s VM status is unavailable."],
  vm_not_running: ["VM’en skal køre for at se flyttemål.", "The VM must be running to view migration destinations."],
  vm_definition_unavailable: ["VM-konfigurationen kunne ikke læses.", "The VM configuration could not be read."],
  quorum_unconfigured: ["Quorumadgang til liveflytning mangler.", "Quorum access for live migration has not been configured."],
  quorum_unavailable: ["Quorum kunne ikke bekræfte værterne.", "Quorum could not confirm the hosts."],
  vm_ownership_unregistered: ["VM’en har endnu ingen ejer i quorum.", "The VM has no owner registered in quorum."],
  vm_owner_changed: ["Quorum registrerer en anden vært som ejer.", "Quorum records a different host as the owner."],
  vm_handoff_pending: ["En overdragelse af VM’en er allerede reserveret.", "A handoff is already reserved for this VM."],
  source_boot_unconfirmed: ["Kildeværtens aktuelle opstart er ubekræftet.", "The source host’s current boot is unconfirmed."],
  host_unreachable: ["Værten kan ikke kontaktes", "Host unreachable"],
  compute_unavailable: ["KVM eller QEMU er utilgængelig", "KVM or QEMU unavailable"],
  host_boot_unconfirmed: ["Opstart ubekræftet i klyngen", "Boot unconfirmed in this cluster"],
  cluster_confirmed: ["Opstart bekræftet i klyngen", "Boot confirmed in this cluster"],
};

export function VMMigrationDestinations({ host, vm, t }: { host: string; vm: string; t: Translate }) {
  const [revision, setRevision] = useState(0);
  const [report, setReport] = useState<LiveMigrationDestinationView>();
  const [failure, setFailure] = useState<unknown>(null);

  useEffect(() => {
    const request = new AbortController();
    const path = "/hosts/" + encodeURIComponent(host) + "/vms/" + encodeURIComponent(vm) + "/live-migration-destinations";
    api<LiveMigrationDestinationView>(path, "GET", undefined, undefined, { signal: request.signal })
      .then(result => { if (!request.signal.aborted) setReport(result); })
      .catch(error => { if (!request.signal.aborted) setFailure(error); });
    return () => request.abort();
  }, [host, vm, revision]);

  function refresh() {
    setReport(undefined);
    setFailure(null);
    setRevision(value => value + 1);
  }

  const reason = (status: string) => t(...(reasons[status] ?? ["Status ukendt", "Unknown status"]));
  const loading = !report && failure === null;
  return <>
    {loading && <p role="status" className="muted">{t("Tjekker værterne i klyngen…", "Checking the hosts in quorum…")}</p>}
    {failure !== null && <p role="alert" className="error">{errorText(failure, t)}</p>}
    {report?.sourceIssue && <p role="status">{reason(report.sourceIssue)}</p>}
    {report && !report.sourceIssue && (report.destinations.length ? <>
      <p className="field-note">{t("Quorum bekræfter værtens opstart. CPU, lager og netværk skal også passe til VM’en.",
        "Quorum confirms the host’s boot. CPU, storage and networking must also be compatible with the VM.")}</p>
      <dl className="properties">
        {report.destinations.map(host => <div key={host.id} className="vm-migration-host">
          <dt>{host.name}</dt>
          <dd><span className="status" data-state={host.status === "cluster_confirmed" ? "online" : "unknown"}>
            <i aria-hidden="true" />{reason(host.status)}
          </span></dd>
        </div>)}
      </dl>
    </> : <p>{t("Der er ingen andre registrerede værter.", "There are no other registered hosts.")}</p>)}
    <div><button type="button" className="secondary" disabled={loading} onClick={refresh}>{t("Opdatér status", "Refresh status")}</button></div>
  </>;
}
